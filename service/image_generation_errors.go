package service

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
)

// IsImageOutcomeGateway checks the destination of the actual outbound request.
func IsImageOutcomeGateway(resp *http.Response) bool {
	return resp != nil && IsImageOutcomeGatewayRequest(resp.Request)
}

func IsImageOutcomeGatewayRequest(req *http.Request) bool {
	return isImageGatewayOrigin(req) && isImageOutcomeGatewayPath(req.URL)
}

func isImageOutcomeGatewayPath(u *url.URL) bool {
	if u == nil {
		return false
	}
	path := u.EscapedPath()
	return path == "/v1/images/generations" || path == "/v1/images/edits"
}

func isImageGatewayOrigin(req *http.Request) bool {
	if req == nil || req.Response != nil || req.Method != http.MethodPost {
		return false
	}
	u := req.URL
	if u == nil || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") ||
		(req.Host != "" && !strings.EqualFold(req.Host, u.Host)) {
		return false
	}
	trusted := common.GetEnvOrDefaultString("KKAI_IMAGE_OUTCOME_GATEWAY_ORIGIN", "http://sub2api-image:8080")
	return u.Scheme+"://"+u.Host == trusted
}

// ImageStudioGatewayError removes provider metadata before building the public error.
// Only a fenced Studio execution can consume a rejection as a financial outcome.
func ImageStudioGatewayError(ctx context.Context, resp *http.Response, body []byte, oai types.OpenAIError) *types.NewAPIError {
	sourceMetadata := oai.Metadata
	oai.Metadata = nil
	apiErr := types.WithOpenAIError(oai, resp.StatusCode, types.ErrOptionWithOriginalStatusCode(resp.StatusCode))
	apiErr.ImageSourceMetadata = sourceMetadata
	apiErr.ImageDescription = gatewayImageErrorDescription(resp, body)
	if apiErr.ImageDescription == nil {
		applyImageGatewayResult(resp, body, apiErr, false)
	}
	if (resp.StatusCode != http.StatusTooManyRequests && resp.StatusCode != http.StatusOK) || !IsImageOutcomeGateway(resp) {
		return apiErr
	}
	proven, exhausted := imageGatewayRejectedRateLimit(body, resp.StatusCode)
	if !proven {
		return apiErr
	}
	apiErr.ImageGatewayRateLimit = true
	_, _, apiErr.ImageRateLimitRejected = ImageExecutionFenceFromContext(ctx)
	if exhausted {
		types.ErrOptionWithSkipRetry()(apiErr)
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		apiErr.RetryAfter = imageGatewayRetryAfter(resp.Header)
	}
	return apiErr
}

// ImageGatewayStreamError keeps the wire status alongside the adapter's error.
// SSE cannot provide the legacy Studio rejection proof.
func ImageGatewayStreamError(resp *http.Response, body []byte, upstream types.OpenAIError) *types.NewAPIError {
	sourceMetadata := upstream.Metadata
	upstream.Metadata = nil
	apiErr := types.WithOpenAIError(upstream, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
	apiErr.ImageSourceMetadata = sourceMetadata
	apiErr.ImageStreamStatusCode = http.StatusBadGateway
	if resp != nil {
		types.ErrOptionWithOriginalStatusCode(resp.StatusCode)(apiErr)
	}
	applyImageGatewayResult(resp, body, apiErr, true)
	return apiErr
}

func imageGatewayRejectedRateLimit(body []byte, status int) (bool, bool) {
	if len(body) > 64<<10 || !utf8.Valid(body) || !bytes.Contains(body, []byte(`"kkai_image_outcome"`)) {
		return false, false
	}
	var envelope map[string]any
	if common.UnmarshalStrict(body, &envelope) != nil || len(envelope) != 1 {
		return false, false
	}
	detail, _ := envelope["error"].(map[string]any)
	// Only the gateway's error envelope can carry proof. Unknown fields may
	// describe a partial output or shadow a field in Go's struct decoder.
	for key, field := range detail {
		switch key {
		case "type", "code", "message", "metadata":
		case "param":
			if _, ok := field.(string); !ok && field != nil {
				return false, false
			}
		default:
			return false, false
		}
	}
	kind, _ := detail["type"].(string)
	message, _ := detail["message"].(string)
	code, stringCode := detail["code"].(string)
	meta, _ := detail["metadata"].(map[string]any)
	if kind == "" || strings.TrimSpace(message) == "" || (detail["code"] != nil && !stringCode) ||
		meta["kkai_image_outcome"] != "rejected" {
		return false, false
	}
	reason, present := meta["kkai_image_reason"]
	if present && reason != "rate_limit" {
		return false, false
	}
	retryStatus, exhausted := meta["kkai_image_retry_status"]
	if exhausted {
		if status != http.StatusOK || !present || retryStatus != "exhausted" || len(meta) != 3 {
			return false, false
		}
	}
	rateLimitType := imageGenerationErrorCode(kind) == "image_rate_limited"
	if code == "" {
		return rateLimitType || kind == "upstream_error" && reason == "rate_limit", exhausted
	}
	genericType := kind == "upstream_error" || kind == "invalid_request_error" || kind == "api_error"
	return (rateLimitType || genericType) && imageGenerationErrorCode(code) == "image_rate_limited", exhausted
}

func imageGatewayRetryAfter(headers http.Header) string {
	const maximum = 7 * 24 * time.Hour
	values := headers.Values("Retry-After")
	if len(values) != 1 || len(values[0]) > 128 || strings.ContainsAny(values[0], "\r\n") {
		return ""
	}
	value := strings.Trim(values[0], " \t")
	if seconds, err := strconv.ParseUint(value, 10, 32); err == nil {
		if seconds <= uint64(maximum/time.Second) {
			return strconv.FormatUint(seconds, 10)
		}
		return ""
	}
	now := time.Now()
	if date, err := http.ParseTime(value); err == nil && date.After(now) && !date.After(now.Add(maximum)) {
		return date.UTC().Format(http.TimeFormat)
	}
	return ""
}

func IsDefinitiveImageRateLimit(err error) bool {
	var apiErr *types.NewAPIError
	return errors.As(err, &apiErr) && apiErr.ImageRateLimitRejected
}

// ClassifyImageGenerationError uses structured diagnostics only. Provider text
// can contain credentials, advertisements, or misleading account instructions.
func ClassifyImageGenerationError(err error) string {
	var apiErr *types.NewAPIError
	hasAPIError := errors.As(err, &apiErr)
	if errors.Is(err, ErrInvalidImageRelayResponse) || errors.Is(err, ErrImageRelayResponseTooLarge) || errors.Is(err, ErrImageStudioResponseTooLarge) ||
		hasAPIError && apiErr.GetErrorType() == types.ErrorTypeNewAPIError && apiErr.GetOriginalStatusCode() == 0 && apiErr.GetOriginalErrorCode() == "archive_failed" {
		return "image_result_unavailable"
	}
	var timeout net.Error
	if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &timeout) && timeout.Timeout() {
		return "image_request_timeout"
	}
	if errors.Is(err, ErrImageStudioTokenRequired) || errors.Is(err, ErrImageStudioTokenInvalid) ||
		errors.Is(err, ErrImageStudioTokenGroupUnavailable) || errors.Is(err, ErrImageStudioTokenIPForbidden) ||
		errors.Is(err, ErrImageStudioTokenModelForbidden) {
		return "image_service_unavailable"
	}
	if !hasAPIError {
		return ""
	}
	if IsDefinitiveImageRateLimit(err) {
		return "image_rate_limited"
	}
	if IsDefinitiveImageProviderError(err) {
		return ImageExecutionFailureProviderError
	}
	local := apiErr.GetErrorType() == types.ErrorTypeNewAPIError && apiErr.GetOriginalStatusCode() == 0
	code := strings.ToLower(strings.TrimSpace(string(apiErr.GetOriginalErrorCode())))
	if code == "insufficient_user_quota" {
		if local {
			return "insufficient_user_quota"
		}
		return "image_service_unavailable"
	}
	status := apiErr.GetOriginalStatusCode()
	if status == 0 {
		status = apiErr.StatusCode
	}
	publicCode := imageGenerationErrorCode(code)
	if publicCode == ImageExecutionFailureContentPolicy {
		if status == http.StatusOK || status >= 400 && status < 500 {
			return ImageExecutionFailureContentPolicy
		}
		return "image_service_unavailable"
	}
	// Broad input errors must not blame the user's settings for a gateway or
	// internal failure. Specific policy/result codes retain their diagnostics.
	if publicCode != "" && publicCode != "image_invalid_request" && publicCode != "image_reference_invalid" {
		return publicCode
	}
	switch status {
	case http.StatusRequestTimeout, http.StatusGatewayTimeout:
		return "image_request_timeout"
	case http.StatusTooManyRequests:
		return "image_rate_limited"
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusPaymentRequired, http.StatusNotFound, 499:
		return "image_service_unavailable"
	}
	if status >= 500 {
		return "image_service_unavailable"
	}
	if publicCode != "" && code != "invalid_request_error" {
		return publicCode
	}
	errorType := strings.ToLower(strings.TrimSpace(apiErr.ToOpenAIError().Type))
	if errorType == "insufficient_user_quota" {
		return "image_service_unavailable"
	}
	if typeCode := imageGenerationErrorCode(errorType); typeCode != "" {
		if typeCode == ImageExecutionFailureContentPolicy && status != http.StatusOK && (status < 400 || status >= 500) {
			return "image_service_unavailable"
		}
		return typeCode
	}
	if publicCode != "" {
		return publicCode
	}
	switch status {
	case http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusUnsupportedMediaType, http.StatusUnprocessableEntity:
		return "image_invalid_request"
	}
	return ""
}

// IsDefinitiveImageProviderError identifies the gateway envelope used when an
// upstream image provider returned a structured error body. A transport error
// or an unstructured upstream failure remains unknown because the provider may
// have accepted the request before the connection failed.
func IsDefinitiveImageProviderError(err error) bool {
	var apiErr *types.NewAPIError
	if !errors.As(err, &apiErr) || apiErr.GetErrorType() != types.ErrorTypeOpenAIError {
		return false
	}
	status := apiErr.GetOriginalStatusCode()
	if status == 0 {
		status = apiErr.StatusCode
	}
	if status != http.StatusOK && status != http.StatusBadGateway {
		return false
	}
	oaiErr := apiErr.ToOpenAIError()
	code, ok := oaiErr.Code.(string)
	if !ok || !strings.EqualFold(strings.TrimSpace(code), ImageExecutionFailureProviderError) || strings.TrimSpace(oaiErr.Type) == "" {
		return false
	}
	metadata := apiErr.ImageSourceMetadata
	if len(metadata) == 0 {
		metadata = oaiErr.Metadata
	}
	var fields map[string]any
	if len(metadata) > 64<<10 || len(metadata) != 0 && common.UnmarshalStrict(metadata, &fields) != nil {
		return false
	}
	_, hasStopMarker := fields["kkai_image_retry_status"]
	return !hasStopMarker
}

// IsDefinitiveImageContentPolicyRejection requires a structured provider code
// and its original response status before treating an image dispatch as rejected.
func IsDefinitiveImageContentPolicyRejection(err *types.NewAPIError) bool {
	status := err.GetOriginalStatusCode()
	switch strings.ToLower(strings.TrimSpace(string(err.GetOriginalErrorCode()))) {
	case "content_policy", "content_policy_violation", "moderation_blocked":
		return status == http.StatusOK || status >= 400 && status < 500
	default:
		return false
	}
}

func imageGenerationErrorCode(code string) string {
	switch strings.ToLower(strings.TrimSpace(code)) {
	case "upstream_content_policy", "content_policy", "content_policy_violation", "moderation_blocked", "content_filter", "safety", "prompt_blocked", "sensitive_words_detected":
		return ImageExecutionFailureContentPolicy
	case "image_provider_error", "image_service_unavailable", "insufficient_balance", "insufficient_quota", "insufficient_funds", "balance_not_enough", "upstream_insufficient_balance", "billing_hard_limit_reached", "billing_not_active", "quota_exceeded", "pre_consume_token_quota_failed", "invalid_api_key", "api_key_invalid", "api_key_expired", "authentication_error", "invalid_authentication", "permission_denied", "permission_error", "access_denied", "channel:no_available_key", "channel:invalid_key", "get_channel_failed", "model_not_found", "do_request_failed", "server_error", "internal_error", "service_unavailable", "overloaded_error", "policy_audit_unavailable", "request_policy_blocked", "session_blocked_by_cyber_policy", "cyber_policy", "key_cooldown", "account_pool_exhausted", "ali_error", "minimax_image_error", "jimeng_error", "zhipu_image_error":
		return "image_service_unavailable"
	case "image_rate_limited", "rate_limit_exceeded", "rate_limit_error", "resource_exhausted", "egress_capacity_exhausted", "account_pool_rate_limited", "gateway_concurrency_limit", "gateway_queue_full", "image_rate_limit", "rate_limited", "usage_limit_reached":
		return "image_rate_limited"
	case "image_request_timeout", "timeout", "request_timeout", "gateway_timeout", "channel:response_time_exceeded", "image_queue_expired":
		return "image_request_timeout"
	case "image_invalid_request", "invalid_request", "invalid_request_error", "invalid_argument", "bad_request_body", "policy_context_incomplete":
		return "image_invalid_request"
	case "image_reference_invalid", "invalid_image", "invalid_image_format", "invalid_image_url", "image_parse_error", "image_too_large", "unsupported_image":
		return "image_reference_invalid"
	case "image_result_unavailable", "response_too_large", "invalid_provider_response", "archive_failed", "incomplete_accounting_intent", "read_response_body_failed", "bad_response", "bad_response_body", "empty_response":
		return "image_result_unavailable"
	case "upstream_outcome_unknown", "submission_interrupted":
		return "upstream_outcome_unknown"
	case "image_prepare_failed", "invalid_execution_payload":
		return "image_prepare_failed"
	case "insufficient_user_quota":
		return "insufficient_user_quota"
	case "image_partial_result", "partial_archive":
		return "image_partial_result"
	case "image_generation_failed", "relay_failed", "billing_not_settled", "provider_usage_exceeded_quote":
		return "image_generation_failed"
	default:
		return ""
	}
}

func imageGenerationPublicError(status, storedCode string) (string, string) {
	switch status {
	case model.ImageGenerationStatusSucceeded, model.ImageGenerationStatusSubmitting, model.ImageGenerationStatusRecovering:
		return "", ""
	case model.ImageGenerationStatusPartial:
		return "image_partial_result", "Only some requested images are available. You can view the completed images."
	}
	code := imageGenerationErrorCode(storedCode)
	if code == "" {
		switch status {
		case model.ImageGenerationStatusUnknown:
			code = "upstream_outcome_unknown"
		case model.ImageGenerationStatusArchiveFailed:
			code = "image_result_unavailable"
		default:
			code = "image_generation_failed"
		}
	}
	if status == model.ImageGenerationStatusUnknown {
		return code, "The generation result could not be confirmed. Please contact support before submitting again."
	}
	switch code {
	case ImageExecutionFailureContentPolicy:
		return code, imageContentPolicyMessage
	case "image_service_unavailable":
		return code, "Image generation is temporarily unavailable. Try another model or try again later."
	case "image_rate_limited":
		return code, "The image service is busy. Please try again later."
	case "image_request_timeout":
		return code, "Image generation timed out. Please try again later."
	case "image_invalid_request":
		return code, "The image settings are not supported. Adjust the settings and try again."
	case "image_reference_invalid":
		return code, "The reference image could not be processed. Replace it and try again."
	case "image_result_unavailable":
		return code, "The image results could not be delivered. Please contact support."
	case "upstream_outcome_unknown":
		return code, "The generation result could not be confirmed. Please contact support before submitting again."
	case "insufficient_user_quota":
		return code, "Your account quota is insufficient. Top up and try again."
	case "image_partial_result":
		return code, "Only some requested images are available. You can view the completed images."
	default:
		return code, "Image generation could not be completed. Please try again later or contact support."
	}
}
