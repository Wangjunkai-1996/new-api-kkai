package types

const (
	ImageErrorChatEndpointUnsupported         = "chat_endpoint_unsupported"
	ImageErrorGenerationImageFieldUnsupported = "generation_image_field_unsupported"
	ImageErrorEditMaskUnsupported             = "edit_mask_unsupported"
	ImageErrorEditStyleUnsupported            = "edit_style_unsupported"
	ImageErrorResponseFormatB64Only           = "response_format_b64_only"
	ImageErrorReferenceFormatUnsupported      = "reference_format_unsupported"
	ImageErrorReferenceMIMEMismatch           = "reference_mime_mismatch"
	ImageErrorLocalFileRequired               = "image_local_file_required"
	ImageErrorTextOnly                        = "image_text_only"
	ImageErrorResultMissing                   = "image_result_missing"
	ImageErrorUpstreamQuotaExhausted          = "image_upstream_quota_exhausted"
	ImageErrorOutcomeUnknown                  = "upstream_outcome_unknown"
	ImageErrorRequestTimeout                  = "image_request_timeout"
	ImageErrorUnknown                         = "unknown"
)

// ImageErrorDescription contains display facts only. It never certifies an execution outcome.
type ImageErrorDescription struct {
	Reason string            `json:"reason"`
	Params *ImageErrorParams `json:"params,omitempty"`
}

type ImageErrorParams struct {
	ReferenceIndex int    `json:"reference_index,omitempty"`
	Declared       string `json:"declared,omitempty"`
	Detected       string `json:"detected,omitempty"`
}

func (d *ImageErrorDescription) Valid() bool {
	if d == nil {
		return false
	}
	p := d.Params
	switch d.Reason {
	case ImageErrorUnknown, ImageErrorChatEndpointUnsupported, ImageErrorGenerationImageFieldUnsupported,
		ImageErrorEditMaskUnsupported, ImageErrorEditStyleUnsupported, ImageErrorResponseFormatB64Only,
		ImageErrorLocalFileRequired, ImageErrorTextOnly, ImageErrorResultMissing, ImageErrorUpstreamQuotaExhausted,
		ImageErrorOutcomeUnknown, ImageErrorRequestTimeout:
		return p == nil
	case ImageErrorReferenceFormatUnsupported, ImageErrorReferenceMIMEMismatch:
	default:
		return false
	}
	if p == nil {
		return true
	}
	if p.ReferenceIndex < 0 || p.ReferenceIndex > 8 {
		return false
	}
	supported := func(s string) bool { return s == "png" || s == "jpeg" || s == "webp" }
	unsupported := func(s string) bool {
		switch s {
		case "gif", "bmp", "tiff", "avif", "heif", "ico":
			return true
		}
		return false
	}
	if d.Reason == ImageErrorReferenceFormatUnsupported {
		return p.Declared == "" && (p.Detected == "" || unsupported(p.Detected))
	}
	return (p.Declared == "" || supported(p.Declared) || unsupported(p.Declared)) &&
		(p.Detected == "" || supported(p.Detected)) && (p.Declared == "" || p.Declared != p.Detected)
}
