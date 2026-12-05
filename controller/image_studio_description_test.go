package controller

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestImageErrorDescriptionStudioSync(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service.InitHttpClient()
	db := setupImageStudioIntegrationState(t)
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(400)
		_, _ = w.Write([]byte(`{"error":{"code":"invalid_request","type":"invalid_request_error","param":"response_format","message":"Field 'response_format' only accepts 'b64_json'. Use that value or omit the field."}}`))
	}))
	t.Cleanup(upstream.Close)
	t.Setenv("KKAI_IMAGE_OUTCOME_GATEWAY_ORIGIN", upstream.URL)
	var channel model.Channel
	require.NoError(t, db.First(&channel).Error)
	channel.BaseURL = &upstream.URL
	require.NoError(t, db.Save(&channel).Error)
	model.InitChannelCache()
	pipeline, err := service.NewImageAssetPipeline(db, &imageIntegrationAssetStore{objects: map[string][]byte{}}, service.NewHTTPImageArchiveFetcher(t.TempDir()), 1<<20, 100)
	require.NoError(t, err)
	engine := imageStudioIntegrationEngine(pipeline)
	payload := imageStudioIntegrationRequestBody(t, db, "A test of the public error")
	var first service.ImageGenerationView
	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodPost, "/pg/images", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", "image-error-sync")
		recorder := httptest.NewRecorder()
		engine.ServeHTTP(recorder, req)
		var body struct {
			ImageError *types.ImageErrorDescription `json:"image_error"`
			Data       service.ImageGenerationView  `json:"data"`
			Message    string                       `json:"message"`
		}
		require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &body))
		require.NotNil(t, body.Data.ImageError, recorder.Body.String())
		require.Equal(t, types.ImageErrorResponseFormatB64Only, body.Data.ImageError.Reason)
		require.NotEmpty(t, body.Data.ErrorMessage)
		require.NotContains(t, body.Data.ErrorMessage, "b64_json")
		if i == 0 {
			require.Equal(t, 400, recorder.Code)
			require.Equal(t, body.Data.ImageError, body.ImageError)
			require.Equal(t, body.Data.ErrorMessage, body.Message)
			first = body.Data
		} else {
			require.Equal(t, 200, recorder.Code)
			require.Equal(t, first, body.Data)
		}
	}
	require.EqualValues(t, 1, calls.Load())
}

func TestImageErrorDescriptionStudioLegacyOutcomeLanguage(t *testing.T) {
	require.NoError(t, i18n.Init())
	detail := &types.ImageErrorDescription{Reason: types.ImageErrorResponseFormatB64Only}
	for _, tc := range []struct {
		name, status, execution, code, expectKey string
		description                              *types.ImageErrorDescription
	}{
		{"legacy_checking", model.ImageGenerationStatusSubmitting, model.ImageGenerationExecutionUnknown, "", "image_error.checking_outcome", nil},
		{"checking_with_cause", model.ImageGenerationStatusSubmitting, model.ImageGenerationExecutionUnknown, "image_invalid_request", "image_error.checking_outcome", detail},
		{"legacy_unknown", model.ImageGenerationStatusUnknown, "", "image_request_timeout", "image_error.unknown_outcome", nil},
		{"unknown_with_cause", model.ImageGenerationStatusUnknown, "", "image_invalid_request", "image_error.unknown_outcome", detail},
		{"legacy_failed", model.ImageGenerationStatusFailed, "", "image_reference_invalid", "image_error.image_reference_invalid", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodGet, "/api/image-studio/generations/1", nil)
			c.Request.Header.Set("Accept-Language", "zh-CN")
			view := &service.ImageGenerationView{Status: tc.status, ExecutionState: tc.execution, ErrorCode: tc.code, ImageError: tc.description}
			respondImageStudioRelayFailure(c, http.StatusBadGateway, view, tc.description)
			var body struct {
				Message string                      `json:"message"`
				Data    service.ImageGenerationView `json:"data"`
			}
			require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &body))
			expected := i18n.Translate(i18n.LangZhCN, tc.expectKey)
			require.NotEqual(t, tc.expectKey, expected)
			require.Equal(t, expected, body.Message)
			require.Equal(t, expected, body.Data.ErrorMessage)
			require.Equal(t, tc.description, body.Data.ImageError)
		})
	}
}
