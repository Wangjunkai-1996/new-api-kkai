package service

import (
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/model_setting"

	"github.com/gin-gonic/gin"
)

const (
	ViolationFeeCodePrefix     = "violation_fee."
	CSAMViolationMarker        = "Failed check: SAFETY_CHECK_TYPE"
	ContentViolatesUsageMarker = "Content violates usage guidelines"
)

func IsViolationFeeCode(code types.ErrorCode) bool {
	return strings.HasPrefix(string(code), ViolationFeeCodePrefix)
}

func HasCSAMViolationMarker(err *types.NewAPIError) bool {
	if err == nil {
		return false
	}
	if strings.Contains(err.Error(), CSAMViolationMarker) || strings.Contains(err.Error(), ContentViolatesUsageMarker) {
		return true
	}
	msg := err.ToOpenAIError().Message
	return strings.Contains(msg, CSAMViolationMarker) || strings.Contains(err.Error(), ContentViolatesUsageMarker)
}

func WrapAsViolationFeeGrokCSAM(err *types.NewAPIError) *types.NewAPIError {
	if err == nil {
		return nil
	}
	oai := err.ToOpenAIError()
	oai.Type = string(types.ErrorCodeViolationFeeGrokCSAM)
	oai.Code = string(types.ErrorCodeViolationFeeGrokCSAM)
	return types.WithOpenAIError(
		oai,
		err.StatusCode,
		types.ErrOptionWithSkipRetry(),
		types.ErrOptionWithOriginalStatusCode(err.GetOriginalStatusCode()),
		types.ErrOptionWithOriginalErrorCode(err.GetOriginalErrorCode()),
		types.ErrOptionWithPolicyEvidence(err.GetPolicyEvidence()),
	)
}

// NormalizeViolationFeeError ensures:
// - if the CSAM marker is present, error.code is set to a stable violation-fee code and skip-retry is enabled.
// - if error.code already has the violation-fee prefix, skip-retry is enabled.
//
// It must be called before retry decision logic.
func NormalizeViolationFeeError(err *types.NewAPIError) *types.NewAPIError {
	if err == nil {
		return nil
	}

	if HasCSAMViolationMarker(err) {
		return WrapAsViolationFeeGrokCSAM(err)
	}

	if IsViolationFeeCode(err.GetErrorCode()) {
		oai := err.ToOpenAIError()
		return types.WithOpenAIError(
			oai,
			err.StatusCode,
			types.ErrOptionWithSkipRetry(),
			types.ErrOptionWithOriginalStatusCode(err.GetOriginalStatusCode()),
			types.ErrOptionWithOriginalErrorCode(err.GetOriginalErrorCode()),
			types.ErrOptionWithPolicyEvidence(err.GetPolicyEvidence()),
		)
	}

	return err
}

func shouldChargeViolationFee(ctx *gin.Context, err *types.NewAPIError) bool {
	if err == nil {
		return false
	}
	if ShouldSkipRetryAfterKKAIPolicy(ctx) {
		return false
	}
	if err.GetErrorCode() == types.ErrorCodeViolationFeeGrokCSAM {
		return true
	}
	// In case some callers didn't normalize, keep a safety net.
	return HasCSAMViolationMarker(err)
}

func calcViolationFeeQuota(amount, groupRatio float64) int {
	if amount <= 0 {
		return 0
	}
	if groupRatio <= 0 {
		return 0
	}
	return common.QuotaRound(amount * common.QuotaPerUnit * groupRatio)
}

// ProtectWalletViolationFee holds a zero-amount receipt. Free requests can
// still run at zero balance and keep their original billing preferences.
func ProtectWalletViolationFee(info *relaycommon.RelayInfo) *types.NewAPIError {
	if !model.WalletRefundTrackingEnabled() || info.UserId <= 0 || info.TenantID != 0 || info.MembershipBillingRequestID != "" || info.BillingSource == BillingSourceSubscription {
		return nil
	}
	if info.RequestId == "" {
		return types.NewError(model.ErrWalletRefundFunding, types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
	}
	key := fmt.Sprintf("violation:%x", common.Sha256Raw([]byte(info.RequestId)))
	applied, err := model.SetWalletRefundRelayUsage(info.UserId, key, 0, "reserve", false)
	if err != nil {
		return types.NewError(err, types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
	}
	if applied {
		info.WalletViolationFeeReceipt = key
	}
	return nil
}

func ReleaseWalletViolationFee(info *relaycommon.RelayInfo) {
	if info != nil && info.WalletViolationFeeReceipt != "" {
		if _, err := model.SetWalletRefundRelayUsage(info.UserId, info.WalletViolationFeeReceipt, 0, "release", false); err != nil {
			common.SysError("wallet violation fee receipt release failed: " + err.Error())
		}
	}
}

// ChargeViolationFeeIfNeeded owns the failed request's funding decision once
// a fee applies. Preserve the receipt if the atomic settlement must be retried.
func ChargeViolationFeeIfNeeded(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, apiErr *types.NewAPIError) bool {
	if ctx == nil || relayInfo == nil || apiErr == nil {
		return false
	}
	if !shouldChargeViolationFee(ctx, apiErr) {
		return false
	}

	groupRatio := relayInfo.PriceData.GroupRatioInfo.GroupRatio
	baseAmount, feeQuota := 0.0, 0
	member := relayInfo.MembershipBillingRequestID != ""
	if member {
		if relayInfo.MembershipPricing == nil {
			return false
		}
		baseAmount = relayInfo.MembershipPricing.ViolationFeeBeforeGroup / relayInfo.MembershipPricing.QuotaPerUnit
		feeQuota = common.QuotaRound(relayInfo.MembershipPricing.ViolationFeeBeforeGroup * groupRatio)
	} else {
		settings := model_setting.GetGrokSettings()
		if settings == nil || !settings.ViolationDeductionEnabled {
			return false
		}
		baseAmount = settings.ViolationDeductionAmount
		feeQuota = calcViolationFeeQuota(baseAmount, groupRatio)
	}
	if feeQuota <= 0 {
		return false
	}

	if member {
		feeQuota = MembershipCharge(relayInfo, feeQuota)
		relayInfo.MembershipHasBillableUsage = true
		if err := SettleBilling(ctx, relayInfo, feeQuota); err != nil {
			logger.LogError(ctx, "membership violation fee settlement pending: "+err.Error())
			return true // Keep the reservation; a database failure is not a refund.
		}
	} else {
		receipt := relayInfo.WalletViolationFeeReceipt
		tokenReserved := 0
		session, _ := relayInfo.Billing.(*BillingSession)
		if session != nil {
			wallet, _ := session.funding.(*WalletFunding)
			if wallet != nil && wallet.tracked {
				session.mu.Lock()
				defer session.mu.Unlock()
				receipt, tokenReserved = wallet.requestID, session.tokenConsumed
				if session.refunded {
					logger.LogError(ctx, "wallet violation fee conflicts with a released request")
					return true
				}
			}
		}
		if receipt != "" {
			if image, ok := relayInfo.Billing.(*imageGenerationBillingSession); ok {
				image.Refund(ctx)
				image.mu.Lock()
				released := image.refunded || image.settled
				image.mu.Unlock()
				if !released {
					logger.LogError(ctx, "image violation fee waiting for generation refund")
					return true
				}
			}
			tokenID := relayInfo.TokenId
			if relayInfo.IsPlayground {
				tokenID = 0
			}
			applied, err := model.SettleWalletViolationFee(relayInfo.UserId, receipt, feeQuota, tokenID, tokenReserved, relayInfo.TokenKey)
			if err != nil {
				logger.LogError(ctx, "wallet violation fee settlement pending: "+err.Error())
				return true
			}
			if session != nil {
				session.settled, session.fundingSettled = true, true
			}
			if receipt != relayInfo.WalletViolationFeeReceipt {
				ReleaseWalletViolationFee(relayInfo)
			}
			if !applied {
				return true
			}
			checkAndSendQuotaNotify(relayInfo, feeQuota-tokenReserved, tokenReserved)
		} else {
			if relayInfo.Billing != nil {
				relayInfo.Billing.Refund(ctx)
			}
			if err := PostConsumeQuota(relayInfo, feeQuota, 0, true); err != nil {
				logger.LogError(ctx, fmt.Sprintf("failed to charge violation fee: %s", err.Error()))
				return true
			}
		}
		model.UpdateUserUsedQuotaAndRequestCount(relayInfo.UserId, int64(feeQuota))
		model.UpdateChannelUsedQuota(relayInfo.ChannelId, feeQuota)
	}

	frtMs, _ := firstSSELatencyMs(relayInfo)
	useTimeSeconds := elapsedSeconds(relayInfo.StartTime, time.Now(), frtMs)
	tokenName := ctx.GetString("token_name")
	oai := apiErr.ToOpenAIError(common.UpstreamAddresses(ctx)...)

	other := model.NewLogOther()
	other.SetAdmin("violation_fee", true)
	other.SetAdmin("violation_fee_code", string(types.ErrorCodeViolationFeeGrokCSAM))
	other.SetAdmin("fee_quota", feeQuota)
	other.SetAdmin("base_amount", baseAmount)
	other.SetPublic("group_ratio", groupRatio)
	other.SetAdmin("status_code", apiErr.StatusCode)
	other.SetAdmin("upstream_error_type", oai.Type)
	other.SetAdmin("upstream_error_code", fmt.Sprintf("%v", oai.Code))
	other.SetAdmin("violation_fee_marker", CSAMViolationMarker)
	attachQuotaSaturation(ctx, relayInfo, other)

	model.RecordConsumeLog(ctx, relayInfo.UserId, model.RecordConsumeLogParams{
		ChannelId:      relayInfo.ChannelId,
		ModelName:      relayInfo.OriginModelName,
		TokenName:      tokenName,
		Quota:          feeQuota,
		Content:        []*common.Message{common.NewMessage("Violation fee charged")},
		TokenId:        relayInfo.TokenId,
		UseTimeSeconds: int(useTimeSeconds),
		IsStream:       relayInfo.IsStream,
		Group:          relayInfo.UsingGroup,
		Other:          other,
	})

	return true
}
