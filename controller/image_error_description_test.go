package controller

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	openaiRelay "github.com/QuantumNous/new-api/relay/channel/openai"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestImageErrorChatEndpointUnsupported(t *testing.T) {
	require.NoError(t, i18n.Init())
	const origin = "http://image-gateway.test"
	const chat = "/v1/chat/completions"
	const model = "gpt-image-2.6-sunburst"
	const requestID = "public-chat-request"
	const message = "This model is not supported on the Chat Completions endpoint"
	const body = `{"error":{"type":"invalid_request_error","message":"` + message + `"}}`
	const responses = "/v1/responses"
	const rejection = `{"error":{"type":"invalid_request_error","code":"image_endpoint_unsupported","message":"This image model requires the Images API. Use /v1/images/generations or /v1/images/edits."}}`
	t.Setenv("KKAI_IMAGE_OUTCOME_GATEWAY_ORIGIN", origin)

	parse := func(t *testing.T, c *gin.Context, target string, status int, payload string) *types.NewAPIError {
		t.Helper()
		resp := &http.Response{
			StatusCode: status,
			Request:    httptest.NewRequest(http.MethodPost, target, nil),
			Body:       io.NopCloser(strings.NewReader(payload)),
		}
		apiErr := service.RelayErrorHandler(c.Request.Context(), resp, false)
		require.NotNil(t, apiErr)
		return apiErr
	}
	request := func(path, modelName, language string) *gin.Context {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, path, nil)
		c.Request.Header.Set("Accept-Language", language)
		c.Set(common.RequestIdKey, requestID)
		common.SetContextKey(c, constant.ContextKeyOriginalModel, modelName)
		return c
	}

	t.Run("trusted response explains how to switch to image generation", func(t *testing.T) {
		for _, tc := range []struct{ model, language, mode, studio string }{
			{model, "zh-CN", "图片生成", "图片工作室"},
			{"gpt-image-2.5-flare", "en", "image generation mode", "Image Studio"},
		} {
			c := request(chat, tc.model, tc.language)
			apiErr := parse(t, c, origin+chat, 400, body)
			assert.Equal(t, 400, apiErr.GetOriginalStatusCode())
			assert.Equal(t, types.ErrorCode("unknown_error"), apiErr.GetOriginalErrorCode())
			status, public := kkaiPublicOpenAIError(c, apiErr)
			assert.Equal(t, 400, status)
			assert.Equal(t, "invalid_request_error", public.Type)
			assert.Nil(t, public.Code)
			assert.Contains(t, public.Message, tc.mode)
			assert.Contains(t, public.Message, tc.studio)
			assert.Contains(t, public.Message, requestID)
		}
	})
	t.Run("responses image model uses the same localized hint", func(t *testing.T) {
		c := request(responses, "gpt-image-2.6-flare", "zh-CN")
		apiErr := parse(t, c, origin+responses, 400, rejection)
		status, public := kkaiPublicOpenAIError(c, apiErr)
		assert.Equal(t, 400, status)
		assert.Equal(t, "invalid_request_error", public.Type)
		assert.Equal(t, "image_endpoint_unsupported", public.Code)
		assert.Equal(t, types.ImageErrorChatEndpointUnsupported, gjson.GetBytes(public.Metadata, "image_error.reason").String())
		assert.Contains(t, public.Message, "当前生图模型不支持聊天模式")
		assert.Contains(t, public.Message, "图片生成")
		assert.Contains(t, public.Message, "图片工作室")
		assert.Contains(t, public.Message, requestID)
	})
	for _, tc := range []struct {
		name, target, inbound, model, body string
		status                             int
	}{
		{"untrusted responses", "http://other.test" + responses, responses, model, rejection, 400},
		{"responses via chat", origin + responses, chat, model, rejection, 400},
		{"chat via responses", origin + chat, responses, model, body, 400},
		{"responses text model", origin + responses, responses, "gpt-5", rejection, 400},
		{"responses wrong status", origin + responses, responses, model, rejection, 503},
		{"responses unknown code", origin + responses, responses, model, strings.Replace(rejection, "image_endpoint_unsupported", "invalid_request", 1), 400},
		{"responses extra field", origin + responses, responses, model, strings.Replace(rejection, `"code":`, `"param":"model","code":`, 1), 400},
		{"responses exhausted", origin + responses, responses, model, `{"error":{"type":"api_error","code":"account_pool_exhausted","message":"Service temporarily unavailable"}}`, 503},
		{"untrusted gateway", "http://other.test" + chat, chat, model, body, 400},
		{"other outbound path", origin + "/v1/responses", chat, model, body, 400},
		{"other inbound path", origin + chat, "/v1/images/generations", model, body, 400},
		{"other model", origin + chat, chat, "gpt-4o", body, 400},
		{"server error", origin + chat, chat, model, body, 502},
		{"different error type", origin + chat, chat, model, strings.Replace(body, "invalid_request_error", "api_error", 1), 400},
		{"different wording", origin + chat, chat, model, strings.Replace(body, message, message+" for this organization", 1), 400},
		{"additional wire code", origin + chat, chat, model, strings.Replace(body, `"type":`, `"code":"invalid_request","type":`, 1), 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := request(tc.inbound, tc.model, "en")
			apiErr := parse(t, c, tc.target, tc.status, tc.body)
			status, public := kkaiPublicOpenAIError(c, apiErr)
			assert.Equal(t, tc.status, status)
			assert.False(t, gjson.GetBytes(public.Metadata, "image_error").Exists())
			assert.NotContains(t, public.Message, "image generation mode")
			assert.NotContains(t, public.Message, "Image Studio")
		})
	}
	t.Run("an earlier attempt cannot explain a later error", func(t *testing.T) {
		c := request(chat, model, "en")
		first := parse(t, c, origin+chat, 400, body)
		service.RecordPolicyFailure(c, 49, first, service.PolicyDecision{Action: "retry", Reason: "retry_status_matched"})
		final := parse(t, c, origin+chat, 400, strings.Replace(body, message, "Invalid sampling parameter.", 1))
		status, public := kkaiPublicOpenAIError(c, final)
		assert.Equal(t, 400, status)
		assert.Equal(t, "Invalid sampling parameter.", public.Message)
	})
}

func TestImageErrorDescriptionAPIAndStream(t *testing.T) {
	require.NoError(t, i18n.Init())
	const origin = "http://images.test"
	t.Setenv("KKAI_IMAGE_OUTCOME_GATEWAY_ORIGIN", origin)
	raw := types.OpenAIError{Type: "invalid_request_error", Code: "invalid_request", Message: "Reference image 1 has a MIME type mismatch (declared image/png, detected image/jpeg)."}
	body, err := common.Marshal(map[string]any{"error": map[string]string{"type": raw.Type, "code": "invalid_request", "message": raw.Message}})
	require.NoError(t, err)
	apiErr := service.ImageStudioGatewayError(t.Context(), &http.Response{Request: httptest.NewRequest(http.MethodPost, origin+"/v1/images/edits", nil), StatusCode: 400}, body, raw)
	for _, tc := range []struct{ lang, expected string }{{"zh-CN", "第 1 张参考图"}, {"zh-TW", "第 1 張參考圖"}, {"en", "Reference image 1"}} {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/edits", nil)
		c.Request.Header.Set("Accept-Language", tc.lang)
		c.Set(common.RequestIdKey, "public-image-request")
		status, result := kkaiPublicOpenAIError(c, apiErr)
		assert.Equal(t, 400, status)
		assert.Contains(t, result.Message, tc.expected)
		assert.Contains(t, result.Message, "public-image-request")
		assert.Contains(t, result.Message, "PNG")
		assert.Contains(t, result.Message, "JPG")
		assert.Equal(t, "invalid_request", result.Code)
		assert.Equal(t, "reference_mime_mismatch", gjson.GetBytes(result.Metadata, "image_error.reason").String())

		helper.SetEventStreamHeaders(c)
		require.NoError(t, helper.PingData(c))
		writeRelayStreamError(c, types.RelayFormatOpenAIImage, apiErr)
		assert.Equal(t, http.StatusOK, recorder.Code)
		assert.Contains(t, recorder.Body.String(), tc.expected)
		assert.Contains(t, recorder.Body.String(), "reference_mime_mismatch")
		assert.Contains(t, recorder.Body.String(), "data: [DONE]")
	}
}

func TestImageEditContentModerationPublicResponse(t *testing.T) {
	require.NoError(t, i18n.Init())
	const path = "/v1/images/edits"
	const providerRequestID = "0c23a12a-0f38-47f1-b821-bf27419a848f"
	const requestID = "public-image-request"
	const providerMessage = "Your request was rejected by the safety system. If you believe this is an error, contact us at help.openai.com and include the request ID " + providerRequestID + "."
	const upstreamType = "image_generation_user_error"
	policyMessage := common.MessageWithRequestId("这次图片请求未通过内容安全检查。请检查描述和参考图。", requestID)
	for _, tc := range []struct {
		name, code, message string
		status              int
		wantType, wantText  string
		wantCode            any
	}{
		{"unsafe policy message", "moderation_blocked", providerMessage, http.StatusBadRequest, "invalid_request_error", policyMessage, "upstream_content_policy"},
		{"safe policy message", "moderation_blocked", "Request rejected by the safety system.", http.StatusBadRequest, upstreamType, policyMessage, "moderation_blocked"},
		{"generic error type", "unrecognized_error", providerMessage, http.StatusBadRequest, "upstream_error", kkaiPublicUpstreamError, types.ErrorTypeUpstreamError},
		{"gateway failure", "moderation_blocked", providerMessage, http.StatusBadGateway, "upstream_error", kkaiPublicUpstreamError, types.ErrorTypeUpstreamError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := types.OpenAIError{Type: upstreamType, Code: tc.code, Message: tc.message}
			if tc.name == "unsafe policy message" {
				upstream.Param = "unsafe-provider-param"
				upstream.Metadata = []byte(`{"provider_url":"https://provider.test/private"}`)
			}
			body, err := common.Marshal(gin.H{"error": upstream})
			require.NoError(t, err)
			resp := &http.Response{
				StatusCode: tc.status,
				Request:    httptest.NewRequest(http.MethodPost, "http://images.test"+path, nil),
				Body:       io.NopCloser(bytes.NewReader(body)),
			}
			apiErr := service.RelayErrorHandler(t.Context(), resp, false)
			require.NotNil(t, apiErr)

			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, path, nil)
			c.Request.Header.Set("Accept-Language", "zh-CN")
			c.Set(common.RequestIdKey, requestID)
			status, public := kkaiPublicOpenAIError(c, apiErr)
			assert.Equal(t, tc.status, status)
			assert.Equal(t, tc.wantText, public.Message)
			assert.Equal(t, tc.wantType, public.Type)
			assert.Equal(t, tc.wantCode, public.Code)
			assert.Empty(t, public.Param)
			assert.Empty(t, public.Metadata)
		})
	}
}

func TestImageGatewayResultDiagnosticsPublicResponse(t *testing.T) {
	require.NoError(t, i18n.Init())
	const origin = "http://images.test"
	const path = "/v1/images/generations"
	t.Setenv("KKAI_IMAGE_OUTCOME_GATEWAY_ORIGIN", origin)
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })

	for _, result := range []struct {
		code, kind, param, message string
		status                     int
	}{
		{
			code: "image_local_file_required", kind: "invalid_request_error", param: "prompt",
			message: "The upstream needs a local file or project to fulfill the prompt. Describe the image directly, upload a reference image through /v1/images/edits, or run the local project and save its output on your device.",
			status:  http.StatusUnprocessableEntity,
		},
		{
			code: "image_text_only", kind: "server_error",
			message: "The upstream replied with text and returned no image. Describe the desired image directly and include any required visual references.",
			status:  http.StatusBadGateway,
		},
		{
			code: "image_result_missing", kind: "server_error",
			message: "The upstream signaled an image result or tool activity, but no image was available to return.",
			status:  http.StatusBadGateway,
		},
		{
			code: "image_upstream_quota_exhausted", kind: "server_error",
			message: "The upstream account reported insufficient image generation quota.",
			status:  http.StatusBadGateway,
		},
		{
			code: types.ImageErrorOutcomeUnknown, kind: "upstream_error",
			message: "Image outcome could not be confirmed.",
			status:  http.StatusBadGateway,
		},
		{
			code: types.ImageErrorRequestTimeout, kind: "server_error",
			message: "Timed out waiting for image files.",
			status:  http.StatusBadGateway,
		},
	} {
		for _, wire := range []struct {
			name, outbound                   string
			upstreamStatus, downstreamStatus int
		}{
			{"http", origin + path, result.status, result.status},
			{"json_keepalive", origin + path, http.StatusOK, http.StatusOK},
			{"sse_keepalive", origin + path, http.StatusOK, http.StatusOK},
			{"sse_to_json", origin + path, http.StatusOK, http.StatusBadGateway},
			{"untrusted_origin", "http://other.test" + path, result.status, result.status},
		} {
			t.Run(result.code+"/"+wire.name, func(t *testing.T) {
				errorFields := gin.H{"type": result.kind, "code": result.code, "message": result.message}
				if result.param != "" {
					errorFields["param"] = result.param
				} else if result.code == types.ImageErrorUpstreamQuotaExhausted && wire.name == "http" {
					errorFields["param"] = nil
				}
				if wire.upstreamStatus == http.StatusOK && (result.code == types.ImageErrorOutcomeUnknown || result.code == types.ImageErrorRequestTimeout) {
					errorFields["metadata"] = gin.H{"kkai_image_retry_status": "exhausted"}
				}
				envelope := gin.H{"error": errorFields}
				downstreamSSE := wire.name == "sse_keepalive"
				upstreamSSE := downstreamSSE || wire.name == "sse_to_json"
				if upstreamSSE {
					envelope["type"] = "error"
				}
				payload, err := common.Marshal(envelope)
				require.NoError(t, err)

				recorder := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(recorder)
				c.Request = httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, nil)
				c.Request.Header.Set("Accept-Language", "zh-CN")
				c.Set(common.RequestIdKey, "public-image-request")
				resp := &http.Response{
					StatusCode: wire.upstreamStatus,
					Request:    httptest.NewRequest(http.MethodPost, wire.outbound, nil),
					Header:     http.Header{"Content-Type": {"application/json"}},
				}
				body := string(payload)
				var apiErr *types.NewAPIError
				if wire.upstreamStatus == http.StatusOK {
					if upstreamSSE {
						resp.Header.Set("Content-Type", "text/event-stream")
						resp.Body = io.NopCloser(strings.NewReader(": ping\n\nevent: error\ndata: " + body + "\n\n"))
					} else {
						resp.Body = io.NopCloser(strings.NewReader(" \n" + body))
					}
					if downstreamSSE {
						helper.SetEventStreamHeaders(c)
						require.NoError(t, helper.PingData(c))
					}
					info := &relaycommon.RelayInfo{
						RelayMode:        relayconstant.RelayModeImagesGenerations,
						IsStream:         downstreamSSE,
						UpstreamIsStream: upstreamSSE,
						ChannelMeta:      &relaycommon.ChannelMeta{},
					}
					_, apiErr = (&openaiRelay.Adaptor{}).DoResponse(c, resp, info)
				} else {
					resp.Header.Set("X-Sub2-Retry-Status", "exhausted")
					resp.Body = io.NopCloser(strings.NewReader(body))
					apiErr = service.RelayErrorHandler(c.Request.Context(), resp, false)
				}
				require.NotNil(t, apiErr)
				if wire.name == "untrusted_origin" {
					assert.False(t, types.IsSkipRetryError(apiErr))
				} else {
					if upstreamSSE || wire.upstreamStatus != http.StatusOK || errorFields["metadata"] != nil {
						assert.True(t, types.IsSkipRetryError(apiErr))
					}
					assert.False(t, shouldRetry(c, &relaycommon.RelayInfo{}, apiErr, 1))
				}
				assert.False(t, service.IsDefinitiveImageProviderError(apiErr))
				assert.False(t, service.IsDefinitiveImageRateLimit(apiErr))

				if downstreamSSE {
					writeRelayStreamError(c, types.RelayFormatOpenAIImage, apiErr)
					_, frame, found := strings.Cut(recorder.Body.String(), "data: {")
					require.True(t, found, recorder.Body.String())
					body, _, found = strings.Cut("{"+frame, "\n\n")
					require.True(t, found, frame)
					assert.Contains(t, recorder.Body.String(), "data: [DONE]")
				} else {
					status, public := kkaiPublicOpenAIError(c, apiErr)
					require.NoError(t, writeRelayHTTPError(c, types.RelayFormatOpenAIImage, status, gin.H{"error": public}))
					assert.Contains(t, recorder.Header().Get("Content-Type"), "application/json")
					body = recorder.Body.String()
				}
				assert.Equal(t, wire.downstreamStatus, recorder.Code)
				require.True(t, gjson.Valid(body), body)
				assert.Equal(t, result.code, gjson.Get(body, "error.code").Str)
				assert.Equal(t, result.kind, gjson.Get(body, "error.type").Str)
				assert.Equal(t, result.param, gjson.Get(body, "error.param").Str)
				assert.False(t, gjson.Get(body, "error.metadata.kkai_image_outcome").Exists())
				assert.False(t, gjson.Get(body, "error.metadata.kkai_image_retry_status").Exists())
				reason := gjson.Get(body, "error.metadata.image_error.reason")
				if wire.name == "untrusted_origin" {
					assert.False(t, reason.Exists())
					return
				}
				assert.Equal(t, result.code, reason.Str)
				message := gjson.Get(body, "error.message").Str
				assert.NotContains(t, message, result.message)
				assert.NotContains(t, message, "image_error."+result.code)
				assert.Equal(t, common.MessageWithRequestId(service.ImageErrorMessage(c, &types.ImageErrorDescription{Reason: result.code}), "public-image-request"), message)
			})
		}
	}
}

func TestImageErrorDescriptionPlainLanguageFieldErrors(t *testing.T) {
	require.NoError(t, i18n.Init())
	const origin = "http://images.test"
	t.Setenv("KKAI_IMAGE_OUTCOME_GATEWAY_ORIGIN", origin)
	for _, tc := range []struct {
		path, field, message, reason string
		zhCN, zhTW, en               string
	}{
		{"/v1/images/generations", "image", "Unsupported field 'image'.", types.ImageErrorGenerationImageFieldUnsupported,
			"请移除参考图", "請移除參考圖", "remove the reference image"},
		{"/v1/images/edits", "mask", "Upload field 'mask' is unsupported. Upload reference files as image or image[].", types.ImageErrorEditMaskUnsupported,
			"只上传原图，用文字说明想改哪里", "只上傳原圖，用文字說明想改哪裡", "upload only the original image"},
	} {
		t.Run(tc.field, func(t *testing.T) {
			body, err := common.Marshal(map[string]any{"error": types.OpenAIError{
				Type: "invalid_request_error", Code: "invalid_request", Param: tc.field, Message: tc.message,
			}})
			require.NoError(t, err)
			resp := &http.Response{
				Request: httptest.NewRequest(http.MethodPost, origin+tc.path, nil), StatusCode: http.StatusBadRequest,
				Body: io.NopCloser(bytes.NewReader(body)),
			}
			apiErr := service.RelayErrorHandler(t.Context(), resp, false)
			require.NotNil(t, apiErr)
			for _, lang := range []struct{ tag, action string }{{"zh-CN", tc.zhCN}, {"zh-TW", tc.zhTW}, {"en", tc.en}} {
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodPost, tc.path, nil)
				c.Request.Header.Set("Accept-Language", lang.tag)
				status, public := kkaiPublicOpenAIError(c, apiErr)
				assert.Equal(t, http.StatusBadRequest, status)
				assert.Equal(t, "invalid_request_error", public.Type)
				assert.Equal(t, "invalid_request", public.Code)
				assert.Contains(t, public.Message, lang.action)
				assert.NotContains(t, public.Message, "/v1/")
				assert.NotContains(t, public.Message, "multipart")
				assert.Equal(t, tc.reason, gjson.GetBytes(public.Metadata, "image_error.reason").String())
			}
		})
	}
}

func TestImageErrorDescriptionUnsupportedFormatMessage(t *testing.T) {
	require.NoError(t, i18n.Init())
	for _, tc := range []struct{ lang, indexed string }{{"zh-CN", "第 2 张"}, {"zh-TW", "第 2 張"}, {"en", "Reference image 2"}} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/edits", nil)
		c.Request.Header.Set("Accept-Language", tc.lang)
		for _, index := range []int{0, 2} {
			d := &types.ImageErrorDescription{Reason: types.ImageErrorReferenceFormatUnsupported, Params: &types.ImageErrorParams{ReferenceIndex: index, Detected: "gif"}}
			apiErr := types.WithOpenAIError(types.OpenAIError{Type: "invalid_request_error", Code: "invalid_request", Message: "unsupported format"}, 400)
			apiErr.ImageDescription = d
			_, public := kkaiPublicOpenAIError(c, apiErr)
			assert.Contains(t, public.Message, "GIF")
			assert.Contains(t, public.Message, "JPG")
			if index != 0 {
				assert.Contains(t, public.Message, tc.indexed)
			} else {
				assert.NotContains(t, public.Message, "2")
			}
			d.Params.Detected = ""
			_, public = kkaiPublicOpenAIError(c, apiErr)
			assert.NotContains(t, public.Message, "GIF")
			assert.NotContains(t, public.Message, "<no value>")
		}
	}
}

func TestImageErrorDescriptionPublicPrecedence(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/edits", nil)
	c.Set("token_key", "opaque-secret-sentinel")
	for _, data := range []types.OpenAIError{
		{Message: "opaque-secret-sentinel", Type: "invalid_request_error", Code: "invalid_request"},
		{Message: "safe to log", Type: "invalid_request_error", Code: "invalid_request", Metadata: []byte(`{"reason":"opaque-secret-sentinel"}`)},
	} {
		apiErr := service.ImageStudioGatewayError(t.Context(), &http.Response{StatusCode: 400}, nil, data)
		_, public := kkaiPublicOpenAIError(c, apiErr)
		assert.Equal(t, kkaiPublicUpstreamError, public.Message)
		assert.Empty(t, public.Metadata)
	}
	local := types.NewErrorWithStatusCode(errors.New("Choose a token to continue."), "image_token_required", http.StatusBadRequest)
	_, public := kkaiPublicOpenAIError(c, local)
	assert.Equal(t, "Choose a token to continue.", public.Message)
	assert.Empty(t, public.Metadata)
	req := types.WithOpenAIError(types.OpenAIError{Type: "invalid_request_error", Code: "invalid_request", Message: "Unrecognized provider wording", Metadata: []byte(`{"image_error":{"reason":"edit_style_unsupported"},"other":"keep"}`)}, 400, types.ErrOptionWithOriginalStatusCode(400))
	require.NoError(t, i18n.Init())
	_, public = kkaiPublicOpenAIError(c, req)
	assert.NotContains(t, public.Message, "Unrecognized provider wording")
	assert.False(t, gjson.GetBytes(public.Metadata, "image_error").Exists())
	assert.Equal(t, "keep", gjson.GetBytes(public.Metadata, "other").String())
}

func TestImageErrorDescriptionPluginDataRedaction(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	c.Set(common.RequestIdKey, "plugin-check")
	problem := &dto.TaskError{StatusCode: 400, Code: "invalid_request", Message: `{"code":"supplier","message":"supplier diagnostic"}`, Data: map[string]string{"detail": "https://provider-secret.example"}}
	respondTaskPluginImageError(c, problem)
	assert.Equal(t, http.StatusBadRequest, recorder.Code)
	assert.Equal(t, "invalid_request", gjson.Get(recorder.Body.String(), "error.code").String())
	assert.Contains(t, gjson.Get(recorder.Body.String(), "error.message").String(), kkaiPublicUpstreamError)
	assert.Contains(t, recorder.Body.String(), "plugin-check")
	assert.NotContains(t, recorder.Body.String(), "supplier")
	assert.NotContains(t, recorder.Body.String(), "provider-secret")
}

func TestImageErrorDescriptionRateLimitEvidence(t *testing.T) {
	require.NoError(t, i18n.Init())
	const origin = "http://image-test"
	t.Setenv("KKAI_IMAGE_OUTCOME_GATEWAY_ORIGIN", origin)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	c.Request.Header.Set("Accept-Language", "en")
	for _, tc := range []struct {
		metadata, want string
		proof          bool
	}{
		{"", "Check the original request", false},
		{`,"metadata":{"kkai_image_outcome":"rejected","kkai_image_reason":"rate_limit"}`, "did not accept this request", true},
	} {
		raw := types.OpenAIError{Type: "rate_limit_error", Code: "rate_limit_exceeded", Message: "busy"}
		body := []byte(`{"error":{"type":"rate_limit_error","code":"rate_limit_exceeded","message":"busy"` + tc.metadata + `}}`)
		resp := &http.Response{StatusCode: 429, Request: httptest.NewRequest(http.MethodPost, origin+"/v1/images/generations", nil), Header: http.Header{"Retry-After": {"10"}}}
		apiErr := service.ImageStudioGatewayError(t.Context(), resp, body, raw)
		status, public := kkaiPublicOpenAIError(c, apiErr)
		assert.Equal(t, 429, status)
		assert.Equal(t, "rate_limit_exceeded", public.Code)
		assert.Equal(t, tc.proof, apiErr.ImageGatewayRateLimit)
		assert.Contains(t, public.Message, tc.want)
		assert.Equal(t, tc.proof, strings.Contains(public.Message, "try again later"))
	}
}
