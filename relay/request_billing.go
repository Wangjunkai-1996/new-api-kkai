package relay

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/gin-gonic/gin"
	"github.com/samber/lo"
)

// PrepareRequestBilling selects the payer and freezes pricing. Transports
// provide the current request body through BodyStorage or BillingRequestInput;
// channel retries retain the resulting billing session and pricing snapshot.
func PrepareRequestBilling(c *gin.Context, info *relaycommon.RelayInfo, beforePreConsume func() error) *types.NewAPIError {
	if err := service.PrepareTenantPricing(c, info); err != nil {
		return types.NewErrorWithStatusCode(err, types.ErrorCodeModelPriceError, http.StatusForbidden, types.ErrOptionWithSkipRetry())
	}
	if err := service.PrepareImagePricing(c, info); err != nil {
		return types.NewErrorWithStatusCode(err, types.ErrorCodeModelPriceError, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	membershipBilling := false
	if info.TenantID == 0 && model.MembershipEnabled() && !info.IsChannelTest {
		var err error
		membershipBilling, err = model.ShouldUseMembershipBilling(info.UserId)
		if err != nil {
			return types.NewErrorWithStatusCode(err, types.ErrorCodeModelPriceError, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
		info.MembershipBillingEnabled = &membershipBilling
	}
	needSensitiveCheck := setting.ShouldCheckPromptSensitive()
	meta := &types.TokenCountMeta{TokenType: types.TokenTypeTokenizer}
	if info.Request != nil && (info.TenantID > 0 || needSensitiveCheck || constant.CountToken || membershipBilling) {
		meta = info.Request.GetTokenCountMeta()
	} else {
		// Avoid building CombineText when only the pricing quantities are needed.
		switch request := info.Request.(type) {
		case *dto.GeneralOpenAIRequest:
			meta.MaxTokens = int(max(lo.FromPtr(request.MaxTokens), lo.FromPtr(request.MaxCompletionTokens)))
		case *dto.OpenAIResponsesRequest:
			meta.MaxTokens = int(lo.FromPtr(request.MaxOutputTokens))
		case *dto.ClaudeRequest:
			meta.MaxTokens = int(lo.FromPtr(request.MaxTokens))
		case *dto.ImageRequest:
			meta = request.GetTokenCountMeta()
		}
	}
	if needSensitiveCheck && meta != nil {
		if contains, words := service.CheckSensitiveText(meta.CombineText); contains {
			service.RequestPolicy(c).AddEvent(service.PolicyEvent{ErrorCode: string(types.ErrorCodeSensitiveWordsDetected), ErrorSource: "local", Decision: service.PolicyDecision{Action: "stop", Reason: "local_rejection", Source: "global"}, Health: "unchanged"})
			message := fmt.Sprintf("user sensitive words detected: %d match(es)", len(words))
			logger.LogWarn(c, message)
			return types.NewErrorWithStatusCode(errors.New("prompt blocked"), types.ErrorCodeSensitiveWordsDetected, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
	}

	var tokens int
	var err error
	if membershipBilling {
		tokens, err = service.CountRequestToken(c, meta, info)
	} else {
		tokens, err = service.EstimateRequestToken(c, meta, info)
	}
	if err != nil {
		return types.NewError(err, types.ErrorCodeCountTokenFailed)
	}
	info.SetEstimatePromptTokens(tokens)

	if info.TokenGroup == service.CustomTokenGroup {
		c.Set(customPricingInput, meta)
	}
	priceData, err := helper.ModelPriceHelper(c, info, tokens, meta)
	if err != nil {
		return types.NewError(err, types.ErrorCodeModelPriceError, types.ErrOptionWithStatusCode(http.StatusBadRequest))
	}
	if err := service.ApplyImageStudioMaximumPreconsume(c, info, &priceData, tokens, meta); err != nil {
		return types.NewErrorWithStatusCode(err, types.ErrorCodeModelPriceError, http.StatusBadRequest)
	}
	if membershipBilling {
		if err := service.PrepareMembershipBudget(c, info, &priceData, tokens, meta); err != nil {
			return types.NewErrorWithStatusCode(err, types.ErrorCodeModelPriceError, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
	} else if info.TenantID > 0 {
		if err := service.PrepareTenantBudget(info, &priceData, tokens, meta); err != nil {
			return types.NewErrorWithStatusCode(err, types.ErrorCodeModelPriceError, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
	}
	if err := service.EnforceImageStudioPreconsumeLimit(c, priceData.QuotaToPreConsume); err != nil {
		return types.NewErrorWithStatusCode(err, types.ErrorCodeQuoteStale, http.StatusConflict, types.ErrOptionWithSkipRetry())
	}
	if beforePreConsume != nil {
		if err := beforePreConsume(); err != nil {
			return types.NewErrorWithStatusCode(err, types.ErrorCodeInvalidRequest, http.StatusInternalServerError, types.ErrOptionWithSkipRetry())
		}
	}
	if info.MembershipRealtime {
		return nil // Each response.create obtains its own complete authorization.
	}
	imageGeneration := service.ImageStudioGenerationID(c) > 0
	if priceData.FreeModel && info.MembershipPricing == nil && info.TenantID == 0 && !imageGeneration {
		logger.LogInfo(c, common.LogText("model %s is free, skipping pre-consume", info.OriginModelName))
		return service.ProtectWalletViolationFee(info)
	}
	preConsume := priceData.QuotaToPreConsume
	if priceData.FreeModel && info.MembershipPricing == nil && info.TenantID == 0 {
		preConsume = 0
	}
	if err := service.PreConsumeBilling(c, preConsume, info); err != nil {
		return err
	}
	if imageGeneration {
		if err := service.ProtectWalletViolationFee(info); err != nil {
			info.Billing.Refund(c)
			return err
		}
	}
	return nil
}

const customPricingInput = "custom_pricing_input"

// LockRetryGroup keeps durable authorizations and bound tasks on their
// originally selected group, while allowing another channel in that group.
func LockRetryGroup(retry *service.RetryParam, info *relaycommon.RelayInfo) {
	if retry.TokenGroup == service.CustomTokenGroup && retryGroupBound(info) {
		retry.LockedGroup = info.UsingGroup
	}
}

func retryGroupBound(info *relaycommon.RelayInfo) bool {
	return info.HasDurableBilling() || info.MembershipPricing != nil ||
		info.ImagePricingSnapshot != nil || info.TaskRelayInfo != nil || info.MembershipRealtime
}

// PrepareRetryPrice refreshes the quote before the next upstream send.
// Tiered requests retain their frozen expression and reprice in the existing
// PrepareTieredBillingForSelectedGroup step.
func PrepareRetryPrice(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
	group := common.GetContextKeyString(c, constant.ContextKeyAutoGroup)
	if info.TokenGroup != service.CustomTokenGroup {
		ratio := helper.HandleGroupRatio(c, info)
		if info.ImagePricingSnapshot == nil {
			info.PriceData.GroupRatioInfo = ratio
		}
		return nil
	}
	if group == info.UsingGroup {
		return nil
	}
	if group == "" || retryGroupBound(info) {
		return types.NewErrorWithStatusCode(errors.New("retry cannot change the authorized billing group"), types.ErrorCodeInvalidRequest, http.StatusConflict, types.ErrOptionWithSkipRetry())
	}
	// A new paid reservation must check available funds even for trusted keys.
	info.ForcePreConsume = true
	if info.TieredBillingSnapshot != nil {
		info.PriceData.GroupRatioInfo = helper.HandleGroupRatio(c, info)
		return nil
	}
	input, _ := c.Get(customPricingInput)
	meta, ok := input.(*types.TokenCountMeta)
	if !ok || meta == nil {
		return types.NewError(errors.New("missing original pricing input"), types.ErrorCodeModelPriceError, types.ErrOptionWithSkipRetry())
	}
	price, err := helper.ModelPriceHelper(c, info, info.GetEstimatePromptTokens(), meta)
	if err != nil {
		return types.NewError(err, types.ErrorCodeModelPriceError, types.ErrOptionWithSkipRetry())
	}
	if price.FreeModel {
		// Existing holds must reach settlement so it can release the delta.
		if info.Billing != nil {
			info.PriceData.FreeModel = false
		}
		return nil
	}
	return service.PreConsumeBilling(c, price.QuotaToPreConsume, info)
}

// RefundFailedRequestBilling applies the common final-failure policy after all
// eligible attempts have ended. A settled BillingSession never refunds again.
func RefundFailedRequestBilling(c *gin.Context, info *relaycommon.RelayInfo, apiErr *types.NewAPIError) *types.NewAPIError {
	if apiErr == nil {
		service.ReleaseWalletViolationFee(info)
		return nil
	}
	if info.MembershipRealtime {
		return apiErr // Each realtime response owns its own authorization.
	}
	apiErr = service.NormalizeViolationFeeError(apiErr)
	if info.HasDurableBilling() && service.FinalizeFailedRequestUsage(c, info, apiErr) {
		return apiErr
	}
	if info.TenantID > 0 && info.HasDurableBilling() && info.BillingOutcomeUnknown {
		types.ErrOptionWithSkipRetry()(apiErr)
		if err := model.MarkTenantConsumptionUncertain(model.DB, info.RequestId, info.ChannelId); err != nil {
			logger.LogError(c, "failed to flag tenant billing for review: "+err.Error())
		}
		return apiErr
	}
	if info.MembershipBillingRequestID != "" && info.BillingOutcomeUnknown {
		types.ErrOptionWithSkipRetry()(apiErr)
		if info.MembershipPostpaid {
			info.Billing.Refund(c)
			return apiErr
		}
		reason := "upstream_outcome_unknown"
		if err := service.MarkMembershipBillingUncertain(info.MembershipBillingRequestID, info.ChannelId, reason); err != nil {
			logger.LogError(c, "failed to flag membership billing for review: "+err.Error())
		}
		logger.LogWarn(c, fmt.Sprintf("membership billing outcome unknown: request=%s reason=%s", info.MembershipBillingRequestID, reason))
		return apiErr
	}
	if info.TenantID == 0 && service.ChargeViolationFeeIfNeeded(c, info, apiErr) {
		// A confirmed rejection can still carry a billable fee.
		if info.ResponsesRetryGuard {
			info.ResponsesPossiblySent = true
		}
		return apiErr
	}
	if info.Billing != nil {
		info.Billing.Refund(c)
	}
	service.ReleaseWalletViolationFee(info)
	return apiErr
}

// WaiveEmptyStreamFailure turns a stream the upstream ended without a single
// event into a failed attempt when the channel does not charge such failures,
// so the reserved quota is refunded and the attempt is logged as an error.
// The error carries what the upstream sent instead, if anything. With the
// switch off the stream settles on the estimate as before. When the handler
// already ended the client's stream with its own final chunk, another
// channel's answer would arrive after that end, so the attempt is not
// retried.
func WaiveEmptyStreamFailure(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
	if !info.ChannelSetting.NoChargeEmptyFailure || !info.StreamStatus.EndedWithoutEvent() {
		return nil
	}
	message := i18n.T(c, i18n.MsgRelayUpstreamNoOutput)
	if text := info.StreamStatus.NonEventText(); text != "" {
		detail := text
		var errResponse dto.GeneralErrorResponse
		if common.UnmarshalJsonStr(text, &errResponse) == nil {
			if msg := errResponse.ToMessage(); msg != "" {
				detail = msg
			}
		}
		message += ": " + detail
	}
	var options []types.NewAPIErrorOptions
	if info.StreamStatus.WroteAfterNoEvent(c.Writer.Size()) {
		options = append(options, types.ErrOptionWithSkipRetry())
	}
	return types.NewErrorWithStatusCode(errors.New(message), types.ErrorCodeEmptyResponse, http.StatusBadGateway, options...)
}
