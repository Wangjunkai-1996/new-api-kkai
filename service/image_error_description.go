package service

import (
	"mime"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

const imageModelChatRejection = "This model is not supported on the Chat Completions endpoint"
const imageEndpointUnsupported = "image_endpoint_unsupported"

// This is a display hint for the gateway's chat rejection, never image execution evidence.
func isGatewayImageChatRejection(resp *http.Response, body []byte) bool {
	if resp.StatusCode != http.StatusBadRequest || !isImageGatewayOrigin(resp.Request) ||
		len(body) > 64<<10 || !utf8.Valid(body) {
		return false
	}
	var envelope map[string]map[string]string
	if common.UnmarshalStrict(body, &envelope) != nil || len(envelope) != 1 {
		return false
	}
	detail := envelope["error"]
	if detail["type"] != "invalid_request_error" {
		return false
	}
	switch resp.Request.URL.EscapedPath() {
	case "/v1/chat/completions":
		return len(detail) == 2 && detail["message"] == imageModelChatRejection
	case "/v1/responses":
		return len(detail) == 3 && detail["code"] == imageEndpointUnsupported && strings.TrimSpace(detail["message"]) != ""
	}
	return false
}

func IsImageChatRejection(c *gin.Context, err *types.NewAPIError) bool {
	if err == nil || !err.ImageDescription.Valid() || err.ImageDescription.Reason != types.ImageErrorChatEndpointUnsupported ||
		c == nil || c.Request == nil || c.Request.Method != http.MethodPost || c.Request.URL == nil ||
		!strings.HasPrefix(strings.ToLower(common.GetContextKeyString(c, constant.ContextKeyOriginalModel)), "gpt-image-") {
		return false
	}
	// Keep the verified outbound contract bound to its matching client endpoint.
	if err.GetOriginalErrorCode() == imageEndpointUnsupported {
		return c.Request.URL.EscapedPath() == "/v1/responses"
	}
	return c.Request.URL.EscapedPath() == "/v1/chat/completions"
}

var (
	unsupportedReference = regexp.MustCompile("^Reference image ([1-8]) has an unsupported format \\(([^()]+)\\)\\. Use PNG, JPEG or WebP\\.$")
	mismatchedReference  = regexp.MustCompile("^Reference image ([1-8]) has a MIME type mismatch \\(declared ([^(),]+), detected ([^(),]+)\\)\\.$")
)

// gatewayImageErrorDescription recognizes only the image validator's closed HTTP 400 contract.
// Sub2API preserves allowed param values or omits the field on its sanitized relay path.
func gatewayImageErrorDescription(resp *http.Response, body []byte) *types.ImageErrorDescription {
	if resp.StatusCode != http.StatusBadRequest || !IsImageOutcomeGateway(resp) || len(body) > 64<<10 || !utf8.Valid(body) {
		return nil
	}
	var envelope map[string]map[string]any
	if common.UnmarshalStrict(body, &envelope) != nil || len(envelope) != 1 {
		return nil
	}
	detail := envelope["error"]
	if detail["type"] != "invalid_request_error" || detail["code"] != "invalid_request" {
		return nil
	}
	param, hasParam := detail["param"]
	if len(detail) != 3 && !(hasParam && len(detail) == 4) {
		return nil
	}
	message, _ := detail["message"].(string)
	field := "image"
	expectedPath := "/v1/images/edits"
	description := &types.ImageErrorDescription{}
	switch message {
	case "Unsupported field 'image'.":
		expectedPath = "/v1/images/generations"
		description.Reason = types.ImageErrorGenerationImageFieldUnsupported
	case "Field 'response_format' only accepts 'b64_json'. Use that value or omit the field.":
		field = "response_format"
		expectedPath = ""
		description.Reason = types.ImageErrorResponseFormatB64Only
	case "Field 'style' is unsupported for image edits.":
		field = "style"
		description.Reason = types.ImageErrorEditStyleUnsupported
	case "Upload field 'mask' is unsupported. Upload reference files as image or image[].":
		field = "mask"
		description.Reason = types.ImageErrorEditMaskUnsupported
	default:
		if m := unsupportedReference.FindStringSubmatch(message); m != nil {
			if m[2] == "unrecognized MIME type" {
				return nil
			}
			description.Reason = types.ImageErrorReferenceFormatUnsupported
			description.Params = &types.ImageErrorParams{ReferenceIndex: int(m[1][0] - '0'), Detected: imageDiagnosticFormat(m[2])}
		} else if m := mismatchedReference.FindStringSubmatch(message); m != nil {
			if m[2] == "unrecognized format" || m[3] == "unrecognized MIME type" || m[3] == "unrecognized format" {
				return nil
			}
			description.Reason = types.ImageErrorReferenceMIMEMismatch
			description.Params = &types.ImageErrorParams{ReferenceIndex: int(m[1][0] - '0'), Declared: imageDiagnosticFormat(m[2]), Detected: imageDiagnosticFormat(m[3])}
		} else {
			return nil
		}
	}
	if (hasParam && param != field) || (expectedPath != "" && resp.Request.URL.EscapedPath() != expectedPath) || !description.Valid() {
		return nil
	}
	return description
}

// applyImageGatewayResult reads Sub2API's terminal display and retry contract.
// The closed envelope cannot also report images, tasks or usage.
func applyImageGatewayResult(resp *http.Response, body []byte, apiErr *types.NewAPIError, streamEvent bool) {
	if !IsImageOutcomeGateway(resp) || len(body) > 64<<10 || !utf8.Valid(body) {
		return
	}
	var envelope map[string]any
	if common.UnmarshalStrict(body, &envelope) != nil {
		return
	}
	mediaType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if streamEvent != (mediaType == "text/event-stream") || streamEvent && resp.StatusCode != http.StatusOK {
		return
	}
	if len(envelope) != 1 && (len(envelope) != 2 || !streamEvent || envelope["type"] != "error") {
		return
	}
	detail, ok := envelope["error"].(map[string]any)
	if !ok {
		return
	}
	for key := range detail {
		switch key {
		case "code", "type", "message", "param", "metadata":
		default:
			return
		}
	}
	message, _ := detail["message"].(string)
	kind, _ := detail["type"].(string)
	code, _ := detail["code"].(string)
	if strings.TrimSpace(message) == "" || !imageDiagnosticIdentifier.MatchString(code) {
		return
	}
	switch kind {
	case "invalid_request_error", "server_error", "upstream_error":
	default:
		return
	}
	if _, ok := detail["param"].(string); !ok && detail["param"] != nil {
		return
	}
	if metadata, present := detail["metadata"]; present {
		meta, valid := metadata.(map[string]any)
		if !valid || len(meta) == 0 {
			return
		}
		for key, value := range meta {
			switch key {
			case "kkai_image_retry_status":
				if resp.StatusCode != http.StatusOK || value != "exhausted" {
					return
				}
			default:
				return
			}
		}
		if meta["kkai_image_retry_status"] == "exhausted" {
			types.ErrOptionWithSkipRetry()(apiErr)
		}
	}

	switch code {
	case types.ImageErrorLocalFileRequired:
		if (resp.StatusCode != http.StatusUnprocessableEntity && resp.StatusCode != http.StatusOK) ||
			kind != "invalid_request_error" || detail["param"] != "prompt" {
			return
		}
	case types.ImageErrorTextOnly, types.ImageErrorResultMissing, types.ImageErrorUpstreamQuotaExhausted:
		if (resp.StatusCode != http.StatusBadGateway && resp.StatusCode != http.StatusOK) ||
			kind != "server_error" || detail["param"] != nil {
			return
		}
	case types.ImageErrorOutcomeUnknown, types.ImageErrorRequestTimeout:
		if (resp.StatusCode != http.StatusBadGateway && resp.StatusCode != http.StatusOK) ||
			(kind != "server_error" && kind != "upstream_error") || detail["param"] != nil {
			return
		}
	default:
		return
	}
	apiErr.ImageDescription = &types.ImageErrorDescription{Reason: code}
}

func imageDiagnosticFormat(mime string) string {
	switch mime {
	case "image/png", "image/jpeg", "image/webp", "image/gif", "image/bmp", "image/tiff", "image/avif", "image/heif":
		return strings.TrimPrefix(mime, "image/")
	case "image/x-icon":
		return "ico"
	case "unrecognized format", "unrecognized MIME type":
		return ""
	default:
		return "invalid"
	}
}

func IsImageErrorRequest(c *gin.Context) bool {
	if c == nil || c.Request == nil || c.Request.URL == nil {
		return false
	}
	switch c.Request.URL.Path {
	case "/v1/images/edits", "/v1/images/generations", "/pg/images", "/pg/images/edits":
		return true
	}
	return false
}

// PublicImageError applies the same precedence to one relay attempt in the response,
// the attempt log and the worker. A nil description with a code uses the existing coarse cause.
func PublicImageError(c *gin.Context, err *types.NewAPIError, policyDetected bool) (*types.ImageErrorDescription, string) {
	if (!IsImageErrorRequest(c) && !IsImageChatRejection(c, err)) || err == nil || policyDetected || IsRequestCancelled(c, err) ||
		ShouldSkipRetryAfterKKAIPolicy(c) || err.GetErrorCode() == types.ErrorCodeSensitiveWordsDetected ||
		KKAILocalPolicyCode(string(err.GetErrorCode()), string(err.GetOriginalErrorCode())) != "" ||
		ClassifyKKAIUpstreamPolicyError(err).Detected {
		return nil, ""
	}
	// This category uses server-owned copy, even when the provider adds a support link or request ID.
	if IsDefinitiveImageContentPolicyRejection(err) {
		return nil, ImageExecutionFailureContentPolicy
	}
	if ImageSourcePayloadUnsafe(c, err) {
		return nil, ""
	}
	// Local validation, authorization and quote errors already carry the instruction
	// chosen at their source. A transport status alone is not provider evidence.
	if err.GetOriginalStatusCode() == 0 && err.GetErrorType() == types.ErrorTypeNewAPIError {
		return nil, ""
	}
	d := err.ImageDescription
	if d.Valid() && d.Reason == types.ImageErrorChatEndpointUnsupported && !IsImageChatRejection(c, err) {
		d = nil
	}
	if d.Valid() {
		if d.Params == nil || d.Params.ReferenceIndex == 0 {
			return d, ""
		}
		if count, known := c.Get(imageStudioReferenceCountContextKey); known {
			if actual, ok := count.(int); ok && d.Params.ReferenceIndex <= actual {
				return d, ""
			}
		} else if c.Request.MultipartForm == nil {
			return d, ""
		} else {
			files := c.Request.MultipartForm.File
			count := len(files["image"])
			if count == 0 {
				count = len(files["image[]"])
			}
			if count == 0 {
				for key, values := range files {
					if strings.HasPrefix(key, "image[") {
						count += len(values)
					}
				}
			}
			if d.Params.ReferenceIndex <= count {
				return d, ""
			}
		}
	}
	if code := ClassifyImageGenerationError(err); code != "" {
		return nil, code
	}
	return &types.ImageErrorDescription{Reason: types.ImageErrorUnknown}, ""
}

// ImageSourcePayloadUnsafe inspects the original values before ToOpenAIError masks
// addresses and before ImageStudioGatewayError removes provider metadata.
func ImageSourcePayloadUnsafe(c *gin.Context, err *types.NewAPIError) bool {
	raw, ok := err.RelayError.(types.OpenAIError)
	if !ok {
		raw = err.ToOpenAIError()
	}
	return PublicErrorPayloadUnsafe(c, raw.Message, raw.Param, string(raw.Metadata), string(err.ImageSourceMetadata))
}

func PublicImageErrorDescription(c *gin.Context, err *types.NewAPIError, policyDetected bool) *types.ImageErrorDescription {
	d, _ := PublicImageError(c, err, policyDetected)
	return d
}
