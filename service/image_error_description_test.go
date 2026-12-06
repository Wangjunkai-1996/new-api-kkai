package service

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestImageErrorDescriptionGatewayValidation(t *testing.T) {
	const origin = "http://image-gateway.test"
	const imageField = "Unsupported field 'image'."
	const mask = "Upload field 'mask' is unsupported. Upload reference files as image or image[]."
	const style = "Field 'style' is unsupported for image edits."
	const format = "Field 'response_format' only accepts 'b64_json'. Use that value or omit the field."
	const gif = "Reference image 2 has an unsupported format (image/gif). Use PNG, JPEG or WebP."
	const mismatch = "Reference image 1 has a MIME type mismatch (declared image/png, detected image/jpeg)."
	t.Setenv("KKAI_IMAGE_OUTCOME_GATEWAY_ORIGIN", origin)
	for _, tc := range []struct {
		name, path, message, extra string
		status                     int
		expected                   *types.ImageErrorDescription
	}{
		{"image field on generation", "/v1/images/generations", imageField, `,"param":"image"`, 400, &types.ImageErrorDescription{Reason: types.ImageErrorGenerationImageFieldUnsupported}},
		{"image field with param omitted", "/v1/images/generations", imageField, "", 400, &types.ImageErrorDescription{Reason: types.ImageErrorGenerationImageFieldUnsupported}},
		{"image field on edit", "/v1/images/edits", imageField, `,"param":"image"`, 400, nil},
		{"image field from untrusted source", "http://other.test/v1/images/generations", imageField, `,"param":"image"`, 400, nil},
		{"image field with conflicting param", "/v1/images/generations", imageField, `,"param":"style"`, 400, nil},
		{"image field in combined error", "/v1/images/generations", imageField + " " + format, "", 400, nil},
		{"mask file on edit", "/v1/images/edits", mask, `,"param":"mask"`, 400, &types.ImageErrorDescription{Reason: types.ImageErrorEditMaskUnsupported}},
		{"mask file with param omitted", "/v1/images/edits", mask, "", 400, &types.ImageErrorDescription{Reason: types.ImageErrorEditMaskUnsupported}},
		{"mask file on generation", "/v1/images/generations", mask, `,"param":"mask"`, 400, nil},
		{"mask file with conflicting param", "/v1/images/edits", mask, `,"param":"image"`, 400, nil},
		{"style", "/v1/images/edits", style, `,"param":"style"`, 400, &types.ImageErrorDescription{Reason: types.ImageErrorEditStyleUnsupported}},
		{"sub2 sanitized response omits param", "/v1/images/edits", mismatch, "", 400, &types.ImageErrorDescription{Reason: types.ImageErrorReferenceMIMEMismatch, Params: &types.ImageErrorParams{ReferenceIndex: 1, Declared: "png", Detected: "jpeg"}}},
		{"format on generation", "/v1/images/generations", format, `,"param":"response_format"`, 400, &types.ImageErrorDescription{Reason: types.ImageErrorResponseFormatB64Only}},
		{"format on edit", "/v1/images/edits", format, "", 400, &types.ImageErrorDescription{Reason: types.ImageErrorResponseFormatB64Only}},
		{"unsupported format", "/v1/images/edits", gif, `,"param":"image"`, 400, &types.ImageErrorDescription{Reason: types.ImageErrorReferenceFormatUnsupported, Params: &types.ImageErrorParams{ReferenceIndex: 2, Detected: "gif"}}},
		{"unrecognized format", "/v1/images/edits", strings.Replace(gif, "image/gif", "unrecognized format", 1), "", 400, &types.ImageErrorDescription{Reason: types.ImageErrorReferenceFormatUnsupported, Params: &types.ImageErrorParams{ReferenceIndex: 2}}},
		{"wrong path", "/v1/images/generations", style, "", 400, nil},
		{"wrong source", "http://other.test/v1/images/edits", style, "", 400, nil},
		{"altered field", "/v1/images/edits", style, `,"param":"image"`, 400, nil},
		{"combined", "/v1/images/edits", style + " " + format, "", 400, nil},
		{"wrong status", "/v1/images/edits", style, "", 502, nil},
		{"wrong envelope", "/v1/images/edits", style, `,"metadata":{"image_error":{"reason":"edit_style_unsupported"}}`, 400, nil},
		{"no format conflict", "/v1/images/edits", strings.Replace(mismatch, "image/jpeg", "image/png", 1), "", 400, nil},
		{"unsupported MIME", "/v1/images/edits", strings.Replace(gif, "image/gif", "unknown/private", 1), "", 400, nil},
		{"overflow index", "/v1/images/edits", strings.Replace(gif, "image 2", "image 9", 1), "", 400, nil},
		{"oversized", "/v1/images/edits", style + strings.Repeat(" ", 65<<10), "", 400, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target := tc.path
			if strings.HasPrefix(target, "/") {
				target = origin + target
			}
			body := fmt.Sprintf(`{"error":{"code":"invalid_request","type":"invalid_request_error","message":%q%s}}`, tc.message, tc.extra)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			req := httptest.NewRequest(http.MethodPost, target, nil)
			c.Request = httptest.NewRequest(http.MethodPost, req.URL.Path, nil)
			apiErr := RelayErrorHandler(t.Context(), &http.Response{StatusCode: tc.status, Request: req, Body: io.NopCloser(strings.NewReader(body))}, false)
			require.NotNil(t, apiErr)
			got, coarse := PublicImageError(c, apiErr, false)
			assert.Equal(t, tc.expected, got)
			if got == nil {
				assert.NotEmpty(t, coarse)
			}
			if got != nil && got.Params != nil && got.Params.ReferenceIndex == 2 {
				SetImageStudioReferenceCount(c, 1)
				fallback, code := PublicImageError(c, apiErr, false)
				assert.Nil(t, fallback)
				assert.Equal(t, "image_invalid_request", code)
			}
		})
	}
}
