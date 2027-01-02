package relay

import (
	"errors"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/types"
)

// Old writers used one opaque block for several incompatible outcomes.
// A legacy no-output receipt has its own explicit marker.
func isProtectedReceipt(value string) bool {
	return strings.HasPrefix(value, responsesPartial) || value == responsesRetryBlocked ||
		strings.HasPrefix(value, responsesRetryBlocked+":") && !strings.HasPrefix(value, responsesQuietBlock)
}

func (step *responsesRetryState) rejectPartial(value string) *types.NewAPIError {
	raw, partial := strings.CutPrefix(value, responsesPartial)
	if !partial {
		if step.tools {
			return unknownResponsesOutcome("result_sent")
		}
		if step.delivered != "" {
			return unknownResponsesOutcome("message")
		}
		return unknownResponsesOutcome("legacy")
	}
	// This reader understands the new receipt but never takes ownership
	// of a partially delivered generation, even when it carries a proof.
	_, rest, _ := strings.Cut(raw, ":")
	kind, _, _ := strings.Cut(rest, ":")
	return unknownResponsesOutcome(kind)
}
func unknownResponsesOutcome(kind string) *types.NewAPIError {
	msg := "上次连接中断，无法确认结果。请在原会话继续。"
	switch kind {
	case "legacy":
		msg = "上次连接中断，无法确认回复或工具是否已完成。请先核对原会话，再继续。"
	case "tool":
		msg = "工具调用期间连接中断。请先核对执行状态，再在原会话继续，避免重复操作。"
	case "result", "result_sent":
		msg = "已收到工具结果，后续回复中断。请在原会话根据已有结果继续。"
	case "message":
		msg = "已保留收到的回复，但缺少完成确认。请先查看已有内容，如有遗漏可在原会话继续。"
	}
	return types.NewErrorWithStatusCode(errors.New(msg), types.ErrorCode("responses_outcome_unknown"), http.StatusBadRequest, types.ErrOptionWithSkipRetry())
}
