package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptrace"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting"
	"github.com/gin-gonic/gin"
)

func qualityBillingOrigin(info *relaycommon.RelayInfo) model.QualityOrigin {
	o := model.QualityOrigin{RetryIndex: info.RetryIndex, TenantID: int(info.TenantID), UserID: info.UserId, RequestID: info.RequestId, GroupKey: info.UsingGroup, Model: info.GetBillingModelName(), BusinessKey: "relay:" + info.RequestId, Realtime: info.RelayFormat == types.RelayFormatOpenAIRealtime, CrossGroup: setting.IsAutoGroup(info.TokenGroup) || info.TokenGroup == common.CustomTokenGroup}
	if !info.IsPlayground {
		o.TokenID = info.TokenId
	}
	if info.MembershipBillingRequestID != "" {
		o.BusinessKey = "membership:" + info.MembershipBillingRequestID
	}
	return o
}

func BeginQualityDispatch(info *relaycommon.RelayInfo) (*model.QualityCharge, error) {
	if !model.QualityReady() || info == nil || info.IsChannelTest || info.TenantID != 0 || common.BatchUpdateEnabled {
		return nil, nil
	}
	o := qualityBillingOrigin(info)
	if info.MembershipBillingRequestID == "" {
		switch b := info.Billing.(type) {
		case *imageGenerationBillingSession:
			o.BusinessKey = fmt.Sprintf("image:%d", b.generationID)
			o.TokenID = 0
		case *BillingSession:
			if b.task != nil {
				o.BusinessKey = fmt.Sprintf("task:%d", b.task.ID)
			}
		}
	}
	source := info.BillingSource
	if source == "" {
		source = BillingSourceWallet
	}
	return model.BeginQualityAttempt(o, source, int64(info.SubscriptionId))
}

func qualityBillingError(err error) *types.NewAPIError {
	switch {
	case errors.Is(err, model.ErrTaskBillingInsufficientToken):
		return types.NewErrorWithStatusCode(err, types.ErrorCodePreConsumeTokenQuotaFailed, http.StatusForbidden, types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
	case errors.Is(err, model.ErrTaskBillingInsufficientWallet), errors.Is(err, model.ErrTaskBillingInsufficientSubscription), errors.Is(err, model.ErrTaskBillingNoActiveSubscription):
		return types.NewErrorWithStatusCode(err, types.ErrorCodeInsufficientUserQuota, http.StatusForbidden, types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
	}
	return types.NewError(err, types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
}

func (s *BillingSession) startQualityPreConsume(quota int) (bool, *types.NewAPIError) {
	if !model.QualityReady() || s.relayInfo == nil || s.relayInfo.IsChannelTest {
		return false, nil
	}
	receipt, res, err := model.StartQualityReservation(qualityBillingOrigin(s.relayInfo), s.funding.Source(), int64(quota))
	if err != nil {
		return true, qualityBillingError(err)
	}
	if receipt == nil {
		return false, nil
	}
	s.qualityID = receipt.ChargeID
	s.preConsumedQuota = quota
	if !s.relayInfo.IsPlayground {
		s.tokenConsumed = quota
	}
	switch f := s.funding.(type) {
	case *WalletFunding:
		f.consumed = quota
		f.tracked = receipt.WalletUsageID != ""
	case *SubscriptionFunding:
		f.subscriptionId = res.UserSubscriptionId
		f.preConsumed = res.PreConsumed
		f.AmountTotal = res.AmountTotal
		f.AmountUsedAfter = res.AmountUsedAfter
		if p, err := model.GetSubscriptionPlanInfoByUserSubscriptionId(f.subscriptionId); err == nil && p != nil {
			f.PlanId, f.PlanTitle = p.PlanId, p.PlanTitle
		}
	}
	s.syncRelayInfo()
	return true, nil
}

// Legacy requests without an initial reservation may still be charged by
// SettleBilling. A missing receipt means the request was never in scope.
func settleQualityFallback(ctx *gin.Context, info *relaycommon.RelayInfo, actual int) (bool, error) {
	if !model.QualityReady() || info.TenantID != 0 || info.FinalPreConsumedQuota != 0 || info.BillingSource == BillingSourceSubscription || common.BatchUpdateEnabled {
		return false, nil
	}
	c, err := model.FindQualityAttempt(qualityBillingOrigin(info))
	if err != nil || c == nil || !c.GPT {
		return false, err
	}
	if _, err := model.SettleQualityReservation(c.ChargeID, int64(actual), qualityBillingOrigin(info)); err != nil {
		return true, err
	}
	if actual > 0 {
		checkAndSendQuotaNotify(info)
	}
	return true, nil
}

func (s *BillingSession) recordQualityGap(actual int) {
	if !model.QualityReady() || s.relayInfo == nil || s.relayInfo.IsChannelTest {
		return
	}
	charged := int64(actual)
	if sub, ok := s.funding.(*SubscriptionFunding); ok {
		charged = int64(s.preConsumedQuota) + sub.settledDelta
	}
	model.RecordQualityCoverageGap(qualityBillingOrigin(s.relayInfo), s.funding.Source(), int64(s.relayInfo.SubscriptionId), charged)
}

// FinishQualityFrame must run immediately after the application frame is
// written. Losing the receipt after a successful write must not cause a retry.
func FinishQualityFrame(c *model.QualityCharge, ambiguous bool) {
	if c == nil {
		return
	}
	if err := model.FinishQualityAttempt(c, time.Now().UnixMilli(), ambiguous); err != nil {
		common.SysError("quality frame evidence pending, charge=" + c.ChargeID)
	}
}

// TraceQualitySDK propagates through SDK-created net/http requests. A second
// complete write can be an SDK replay and does not prove which attempt billed.
func TraceQualitySDK(ctx context.Context, info *relaycommon.RelayInfo) (context.Context, func(), error) {
	c, err := BeginQualityDispatch(info)
	if err != nil || c == nil {
		return ctx, func() {}, err
	}
	var first atomic.Int64
	var repeated atomic.Bool
	trace := &httptrace.ClientTrace{WroteRequest: func(w httptrace.WroteRequestInfo) {
		if w.Err == nil && !first.CompareAndSwap(0, time.Now().UnixMilli()) {
			repeated.Store(true)
		}
	}}
	return httptrace.WithClientTrace(ctx, trace), func() {
		if err := model.FinishQualityAttempt(c, first.Load(), repeated.Load()); err != nil {
			common.SysError("quality SDK dispatch evidence pending, charge=" + c.ChargeID)
		}
	}, nil
}

// QualityTurnMeter belongs to a single websocket reader. Only committed
// differences advance the meter. Settlement independently sums the receipts
// under the parent lock, including a commit whose acknowledgement was lost.
type QualityTurnMeter struct {
	Session *model.QualityCharge
	posted  int
	turn    int
}

func (m *QualityTurnMeter) Charge(info *relaycommon.RelayInfo, total *dto.RealtimeUsage, sentAtMS int64) (int, error) {
	// Fixed and expression prices are for the whole session. A later tier
	// can even lower the final price, so they settle once at close.
	price := info.PriceData
	if snapshot := info.RequestBudget(); snapshot != nil {
		price = snapshot.Price
	}
	if total.TotalTokens == 0 {
		return 0, nil
	}
	if tiered, target, _ := realtimeTieredQuota(info, total); tiered {
		// Keep checking available funds as the stream grows without
		// treating a reversible hold as a separately refundable debit.
		if b, ok := info.Billing.(*BillingSession); ok && b.qualityID == m.Session.ChargeID {
			return 0, b.ReserveBeforeSubmit(target)
		}
		if target > 0 {
			_, err := model.ChangeQualityReservation(m.Session.ChargeID, int64(target), "reserve", false)
			return 0, err
		}
		return 0, nil
	}
	if price.UsePrice {
		return 0, nil
	}
	quota := realtimeAudioQuota(info, info.GetUpstreamModelName(), total)
	delta := quota - m.posted
	if delta < 0 {
		return 0, model.ErrQualityReview
	}
	if delta == 0 {
		return 0, nil
	}
	key := fmt.Sprintf("%s:%d:%d", m.Session.ChargeID, m.Session.Attempt, m.turn+1)
	if err := model.ChargeQualityTurn(m.Session, key, sentAtMS, int64(delta)); err != nil {
		return 0, err
	}
	m.posted, m.turn = quota, m.turn+1
	if m.Session.Source == BillingSourceSubscription {
		info.SubscriptionPostDelta += int64(delta)
	}
	return delta, nil
}
