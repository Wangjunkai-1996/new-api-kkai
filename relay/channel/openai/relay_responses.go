package openai

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/pkg/wsttft"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

	"github.com/MoeForge/moego/ojson"
	"github.com/gin-gonic/gin"
)

var (
	responsesStreamCredentialPattern = regexp.MustCompile(`(?i)\b(?:authorization|proxy-authorization|x-api-key|api[-_ ]?key|apikey|upstream[-_ ]?key|client[-_ ]?token|access[-_ ]?token|refresh[-_ ]?token|client[-_ ]?secret|secret[-_ ]?key)\b["']?\s*[:=]\s*["']?(?:bearer[ \t]+)?[^\s,;)}\]"']+`)
	responsesStreamBearerPattern     = regexp.MustCompile(`(?i)\bbearer[ \t]+[^\s,;)}\]]+`)
	responsesStreamSKPattern         = regexp.MustCompile(`(?i)\bsk-[a-z0-9][a-z0-9._~+/=-]*`)
)

const (
	responsesStreamDiagnosticMessageLimit = common.LocalLogContentLimit
	responsesStreamDiagnosticFieldLimit   = 256
)

func OaiResponsesHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	defer service.CloseResponseBodyGracefully(resp)

	// read response body
	var responsesResponse dto.OpenAIResponsesResponse
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeReadResponseBodyFailed, http.StatusInternalServerError)
	}
	err = common.Unmarshal(responseBody, &responsesResponse)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	if info.HasDurableBilling() {
		info.BillingHasReportedUsage = service.HasReportedResponsesUsage(ojson.GetBytes(responseBody, "usage"))
		if !info.BillingHasReportedUsage {
			responsesResponse.Usage = nil // An empty object is not explicit zero usage.
		}
	}
	if oaiError := responsesResponse.GetOpenAIError(); oaiError != nil {
		if info.HasDurableBilling() && responsesResponse.Usage != nil {
			info.BillingHasReportedUsage = true
			usage := &dto.Usage{}
			service.ApplyResponsesUsage(usage, responsesResponse.Usage)
			var tools responsesToolUsage
			tools.observeResponse(&responsesResponse)
			tools.commit(info, false)
			return usage, service.NewKKAIStructuredRelayError(oaiError)
		}
		return nil, service.NewKKAIStructuredRelayError(oaiError)
	}
	if responsesResponse.IncompleteDetails != nil &&
		strings.EqualFold(strings.TrimSpace(responsesResponse.IncompleteDetails.Reason), "content_filter") {
		var responseStatus string
		if err := common.Unmarshal(responsesResponse.Status, &responseStatus); err == nil &&
			strings.EqualFold(strings.TrimSpace(responseStatus), "incomplete") {
			info.PerformanceBusinessRejection = true
			common.SetContextKey(c, constant.ContextKeyAdminRejectReason, "openai_responses_incomplete_reason=content_filter")
		}
	}

	info.ObserveResponseModel(responsesResponse.Model)
	responseBody = rewriteSGLangResponsesCreatedAt(info, responseBody, "created_at", responsesResponse.CreatedAt)

	// 写入新的 response body
	service.IOCopyBytesGracefully(c, resp, responseBody)

	// compute usage
	usage := &dto.Usage{}
	if info.HasDurableBilling() && responsesResponse.Usage == nil && !info.PriceData.UsePrice && info.ImagePricingSnapshot == nil {
		info.BillingOutcomeUnknown = true
	}
	service.ApplyResponsesUsage(usage, responsesResponse.Usage)
	var toolUsage responsesToolUsage
	toolUsage.observeResponse(&responsesResponse)
	toolUsage.commit(info, true)
	info.ApplyVendorToolUsage(responseBody)
	return usage, nil
}

func OaiResponsesStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if resp == nil || resp.Body == nil {
		logger.LogError(c, common.LogText("invalid response or response body"))
		return nil, types.NewError(fmt.Errorf("invalid response"), types.ErrorCodeBadResponse)
	}

	defer service.CloseResponseBodyGracefully(resp)

	accumulator := service.NewResponsesUsageAccumulator(info)
	var reportedUsage dto.Usage
	// The accumulator observes tools before the terminal arrives. Keep those
	// provisional counts isolated until this upstream attempt succeeds.
	previousTools := info.ResponsesUsageInfo
	if previousTools != nil {
		copy := *previousTools
		copy.BuiltInTools = make(map[string]*relaycommon.BuildInToolInfo, len(previousTools.BuiltInTools))
		copy.ImageGenerationCalls = append([]relaycommon.ResponsesImageGenerationCall(nil), previousTools.ImageGenerationCalls...)
		for name, tool := range previousTools.BuiltInTools {
			if tool != nil {
				value := *tool
				copy.BuiltInTools[name] = &value
			}
		}
		info.ResponsesUsageInfo = &copy
	}
	committedTools := false
	defer func() {
		if !committedTools {
			info.ResponsesUsageInfo = previousTools
		}
	}()
	var streamErr *types.NewAPIError
	var toolUsage responsesToolUsage
	sawSuccessfulTerminal := false
	var downstreamWriteErr error
	boundary := &info.ResponsesBoundary
	write := func(kind, data string) error {
		return helper.ResponseChunkData(c, dto.ResponsesStreamResponse{Type: kind}, data)
	}
	resetResponsesStreamDiagnostics(c, resp.StatusCode)
	timing := common.ResponsesTimingFor(c)
	info.ResponsesEarlyFailure = false
	var createdID string

	helper.StreamScannerHandler(c, resp, info, func(data string, sr *helper.StreamResult) {
		count := common.GetContextKeyInt(c, constant.ContextKeyResponsesStreamEventCount) + 1
		common.SetContextKey(c, constant.ContextKeyResponsesStreamEventCount, count)

		// 检查当前数据是否包含 completed 状态和 usage 信息
		var streamResponse dto.ResponsesStreamResponse
		if err := common.UnmarshalJsonStr(data, &streamResponse); err != nil {
			createdID = ""
			markResponsesStreamFailure(c, "stream.decode_error", "", err.Error(), true)
			logger.LogError(c, common.LogText("failed to unmarshal stream response: %s", err.Error()))
			sr.Error(err)
			return
		}
		if info.ResponsesRetryGuard && (count == 1 || createdID != "") {
			createdID = responsesEarlyFailureID(createdID, count, &streamResponse, data)
		}
		if info.HasDurableBilling() && streamResponse.Response != nil && !service.HasReportedResponsesUsage(ojson.Get(data, "response.usage")) {
			streamResponse.Response.Usage = nil
		}
		accountingEvent := &streamResponse
		if info.HasDurableBilling() && streamResponse.Type == "response.error" && streamResponse.Response != nil && streamResponse.Response.Usage != nil {
			// HTTP treats response.error as terminal. Feed its validated usage
			// into the existing failed-response accounting path.
			failure := streamResponse
			failure.Type = "response.failed"
			accountingEvent = &failure
		}
		accumulator.Observe(accountingEvent, common.StringToByteSlice(data))
		if info.HasDurableBilling() && accumulator.HasReportedUsage() {
			toolUsage.observeResponse(streamResponse.Response)
		}
		if streamResponse.Response != nil {
			service.ApplyResponsesUsage(&reportedUsage, streamResponse.Response.Usage)
			original := data
			data = string(rewriteSGLangResponsesCreatedAt(info, []byte(data), "response.created_at", streamResponse.Response.CreatedAt))
			if info.ResponsesObserveOutput && info.ResponsesCompleted != nil && (streamResponse.Type == "response.completed" || streamResponse.Type == "response.done") {
				info.ResponsesOutputChanged = original != data && ojson.Get(original, "response.output").Raw != ojson.Get(data, "response.output").Raw
			}
		}
		// A token limit is a valid billed termination, not a provider failure.
		tokenLimited := false
		if streamResponse.Type == "response.incomplete" && streamResponse.Response != nil && streamResponse.Response.IncompleteDetails != nil {
			reason := strings.ToLower(strings.TrimSpace(streamResponse.Response.IncompleteDetails.Reason))
			tokenLimited = reason == "max_output_tokens" || reason == "max_tokens"
			if reason == "content_filter" {
				info.PerformanceBusinessRejection = true
				common.SetContextKey(c, constant.ContextKeyAdminRejectReason, "openai_responses_incomplete_reason=content_filter")
			}
		}
		if timing != nil && timing.FirstOutput.Load() == nil && wsttft.StartsOutput(streamResponse.Type, []byte(data)) {
			now := time.Now()
			timing.FirstOutput.CompareAndSwap(nil, &now)
		}
		if responsesStreamEventStartsSemanticOutput(&streamResponse, data) {
			common.SetContextKey(c, constant.ContextKeyResponsesStreamOutputStarted, true)
		}
		if !tokenLimited && (strings.HasPrefix(streamResponse.Type, "response.") || streamResponse.Type == "error") {
			switch streamResponse.Type {
			case "response.failed", "response.incomplete", "response.error", "response.cancelled", "response.canceled", "error":
				common.SetContextKey(c, constant.ContextKeyResponsesStreamFailedEventType, sanitizeResponsesStreamDiagnosticField(streamResponse.Type))
				if openAIError := responsesStreamOpenAIError(&streamResponse); openAIError != nil {
					common.SetContextKey(c, constant.ContextKeyResponsesStreamUpstreamErrorCode, sanitizeResponsesStreamDiagnosticField(responsesStreamErrorCode(openAIError)))
					common.SetContextKey(c, constant.ContextKeyResponsesStreamUpstreamErrorMessage, sanitizeResponsesStreamDiagnosticMessage(openAIError.Message))
				}
			}
		}
		if upstreamErr := responsesStreamError(&streamResponse); upstreamErr != nil {
			code := responsesStreamErrorCode(responsesStreamOpenAIError(&streamResponse))
			info.ResponsesEarlyFailure = createdID != "" && (streamResponse.Type == "response.failed" || streamResponse.Type == "error") &&
				code == "server_error" && upstreamErr.StatusCode >= 500 && upstreamErr.GetPolicyEvidence() == "" &&
				downstreamWriteErr == nil && !accumulator.HasMeasuredUsage() && !accumulator.HasReportedUsage()
			markResponsesStreamFailure(c, streamResponse.Type, code, upstreamErr.Error(), true)
			streamErr = upstreamErr
			sr.Stop(upstreamErr)
			return
		}
		switch streamResponse.Type {
		case "response.completed", "response.done":
			sawSuccessfulTerminal = streamResponse.Response != nil && info.StreamStatus.ResponseOutcome() == string(relaycommon.ResponseOutcomeCompleted)
		case "response.failed", "response.incomplete", "response.error", "response.cancelled", "response.canceled", "error":
			if tokenLimited {
				sawSuccessfulTerminal = true
				break
			}
			message := fmt.Sprintf("responses stream ended with %s", streamResponse.Type)
			if streamResponse.Response != nil && streamResponse.Response.IncompleteDetails != nil {
				if reason := strings.TrimSpace(streamResponse.Response.IncompleteDetails.Reason); reason != "" {
					message += fmt.Sprintf(" (reason=%s)", reason)
				}
			}
			markResponsesStreamFailure(c, streamResponse.Type, responsesStreamErrorCode(responsesStreamOpenAIError(&streamResponse)), message, true)
			streamErr = types.NewOpenAIError(
				errors.New(message),
				types.ErrorCodeBadResponse,
				http.StatusBadGateway,
				types.ErrOptionWithSkipRetry(),
			)
			sr.Stop(streamErr)
		}
		if streamErr == nil {
			toolUsage.observeEvent(&streamResponse)
			if downstreamWriteErr == nil {
				boundary.Observe(streamResponse.Type, data)
				if err := write(streamResponse.Type, data); err != nil {
					info.ResponsesWrite = "failed"
					// Preserve the bounded upstream drain after a downstream write
					// fails so disconnecting cannot conceal a later policy error.
					downstreamWriteErr = err
					sr.Error(err)
				} else if sawSuccessfulTerminal {
					info.ResponsesWrite = "accepted"
				} else {
					info.ResponsesWrite = "partial"
				}
			}
			if sawSuccessfulTerminal {
				if info.ResponsesCompleted != nil && (streamResponse.Type == "response.completed" || streamResponse.Type == "response.done") {
					// The owner publishes recovery data only after settlement.
					info.ResponsesCompleted(common.StringToByteSlice(data))
				}
				if downstreamWriteErr != nil {
					sr.Stop(downstreamWriteErr)
				} else {
					sr.Done()
				}
			}
		}
	})
	common.SetContextKey(c, constant.ContextKeyResponseStreamStatus, info.StreamStatus)
	info.StreamStatus.RequireTerminal()
	if streamErr != nil {
		if info.HasDurableBilling() && accumulator.HasReportedUsage() {
			usage := accumulator.Finish()
			toolUsage.commit(info, false)
			committedTools = true
			return usage, streamErr
		}
		return nil, streamErr
	}
	usage := accumulator.Finish()
	if !sawSuccessfulTerminal {
		endReason := relaycommon.StreamEndReasonNone
		var endErr error
		if info.StreamStatus != nil {
			endReason = info.StreamStatus.EndReason
			endErr = info.StreamStatus.EndError
		}
		clientCancelled := endReason == relaycommon.StreamEndReasonClientGone || errors.Is(c.Request.Context().Err(), context.Canceled)
		interrupted := clientCancelled || endReason == relaycommon.StreamEndReasonTimeout
		measuredUsage := usage.CompletionTokens > 0 || reportedUsage.TotalTokens > 0 || reportedUsage.PromptTokens > 0
		// Only measurable output from an explicit timeout or client cancellation
		// settles partially. EOF and upstream failures retain the failure boundary.
		if !interrupted || !measuredUsage {
			message := fmt.Sprintf(
				"responses stream ended without a successful terminal event (reason=%s, received=%d)",
				endReason,
				info.ReceivedResponseCount,
			)
			if endErr != nil {
				message += fmt.Sprintf(": %v", endErr)
			}
			markResponsesStreamFailure(c, "stream.no_successful_terminal", "", message, true)
			streamErr = types.NewOpenAIError(
				errors.New(message),
				types.ErrorCodeBadResponse,
				http.StatusBadGateway,
				types.ErrOptionWithSkipRetry(),
			)
			if info.StreamStatus != nil {
				info.StreamStatus.RecordError(streamErr.Error())
			}
			return nil, streamErr
		}
	}

	if (usage.CompletionTokens != 0 && reportedUsage.CompletionTokens == 0) ||
		(usage.PromptTokens != 0 && reportedUsage.PromptTokens == 0) {
		common.SetContextKey(c, constant.ContextKeyLocalCountTokens, true)
	}
	toolUsage.commit(info, sawSuccessfulTerminal)
	committedTools = true
	return usage, nil
}

// Only creation, empty progress for the same response, and an explicit
// failure may authorize retry. Once lost, eligibility cannot be regained.
func responsesEarlyFailureID(id string, count int, event *dto.ResponsesStreamResponse, data string) string {
	r := event.Response
	if count == 1 && event.Type == "response.created" && r != nil {
		id = r.ID
	} else if event.Type != "response.in_progress" && event.Type != "response.failed" && event.Type != "error" {
		return ""
	}
	if strings.TrimSpace(id) == "" {
		return ""
	}
	// Reject unfamiliar payloads, including output or usage on the envelope.
	valid := true
	ojson.Parse(data).ForEach(func(key, value ojson.Result) bool {
		switch key.Str {
		case "type", "sequence_number":
		case "response":
			valid = !value.Get("output_text").Exists() && !value.Get("call_id").Exists() && !value.Get("delta").Exists()
		case "response_id":
			valid = value.Str == id
		case "error", "code", "message", "param":
			valid = event.Type == "error"
		default:
			valid = false
		}
		return valid
	})
	if !valid {
		return ""
	}
	if event.Type == "error" && r == nil {
		return id
	}
	if r == nil || r.ID != id || r.Usage != nil || r.Output == nil || len(r.Output) != 0 || r.IncompleteDetails != nil {
		return ""
	}
	if event.Type == "response.failed" && string(r.Status) == `"failed"` {
		return id
	}
	if (event.Type == "response.created" || event.Type == "response.in_progress") && r.Error == nil && string(r.Status) == `"in_progress"` {
		return id
	}
	return ""
}

func rewriteSGLangResponsesCreatedAt(info *relaycommon.RelayInfo, payload []byte, path string, createdAt dto.IntValue) []byte {
	if info.GetChannelType() != constant.ChannelTypeSGLang || !ojson.GetBytes(payload, path).Exists() {
		return payload
	}
	patched, err := ojson.SetBytes(payload, path, int(createdAt))
	if err != nil {
		return payload
	}
	return patched
}

// responsesStreamEventStartsSemanticOutput uses the original event JSON rather
// than the narrow DTO. Responses has several output-bearing fields that are not
// represented by ResponsesStreamResponse (for example arguments, input,
// encrypted_content, and partial_image_b64). The detector is deliberately
// conservative: an unknown non-preamble event is treated as output so a later
// failure cannot accidentally be replayed after bytes that may be meaningful.
func responsesStreamEventStartsSemanticOutput(response *dto.ResponsesStreamResponse, rawData string) bool {
	if response == nil {
		return false
	}
	rawData = strings.TrimSpace(rawData)
	if rawData == "" || rawData == "[DONE]" || !ojson.Valid(rawData) {
		return false
	}
	eventType := strings.TrimSpace(response.Type)
	if eventType == "" {
		eventType = strings.TrimSpace(ojson.Get(rawData, "type").String())
	}
	if eventType == "" {
		return false
	}

	switch eventType {
	case "response.created", "response.in_progress":
		return false
	case "response.failed", "response.incomplete", "response.error", "response.cancelled", "response.canceled", "error":
		// Error frames are terminal control messages. They must not turn a
		// pre-output failure into an apparent semantic response.
		return false
	case "response.output_item.added":
		return responsesStreamAddedItemStartsOutput(ojson.Get(rawData, "item"))
	case "response.reasoning_summary_part.added":
		return responsesStreamAddedPartStartsOutput(ojson.Get(rawData, "part"), true)
	case "response.content_part.added":
		return responsesStreamAddedPartStartsOutput(ojson.Get(rawData, "part"), false)
	case "response.output_item.done", "response.content_part.done":
		// A done event can carry the complete item/part even when no delta was
		// emitted. Keep the replay guard conservative for this boundary.
		return true
	case "response.output_text.delta", "response.reasoning_summary_text.delta", "response.reasoning_text.delta", "response.function_call_arguments.delta", "response.audio_transcript.delta", "response.audio.delta", "response.custom_tool_call_input.delta", "response.refusal.delta":
		return responsesStreamHasNonEmptyString(rawData, "delta")
	case "response.output_text.done", "response.reasoning_summary_text.done", "response.reasoning_text.done", "response.audio_transcript.done":
		return responsesStreamHasNonEmptyString(rawData, "text")
	case "response.function_call_arguments.done":
		return responsesStreamHasNonEmptyString(rawData, "arguments")
	case "response.custom_tool_call_input.done":
		return responsesStreamHasNonEmptyString(rawData, "input")
	case "response.image_generation_call.partial_image":
		return responsesStreamHasNonEmptyString(rawData, "partial_image_b64")
	case "response.reasoning_summary_part.done":
		return responsesStreamPartHasText(ojson.Get(rawData, "part"))
	case "response.completed", "response.done":
		for _, item := range ojson.Get(rawData, "response.output").Array() {
			if responsesStreamItemHasOutput(item) {
				return true
			}
		}
		return false
	default:
		// Preserve the same safety direction as Sub2API's stream guard for
		// future Responses event types.
		return true
	}
}

func responsesStreamHasNonEmptyString(rawData, path string) bool {
	value := ojson.Get(rawData, path)
	return value.Exists() && value.String() != ""
}

func responsesStreamPartHasText(part ojson.Result) bool {
	if !part.Exists() || !part.IsObject() {
		return false
	}
	return part.Get("text").String() != "" ||
		part.Get("transcript").String() != "" ||
		part.Get("refusal").String() != ""
}

func responsesStreamAddedPartStartsOutput(part ojson.Result, reasoning bool) bool {
	if !part.Exists() || !part.IsObject() {
		return true
	}
	partType := strings.TrimSpace(part.Get("type").String())
	if reasoning && partType != "summary_text" {
		return true
	}
	switch partType {
	case "output_text":
		return part.Get("text").String() != ""
	case "refusal":
		return part.Get("refusal").String() != ""
	case "summary_text":
		return part.Get("text").String() != ""
	default:
		return true
	}
}

func responsesStreamAddedItemStartsOutput(item ojson.Result) bool {
	if !item.Exists() || !item.IsObject() {
		return true
	}
	switch strings.TrimSpace(item.Get("type").String()) {
	case "reasoning":
		if item.Get("encrypted_content").String() != "" {
			return true
		}
		summary := item.Get("summary")
		if !summary.IsArray() {
			return false
		}
		for _, part := range summary.Array() {
			if strings.TrimSpace(part.Get("type").String()) != "summary_text" ||
				part.Get("text").String() != "" {
				return true
			}
		}
		return false
	case "message":
		content := item.Get("content")
		if !content.IsArray() {
			return false
		}
		for _, part := range content.Array() {
			switch strings.TrimSpace(part.Get("type").String()) {
			case "output_text":
				if part.Get("text").String() != "" {
					return true
				}
			case "refusal":
				if part.Get("refusal").String() != "" {
					return true
				}
			default:
				return true
			}
		}
		return false
	case "function_call":
		return item.Get("arguments").String() != ""
	case "custom_tool_call":
		return item.Get("input").String() != ""
	case "compaction":
		return item.Get("encrypted_content").String() != ""
	default:
		return true
	}
}

func responsesStreamItemHasOutput(item ojson.Result) bool {
	if !item.Exists() || !item.IsObject() {
		return false
	}
	for _, path := range []string{"arguments", "input", "result", "encrypted_content"} {
		if item.Get(path).String() != "" {
			return true
		}
	}
	for _, path := range []string{"content", "summary"} {
		for _, part := range item.Get(path).Array() {
			if responsesStreamPartHasText(part) {
				return true
			}
		}
	}
	return false
}

func resetResponsesStreamDiagnostics(c *gin.Context, upstreamStatusCode int) {
	if c == nil {
		return
	}
	common.SetContextKey(c, constant.ContextKeyResponsesStreamFailedEventType, "")
	common.SetContextKey(c, constant.ContextKeyResponsesStreamUpstreamErrorCode, "")
	common.SetContextKey(c, constant.ContextKeyResponsesStreamUpstreamErrorMessage, "")
	common.SetContextKey(c, constant.ContextKeyResponsesStreamOutputStarted, false)
	common.SetContextKey(c, constant.ContextKeyResponsesStreamEventCount, 0)
	common.SetContextKey(c, constant.ContextKeyResponsesStreamUpstreamStatusCode, upstreamStatusCode)
	common.SetContextKey(c, constant.ContextKeyResponsesStreamTerminalError, false)
	common.SetContextKey(c, constant.ContextKeyResponsesStreamRetryAllowed, false)
}

func markResponsesStreamFailure(c *gin.Context, eventType, code, message string, terminal bool) {
	if c == nil {
		return
	}
	if eventType = sanitizeResponsesStreamDiagnosticField(eventType); eventType != "" {
		common.SetContextKey(c, constant.ContextKeyResponsesStreamFailedEventType, eventType)
	}
	if code = sanitizeResponsesStreamDiagnosticField(code); code != "" && code != "<nil>" {
		common.SetContextKey(c, constant.ContextKeyResponsesStreamUpstreamErrorCode, code)
	}
	if message = sanitizeResponsesStreamDiagnosticMessage(message); message != "" {
		common.SetContextKey(c, constant.ContextKeyResponsesStreamUpstreamErrorMessage, message)
	}
	common.SetContextKey(c, constant.ContextKeyResponsesStreamTerminalError, terminal)
	// Responses terminal errors are intentionally marked SkipRetry by the
	// existing relay contract; keep this diagnostic explicit for operators.
	common.SetContextKey(c, constant.ContextKeyResponsesStreamRetryAllowed, false)
}

func responsesStreamErrorCode(openAIError *types.OpenAIError) string {
	if openAIError == nil || openAIError.Code == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(openAIError.Code))
}

func sanitizeResponsesStreamDiagnosticField(value string) string {
	value = maskResponsesStreamCredentials(strings.TrimSpace(value))
	return truncateResponsesStreamDiagnostic(value, responsesStreamDiagnosticFieldLimit)
}

func sanitizeResponsesStreamDiagnosticMessage(value string) string {
	value = common.MaskSensitiveInfo(strings.TrimSpace(value))
	value = maskResponsesStreamCredentials(value)
	return truncateResponsesStreamDiagnostic(value, responsesStreamDiagnosticMessageLimit)
}

func maskResponsesStreamCredentials(value string) string {
	if value == "" {
		return value
	}
	value = responsesStreamCredentialPattern.ReplaceAllString(value, "[redacted]")
	value = responsesStreamBearerPattern.ReplaceAllString(value, "[redacted]")
	value = responsesStreamSKPattern.ReplaceAllString(value, "[redacted]")
	return value
}

func truncateResponsesStreamDiagnostic(value string, limit int) string {
	if value == "" {
		return ""
	}
	if limit <= 0 {
		return ""
	}
	if len(value) <= limit {
		return value
	}
	const truncatedSuffix = "... [truncated]"
	if len(truncatedSuffix) >= limit {
		return value[:limit]
	}
	prefixLimit := limit - len(truncatedSuffix)
	for prefixLimit > 0 && !utf8.RuneStart(value[prefixLimit]) {
		prefixLimit--
	}
	return value[:prefixLimit] + truncatedSuffix
}
