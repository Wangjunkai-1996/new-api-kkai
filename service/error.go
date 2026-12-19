package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	relaydto "github.com/QuantumNous/new-api/relaykit/dto"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/relaykit/types"
)

func MidjourneyErrorWrapper(code int, desc string) *dto.MidjourneyResponse {
	return &dto.MidjourneyResponse{
		Code:        code,
		Description: common.PublicErrorText(desc),
	}
}

func MidjourneyErrorWithStatusCodeWrapper(code int, desc string, statusCode int) *dto.MidjourneyResponseWithStatusCode {
	return &dto.MidjourneyResponseWithStatusCode{
		StatusCode: statusCode,
		Response:   *MidjourneyErrorWrapper(code, desc),
	}
}

//// OpenAIErrorWrapper wraps an error into an OpenAIErrorWithStatusCode
//func OpenAIErrorWrapper(err error, code string, statusCode int) *dto.OpenAIErrorWithStatusCode {
//	text := err.Error()
//	lowerText := strings.ToLower(text)
//	if !strings.HasPrefix(lowerText, "get file base64 from url") && !strings.HasPrefix(lowerText, "mime type is not supported") {
//		if strings.Contains(lowerText, "post") || strings.Contains(lowerText, "dial") || strings.Contains(lowerText, "http") {
//			common.SysLog(fmt.Sprintf("error: %s", text))
//			text = "请求上游地址失败"
//		}
//	}
//	openAIError := dto.OpenAIError{
//		Message: text,
//		Type:    "new_api_error",
//		Code:    code,
//	}
//	return &dto.OpenAIErrorWithStatusCode{
//		Error:      openAIError,
//		StatusCode: statusCode,
//	}
//}
//
//func OpenAIErrorWrapperLocal(err error, code string, statusCode int) *dto.OpenAIErrorWithStatusCode {
//	openaiErr := OpenAIErrorWrapper(err, code, statusCode)
//	openaiErr.LocalError = true
//	return openaiErr
//}

func ClaudeErrorWrapper(err error, code string, statusCode int) *relaydto.ClaudeErrorWithStatusCode {
	text := common.PublicError(err).Error()
	lowerText := strings.ToLower(text)
	if !strings.HasPrefix(lowerText, "get file base64 from url") {
		if strings.Contains(lowerText, "post") || strings.Contains(lowerText, "dial") || strings.Contains(lowerText, "http") {
			common.SysLog(common.LogText("error: %s", text))
			text = "request to the upstream address failed"
		}
	}
	claudeError := types.ClaudeError{
		Message: text,
		Type:    "new_api_error",
	}
	return &relaydto.ClaudeErrorWithStatusCode{
		Error:      claudeError,
		StatusCode: statusCode,
	}
}

func ClaudeErrorWrapperLocal(err error, code string, statusCode int) *relaydto.ClaudeErrorWithStatusCode {
	claudeErr := ClaudeErrorWrapper(err, code, statusCode)
	claudeErr.LocalError = true
	return claudeErr
}

func RelayErrorHandler(ctx context.Context, resp *http.Response, showBodyWhenFail bool) (newApiErr *types.NewAPIError) {
	image := resp.Request != nil && isImageOutcomeGatewayPath(resp.Request.URL)
	return relayErrorHandler(ctx, resp, showBodyWhenFail, image)
}

func ImageRelayErrorHandler(ctx context.Context, resp *http.Response) *types.NewAPIError {
	return relayErrorHandler(ctx, resp, false, true)
}

func relayErrorHandler(ctx context.Context, resp *http.Response, showBodyWhenFail, image bool) (newApiErr *types.NewAPIError) {
	defer func() {
		// A gateway that already exhausted this request's account/retry budget
		// owns its terminal failure. Re-entering it would reset that budget.
		// Preserve the original error and status; this says nothing about the
		// health or remaining capacity of the channel as a whole.
		retryStatus := resp.Header.Values("X-Sub2-Retry-Status")
		exhausted := resp.Header.Get("X-Sub2-Retry-Status") == "exhausted"
		if image {
			exhausted = IsImageOutcomeGateway(resp) && len(retryStatus) == 1 && retryStatus[0] == "exhausted"
		}
		if newApiErr != nil && resp.StatusCode >= 400 && resp.StatusCode <= 599 && exhausted {
			types.ErrOptionWithSkipRetry()(newApiErr)
		}
		if !IsUpstreamPoolExhausted(newApiErr) || newApiErr.ImageGatewayRateLimit {
			return
		}
		value := strings.TrimSpace(resp.Header.Get("Retry-After"))
		if seconds, err := strconv.ParseUint(value, 10, 31); err == nil {
			newApiErr.RetryAfter = strconv.FormatUint(seconds, 10)
		} else if retryAt, err := http.ParseTime(value); err == nil && retryAt.After(time.Now()) {
			newApiErr.RetryAfter = retryAt.UTC().Format(http.TimeFormat)
		}
	}()
	upstreamStatusOption := types.ErrOptionWithOriginalStatusCode(resp.StatusCode)
	newApiErr = types.InitOpenAIError(types.ErrorCodeBadResponseStatusCode, resp.StatusCode, upstreamStatusOption)

	responseBody, err := ReadRelayResponseBody(ctx, resp.Body)
	if err != nil {
		CloseResponseBodyGracefully(resp)
		if errors.Is(err, ErrImageStudioResponseTooLarge) {
			newApiErr = types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusBadGateway, upstreamStatusOption)
		}
		return
	}
	CloseResponseBodyGracefully(resp)
	var errResponse relaydto.GeneralErrorResponse
	responseBodyText := string(responseBody)
	responseBodyPreview := common.LocalLogPreview(responseBodyText)
	err = common.Unmarshal(responseBody, &errResponse)
	structuredError := kkaiOpenAIErrorFromGeneralError(errResponse)
	structuredAPIError := NewKKAIStructuredRelayErrorFromField(errResponse.Error)
	policyEvidence := ""
	if structuredAPIError != nil {
		policyEvidence = structuredAPIError.GetPolicyEvidence()
		localPolicyCode := KKAILocalPolicyCode(
			string(structuredAPIError.GetErrorCode()),
			string(structuredAPIError.GetOriginalErrorCode()),
		)
		if err == nil && (localPolicyCode != "" || policyEvidence != "") {
			return types.NewOpenAIError(
				structuredAPIError,
				structuredAPIError.GetErrorCode(),
				structuredAPIError.StatusCode,
				upstreamStatusOption,
				types.ErrOptionWithOriginalErrorCode(structuredAPIError.GetOriginalErrorCode()),
				types.ErrOptionWithPolicyEvidence(policyEvidence),
				types.ErrOptionWithSkipRetry(),
			)
		}
	}
	if policyEvidence == "" {
		policyEvidence = kkaiStructuredPolicyEvidence(structuredError)
	}
	if policyEvidence == "" {
		// Unstructured markers still suppress retries and raw-body exposure, but
		// remain ambiguous because they cannot authorize a user/token penalty.
		policyEvidence = kkaiPolicyMarkerEvidence(responseBodyText)
	}
	if localPolicyCode := KKAILocalPolicyCode(kkaiStructuredErrorCode(structuredError)); err == nil && localPolicyCode != "" {
		return types.NewOpenAIError(
			errors.New(string(localPolicyCode)),
			localPolicyCode,
			KKAILocalPolicyStatus(localPolicyCode),
			upstreamStatusOption,
			types.ErrOptionWithPolicyEvidence(string(localPolicyCode)),
			types.ErrOptionWithSkipRetry(),
		)
	}
	newApiErr.SetPolicyEvidence(policyEvidence)
	buildErrWithBody := func(message string) error {
		if message == "" {
			return fmt.Errorf("bad response status code %d, body: %s", resp.StatusCode, responseBodyText)
		}
		return fmt.Errorf("bad response status code %d, message: %s, body: %s", resp.StatusCode, message, responseBodyText)
	}

	if err != nil {
		if policyEvidence != "" {
			newApiErr.SetMessage(fmt.Sprintf("bad response status code %d", resp.StatusCode))
			return
		}
		_, _, imageExecution := ImageExecutionFenceFromContext(ctx)
		switch {
		case IsImageOutcomeGateway(resp) || (imageExecution && !showBodyWhenFail):
			logger.LogError(ctx, fmt.Sprintf("bad image response status code %d; response body omitted", resp.StatusCode))
		case showBodyWhenFail:
			newApiErr.Err = buildErrWithBody("")
			return
		default:
			logger.LogError(ctx, common.LogText("bad response status code %d, body: %s", resp.StatusCode, responseBodyPreview))
		}
		newApiErr.Err = fmt.Errorf("bad response status code %d", resp.StatusCode)
		return
	}

	if common.GetJsonType(errResponse.Error) == "object" {
		// General format error (OpenAI, Anthropic, Gemini, etc.)
		oaiError := errResponse.TryToOpenAIError()
		if oaiError != nil {
			if _, _, studio := ImageExecutionFenceFromContext(ctx); policyEvidence == "" && (studio || IsImageOutcomeGateway(resp)) {
				return ImageStudioGatewayError(ctx, resp, responseBody, *oaiError)
			}
			newApiErr = types.WithOpenAIError(
				*oaiError,
				resp.StatusCode,
				upstreamStatusOption,
				types.ErrOptionWithPolicyEvidence(policyEvidence),
			)
			if policyEvidence == "" && (oaiError.Message == imageModelChatRejection || newApiErr.GetOriginalErrorCode() == imageEndpointUnsupported) &&
				isGatewayImageChatRejection(resp, responseBody) {
				newApiErr.ImageDescription = &types.ImageErrorDescription{Reason: types.ImageErrorChatEndpointUnsupported}
			}
			if policyEvidence != "" {
				newApiErr.SetMessage(fmt.Sprintf("bad response status code %d", resp.StatusCode))
			} else if showBodyWhenFail {
				newApiErr.Err = buildErrWithBody(newApiErr.Error())
			}
			return
		}
	}
	newApiErr = types.NewOpenAIError(
		errors.New(errResponse.ToMessage()),
		types.ErrorCodeBadResponseStatusCode,
		resp.StatusCode,
		upstreamStatusOption,
		types.ErrOptionWithPolicyEvidence(policyEvidence),
	)
	if policyEvidence != "" {
		newApiErr.SetMessage(fmt.Sprintf("bad response status code %d", resp.StatusCode))
	} else if showBodyWhenFail {
		newApiErr.Err = buildErrWithBody(newApiErr.Error())
	}
	return
}

// IsUpstreamPoolExhausted recognizes the pool-level admission contract from a
// configured upstream. Ordinary rate limits and individual key failures do not
// authorize excluding an entire channel, even if their messages mention a pool.
func IsUpstreamPoolExhausted(apiErr *types.NewAPIError) bool {
	if apiErr == nil || apiErr.GetErrorType() != types.ErrorTypeOpenAIError {
		return false
	}
	providerError, ok := apiErr.RelayError.(types.OpenAIError)
	if !ok {
		return false
	}
	switch apiErr.GetOriginalErrorCode() {
	case "account_pool_exhausted":
		return apiErr.GetOriginalStatusCode() == http.StatusServiceUnavailable && providerError.Type == "api_error"
	case "egress_capacity_exhausted", "account_pool_rate_limited":
		return apiErr.GetOriginalStatusCode() == http.StatusTooManyRequests && providerError.Type == "rate_limit_error"
	default:
		return false
	}
}

func ResetStatusCode(newApiErr *types.NewAPIError, statusCodeMappingStr string) {
	if newApiErr == nil {
		return
	}
	if statusCodeMappingStr == "" || statusCodeMappingStr == "{}" {
		return
	}
	statusCodeMapping := make(map[string]any)
	err := common.Unmarshal([]byte(statusCodeMappingStr), &statusCodeMapping)
	if err != nil {
		return
	}
	if newApiErr.StatusCode == http.StatusOK {
		return
	}
	codeStr := strconv.Itoa(newApiErr.StatusCode)
	if value, ok := statusCodeMapping[codeStr]; ok {
		intCode, ok := parseStatusCodeMappingValue(value)
		if !ok {
			return
		}
		newApiErr.StatusCode = intCode
	}
}

func parseStatusCodeMappingValue(value any) (int, bool) {
	switch v := value.(type) {
	case string:
		if v == "" {
			return 0, false
		}
		statusCode, err := strconv.Atoi(v)
		if err != nil {
			return 0, false
		}
		return statusCode, true
	case float64:
		if v != math.Trunc(v) {
			return 0, false
		}
		return int(v), true
	case int:
		return v, true
	case json.Number:
		statusCode, err := strconv.Atoi(v.String())
		if err != nil {
			return 0, false
		}
		return statusCode, true
	default:
		return 0, false
	}
}

func TaskErrorWrapperLocal(err error, code string, statusCode int) *dto.TaskError {
	openaiErr := TaskErrorWrapper(err, code, statusCode)
	openaiErr.LocalError = true
	return openaiErr
}

func TaskErrorWrapper(err error, code string, statusCode int, upstreamURLs ...string) *dto.TaskError {
	text := common.PublicError(err).Error()
	lowerText := strings.ToLower(err.Error())
	if strings.Contains(lowerText, "post") || strings.Contains(lowerText, "dial") || strings.Contains(lowerText, "http") {
		common.SysLog(common.LogText("error: %s", common.MaskSensitiveInfo(err.Error(), upstreamURLs...)))
		//text = "请求上游地址失败"
		text = common.MaskSensitiveInfo(text, upstreamURLs...)
	}
	//避免暴露内部错误
	taskError := &dto.TaskError{
		Code:       code,
		Message:    text,
		StatusCode: statusCode,
		Error:      err,
	}

	return taskError
}

func TaskErrorWrapperUpstream(err error, code string, statusCode int) *dto.TaskError {
	taskErr := TaskErrorWrapper(err, code, statusCode)
	taskErr.UpstreamStatusCode = statusCode
	localPolicyCode := KKAILocalPolicyCode(code)
	var errResponse relaydto.GeneralErrorResponse
	if common.Unmarshal([]byte(err.Error()), &errResponse) == nil {
		structuredAPIError := NewKKAIStructuredRelayErrorFromField(errResponse.Error)
		upstreamCode := types.ErrorCode("")
		if structuredAPIError != nil {
			upstreamCode = structuredAPIError.GetOriginalErrorCode()
			taskErr.PolicyEvidence = structuredAPIError.GetPolicyEvidence()
		}
		taskErr.UpstreamErrorCode = string(upstreamCode)
		if localPolicyCode == "" {
			localPolicyCode = KKAILocalPolicyCode(string(upstreamCode))
		}
	}
	if taskErr.PolicyEvidence == "" {
		taskErr.PolicyEvidence = kkaiPolicyMarkerEvidence(err.Error())
	}
	if localPolicyCode != "" {
		taskErr.Code = string(localPolicyCode)
		taskErr.UpstreamErrorCode = string(localPolicyCode)
		taskErr.PolicyEvidence = string(localPolicyCode)
	}
	return taskErr
}

// TaskErrorFromAPIError 将 PreConsumeBilling 返回的 NewAPIError 转换为 TaskError。
func TaskErrorFromAPIError(apiErr *types.NewAPIError) *dto.TaskError {
	if apiErr == nil {
		return nil
	}
	return &dto.TaskError{
		Code:       string(apiErr.GetErrorCode()),
		Message:    common.PublicError(apiErr.Err).Error(),
		StatusCode: apiErr.StatusCode,
		LocalError: true,
		Error:      apiErr.Err,
	}
}
