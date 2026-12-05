package controller

import "github.com/QuantumNous/new-api/relaykit/types"

func kkaiIsPublicUpstreamError(apiErr *types.NewAPIError) bool {
	if apiErr == nil {
		return false
	}
	switch apiErr.GetErrorType() {
	case types.ErrorTypeOpenAIError, types.ErrorTypeClaudeError, types.ErrorTypeUpstreamError:
		return true
	}
	switch apiErr.GetErrorCode() {
	case types.ErrorCodeDoRequestFailed, types.ErrorCodeReadResponseBodyFailed,
		types.ErrorCodeBadResponseStatusCode, types.ErrorCodeBadResponse,
		types.ErrorCodeBadResponseBody, types.ErrorCodeEmptyResponse,
		types.ErrorCodeAwsInvokeError, types.ErrorCodePromptBlocked,
		types.ErrorCodeChannelAwsClientError, types.ErrorCodeChannelInvalidKey:
		return true
	}
	return false
}
