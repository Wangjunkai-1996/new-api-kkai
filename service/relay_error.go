package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/gin-gonic/gin"
)

// IsRequestCancelled identifies a client cancellation at the relay boundary.
// A context deadline is a server-side timeout and remains a regular failure.
func IsRequestCancelled(c *gin.Context, err *types.NewAPIError) bool {
	if c != nil && c.Request != nil && errors.Is(c.Request.Context().Err(), context.Canceled) {
		return true
	}
	return errors.Is(err, context.Canceled)
}

// ProcessKKAIPolicyAPIError applies the same incident and cooldown policy to
// HTTP and persistent WebSocket requests before any retry or health decision.
func ProcessKKAIPolicyAPIError(c *gin.Context, channel types.ChannelError, apiErr *types.NewAPIError) bool {
	if apiErr != nil && IsKKAILocalPolicyCode(string(apiErr.GetErrorCode()), string(apiErr.GetOriginalErrorCode())) {
		MarkKKAIPolicyNoRetry(c)
		return true
	}
	guard := NewKKAIPolicyIncidentGuard(NewRiskActionService(model.DB))
	detected, err := guard.HandleAPIError(c, channel, apiErr)
	if err != nil {
		logger.LogError(c, "KKAI policy incident persistence failed: "+err.Error())
	}
	return detected
}

// DecideRelayRetry is the single retry decision for relay attempts. The reason
// is recorded in the request policy decision events of the log details.
func DecideRelayRetry(c *gin.Context, err *types.NewAPIError, retryTimes int) PolicyDecision {
	if err == nil {
		return PolicyDecision{Action: "stop", Reason: "request_completed", Source: "system"}
	}
	if ShouldSkipRetryAfterKKAIPolicy(c) {
		return PolicyDecision{Action: "stop", Reason: "local_rejection", Source: "system"}
	}
	if IsRequestCancelled(c, err) {
		return PolicyDecision{Action: "stop", Reason: "request_cancelled", Source: "system"}
	}
	if ShouldSkipRetryAfterChannelAffinityFailure(c) {
		source := RequestPolicy(c).SessionModeSource
		if source == "" {
			source = "session_rule"
		}
		return PolicyDecision{Action: "stop", Reason: "strict_session", Source: source}
	}
	if GetChannelConstraints(c).SuppressesRetry() {
		return PolicyDecision{Action: "stop", Reason: "pinned_channel", Source: "channel_constraint"}
	}
	if types.IsChannelError(err) {
		return PolicyDecision{Action: "retry", Reason: "channel_error", Source: "system"}
	}
	if types.IsSkipRetryError(err) {
		return PolicyDecision{Action: "stop", Reason: "non_retryable_error", Source: "system"}
	}
	if retryTimes <= 0 {
		return PolicyDecision{Action: "stop", Reason: "attempt_budget_exhausted", Source: "global"}
	}
	code := err.StatusCode
	if code >= 200 && code < 300 {
		return PolicyDecision{Action: "stop", Reason: "system_retry_exclusion", Source: "system"}
	}
	if code < 100 || code > 599 {
		return PolicyDecision{Action: "retry", Reason: "unrecognized_status", Source: "system"}
	}
	if operation_setting.IsAlwaysSkipRetryCode(err.GetErrorCode()) || operation_setting.IsAlwaysSkipRetryStatusCode(code) {
		return PolicyDecision{Action: "stop", Reason: "system_retry_exclusion", Source: "system"}
	}
	if operation_setting.ShouldRetryByStatusCode(code) {
		return PolicyDecision{Action: "retry", Reason: "retry_status_matched", Source: "global"}
	}
	return PolicyDecision{Action: "stop", Reason: "status_not_retryable", Source: "global"}
}

func ShouldRetryRelayError(c *gin.Context, openaiErr *types.NewAPIError, retryTimes int) bool {
	return DecideRelayRetry(c, openaiErr, retryTimes).Action == "retry"
}

func ProcessChannelError(c *gin.Context, channelError types.ChannelError, err *types.NewAPIError, relayInfo *relaycommon.RelayInfo) {
	if err == nil {
		return
	}
	ProcessChannelErrorAfterPolicy(c, channelError, err, relayInfo, ProcessKKAIPolicyAPIError(c, channelError, err))
}

// ProcessChannelErrorAfterPolicy preserves a completed task or health-check
// policy decision while sharing channel health updates and audit logging.
func ProcessChannelErrorAfterPolicy(c *gin.Context, channelError types.ChannelError, err *types.NewAPIError, relayInfo *relaycommon.RelayInfo, policyDetected bool) {
	if err == nil {
		return
	}
	requestCancelled := IsRequestCancelled(c, err)
	upstreamURLs := common.UpstreamAddresses(c)
	var message string
	var imageDiagnostic *imageUpstreamErrorDiagnostic
	imageAttempt := relayInfo != nil && (relayInfo.DurableImageExecution || relayInfo.RelayFormat == types.RelayFormatOpenAIImage)
	if imageAttempt {
		diagnostic := imageGenerationDiagnostic(err, channelError.UsingKey, upstreamURLs, policyDetected)
		imageDiagnostic = &diagnostic
		message = fmt.Sprintf("status_code=%d, image provider request failed", err.StatusCode)
	} else {
		message = err.MaskSensitiveErrorWithStatusCode(upstreamURLs...)
	}
	if policyDetected {
		message = fmt.Sprintf("status_code=%d, policy event detected", err.StatusCode)
	}
	if requestCancelled {
		logger.LogInfo(c, fmt.Sprintf("request cancelled (channel #%d)", channelError.ChannelId))
	} else {
		logger.LogError(c, fmt.Sprintf("channel error (channel #%d, status code: %d): %s", channelError.ChannelId, err.StatusCode, common.LocalLogPreview(message)))
	}
	if !requestCancelled && !policyDetected && ShouldDisableChannel(err) && channelError.AutoBan {
		reason := err.MaskSensitiveErrorWithStatusCode(upstreamURLs...)
		gopool.Go(func() {
			DisableChannel(channelError, reason)
		})
	}

	if constant.ErrorLogEnabled && types.IsRecordErrorLog(err) {
		userId := c.GetInt("id")
		tokenName := c.GetString("token_name")
		modelName := c.GetString("original_model")
		tokenId := c.GetInt("token_id")
		userGroup := c.GetString("group")
		other := model.NewLogOther()
		if c.Request != nil && c.Request.URL != nil {
			other.SetPublic("request_path", c.Request.URL.Path)
		}
		if requestCancelled {
			other.SetPublic("status", "cancelled")
		} else {
			other.SetPublic("error_type", err.GetErrorType())
			code := string(err.GetErrorCode())
			if relayInfo != nil && relayInfo.DurableImageExecution {
				code = ClassifyImageGenerationError(err)
				if code == "" {
					code = "image_generation_failed"
				}
			} else if imageAttempt && imageDiagnosticTag(code, channelError.UsingKey) == "" {
				code = "image_generation_failed"
			}
			if imageDiagnostic != nil {
				other.SetAdmin("image_upstream_error", imageDiagnostic)
			}
			other.SetPublic("error_code", code)
			other.SetPublic("status_code", err.StatusCode)
		}
		other.SetAdmin("channel_id", channelError.ChannelId)
		other.SetAdmin("channel_name", channelError.ChannelName)
		other.SetAdmin("channel_type", channelError.ChannelType)
		if eventType := common.GetContextKeyString(c, constant.ContextKeyResponsesStreamFailedEventType); eventType != "" || common.GetContextKeyInt(c, constant.ContextKeyResponsesStreamUpstreamStatusCode) > 0 {
			other.MergeAdmin(map[string]any{
				"responses_stream_failed_event_type":      eventType,
				"responses_stream_upstream_error_code":    common.GetContextKeyString(c, constant.ContextKeyResponsesStreamUpstreamErrorCode),
				"responses_stream_upstream_error_message": common.GetContextKeyString(c, constant.ContextKeyResponsesStreamUpstreamErrorMessage),
				"responses_stream_output_started":         common.GetContextKeyBool(c, constant.ContextKeyResponsesStreamOutputStarted),
				"responses_stream_event_count":            common.GetContextKeyInt(c, constant.ContextKeyResponsesStreamEventCount),
				"responses_stream_upstream_status_code":   common.GetContextKeyInt(c, constant.ContextKeyResponsesStreamUpstreamStatusCode),
				"responses_stream_terminal_error":         common.GetContextKeyBool(c, constant.ContextKeyResponsesStreamTerminalError),
				"responses_stream_retry_allowed":          common.GetContextKeyBool(c, constant.ContextKeyResponsesStreamRetryAllowed),
			})
		}
		AppendRelayLogAdminInfo(c, relayInfo, other)
		AppendResponseModelLogInfo(relayInfo, other)
		AppendTaskPluginContextAuditInfo(c, other)
		startTime := common.GetContextKeyTime(c, constant.ContextKeyRequestStartTime)
		useTimeSeconds := 0
		if !startTime.IsZero() {
			elapsed := time.Since(startTime)
			useTimeSeconds = int(elapsed / time.Second)
			if imageAttempt && elapsed >= 0 {
				other.SetPublic("duration_ms", elapsed.Milliseconds())
			}
		}
		if requestCancelled {
			model.RecordCancelledLog(c, userId, channelError.ChannelId, modelName, tokenName, "request cancelled", tokenId, useTimeSeconds, common.GetContextKeyBool(c, constant.ContextKeyIsStream), userGroup, other)
		} else {
			var content any = message
			if imageAttempt || IsImageChatRejection(c, err) {
				description, coarse := PublicImageError(c, err, policyDetected)
				if description != nil {
					other.SetPublic("image_error", description)
					content = imageAttemptMessage(description)
				} else if coarse != "" {
					content = imageAttemptCategoryMessage(coarse)
				}
			}
			model.RecordErrorLog(c, userId, channelError.ChannelId, modelName, tokenName, content, tokenId, useTimeSeconds, common.GetContextKeyBool(c, constant.ContextKeyIsStream), userGroup, other)
		}
	}
}
