package service

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const membershipPostpaidTopic = "membership.relay.charge"
const membershipLogTopic = "membership.relay.log"

// Only a failed write of a known charge needs retry. Unknown usage never
// enters the outbox, and no request body or API key is retained.
type membershipChargeRetry struct {
	Charge      model.MembershipRelayCharge
	RequestHash string
	Log         *model.ConsumeLogSnapshot `json:",omitempty"`
}

func retryMembershipCharge(ctx context.Context, event model.KKAIOutboxEvent) error {
	var retry membershipChargeRetry
	if common.UnmarshalJsonStr(event.Payload, &retry) != nil || retry.Charge.Quote.RequestID != event.AggregateID ||
		event.EventKey != membershipPostpaidTopic+":"+event.AggregateID || retry.RequestHash == "" {
		return PermanentKKAIOutboxError(model.ErrMembershipInvalidInput)
	}
	retry.Charge.Quote.RequestHash = retry.RequestHash
	_, err := retry.apply(ctx)
	if errors.Is(err, model.ErrMembershipConflict) || errors.Is(err, model.ErrMembershipInvalidInput) {
		return PermanentKKAIOutboxError(err)
	}
	return err
}

func (r *membershipChargeRetry) apply(ctx context.Context) (*model.MembershipBillingRecord, error) {
	if r.Log == nil {
		return r.Charge.Settle(ctx)
	}
	var pricing types.MembershipPricing
	if err := common.UnmarshalJsonStr(r.Charge.Quote.Snapshot, &pricing); err != nil {
		return nil, model.ErrMembershipInvalidInput
	}
	final := *r.Log
	result, err := r.Charge.SettleWithAccounting(ctx, func(tx *gorm.DB, record *model.MembershipBillingRecord) error {
		params := &final.Params
		params.Quota = int(record.ChargedQuota)
		params.Other = r.Log.Params.Other.ForSettlement(params.Quota)
		appendMembershipSettlement(params.Other, record.Source, &pricing, record.RequestID, 0, int(record.ActualQuota), params.Quota)
		entry := final.Entry(record.UserID, record.RequestID)
		if model.LOG_DB == model.DB {
			return model.InsertMembershipConsumeLog(tx, entry)
		}
		// The independent log store must not observe an uncommitted charge.
		return EnqueueKKAIOutboxEvent(ctx, tx, membershipLogTopic+":"+record.RequestID, membershipLogTopic, record.RequestID, time.Time{}, entry)
	})
	if err == nil && result.Applied {
		final.Export(result.UserID)
	}
	return result, err
}

func deliverMembershipLog(ctx context.Context, event model.KKAIOutboxEvent) error {
	var log model.Log
	if common.UnmarshalJsonStr(event.Payload, &log) != nil || log.RequestId == "" || log.RequestId != event.AggregateID || event.EventKey != membershipLogTopic+":"+log.RequestId || log.Id != 0 {
		return PermanentKKAIOutboxError(model.ErrMembershipInvalidInput)
	}
	return model.DeliverMembershipConsumeLog(ctx, &log)
}

// recordRelayConsumption waits for the final log fields before committing a
// postpaid debit. Other funding sources already settled through their own flow.
func recordRelayConsumption(ctx *gin.Context, info *relaycommon.RelayInfo, params model.RecordConsumeLogParams) {
	if !info.MembershipPostpaid {
		model.RecordConsumeLog(ctx, info.UserId, params)
		return
	}
	if info.BillingOutcomeUnknown || membershipStreamIncomplete(info) {
		info.BillingOutcomeUnknown = true
		info.Billing.Refund(ctx)
		return
	}
	session, ok := info.Billing.(*membershipPostpaidSession)
	if !ok {
		info.MembershipSettlementFailed = true
		logger.LogError(ctx, "missing postpaid membership session")
		return
	}
	var snapshot *model.ConsumeLogSnapshot
	if common.LogConsumeEnabled {
		snapshot = model.NewConsumeLogSnapshot(ctx, params)
	}
	if err := session.settle(max(params.Quota, info.MembershipAssessedQuota), snapshot); err != nil {
		logger.LogError(ctx, "membership settlement pending: "+err.Error())
		return
	}
	if info.ResponsesRetryGuard {
		info.ResponsesSettled = true
	}
	params.Quota = info.MembershipChargedQuota
	params.Other = params.Other.ForSettlement(params.Quota)
	appendMembershipSettlement(params.Other, info.BillingSource, info.MembershipPricing, info.MembershipBillingRequestID, 0, info.MembershipAssessedQuota, params.Quota)
	common.SetContextKey(ctx, constant.ContextKeyConsumeLog, &params)
}

type membershipPostpaidSession struct {
	mu       sync.Mutex
	info     *relaycommon.RelayInfo
	quote    model.MembershipBillingRecord
	finished bool
}

func (s *membershipPostpaidSession) Settle(actual int) error {
	return s.settle(actual, nil)
}

func (s *membershipPostpaidSession) settle(actual int, log *model.ConsumeLogSnapshot) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if actual < 0 {
		return model.ErrMembershipInvalidInput
	}
	if s.finished {
		if s.quote.State == "settled" && s.quote.ActualQuota == int64(actual) {
			return nil
		}
		return model.ErrMembershipConflict
	}
	c := model.MembershipRelayCharge{
		Quote: s.quote, Actual: int64(actual),
		Billable: actual > 0 || s.info.MembershipHasBillableUsage,
	}
	if s.info.ChannelMeta != nil {
		c.ChannelID = s.info.ChannelId
	}
	retry := membershipChargeRetry{Charge: c, RequestHash: s.quote.RequestHash, Log: log}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	result, err := retry.apply(ctx)
	if err != nil {
		if errors.Is(err, model.ErrMembershipConflict) || errors.Is(err, model.ErrMembershipInvalidInput) {
			s.info.MembershipSettlementFailed = true
			return err
		}
		queueCtx, stop := context.WithTimeout(context.Background(), 2*time.Second)
		defer stop()
		queueErr := retry.enqueue(queueCtx)
		if queueErr != nil {
			if fileErr := retry.persist(); fileErr != nil {
				s.info.MembershipSettlementFailed = true
				if s.info.TrackWSSettlement != nil {
					s.finished = true
					done := s.info.TrackWSSettlement()
					common.SysError("membership charge has no durable receipt, blocking drain: request=" + s.quote.RequestID)
					go retry.awaitReceipt(done)
				}
				return errors.Join(err, queueErr, fileErr)
			}
		}
		s.finished = true
		return errors.Join(err, queueErr)
	}
	s.quote, s.finished = *result, true
	s.info.MembershipAssessedQuota = int(result.ActualQuota)
	s.info.MembershipChargedQuota = int(result.ChargedQuota)
	return nil
}

func (s *membershipPostpaidSession) Refund(c *gin.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.finished {
		return
	}
	s.finished = true
	if err := model.CloseUnbilledMembershipRelay(s.quote); err != nil {
		s.info.ResponsesRefundFailed = s.info.ResponsesRetryGuard
		logger.LogError(c, "cannot close unbilled membership receipt: "+err.Error())
	}
}

func (*membershipPostpaidSession) NeedsRefund() bool        { return false }
func (*membershipPostpaidSession) GetPreConsumedQuota() int { return 0 }
func (*membershipPostpaidSession) Reserve(target int) error {
	if target < 0 {
		return model.ErrMembershipInvalidInput
	}
	return nil
}
func (s *membershipPostpaidSession) ReserveBeforeSubmit(target int) error { return s.Reserve(target) }
