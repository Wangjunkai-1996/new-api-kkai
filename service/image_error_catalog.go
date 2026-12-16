package service

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

const imageContentPolicyMessage = "This image request was blocked because it did not pass the content safety review. Review and revise your prompt or reference images before submitting it again. If you submit violating content again or try to bypass the review, your platform account may be suspended."

// The reason is the API translation key suffix. Attempt logs use a separate
// sentence because a later channel can still complete the request.
var imageErrorCatalog = map[string]struct {
	attempt        string
	indexedAttempt string
}{
	types.ImageErrorChatEndpointUnsupported:         {attempt: "This image model cannot be used in chat mode. Switch to image generation mode or use Image Studio."},
	types.ImageErrorGenerationImageFieldUnsupported: {attempt: "This request included a reference image in text-to-image mode. To use it, switch to image editing."},
	types.ImageErrorEditMaskUnsupported:             {attempt: "This model cannot edit just the selected area. Upload only the original image and describe what you want to change."},
	types.ImageErrorEditStyleUnsupported:            {attempt: "This image edit includes a style setting that the service does not support."},
	types.ImageErrorResponseFormatB64Only:           {attempt: "The image service cannot return pictures in the way your tool requested."},
	types.ImageErrorReferenceFormatUnsupported: {
		attempt:        "This attempt could not read a reference image because its format is unsupported.",
		indexedAttempt: "This attempt could not read reference image {{index}} because its format is unsupported.",
	},
	types.ImageErrorReferenceMIMEMismatch: {
		attempt:        "On this attempt, the format label of a reference image did not match the file.",
		indexedAttempt: "On this attempt, the format label of reference image {{index}} did not match the file.",
	},
	types.ImageErrorLocalFileRequired:      {attempt: "The image service cannot access files on your device."},
	types.ImageErrorTextOnly:               {attempt: "The image service replied with text and did not return an image."},
	types.ImageErrorResultMissing:          {attempt: "The image service could not provide a picture for this request."},
	types.ImageErrorUpstreamQuotaExhausted: {attempt: "The image service cannot generate pictures right now."},
	types.ImageErrorOutcomeUnknown:         {attempt: "The result of this image request could not be confirmed."},
	types.ImageErrorRequestTimeout:         {attempt: "The image request timed out."},
	types.ImageErrorUnknown:                {attempt: "This image attempt did not finish. You can give the request ID to support."},
}

func imageAttemptMessage(d *types.ImageErrorDescription) *common.Message {
	entry, ok := imageErrorCatalog[d.Reason]
	if !ok {
		entry = imageErrorCatalog[types.ImageErrorUnknown]
	}
	if entry.indexedAttempt != "" && d.Params != nil && d.Params.ReferenceIndex > 0 {
		return common.NewMessage(entry.indexedAttempt, map[string]any{"index": d.Params.ReferenceIndex})
	}
	return common.NewMessage(entry.attempt)
}

func imageFormatLabel(format string) string {
	if format == "jpeg" {
		return "JPG"
	}
	return strings.ToUpper(format)
}

func ImageErrorMessage(c *gin.Context, d *types.ImageErrorDescription) string {
	if !d.Valid() {
		return ""
	}
	key := "image_error." + d.Reason
	if d.Reason == types.ImageErrorOutcomeUnknown {
		key = "image_error.unknown_outcome"
	}
	args := map[string]any{}
	if p := d.Params; p != nil {
		if p.ReferenceIndex != 0 {
			key += "_indexed"
			args["Index"] = p.ReferenceIndex
		}
		if d.Reason == types.ImageErrorReferenceFormatUnsupported && p.Detected != "" {
			key += "_format"
			args["Detected"] = imageFormatLabel(p.Detected)
		}
		if d.Reason == types.ImageErrorReferenceMIMEMismatch && p.Declared != "" && p.Detected != "" {
			key += "_formats"
			args["Declared"], args["Detected"] = imageFormatLabel(p.Declared), imageFormatLabel(p.Detected)
		}
	}
	return i18n.T(c, key, args)
}

// ImageCoarseErrorMessage renders existing classification codes in the request language.
func ImageCoarseErrorMessage(c *gin.Context, code string) string {
	switch code {
	case "upstream_content_policy", "image_service_unavailable", "image_rate_limited", "image_request_timeout",
		"image_invalid_request", "image_reference_invalid", "image_result_unavailable", "insufficient_user_quota", "image_partial_result":
	case "upstream_outcome_unknown":
		return i18n.T(c, "image_error.unknown_outcome")
	case "image_prepare_failed", "image_generation_failed":
		return i18n.T(c, "image_error.image_generation_failed")
	default:
		code = types.ImageErrorUnknown
	}
	return i18n.T(c, "image_error."+code)
}

func imageAttemptCategoryMessage(code string) *common.Message {
	switch code {
	case ImageExecutionFailureContentPolicy:
		return common.NewMessage(imageContentPolicyMessage)
	case "image_rate_limited":
		return common.NewMessage("The image service is busy.")
	case "image_request_timeout":
		return common.NewMessage("The image request timed out.")
	case "image_service_unavailable":
		return common.NewMessage("The image service is temporarily unavailable.")
	case "image_invalid_request":
		return common.NewMessage("This attempt could not use the requested image settings.")
	case "image_reference_invalid":
		return common.NewMessage("This attempt could not read a reference image.")
	case "image_result_unavailable":
		return common.NewMessage("This attempt could not deliver the image.")
	case "image_prepare_failed", "image_generation_failed":
		return common.NewMessage("Image generation could not be completed. Please try again later or contact support.")
	default:
		return common.NewMessage(imageErrorCatalog[types.ImageErrorUnknown].attempt)
	}
}
