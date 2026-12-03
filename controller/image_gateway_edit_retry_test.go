package controller

import (
	"bytes"
	"image/color"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTrustedImageEditAdmissionRetryAfterReachesCaller(t *testing.T) {
	testTrustedImageGatewayFailure(t, "rate_limit")
}

func TestTrustedImageTruncatedKeepaliveDoesNotReplay(t *testing.T) {
	testTrustedImageGatewayFailure(t, "truncated_keepalive")
}

func TestTrustedImageDisconnectBeforeHeadersDoesNotReplay(t *testing.T) {
	testTrustedImageGatewayFailure(t, "disconnect_before_headers")
}

func testTrustedImageGatewayFailure(t *testing.T, failure string) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	service.InitHttpClient()
	db := setupImageStudioIntegrationState(t)
	enableImageStudioEditIntegrationModel(t, db)
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"gpt-image-1":0.001,"gpt-image-2":0.001}`))
	const prompt = "Edit this reference"
	reference := imageStudioEditTestPNGSize(t, 64, 64, color.RGBA{R: 48, A: 255})
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		assert.Equal(t, http.MethodPost, r.Method)
		w.Header().Set("Content-Type", "application/json")
		switch failure {
		case "disconnect_before_headers":
			received, err := io.Copy(io.Discard, r.Body)
			if !assert.NoError(t, err) || !assert.Positive(t, received) {
				return
			}
			conn, _, err := http.NewResponseController(w).Hijack()
			if assert.NoError(t, err) {
				assert.NoError(t, conn.Close())
			}
			return
		case "truncated_keepalive":
			// A gateway keepalive commits HTTP 200 while the generation is running.
			w.Header().Set("Content-Length", "100")
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, " \n")
			w.(http.Flusher).Flush()
			return
		}
		assert.Equal(t, "/v1/images/edits", r.URL.Path)
		if !assert.NoError(t, r.ParseMultipartForm(1<<20)) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		defer r.MultipartForm.RemoveAll()
		assert.Equal(t, imageStudioEditTestModel, r.FormValue("model"))
		assert.Equal(t, prompt, r.FormValue("prompt"))
		file, header, err := r.FormFile("image")
		if assert.NoError(t, err) {
			defer file.Close()
			assert.Equal(t, "image/png", header.Header.Get("Content-Type"))
			data, err := io.ReadAll(file)
			assert.NoError(t, err)
			assert.Equal(t, reference, data)
		}
		w.Header().Set("Retry-After", "10")
		w.Header().Set("X-Sub2-Retry-Status", "exhausted")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"error":{"type":"upstream_error","message":"busy","metadata":{"kkai_image_outcome":"rejected","kkai_image_reason":"rate_limit","private":"debug-only"}}}`)
	}))
	t.Cleanup(upstream.Close)
	t.Setenv("KKAI_IMAGE_OUTCOME_GATEWAY_ORIGIN", upstream.URL)
	oldRetries := common.RetryTimes
	common.RetryTimes = 2
	t.Cleanup(func() { common.RetryTimes = oldRetries })
	var channel model.Channel
	require.NoError(t, db.First(&channel).Error)
	require.NoError(t, db.Model(&channel).Update("base_url", upstream.URL).Error)
	model.InitChannelCache()

	var token model.Token
	require.NoError(t, db.First(&token).Error)
	user, err := model.GetUserCache(token.UserId)
	require.NoError(t, err)
	pipeline, err := service.NewImageAssetPipeline(db, &imageIntegrationAssetStore{objects: map[string][]byte{}},
		service.NewHTTPImageArchiveFetcher(t.TempDir()), 1<<20, 100)
	require.NoError(t, err)
	engine := imageStudioIntegrationEngine(pipeline)
	authorize := func(c *gin.Context) {
		user.WriteContext(c)
		common.SetContextKey(c, constant.ContextKeyUsingGroup, token.Group)
		require.NoError(t, middleware.SetupContextForToken(c, &token))
	}
	for _, path := range []string{"/v1/images/generations", "/v1/images/edits"} {
		engine.POST(path, authorize, middleware.Distribute(), func(c *gin.Context) { Relay(c, types.RelayFormatOpenAIImage) })
	}

	var ordinaryBody bytes.Buffer
	form := multipart.NewWriter(&ordinaryBody)
	require.NoError(t, form.WriteField("model", imageStudioEditTestModel))
	require.NoError(t, form.WriteField("prompt", prompt))
	writeImageStudioEditTestImage(t, form, "image", reference)
	require.NoError(t, form.Close())

	images := [][]byte{reference}
	submission := service.ImageStudioSubmissionRequest{
		TokenID: token.Id, Model: imageStudioEditTestModel, Prompt: prompt,
		Parameters: map[string]any{"count": 1, "size": "1024x1024"},
		References: imageStudioEditTestReferences(images),
	}
	quoteJSON, err := common.Marshal(submission)
	require.NoError(t, err)
	quoteRequest := httptest.NewRequest(http.MethodPost, "/pg/images/edits/quote", bytes.NewReader(quoteJSON))
	quoteRequest.Header.Set("Content-Type", "application/json")
	quoteResponse := httptest.NewRecorder()
	engine.ServeHTTP(quoteResponse, quoteRequest)
	require.Equal(t, http.StatusOK, quoteResponse.Code, quoteResponse.Body.String())
	var quote struct {
		Data service.ImageStudioQuote `json:"data"`
	}
	require.NoError(t, common.Unmarshal(quoteResponse.Body.Bytes(), &quote))
	require.NotEmpty(t, quote.Data.QuoteToken)
	assert.Zero(t, calls.Load(), "quoting does not submit a generation")
	submission.QuoteToken = quote.Data.QuoteToken
	submissionJSON, err := common.Marshal(submission)
	require.NoError(t, err)
	studioBody, studioContentType := imageStudioEditMultipartBody(t, submissionJSON, images, false)

	type imageRequest struct {
		path, contentType string
		body              []byte
	}
	requests := []imageRequest{
		{"/v1/images/edits", form.FormDataContentType(), ordinaryBody.Bytes()},
		{"/pg/images/edits", studioContentType, studioBody},
	}
	wantStatus := http.StatusTooManyRequests
	wantRetryAfter := []string{"10"}
	if failure != "rate_limit" {
		wantStatus, wantRetryAfter = http.StatusInternalServerError, nil
		requests = append(requests,
			imageRequest{"/v1/images/generations", "application/json", []byte(`{"model":"gpt-image-1","prompt":"a square","n":1}`)},
			imageRequest{"/pg/images", "application/json", imageStudioIntegrationRequestBody(t, db, "a square")},
		)
	}
	for _, test := range requests {
		t.Run(test.path, func(t *testing.T) {
			previousCalls := calls.Load()
			request := httptest.NewRequest(http.MethodPost, test.path, bytes.NewReader(test.body))
			request.Header.Set("Content-Type", test.contentType)
			request.Header.Set("Idempotency-Key", "image-gateway-"+test.path)
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(recorder, request)
			response := recorder.Result()
			defer response.Body.Close()
			require.Equal(t, wantStatus, response.StatusCode, recorder.Body.String())
			assert.Equal(t, wantRetryAfter, response.Header.Values("Retry-After"))
			assert.NotContains(t, recorder.Body.String(), "debug-only")
			assert.EqualValues(t, 1, calls.Load()-previousCalls)
		})
	}
}
