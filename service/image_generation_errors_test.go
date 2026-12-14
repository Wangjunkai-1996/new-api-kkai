package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestImageStudioRateLimitProofRequiresMatchingGatewayResponse(t *testing.T) {
	const endpoint = "http://sub2api-image:8080/v1/images/generations"
	const proof = `{"error":{"type":"upstream_error","message":"busy","metadata":{"kkai_image_outcome":"rejected","kkai_image_reason":"rate_limit","extra":"private-value"}}}`
	ctx := WithImageExecutionFence(context.Background(), 1, model.ImageExecutionFence{})
	t.Setenv("KKAI_IMAGE_OUTCOME_GATEWAY_ORIGIN", "http://sub2api-image:8080")
	for _, tc := range []struct {
		name, target, body string
		status             int
		want               bool
	}{
		{"keepalive", endpoint, proof, 200, true},
		{"http_rejection", endpoint, proof, 429, true},
		{"full_queue_before_dispatch", endpoint, strings.Replace(proof, `"type":"upstream_error"`, `"type":"rate_limit_error","code":"gateway_queue_full"`, 1), 429, true},
		{"generic_type_with_limit_code", endpoint, strings.Replace(proof, `"type":"upstream_error"`, `"type":"invalid_request_error","code":"rate_limit_exceeded"`, 1), 429, true},
		{"usage_limit_after_keepalive", endpoint, strings.Replace(proof, "upstream_error", "usage_limit_reached", 1), 200, true},
		{"other_origin", "https://external.test/v1/images/generations", proof, 429, false},
		{"different_operation", "http://sub2api-image:8080/v1/chat/completions", proof, 429, false},
		{"other_wire_status", endpoint, proof, 503, false},
		{"generic_without_reason", endpoint, strings.Replace(proof, "rate_limit", "unknown", 1), 200, false},
		{"contradictory_code", endpoint, strings.Replace(proof, `"message"`, `"code":"invalid_api_key","message"`, 1), 429, false},
		{"contradictory_type", endpoint, strings.Replace(proof, `"type":"upstream_error"`, `"type":"authentication_error","code":"rate_limit_exceeded"`, 1), 429, false},
		{"task_id_in_error", endpoint, strings.Replace(proof, `"message"`, `"task_id":"running","message"`, 1), 429, false},
		{"partial_response", endpoint, strings.Replace(proof, `{"error"`, `{"data":[{"url":"image"}],"error"`, 1), 429, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp := &http.Response{Request: httptest.NewRequest(http.MethodPost, tc.target, nil), StatusCode: tc.status}
			err := ImageStudioGatewayError(ctx, resp, []byte(tc.body), types.OpenAIError{Type: "upstream_error", Message: "busy", Metadata: []byte(`{"extra":"private-value"}`)})
			assert.Equal(t, tc.want, IsDefinitiveImageRateLimit(err))
			assert.NotContains(t, err.Error(), "private-value")
			if tc.want {
				assert.Equal(t, "image_rate_limited", ClassifyImageGenerationError(err))
			}
		})
	}
}

func TestSyncImageGatewayRetryAfter(t *testing.T) {
	const origin = "http://sub2api-image:8080"
	const proof = `{"error":{"type":"upstream_error","message":"busy","metadata":{"kkai_image_outcome":"rejected","kkai_image_reason":"rate_limit","private":"internal-only"}}}`
	t.Setenv("KKAI_IMAGE_OUTCOME_GATEWAY_ORIGIN", origin)
	date := time.Now().Add(time.Hour).UTC().Format(http.TimeFormat)
	for _, tc := range []struct {
		name, url, body string
		header          []string
		want            string
	}{
		{"edits", origin + "/v1/images/edits", proof, []string{"10"}, "10"},
		{"http_date", origin + "/v1/images/generations", proof, []string{date}, date},
		{"zero", origin + "/v1/images/edits", proof, []string{"0"}, "0"},
		{"conflicting_headers", origin + "/v1/images/edits", proof, []string{"10", "20"}, ""},
		{"past", origin + "/v1/images/edits", proof, []string{"Wed, 01 Jan 2020 00:00:00 GMT"}, ""},
		{"too_long", origin + "/v1/images/edits", proof, []string{"604801"}, ""},
		{"padded_newline", origin + "/v1/images/edits", proof, []string{"10\r\n"}, ""},
		{"untrusted", "https://external.test/v1/images/edits", proof, []string{"10"}, ""},
		{"no_proof", origin + "/v1/images/edits", `{"error":{"type":"rate_limit_error","message":"busy"}}`, []string{"10"}, ""},
		{"contradictory_type", origin + "/v1/images/edits", strings.Replace(proof, `"type":"upstream_error"`, `"type":"authentication_error","code":"rate_limit_exceeded"`, 1), []string{"10"}, ""},
		{"ambiguous_field", origin + "/v1/images/edits", strings.Replace(proof, `"type":`, `"Type":"authentication_error","type":`, 1), []string{"10"}, ""},
		{"duplicate", origin + "/v1/images/edits", strings.Replace(proof, `"kkai_image_outcome":`, `"kkai_image_outcome":"pending","kkai_image_outcome":`, 1), []string{"10"}, ""},
		{"partial", origin + "/v1/images/edits", strings.Replace(proof, `"error":`, `"data":[{}],"error":`, 1), []string{"10"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp := &http.Response{Request: httptest.NewRequest(http.MethodPost, tc.url, nil), StatusCode: 429, Header: http.Header{"Retry-After": tc.header}, Body: io.NopCloser(strings.NewReader(tc.body))}
			err := RelayErrorHandler(context.Background(), resp, false)
			require.NotNil(t, err)
			assert.Equal(t, tc.want, err.RetryAfter)
			assert.False(t, IsDefinitiveImageRateLimit(err))
			if IsImageOutcomeGateway(resp) {
				assert.NotContains(t, err.Error(), "internal-only")
			}
		})
	}
}

func TestImageGatewayProofRequiresOriginalVirtualHost(t *testing.T) {
	const origin = "http://sub2api-image:8080"
	t.Setenv("KKAI_IMAGE_OUTCOME_GATEWAY_ORIGIN", origin)
	req := httptest.NewRequest(http.MethodPost, origin+"/v1/images/edits", nil)
	req.Host = "other-service"
	resp := &http.Response{Request: req, StatusCode: 429, Header: http.Header{"Retry-After": {"10"}},
		Body: io.NopCloser(strings.NewReader(`{"error":{"type":"rate_limit_error","message":"busy","metadata":{"kkai_image_outcome":"rejected"}}}`))}
	ctx := WithImageExecutionFence(context.Background(), 1, model.ImageExecutionFence{})
	apiErr := RelayErrorHandler(ctx, resp, false)
	require.NotNil(t, apiErr)
	assert.Empty(t, apiErr.RetryAfter)
	assert.False(t, IsDefinitiveImageRateLimit(apiErr))
}

func TestImageGatewayTerminalRetryMarkerIsScopedAndStopOnly(t *testing.T) {
	const origin = "http://image.test"
	const path = "/v1/images/edits"
	const terminal = `{"error":{"type":"upstream_error","code":"image_provider_error","message":"busy","metadata":{"kkai_image_retry_status":"exhausted"}}}`
	const combined = `{"error":{"type":"rate_limit_error","code":"rate_limit_exceeded","message":"busy","metadata":{"kkai_image_retry_status":"exhausted","kkai_image_outcome":"rejected","kkai_image_reason":"rate_limit"}}}`
	t.Setenv("KKAI_IMAGE_OUTCOME_GATEWAY_ORIGIN", origin)
	ctx := WithImageExecutionFence(t.Context(), 7, model.ImageExecutionFence{})
	for _, tc := range []struct {
		name, target, body string
		stop, rejected     bool
	}{
		{"stop only", origin + path, terminal, true, false},
		{"other origin", "http://other.test" + path, terminal, false, false},
		{"other endpoint", origin + "/v1/chat/completions", terminal, false, false},
		{"duplicate marker", origin + path, strings.Replace(terminal, `"kkai_image_retry_status":`, `"kkai_image_retry_status":"pending","kkai_image_retry_status":`, 1), false, false},
		{"invalid marker enum", origin + path, strings.Replace(terminal, "exhausted", "pending", 1), false, false},
		{"contradictory output", origin + path, strings.Replace(terminal, `"error":`, `"data":[{"url":"image"}],"error":`, 1), false, false},
		{"truncated envelope", origin + path, terminal[:len(terminal)-1], false, false},
		{"established rejection with stop", origin + path, combined, true, true},
		{"rejection with unexpected metadata", origin + path, strings.Replace(combined, `"kkai_image_outcome":`, `"task_id":"running","kkai_image_outcome":`, 1), false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp := &http.Response{Request: httptest.NewRequest(http.MethodPost, tc.target, nil), StatusCode: http.StatusOK}
			upstream := types.OpenAIError{Type: "upstream_error", Code: "image_provider_error", Message: "busy"}
			var envelope struct {
				Error types.OpenAIError `json:"error"`
			}
			if err := common.Unmarshal([]byte(tc.body), &envelope); err == nil {
				upstream = envelope.Error
			} else {
				upstream.Code = "upstream_error"
			}
			apiErr := ImageStudioGatewayError(ctx, resp, []byte(tc.body), upstream)
			assert.Equal(t, tc.stop, types.IsSkipRetryError(apiErr))
			assert.Equal(t, tc.rejected, IsDefinitiveImageRateLimit(apiErr))
			assert.False(t, IsDefinitiveImageProviderError(apiErr))
			assert.Empty(t, apiErr.ToOpenAIError().Metadata)
		})
	}

	req := httptest.NewRequest(http.MethodPost, origin+path, nil)
	req.Response = &http.Response{StatusCode: http.StatusTemporaryRedirect}
	for _, tc := range []struct {
		name    string
		request *http.Request
		values  []string
		stop    bool
	}{
		{"trusted", httptest.NewRequest(http.MethodPost, origin+path, nil), []string{"exhausted"}, true},
		{"other origin", httptest.NewRequest(http.MethodPost, "http://other.test"+path, nil), []string{"exhausted"}, false},
		{"redirected", req, []string{"exhausted"}, false},
		{"duplicate header", httptest.NewRequest(http.MethodPost, origin+path, nil), []string{"exhausted", "pending"}, false},
	} {
		t.Run(tc.name+"_header", func(t *testing.T) {
			resp := &http.Response{Request: tc.request, StatusCode: http.StatusBadGateway, Header: http.Header{
				"X-Sub2-Retry-Status": tc.values,
			}, Body: io.NopCloser(strings.NewReader(`{"error":{"type":"upstream_error","code":"upstream_outcome_unknown","message":"unknown"}}`))}
			apiErr := ImageRelayErrorHandler(ctx, resp)
			assert.Equal(t, tc.stop, types.IsSkipRetryError(apiErr))
			assert.False(t, IsDefinitiveImageRateLimit(apiErr))
			assert.False(t, IsDefinitiveImageProviderError(apiErr))
		})
	}
}

func TestClassifyImageGenerationErrorUsesStructuredDiagnostics(t *testing.T) {
	providerError := func(code, errorType string, status int, opts ...types.NewAPIErrorOptions) error {
		return types.WithOpenAIError(types.OpenAIError{
			Code: code, Type: errorType, Message: "insufficient_quota content_policy https://advert.example secret-key",
		}, status, opts...)
	}
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"provider_quota_before_broad_type", providerError("insufficient_quota", "invalid_request_error", 400), "image_service_unavailable"},
		{"provider_credentials_before_broad_type", providerError("invalid_api_key", "invalid_request_error", 401), "image_service_unavailable"},
		{"provider_impersonates_user_quota_code", providerError("insufficient_user_quota", "invalid_request_error", 403), "image_service_unavailable"},
		{"provider_impersonates_user_quota_type", providerError("unrecognized", "insufficient_user_quota", 403), "image_service_unavailable"},
		{"wrapped_provider_quota", types.NewErrorWithStatusCode(errors.New("private"), types.ErrorCodeInsufficientUserQuota, 403, types.ErrOptionWithOriginalStatusCode(403)), "image_service_unavailable"},
		{"local_account_quota", types.NewErrorWithStatusCode(errors.New("private"), types.ErrorCodeInsufficientUserQuota, 403), "insufficient_user_quota"},
		{"local_token_preconsume_failure", types.NewErrorWithStatusCode(errors.New("private"), types.ErrorCodePreConsumeTokenQuotaFailed, 403), "image_service_unavailable"},
		{"content_policy", providerError("content_policy_violation", "invalid_request_error", 400), "upstream_content_policy"},
		{"in_band_policy_mapped_502", providerError("content_policy", "upstream_error", 502, types.ErrOptionWithOriginalStatusCode(200)), "upstream_content_policy"},
		{"marked_image_provider_error_is_definitive", providerError("image_provider_error", "upstream_error", 502), ImageExecutionFailureProviderError},
		{"marked_image_provider_error_with_keepalive_status_is_definitive", providerError("image_provider_error", "upstream_error", 200), ImageExecutionFailureProviderError},
		{"marked_image_provider_error_uses_original_gateway_status", providerError("image_provider_error", "upstream_error", 400, types.ErrOptionWithOriginalStatusCode(502)), ImageExecutionFailureProviderError},
		{"marked_image_provider_error_uses_original_keepalive_status", providerError("image_provider_error", "upstream_error", 502, types.ErrOptionWithOriginalStatusCode(200)), ImageExecutionFailureProviderError},
		{"marked_image_provider_error_requires_gateway_status", providerError("image_provider_error", "upstream_error", 400), "image_service_unavailable"},
		{"mapped_client_error_marker_is_not_definitive", providerError("image_provider_error", "upstream_error", 502, types.ErrOptionWithOriginalStatusCode(400)), "image_service_unavailable"},
		{"marked_image_provider_error_requires_openai_type", types.NewErrorWithStatusCode(errors.New("private"), "image_provider_error", 502), "image_service_unavailable"},
		{"gateway_policy_mapped_400", providerError("content_policy", "server_error", 400, types.ErrOptionWithOriginalStatusCode(502)), "image_service_unavailable"},
		{"gateway_policy_alias_mapped_400", providerError("prompt_blocked", "invalid_request_error", 400, types.ErrOptionWithOriginalStatusCode(502)), "image_service_unavailable"},
		{"rate_limit", providerError("rate_limit_exceeded", "invalid_request_error", 429), "image_rate_limited"},
		{"reference_image", providerError("invalid_image_format", "invalid_request_error", 400), "image_reference_invalid"},
		{"unsupported_parameters", providerError("invalid_argument", "invalid_request_error", 400), "image_invalid_request"},
		{"parameters_before_adapter_family", providerError("invalid_argument", "ali_error", 200), "image_invalid_request"},
		{"reference_before_adapter_family", providerError("invalid_image_format", "ali_error", 400), "image_reference_invalid"},
		{"internal_invalid_request_is_not_user_error", types.NewError(errors.New("billing state conflict"), types.ErrorCodeInvalidRequest), "image_service_unavailable"},
		{"gateway_invalid_argument_is_not_user_error", providerError("invalid_argument", "invalid_request_error", 503), "image_service_unavailable"},
		{"reference_credentials_is_not_user_error", providerError("invalid_image_format", "invalid_request_error", 401), "image_service_unavailable"},
		{"ali_in_band_unknown_code", providerError("unrecognized", "ali_error", 200), "image_service_unavailable"},
		{"minimax_in_band_unknown_code", providerError("1000", "minimax_image_error", 200), "image_service_unavailable"},
		{"jimeng_in_band_unknown_code", providerError("1000", "jimeng_error", 200), "image_service_unavailable"},
		{"zhipu_in_band_unknown_code", providerError("1000", "zhipu_image_error", 200), "image_service_unavailable"},
		{"provider_pool_unavailable", providerError("account_pool_exhausted", "api_error", 503), "image_service_unavailable"},
		{"provider_pool_rate_limited", providerError("account_pool_rate_limited", "rate_limit_error", 429), "image_rate_limited"},
		{"provider_egress_rate_limited", providerError("egress_capacity_exhausted", "rate_limit_error", 429), "image_rate_limited"},
		{"provider_connection_interrupted", providerError("unrecognized", "upstream_error", 499), "image_service_unavailable"},
		{"provider_type_fallback", providerError("unrecognized", "rate_limit_error", 400), "image_rate_limited"},
		{"status_timeout", providerError("unrecognized", "upstream_error", 504), "image_request_timeout"},
		{"status_service_unavailable", providerError("unrecognized", "upstream_error", 503), "image_service_unavailable"},
		{"credentials_override_broad_request_type", providerError("unrecognized", "invalid_request_error", 401), "image_service_unavailable"},
		{"gateway_overrides_broad_request_type", providerError("unrecognized", "invalid_request_error", 503), "image_service_unavailable"},
		{"credentials_override_broad_request_code", providerError("invalid_request_error", "invalid_request_error", 401), "image_service_unavailable"},
		{"gateway_overrides_broad_request_code", providerError("invalid_request_error", "invalid_request_error", 503), "image_service_unavailable"},
		{"timeout_overrides_broad_request_type", providerError("unrecognized", "invalid_request_error", 504), "image_request_timeout"},
		{"deadline", fmt.Errorf("request: %w", context.DeadlineExceeded), "image_request_timeout"},
		{"network_timeout", &url.Error{Op: "Post", URL: "https://private.example", Err: &net.DNSError{IsTimeout: true}}, "image_request_timeout"},
		{"bad_in_band_response", providerError("bad_response", "upstream_error", 200), "image_result_unavailable"},
		{"archive_timeout_is_delivery_failure", types.NewError(context.DeadlineExceeded, "archive_failed"), "image_result_unavailable"},
		{"worker_token_required", ErrImageStudioTokenRequired, "image_service_unavailable"},
		{"worker_token_invalid", ErrImageStudioTokenInvalid, "image_service_unavailable"},
		{"worker_token_group_revoked", ErrImageStudioTokenGroupUnavailable, "image_service_unavailable"},
		{"worker_token_ip_revoked", ErrImageStudioTokenIPForbidden, "image_service_unavailable"},
		{"worker_token_model_revoked", ErrImageStudioTokenModelForbidden, "image_service_unavailable"},
		{"invalid_result", ErrInvalidImageRelayResponse, "image_result_unavailable"},
		{"oversized_result", ErrImageStudioResponseTooLarge, "image_result_unavailable"},
		{"plain_message_never_classified", errors.New("insufficient_quota content_policy https://advert.example"), ""},
		{"unknown_structured_message_never_classified", providerError("unrecognized", "upstream_error", http.StatusOK), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, ClassifyImageGenerationError(tc.err))
		})
	}
}

func TestImageGenerationViewsExposeOnlyPublicErrors(t *testing.T) {
	for _, tc := range []struct {
		name, status, storedCode, wantCode, wantMessage string
	}{
		{"historical_provider_quota", model.ImageGenerationStatusFailed, "insufficient_quota", "image_service_unavailable", "Image generation is temporarily unavailable. Try another model or try again later."},
		{"local_account_quota", model.ImageGenerationStatusFailed, "insufficient_user_quota", "insufficient_user_quota", "Your account quota is insufficient. Top up and try again."},
		{"historical_policy", model.ImageGenerationStatusFailed, "content_policy", "upstream_content_policy", "This image request was blocked because it did not pass the content safety review. Review and revise your prompt or reference images before submitting it again. If you submit violating content again or try to bypass the review, your platform account may be suspended."},
		{"unknown_raw_code", model.ImageGenerationStatusFailed, "visit https://advert.example secret-key", "image_generation_failed", "Image generation could not be completed. Please try again later or contact support."},
		{"unknown_result", model.ImageGenerationStatusUnknown, "", "upstream_outcome_unknown", "The generation result could not be confirmed. Please contact support before submitting again."},
		{"unknown_timeout_is_not_retry_advice", model.ImageGenerationStatusUnknown, "image_request_timeout", "image_request_timeout", "The generation result could not be confirmed. Please contact support before submitting again."},
		{"unknown_provider_quota_is_not_retry_advice", model.ImageGenerationStatusUnknown, "image_service_unavailable", "image_service_unavailable", "The generation result could not be confirmed. Please contact support before submitting again."},
		{"archive_failed", model.ImageGenerationStatusArchiveFailed, "", "image_result_unavailable", "The image results could not be delivered. Please contact support."},
		{"partial_is_not_total_failure", model.ImageGenerationStatusPartial, "relay_failed", "image_partial_result", "Only some requested images are available. You can view the completed images."},
		{"success_clears_old_error", model.ImageGenerationStatusSucceeded, "content_policy", "", ""},
		{"pending_hides_recovery_reason", model.ImageGenerationStatusSubmitting, "image_request_timeout", "", ""},
		{"recovery_hides_old_error", model.ImageGenerationStatusRecovering, "content_policy", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := newImageLibraryTestDB(t)
			generation := createImageLibraryGeneration(t, db, 7, "public-error")
			require.NoError(t, db.Model(&generation).Updates(map[string]any{
				"status": tc.status, "error_code": tc.storedCode,
				"error_message": "private-provider-diagnostic https://advert.example secret-key",
			}).Error)
			detail, err := GetImageGenerationView(context.Background(), db, 7, generation.ID)
			require.NoError(t, err)
			assert.Equal(t, tc.wantCode, detail.ErrorCode)
			assert.Equal(t, tc.wantMessage, detail.ErrorMessage)
			page, err := ListImageGenerations(context.Background(), db, 7, ImageGenerationFilter{})
			require.NoError(t, err)
			require.Len(t, page.Items, 1)
			assert.Equal(t, detail.ErrorCode, page.Items[0].ErrorCode)
			assert.Equal(t, detail.ErrorMessage, page.Items[0].ErrorMessage)
		})
	}
}
