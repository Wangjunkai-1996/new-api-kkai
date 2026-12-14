package controller

import (
	"encoding/json"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

const (
	kkaiPublicUpstreamUnavailable = "服务暂时不可用，请稍后重试。"
	kkaiPublicUpstreamError       = "upstream error"
	kkaiUpstreamUnavailableCode   = "upstream_unavailable"
)

func kkaiPublicOpenAIError(c *gin.Context, apiErr *types.NewAPIError) (int, types.OpenAIError) {
	if apiErr == nil {
		return http.StatusInternalServerError, kkaiGenericUpstreamError()
	}
	if localCode := service.KKAILocalPolicyCode(string(apiErr.GetErrorCode()), string(apiErr.GetOriginalErrorCode())); localCode != "" {
		return kkaiPublicLocalPolicyOpenAIError(localCode)
	}
	classification := service.ClassifyKKAIUpstreamPolicyError(apiErr)
	causality := classification.Causality
	if causality == "" && c != nil {
		causality = c.GetString(service.KKAIPolicyCausalityContextKey)
	}
	if classification.Detected || service.ShouldSkipRetryAfterKKAIPolicy(c) {
		return kkaiPublicPolicyOpenAIError(c, causality)
	}
	if apiErr.GetErrorCode() == types.ErrorCodeSensitiveWordsDetected {
		return http.StatusBadRequest, types.OpenAIError{
			Message: service.KKAIPolicyMessageForKeyword(),
			Type:    string(types.ErrorTypeNewAPIError),
			Code:    types.ErrorCodePromptBlocked,
		}
	}

	status := apiErr.StatusCode
	if status == 0 {
		status = http.StatusInternalServerError
	}
	openAIError := apiErr.ToOpenAIError()
	imageDisplay := service.IsImageErrorRequest(c) || service.IsImageChatRejection(c, apiErr)
	var d *types.ImageErrorDescription
	var coarse string
	if imageDisplay {
		d, coarse = service.PublicImageError(c, apiErr, false)
	}
	if kkaiIsPublicUpstreamError(apiErr) && (service.PublicErrorPayloadUnsafe(c, openAIError.Message, openAIError.Param, string(openAIError.Metadata)) ||
		imageDisplay && service.ImageSourcePayloadUnsafe(c, apiErr)) {
		if coarse != service.ImageExecutionFailureContentPolicy || !service.IsDefinitiveImageContentPolicyRejection(apiErr) {
			return status, kkaiGenericUpstreamError()
		}
		openAIError = types.OpenAIError{Type: "invalid_request_error", Code: coarse}
	}
	openAIError.Message = service.ScrubPublicErrorText(c, openAIError.Message)
	openAIError.Param = service.ScrubPublicErrorText(c, openAIError.Param)
	if service.PublicErrorTextUnsafe(c, string(openAIError.Metadata)) {
		openAIError.Metadata = nil
	}
	if imageDisplay {
		// The reserved field is server-owned even if an untrusted upstream supplied it.
		var meta map[string]json.RawMessage
		if len(openAIError.Metadata) == 0 || common.UnmarshalStrict(openAIError.Metadata, &meta) == nil {
			forged := false
			for _, name := range []string{"image_error", "kkai_image_retry_status", "kkai_image_outcome", "kkai_image_reason"} {
				if _, exists := meta[name]; exists {
					forged = true
					delete(meta, name)
				}
			}
			if d != nil {
				if meta == nil {
					meta = make(map[string]json.RawMessage)
				}
				meta["image_error"], _ = common.Marshal(d)
			}
			if d != nil || forged {
				if len(meta) != 0 {
					openAIError.Metadata, _ = common.Marshal(meta)
				} else {
					openAIError.Metadata = nil
				}
			}
		} else if common.GetJsonType(openAIError.Metadata) == "object" {
			// Duplicate or malformed object keys cannot safely carry the reserved field.
			openAIError.Metadata = nil
		}
		var message string
		if d != nil {
			message = service.ImageErrorMessage(c, d)
			if capture, ok := c.Writer.(*imageRelayCaptureWriter); ok {
				capture.imageError = d
			}
		} else if coarse != "" && kkaiIsPublicUpstreamError(apiErr) {
			message = service.ImageCoarseErrorMessage(c, coarse)
			if coarse == "image_rate_limited" && apiErr.ImageGatewayRateLimit {
				message = i18n.T(c, i18n.MsgImageErrorRateLimitRejected)
			}
		}
		if message != "" {
			if id := c.GetString(common.RequestIdKey); id != "" {
				message = common.MessageWithRequestId(message, id)
			}
			openAIError.Message = message
		}
	}
	return status, openAIError
}

func kkaiPublicClaudeError(c *gin.Context, apiErr *types.NewAPIError) (int, types.ClaudeError) {
	status, openAIError := kkaiPublicOpenAIError(c, apiErr)
	return status, types.ClaudeError{
		Type:    publicErrorCode(openAIError),
		Message: openAIError.Message,
	}
}

func kkaiPublicTaskError(c *gin.Context, taskErr *dto.TaskError) *dto.TaskError {
	public, _ := kkaiPublicTaskErrorResult(c, taskErr)
	return public
}

// The flag identifies an ordinary error that the image bridge may explain.
// Early policy and redaction results are already final.
func kkaiPublicTaskErrorResult(c *gin.Context, taskErr *dto.TaskError) (*dto.TaskError, bool) {
	if taskErr == nil {
		return nil, false
	}
	publicErr := *taskErr
	if localCode := service.KKAILocalPolicyCode(taskErr.Code); localCode != "" {
		status, openAIError := kkaiPublicLocalPolicyOpenAIError(localCode)
		publicErr.StatusCode = status
		publicErr.Code = string(localCode)
		publicErr.Message = openAIError.Message
		publicErr.Data = nil
		publicErr.Error = nil
		return &publicErr, false
	}
	classification := service.ClassifyKKAITaskPolicyError(taskErr)
	causality := classification.Causality
	if causality == "" && c != nil {
		causality = c.GetString(service.KKAIPolicyCausalityContextKey)
	}
	if classification.Detected || service.ShouldSkipRetryAfterKKAIPolicy(c) {
		publicErr.Data = kkaiPolicyCaseData(c)
		publicErr.Error = nil
		if causality == service.KKAIPolicyCausalityClientToken {
			publicErr.StatusCode = http.StatusForbidden
			publicErr.Code = string(types.ErrorCodeRequestPolicyWarning)
			publicErr.Message = kkaiPublicCyberMessage(c)
			return &publicErr, false
		}
		publicErr.StatusCode = http.StatusServiceUnavailable
		publicErr.Code = kkaiUpstreamUnavailableCode
		publicErr.Message = kkaiPublicUpstreamUnavailable
		return &publicErr, false
	}
	if taskErr.Code == string(types.ErrorCodeSensitiveWordsDetected) {
		publicErr.StatusCode = http.StatusBadRequest
		publicErr.Code = string(types.ErrorCodePromptBlocked)
		publicErr.Message = service.KKAIPolicyMessageForKeyword()
		publicErr.Data = nil
		publicErr.Error = nil
		return &publicErr, false
	}

	if !taskErr.LocalError && service.PublicErrorPayloadUnsafe(c, taskErr.Message, taskErrorText(taskErr)) {
		publicErr.Code = string(types.ErrorTypeUpstreamError)
		publicErr.Message = kkaiPublicUpstreamError
		publicErr.Data = nil
		publicErr.Error = nil
		return &publicErr, false
	}
	if !taskErr.LocalError && service.PublicTaskErrorDataUnsafe(c, taskErr.Data) {
		publicErr.Data = nil
		if service.IsImageErrorRequest(c) {
			publicErr.Message = kkaiPublicUpstreamError
			publicErr.Error = nil
			return &publicErr, false
		}
	}
	publicErr.Message = service.ScrubPublicErrorText(c, publicErr.Message)
	publicErr.Error = nil
	return &publicErr, true
}

func kkaiPublicLocalPolicyOpenAIError(code types.ErrorCode) (int, types.OpenAIError) {
	status := service.KKAILocalPolicyStatus(code)
	return status, types.OpenAIError{
		Message: service.KKAIPolicyMessageForLocalCode(code),
		Type:    string(types.ErrorTypeNewAPIError),
		Code:    code,
	}
}

func kkaiPublicPolicyOpenAIError(c *gin.Context, causality string) (int, types.OpenAIError) {
	if causality == service.KKAIPolicyCausalityClientToken {
		return http.StatusForbidden, types.OpenAIError{
			Message:  kkaiPublicCyberMessage(c),
			Type:     string(types.ErrorTypeNewAPIError),
			Code:     types.ErrorCodeRequestPolicyWarning,
			Metadata: kkaiPolicyCaseMetadata(c),
		}
	}
	return http.StatusServiceUnavailable, types.OpenAIError{
		Message:  kkaiPublicUpstreamUnavailable,
		Type:     string(types.ErrorTypeUpstreamError),
		Code:     kkaiUpstreamUnavailableCode,
		Metadata: kkaiPolicyCaseMetadata(c),
	}
}

func kkaiPublicCyberMessage(c *gin.Context) string {
	if service.KKAIPolicyKeyCooldownApplied(c) {
		return service.KKAIPolicyMessageForCyber()
	}
	return service.KKAIPolicyMessageForCyberWithoutKey()
}

func kkaiGenericUpstreamError() types.OpenAIError {
	return types.OpenAIError{
		Message: kkaiPublicUpstreamError,
		Type:    string(types.ErrorTypeUpstreamError),
		Code:    types.ErrorTypeUpstreamError,
	}
}

func kkaiPolicyCaseMetadata(c *gin.Context) []byte {
	caseData := kkaiPolicyCaseData(c)
	if caseData == nil {
		return nil
	}
	data, _ := common.Marshal(caseData)
	return data
}

func kkaiPolicyCaseData(c *gin.Context) map[string]string {
	if c == nil || c.GetString(service.KKAIPolicyCaseContextKey) == "" {
		return nil
	}
	return map[string]string{"case_id": c.GetString(service.KKAIPolicyCaseContextKey)}
}

func publicErrorCode(openAIError types.OpenAIError) string {
	switch code := openAIError.Code.(type) {
	case string:
		if code != "" {
			return code
		}
	case types.ErrorCode:
		if code != "" {
			return string(code)
		}
	}
	return openAIError.Type
}

func taskErrorText(taskErr *dto.TaskError) string {
	if taskErr == nil || taskErr.Error == nil {
		return ""
	}
	return taskErr.Error.Error()
}
