package controller

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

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
