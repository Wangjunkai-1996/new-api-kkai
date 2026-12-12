package openai

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newImageTestContext(t *testing.T, body, contentType string, isStream bool) (*gin.Context, *httptest.ResponseRecorder, *http.Response, *relaycommon.RelayInfo) {
	t.Helper()

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)

	resp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(body)),
		Header:     http.Header{"Content-Type": []string{contentType}},
	}
	info := &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{},
		IsStream:    isStream,
	}
	return c, recorder, resp, info
}

func TestNormalizeOpenAIUsageMapsOutputImageTokens(t *testing.T) {
	usage := &dto.Usage{
		InputTokens:  15,
		OutputTokens: 1352,
		InputTokensDetails: &dto.InputTokenDetails{
			TextTokens: 15,
		},
		OutputTokensDetails: &dto.OutputTokenDetails{
			ImageTokens: 1120,
			TextTokens:  232,
		},
	}

	normalizeOpenAIUsage(usage)

	require.Equal(t, 15, usage.PromptTokens)
	require.Equal(t, 1352, usage.CompletionTokens)
	require.Equal(t, 1120, usage.CompletionTokenDetails.ImageTokens)
	require.Equal(t, 232, usage.CompletionTokenDetails.TextTokens)
}

func TestOpenaiImageDoResponseUsesInfoIsStream(t *testing.T) {
	oldMode := gin.Mode()
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() { gin.SetMode(oldMode) })

	body := `{"created":1710000000,"data":[{"b64_json":"image"}]}`

	t.Run("non-stream response stays JSON", func(t *testing.T) {
		c, recorder, resp, info := newImageTestContext(t, body, "application/json", false)
		info.RelayMode = relayconstant.RelayModeImagesGenerations

		usage, err := (&Adaptor{}).DoResponse(c, resp, info)

		require.Nil(t, err)
		require.NotNil(t, usage)
		require.Equal(t, body, recorder.Body.String())
	})

	t.Run("stream response converts JSON to SSE", func(t *testing.T) {
		c, recorder, resp, info := newImageTestContext(t, body, "application/json", true)
		info.RelayMode = relayconstant.RelayModeImagesGenerations

		usage, err := (&Adaptor{}).DoResponse(c, resp, info)

		require.Nil(t, err)
		require.NotNil(t, usage)
		require.Contains(t, recorder.Body.String(), `event: image_generation.completed`)
		require.Contains(t, recorder.Body.String(), `data: [DONE]`)
	})
}

// TestOpenaiImageStreamHandlerForwardsSSEAndUsage covers the core SSE path:
// chunks are forwarded with rebuilt event lines, usage is extracted and
// normalized (input_tokens -> prompt_tokens with details), and [DONE] is
// re-emitted to the client.
func TestOpenaiImageStreamHandlerForwardsSSEAndUsage(t *testing.T) {
	oldMode := gin.Mode()
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() { gin.SetMode(oldMode) })

	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })

	body := strings.Join([]string{
		`event: image_generation.partial_image`,
		`data: {"type":"image_generation.partial_image","b64_json":"partial"}`,
		``,
		`data: {"type":"image_generation.completed","b64_json":"full"}`,
		``,
		`data: {"usage":{"input_tokens":3,"output_tokens":4,"total_tokens":7,"input_tokens_details":{"image_tokens":2,"text_tokens":1}}}`,
		``,
		`data: [DONE]`,
		``,
	}, "\n")

	c, recorder, resp, info := newImageTestContext(t, body, "text/event-stream", true)
	info.PriceData.UsePrice = true
	info.PriceData.AddOtherRatio("n", 3)

	usage, err := OpenaiImageStreamHandler(c, info, resp)
	require.Nil(t, err)
	require.Equal(t, 3, usage.PromptTokens)
	require.Equal(t, 4, usage.CompletionTokens)
	require.Equal(t, 7, usage.TotalTokens)
	require.Equal(t, 2, usage.PromptTokensDetails.ImageTokens)
	require.Equal(t, 1, usage.PromptTokensDetails.TextTokens)
	require.Contains(t, recorder.Body.String(), `event: image_generation.partial_image`)
	require.Contains(t, recorder.Body.String(), `data: {"type":"image_generation.partial_image","b64_json":"partial"}`)
	require.Contains(t, recorder.Body.String(), `data: {"usage":{"input_tokens":3,"output_tokens":4,"total_tokens":7,"input_tokens_details":{"image_tokens":2,"text_tokens":1}}}`)
	require.Contains(t, recorder.Body.String(), `data: [DONE]`)
	require.Equal(t, "text/event-stream", recorder.Header().Get("Content-Type"))
	require.Equal(t, 1.0, info.PriceData.OtherRatios()["n"])
}

func TestOpenaiImageStreamHandlerUsesCompletedEventCount(t *testing.T) {
	oldMode := gin.Mode()
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() { gin.SetMode(oldMode) })

	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })

	body := strings.Join([]string{
		`data: {"type":"image_generation.partial_image","partial_image_index":0,"b64_json":"partial"}`,
		``,
		`data: {"type":"image_generation.completed","b64_json":"","url":null}`,
		``,
		`data: {"type":"image_generation.completed","b64_json":"first","error":null}`,
		``,
		`data: {"type":"image_edit.completed","url":"https://example.invalid/second.png","usage":{"input_tokens":3,"output_tokens":4,"total_tokens":7}}`,
		``,
		`data: [DONE]`,
		``,
	}, "\n")

	c, _, resp, info := newImageTestContext(t, body, "text/event-stream", true)
	info.PriceData.UsePrice = true
	info.PriceData.AddOtherRatio("n", 3)

	usage, err := OpenaiImageStreamHandler(c, info, resp)

	require.Nil(t, err)
	require.Equal(t, 7, usage.TotalTokens)
	require.Equal(t, 2.0, info.PriceData.OtherRatios()["n"])
}

func TestOpenaiImageStreamHandlerRejectsNoCompletedImages(t *testing.T) {
	oldTimeout, oldMaxMB := constant.StreamingTimeout, constant.StreamScannerMaxBufferMB
	constant.StreamingTimeout = 30
	constant.StreamScannerMaxBufferMB = 1
	t.Cleanup(func() {
		constant.StreamingTimeout = oldTimeout
		constant.StreamScannerMaxBufferMB = oldMaxMB
	})

	for _, tc := range []struct {
		name string
		body string
		code types.ErrorCode
	}{
		{"done only", "data: [DONE]\n\n", types.ErrorCodeEmptyResponse},
		{"empty EOF", ": keepalive\n\n", types.ErrorCodeEmptyResponse},
		{"truncated JSON", `data: {"type":"image_generation.completed","b64_json":"`, types.ErrorCodeBadResponseBody},
		{"scanner limit", "data: " + strings.Repeat("a", 1<<20), types.ErrorCodeReadResponseBodyFailed},
		{"empty completion", "data: {\"type\":\"image_edit.completed\",\"data\":[{\"b64_json\":\"\",\"url\":42}]}\n\ndata: [DONE]\n\n", types.ErrorCodeEmptyResponse},
		{"preview and usage", "data: {\"type\":\"image_edit.partial_image\",\"b64_json\":\"preview\",\"usage\":{\"input_tokens\":12}}\n\ndata: [DONE]\n\n", types.ErrorCodeEmptyResponse},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, recorder, resp, info := newImageTestContext(t, tc.body, "text/event-stream", true)
			info.ImageRequestCount = 3
			info.PriceData.UsePrice = true
			info.PriceData.AddOtherRatio("n", 3)

			usage, apiErr := OpenaiImageStreamHandler(c, info, resp)

			require.Nil(t, usage)
			require.NotNil(t, apiErr)
			assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
			assert.Equal(t, tc.code, apiErr.GetErrorCode())
			assert.True(t, types.IsSkipRetryError(apiErr))
			assert.Zero(t, info.ImageOutputCount)
			assert.NotContains(t, recorder.Body.String(), "data: [DONE]")
		})
	}
}

func TestOpenaiImageStreamHandlerSettlesCompletedImagesAfterUpstreamFailure(t *testing.T) {
	require.NoError(t, i18n.Init())
	oldTimeout, oldMaxMB := constant.StreamingTimeout, constant.StreamScannerMaxBufferMB
	constant.StreamingTimeout = 30
	constant.StreamScannerMaxBufferMB = 1
	t.Cleanup(func() {
		constant.StreamingTimeout = oldTimeout
		constant.StreamScannerMaxBufferMB = oldMaxMB
	})

	for _, tc := range []struct {
		name        string
		tail        string
		trustedStop bool
	}{
		{"ordinary error", `data: {"type":"upstream_error","error":{"message":"private reason","metadata":{"kkai_image_retry_status":"exhausted"}}}` + "\n\n", false},
		{"truncated JSON", `data: {"type":"image_edit.completed","b64_json":"`, false},
		{"scanner limit", "data: " + strings.Repeat("a", 1<<20), false},
		{"trusted terminal error", `event: error` + "\n" + `data: {"type":"error","error":{"type":"server_error","code":"image_request_timeout","message":"private reason","metadata":{"kkai_image_retry_status":"exhausted"}}}` + "\n\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The old edit envelope has no type and carries the image in data.
			body := `data: {"data":{"b64_json":"completed"}}` + "\n\n" + tc.tail
			c, recorder, resp, info := newImageTestContext(t, body, "text/event-stream", true)
			if tc.trustedStop {
				t.Setenv("KKAI_IMAGE_OUTCOME_GATEWAY_ORIGIN", "http://images.test")
				resp.Request = httptest.NewRequest(http.MethodPost, "http://images.test/v1/images/edits", nil)
			}
			info.ImageRequestCount = 3
			info.PriceData.UsePrice = true
			info.PriceData.AddOtherRatio("n", 3)
			info.TieredBillingSnapshot = &billingexpr.BillingSnapshot{EstimatedImageCount: common.GetPointer(3)}

			usage, apiErr := OpenaiImageStreamHandler(c, info, resp)

			require.Nil(t, apiErr)
			require.NotNil(t, usage)
			require.NotNil(t, info.BillingImageCount)
			assert.Equal(t, 1, *info.BillingImageCount)
			assert.Equal(t, 1, info.ImageOutputCount)
			assert.Equal(t, 1.0, info.PriceData.OtherRatios()["n"])
			assert.Contains(t, recorder.Body.String(), `"b64_json":"completed"`)
			assert.NotContains(t, recorder.Body.String(), "kkai_image_retry_status")
			assert.NotContains(t, recorder.Body.String(), "private reason")
			if tc.trustedStop {
				assert.Contains(t, recorder.Body.String(), `"reason":"image_request_timeout"`)
				assert.Contains(t, recorder.Body.String(), "data: [DONE]")
			}
		})
	}
}

func TestOpenaiImageOverdeliveryObservation(t *testing.T) {
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })

	const image = `{"url":"https://image.invalid/signed-secret"}`
	const completed = `data: {"type":"image_generation.completed","url":"https://image.invalid/signed-secret"}` + "\n\n"
	for _, tc := range []struct {
		name, source, contentType string
		handler                   imagePolicyHandler
		count, settled            int
	}{
		{"json", "json_payload", "application/json", OpenaiImageHandler, 2, 2},
		{"json over maximum", "json_payload", "application/json", OpenaiImageHandler, dto.MaxImageN + 1, 1},
		{"json converted to stream", "json_payload", "application/json", OpenaiImageStreamHandler, 2, 2},
		{"completion events", "sse_completed_event", "text/event-stream", OpenaiImageStreamHandler, 2, 2},
		{"bridge", "sse_json_bridge_payload", "text/event-stream", OpenaiImageJSONBridgeHandler, 2, 2},
		{"bridge over maximum", "sse_json_bridge_payload", "text/event-stream", OpenaiImageJSONBridgeHandler, dto.MaxImageN + 1, dto.MaxImageN},
		{"requested count", "json_payload", "application/json", OpenaiImageHandler, 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := `{"data":[` + strings.Repeat(image+",", tc.count-1) + image + `]}`
			if tc.contentType == "text/event-stream" {
				body = strings.Repeat(completed, tc.count) + "data: [DONE]\n\n"
			}
			c, recorder, resp, info := newImageTestContext(t, body, tc.contentType, true)
			c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), common.RequestIdKey, "req-observation"))
			info.ChannelId = 42
			info.ImageRequestCount = 1
			info.PriceData.UsePrice = true
			info.PriceData.AddOtherRatio("n", 1)
			var logs bytes.Buffer
			common.LogWriterMu.Lock()
			oldWriter := gin.DefaultErrorWriter
			gin.DefaultErrorWriter = &logs
			common.LogWriterMu.Unlock()
			t.Cleanup(func() {
				common.LogWriterMu.Lock()
				gin.DefaultErrorWriter = oldWriter
				common.LogWriterMu.Unlock()
			})
			_, apiErr := tc.handler(c, info, resp)
			require.Nil(t, apiErr)
			assert.Equal(t, http.StatusOK, recorder.Code)
			assert.Contains(t, recorder.Body.String(), "signed-secret")
			assert.Equal(t, float64(tc.settled), info.PriceData.OtherRatios()["n"])
			if tc.count == 1 {
				assert.NotContains(t, logs.String(), "overdelivery")
				return
			}
			assert.Equal(t, 1, strings.Count(logs.String(), "output overdelivery"))
			assert.Contains(t, logs.String(), "req-observation")
			assert.Contains(t, logs.String(), fmt.Sprintf("channel_id=42 source=%s requested=1 observed=%d", tc.source, tc.count))
			assert.NotContains(t, logs.String(), "signed-secret")
		})
	}
}

// blockingBody serves one SSE chunk, then blocks until Close (the scanner's
// cleanup) and returns EOF — keeping the upstream "open" while the client-side
// disconnect is simulated elsewhere.
type blockingBody struct {
	mu     sync.Mutex
	sent   bool
	chunk  []byte
	closed chan struct{}
}

func (b *blockingBody) Read(p []byte) (int, error) {
	b.mu.Lock()
	if !b.sent {
		b.sent = true
		n := copy(p, b.chunk)
		b.mu.Unlock()
		return n, nil
	}
	b.mu.Unlock()
	<-b.closed
	return 0, io.EOF
}

func (b *blockingBody) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	select {
	case <-b.closed:
	default:
		close(b.closed)
	}
	return nil
}

// cancelAfterWriter cancels the request context right after the payload
// containing needle has been written to the client, simulating a client that
// disconnects after receiving that event. Cancelling from the write side (not
// the upstream read side) makes the abort deterministic: the handler has
// already processed and counted the event when the disconnect fires.
type cancelAfterWriter struct {
	gin.ResponseWriter
	needle string
	cancel context.CancelFunc
	once   sync.Once
}

func (w *cancelAfterWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	if strings.Contains(string(p), w.needle) {
		w.once.Do(w.cancel)
	}
	return n, err
}

func (w *cancelAfterWriter) WriteString(s string) (int, error) {
	n, err := io.WriteString(w.ResponseWriter, s)
	if strings.Contains(s, w.needle) {
		w.once.Do(w.cancel)
	}
	return n, err
}

func newDisconnectingImageStream(t *testing.T, sseBody, disconnectAfter string) (*gin.Context, *httptest.ResponseRecorder, *http.Response, *relaycommon.RelayInfo) {
	t.Helper()
	c, recorder, resp, info := newImageTestContext(t, "", "text/event-stream", true)
	ctx, cancel := context.WithCancel(c.Request.Context())
	t.Cleanup(cancel)
	c.Request = c.Request.WithContext(ctx)
	c.Writer = &cancelAfterWriter{ResponseWriter: c.Writer, needle: disconnectAfter, cancel: cancel}
	resp.Body = &blockingBody{
		chunk:  []byte(sseBody),
		closed: make(chan struct{}),
	}
	return c, recorder, resp, info
}

// TestOpenaiImageStreamHandlerClientDisconnectKeepsRequestedCount guards the
// billing invariant: completed-event counting must not lower the charge when
// the client aborts the stream. Upstream already generated (and charged for)
// all requested images, so a disconnect after the first completed event keeps
// the requested n instead of dropping it to 1.
func TestOpenaiImageStreamHandlerClientDisconnectKeepsRequestedCount(t *testing.T) {
	oldMode := gin.Mode()
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() { gin.SetMode(oldMode) })

	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })

	body := "data: {\"type\":\"image_generation.completed\",\"b64_json\":\"first\"}\n\n"
	c, recorder, resp, info := newDisconnectingImageStream(t, body, "first")
	info.PriceData.UsePrice = true
	info.PriceData.AddOtherRatio("n", 3)

	usage, err := OpenaiImageStreamHandler(c, info, resp)

	require.Nil(t, err)
	require.NotNil(t, usage)
	require.NotNil(t, info.StreamStatus)
	// A client abort surfaces as client_gone (main-loop ctx watch) or
	// handler_stop (failed client write); both must be treated as untrusted.
	require.Contains(t,
		[]relaycommon.StreamEndReason{relaycommon.StreamEndReasonClientGone, relaycommon.StreamEndReasonHandlerStop},
		info.StreamStatus.EndReason)
	require.Contains(t, recorder.Body.String(), `"b64_json":"first"`)
	require.Equal(t, 3.0, info.PriceData.OtherRatios()["n"], "client abort must not reduce the billed image count")
}

// TestOpenaiImageStreamHandlerClientDisconnectRaisesCount covers the other
// direction of the abort guard: when completed events already exceed the
// recorded n, the higher actual count is billed even though the client aborted.
func TestOpenaiImageStreamHandlerClientDisconnectRaisesCount(t *testing.T) {
	oldMode := gin.Mode()
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() { gin.SetMode(oldMode) })

	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })

	body := strings.Join([]string{
		`data: {"type":"image_generation.completed","b64_json":"first"}`,
		``,
		`data: {"type":"image_generation.completed","b64_json":"second"}`,
		``,
		``,
	}, "\n")
	c, _, resp, info := newDisconnectingImageStream(t, body, "second")
	info.PriceData.UsePrice = true
	info.PriceData.AddOtherRatio("n", 1)

	usage, err := OpenaiImageStreamHandler(c, info, resp)

	require.Nil(t, err)
	require.NotNil(t, usage)
	require.NotNil(t, info.StreamStatus)
	require.Contains(t,
		[]relaycommon.StreamEndReason{relaycommon.StreamEndReasonClientGone, relaycommon.StreamEndReasonHandlerStop},
		info.StreamStatus.EndReason)
	require.Equal(t, 2.0, info.PriceData.OtherRatios()["n"], "completed events beyond the recorded n must raise the charge even on abort")
}

// TestOpenaiImageStreamHandlerWrapsJSONResponse covers the non-SSE fallback:
// a JSON upstream response is wrapped into pseudo-SSE completed events.
func TestOpenaiImageStreamHandlerWrapsJSONResponse(t *testing.T) {
	oldMode := gin.Mode()
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() { gin.SetMode(oldMode) })

	body := `{"created":1710000000,"data":[{"b64_json":"first","revised_prompt":"draw a cat"},{"b64_json":"second"}],"usage":{"input_tokens":3,"output_tokens":4,"total_tokens":7,"input_tokens_details":{"image_tokens":2,"text_tokens":1}}}`

	c, recorder, resp, info := newImageTestContext(t, body, "application/json", true)
	info.PriceData.UsePrice = true
	info.PriceData.AddOtherRatio("n", 3)

	usage, err := OpenaiImageStreamHandler(c, info, resp)
	require.Nil(t, err)
	require.Equal(t, 3, usage.PromptTokens)
	require.Equal(t, 4, usage.CompletionTokens)
	require.Equal(t, 7, usage.TotalTokens)
	require.Equal(t, 2, usage.PromptTokensDetails.ImageTokens)
	require.Equal(t, 1, usage.PromptTokensDetails.TextTokens)
	require.Equal(t, "text/event-stream", recorder.Header().Get("Content-Type"))
	require.Empty(t, recorder.Header().Get("Content-Length"))
	require.Contains(t, recorder.Body.String(), `event: image_generation.completed`)
	require.Contains(t, recorder.Body.String(), `"type":"image_generation.completed"`)
	require.Contains(t, recorder.Body.String(), `"b64_json":"first"`)
	require.Contains(t, recorder.Body.String(), `"b64_json":"second"`)
	require.Contains(t, recorder.Body.String(), `"revised_prompt":"draw a cat"`)
	require.Contains(t, recorder.Body.String(), `data: [DONE]`)
	require.Equal(t, 2, strings.Count(recorder.Body.String(), `event: image_generation.completed`))
	require.Equal(t, 2.0, info.PriceData.OtherRatios()["n"])
}

func TestOpenaiImageHandlerUsesPositiveActualCountForFixedPrice(t *testing.T) {
	oldMode := gin.Mode()
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() { gin.SetMode(oldMode) })
	longImage := strings.Repeat("a", 4096)

	tests := []struct {
		name      string
		body      string
		usePrice  bool
		wantCount float64
	}{
		{
			name:      "fixed price uses data length",
			body:      `{"data":[{"b64_json":"` + longImage + `"},{"b64_json":"second"}]}`,
			usePrice:  true,
			wantCount: 2,
		},
		{
			name:      "empty data keeps requested count",
			body:      `{"data":[]}`,
			usePrice:  true,
			wantCount: 3,
		},
		{
			name:      "ratio billing ignores data length",
			body:      `{"data":[{"b64_json":"first"},{"b64_json":"second"}]}`,
			usePrice:  false,
			wantCount: 3,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, recorder, resp, info := newImageTestContext(t, tt.body, "application/json", false)
			info.PriceData.UsePrice = tt.usePrice
			info.PriceData.AddOtherRatio("n", 3)

			_, err := OpenaiImageHandler(c, info, resp)

			require.Nil(t, err)
			require.Equal(t, tt.wantCount, info.PriceData.OtherRatios()["n"])
			require.Equal(t, tt.body, recorder.Body.String())
		})
	}
}

func TestSiliconFlowImagesSettleAndDeliverActualOutputs(t *testing.T) {
	for _, stream := range []bool{false, true} {
		body := `{"images":[{"url":"https://example.com/first"},{"url":"https://example.com/second"}]}`
		ctx, recorder, resp, info := newImageTestContext(t, body, "application/json", stream)
		info.ChannelType = constant.ChannelTypeSiliconFlow
		info.RelayMode = relayconstant.RelayModeImagesGenerations
		info.ImageRequestCount = 3
		info.PriceData.UsePrice = true
		info.PriceData.AddOtherRatio("n", 3)
		_, apiErr := (&Adaptor{}).DoResponse(ctx, resp, info)
		require.Nil(t, apiErr)
		assert.Equal(t, 2.0, info.PriceData.OtherRatios()["n"])
		if stream {
			assert.Equal(t, 2, strings.Count(recorder.Body.String(), "event: image_generation.completed"))
			assert.Contains(t, recorder.Body.String(), "https://example.com/second")
		} else {
			assert.JSONEq(t, body, recorder.Body.String())
		}
	}
}

// TestOpenaiImageHandlersReturnJSONError covers JSON error responses for both
// entry points: the non-streaming handler and the stream handler's non-SSE
// fallback. Neither must leak the error body to the client.
func TestOpenaiImageHandlersReturnJSONError(t *testing.T) {
	oldMode := gin.Mode()
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() { gin.SetMode(oldMode) })

	body := `{"error":{"message":"content moderation failed","type":"upstream_error","code":"content_moderation_failed","status":502}}`

	t.Run("non-streaming handler", func(t *testing.T) {
		c, recorder, resp, info := newImageTestContext(t, body, "application/json", false)

		usage, err := OpenaiImageHandler(c, info, resp)
		require.Nil(t, usage)
		require.NotNil(t, err)
		require.Equal(t, http.StatusOK, err.StatusCode)
		oaiError := err.ToOpenAIError()
		require.Equal(t, "content moderation failed", oaiError.Message)
		require.Equal(t, "upstream_error", oaiError.Type)
		require.Equal(t, "content_moderation_failed", oaiError.Code)
		require.Empty(t, recorder.Body.String())
	})

	t.Run("stream handler JSON fallback", func(t *testing.T) {
		c, recorder, resp, info := newImageTestContext(t, body, "application/json", true)

		usage, err := OpenaiImageStreamHandler(c, info, resp)
		require.Nil(t, usage)
		require.NotNil(t, err)
		require.Equal(t, http.StatusOK, err.StatusCode)
		require.Equal(t, "content moderation failed", err.ToOpenAIError().Message)
		require.Empty(t, recorder.Body.String())
	})

	t.Run("stream handler non-2xx stays JSON error", func(t *testing.T) {
		c, recorder, resp, info := newImageTestContext(t, body, "application/json", true)
		resp.StatusCode = http.StatusBadGateway

		usage, err := OpenaiImageStreamHandler(c, info, resp)
		require.Nil(t, usage)
		require.NotNil(t, err)
		require.Equal(t, http.StatusBadGateway, err.StatusCode)
		require.Equal(t, "content moderation failed", err.ToOpenAIError().Message)
		require.Empty(t, recorder.Body.String())
		require.NotContains(t, recorder.Header().Get("Content-Type"), "text/event-stream")
	})
}

func TestOpenaiImageStreamHandlerReturnsUpstreamErrorWithoutCompletedImages(t *testing.T) {
	oldMode := gin.Mode()
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() { gin.SetMode(oldMode) })

	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })

	body := strings.Join([]string{
		`event: image_generation.partial_image`,
		`data: {"type":"image_generation.partial_image","b64_json":"partial"}`,
		``,
		`event: error`,
		`data: {"type":"upstream_error","error":{"message":"stream error: stream ID 77; INTERNAL_ERROR; received from peer"}}`,
		``,
	}, "\n")

	c, recorder, resp, info := newImageTestContext(t, body, "text/event-stream", true)

	usage, err := OpenaiImageStreamHandler(c, info, resp)
	require.Nil(t, usage)
	require.NotNil(t, err)
	require.Equal(t, http.StatusBadGateway, err.StatusCode)
	require.True(t, types.IsSkipRetryError(err))
	require.Contains(t, err.Error(), "INTERNAL_ERROR")
	require.NotNil(t, info.StreamStatus)
	require.True(t, info.StreamStatus.HasErrors())
	require.Equal(t, 1, info.StreamStatus.TotalErrorCount())
	require.Contains(t, info.StreamStatus.Errors[0].Message, "INTERNAL_ERROR")
	require.Contains(t, recorder.Body.String(), `event: image_generation.partial_image`)
	require.NotContains(t, recorder.Body.String(), `stream ID 77`)
	require.NotContains(t, recorder.Body.String(), `data: [DONE]`)
}

// Quantity-based expressions settle the delivered count without changing the
// frozen request input or applying the legacy n multiplier a second time.
func TestImageExpressionSettlementUsesDeliveredQuantity(t *testing.T) {
	for _, stream := range []bool{false, true} {
		for _, body := range []string{
			`{"data":{"url":"https://example.invalid/image.png"}}`,
			`{"data":[{}, {"url":"https://example.invalid/image.png"}, {"b64_json":"aW1hZ2U="}]}`,
		} {
			c, _, resp, info := newImageTestContext(t, body, "application/json", stream)
			info.TieredBillingSnapshot = &billingexpr.BillingSnapshot{EstimatedImageCount: common.GetPointer(3)}
			info.BillingRequestInput = &billingexpr.RequestInput{ImageCount: common.GetPointer(3)}
			handler := OpenaiImageHandler
			if stream {
				handler = openaiImageJSONAsStreamHandler
			}
			_, apiErr := handler(c, info, resp)
			require.Nil(t, apiErr)
			require.NotNil(t, info.BillingImageCount)
			require.Equal(t, 1, *info.BillingImageCount)
			require.Equal(t, 1, info.ImageOutputCount)
			require.Equal(t, 3, *info.BillingRequestInput.ImageCount)
			require.NotContains(t, info.PriceData.OtherRatios(), "n")
		}
	}
}
