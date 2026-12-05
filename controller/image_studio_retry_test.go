package controller

import (
	"bytes"
	"errors"
	"fmt"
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

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestShouldRetryKeepsImageStudioChannelFailoverEnabled(t *testing.T) {
	gin.SetMode(gin.TestMode)
	upstreamErr := types.NewErrorWithStatusCode(
		errors.New("upstream unavailable"),
		types.ErrorCodeBadResponseStatusCode,
		http.StatusBadGateway,
	)

	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	require.NoError(t, service.SetImageStudioGenerationID(ctx, 1))
	assert.True(t, shouldRetry(ctx, nil, upstreamErr, 1))
}

func TestImageStudioBatchKeepsExistingChannelFailover(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service.InitHttpClient()
	db := setupImageStudioIntegrationState(t)

	previousRetryTimes := common.RetryTimes
	common.RetryTimes = 1
	t.Cleanup(func() { common.RetryTimes = previousRetryTimes })

	var firstCalls atomic.Int32
	firstUpstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		defer request.Body.Close()
		var payload map[string]any
		if err := common.DecodeJson(request.Body, &payload); err != nil {
			t.Errorf("decode first provider request: %v", err)
		}
		assert.Equal(t, float64(2), payload["n"])
		firstCalls.Add(1)
		writer.Header().Set("Content-Type", "application/json")
		writer.WriteHeader(http.StatusBadRequest)
		_, _ = writer.Write([]byte(`{"error":{"type":"invalid_request_error","code":"invalid_request","message":"Field 'response_format' only accepts 'b64_json'. Use that value or omit the field."}}`))
	}))
	t.Cleanup(firstUpstream.Close)
	t.Setenv("KKAI_IMAGE_OUTCOME_GATEWAY_ORIGIN", firstUpstream.URL)

	var fallbackCalls atomic.Int32
	fallbackUpstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		defer request.Body.Close()
		var payload map[string]any
		if err := common.DecodeJson(request.Body, &payload); err != nil {
			t.Errorf("decode fallback provider request: %v", err)
		}
		assert.Equal(t, float64(2), payload["n"])
		fallbackCalls.Add(1)
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(
			`{"created":1,"data":[` +
				`{"b64_json":"iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="},` +
				`{"b64_json":"iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="}` +
				`],"usage":{"input_tokens":1,"output_tokens":2,"total_tokens":3}}`,
		))
	}))
	t.Cleanup(fallbackUpstream.Close)

	highPriority := int64(10)
	var firstChannel model.Channel
	require.NoError(t, db.First(&firstChannel).Error)
	require.NoError(t, db.Model(&firstChannel).Updates(map[string]any{
		"base_url": firstUpstream.URL,
		"priority": highPriority,
		// This channel maps the provider's 400 to a retryable 502.
		"status_code_mapping": `{"400":502}`,
	}).Error)
	require.NoError(t, db.Model(&model.Ability{}).
		Where("channel_id = ?", firstChannel.Id).
		Update("priority", highPriority).Error)

	lowPriority := int64(0)
	weight := uint(100)
	autoBan := 0
	fallbackBaseURL := fallbackUpstream.URL
	fallbackChannel := model.Channel{
		Type: constant.ChannelTypeOpenAI, Key: "fallback-provider-key", Status: common.ChannelStatusEnabled,
		Name: "image fallback provider", Models: "gpt-image-1", Group: service.ImageStudioTokenGroup,
		BaseURL: &fallbackBaseURL, Priority: &lowPriority, Weight: &weight, AutoBan: &autoBan,
	}
	require.NoError(t, db.Create(&fallbackChannel).Error)
	require.NoError(t, db.Create(&model.Ability{
		Group: service.ImageStudioTokenGroup, Model: "gpt-image-1", ChannelId: fallbackChannel.Id,
		Enabled: true, Priority: &lowPriority, Weight: weight,
	}).Error)
	model.InitChannelCache()

	store := &imageIntegrationAssetStore{objects: map[string][]byte{}}
	pipeline, err := service.NewImageAssetPipeline(
		db, store, service.NewHTTPImageArchiveFetcher(t.TempDir()), 1<<20, 100,
	)
	require.NoError(t, err)
	request := httptest.NewRequest(
		http.MethodPost,
		"/pg/images",
		bytes.NewReader(imageStudioIntegrationRequestBodyWithCount(t, db, "A batch with normal failover", 2)),
	)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", "image-integration-batch-failover")
	response := httptest.NewRecorder()
	imageStudioIntegrationEngine(pipeline).ServeHTTP(response, request)

	require.Equal(t, http.StatusCreated, response.Code, response.Body.String())
	assert.EqualValues(t, 1, firstCalls.Load())
	assert.EqualValues(t, 1, fallbackCalls.Load())
	var generation model.KKAIImageGeneration
	require.NoError(t, db.First(&generation).Error)
	assert.Equal(t, model.ImageGenerationStatusSucceeded, generation.Status)
	assert.Equal(t, 2, generation.SucceededCount)
	assert.Len(t, store.objects, 2)
	var failedAttempt model.Log
	require.NoError(t, db.Where("request_id = ? AND type = ?", generation.RequestID, model.LogTypeError).First(&failedAttempt).Error)
	assert.Contains(t, failedAttempt.Other, types.ImageErrorResponseFormatB64Only)
	assert.Contains(t, failedAttempt.Content, "This attempt")
	assert.NotContains(t, response.Body.String(), "image_error")
	assert.Empty(t, generation.ErrorMessage)
}

func TestTrustedImageAdmissionRetryAfterReachesCaller(t *testing.T) {
	for _, test := range []struct {
		name, kind, code string
		headers, want    []string
	}{
		{"ordinary", "upstream_error", "", []string{"10"}, []string{"10"}},
		{"pool_and_image", "rate_limit_error", "account_pool_rate_limited", []string{"10"}, []string{"10"}},
		{"ambiguous_pool_and_image", "rate_limit_error", "account_pool_rate_limited", []string{"10", "20"}, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			service.InitHttpClient()
			db := setupImageStudioIntegrationState(t)
			var calls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				for _, value := range test.headers {
					w.Header().Add("Retry-After", value)
				}
				w.Header().Set("X-Sub2-Retry-Status", "exhausted")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = fmt.Fprintf(w, `{"error":{"type":%q,"code":%q,"message":"busy","metadata":{"kkai_image_outcome":"rejected","kkai_image_reason":"rate_limit","private":"debug-only"}}}`, test.kind, test.code)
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
			pipeline, err := service.NewImageAssetPipeline(db, &imageIntegrationAssetStore{objects: map[string][]byte{}}, service.NewHTTPImageArchiveFetcher(t.TempDir()), 1<<20, 100)
			require.NoError(t, err)
			engine := imageStudioIntegrationEngine(pipeline)
			engine.POST("/v1/images/generations", func(c *gin.Context) {
				user.WriteContext(c)
				common.SetContextKey(c, constant.ContextKeyUsingGroup, token.Group)
				require.NoError(t, middleware.SetupContextForToken(c, &token))
			}, middleware.Distribute(), func(c *gin.Context) { Relay(c, types.RelayFormatOpenAIImage) })
			for _, tc := range []struct {
				path string
				body []byte
			}{
				{"/v1/images/generations", []byte(`{"model":"gpt-image-1","prompt":"a square","n":1}`)},
				{"/pg/images", imageStudioIntegrationRequestBody(t, db, "a square")},
			} {
				t.Run(tc.path, func(t *testing.T) {
					before := calls.Load()
					req := httptest.NewRequest(http.MethodPost, tc.path, bytes.NewReader(tc.body))
					req.Header.Set("Content-Type", "application/json")
					req.Header.Set("Idempotency-Key", "image-busy")
					rec := httptest.NewRecorder()
					engine.ServeHTTP(rec, req)
					res := rec.Result()
					defer res.Body.Close()
					require.Equal(t, http.StatusTooManyRequests, res.StatusCode, rec.Body.String())
					assert.Equal(t, test.want, res.Header.Values("Retry-After"))
					assert.NotContains(t, rec.Body.String(), "debug-only")
					assert.EqualValues(t, 1, calls.Load()-before)
				})
			}
		})
	}
}
