package relay

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/redis/go-redis/v9"
	"github.com/samber/hot"
)

// Only the gateway that claimed this step can publish a receipt. No prompt,
// assistant text, API key or client-provided identifier is stored in Redis.
const wsTakeoverTTL = 2 * time.Minute
const wsClaimTTL = 30 * time.Minute
const wsRetryBlocked = "blocked"

// Legacy blocked:<id> conflates lost text, delivered tools and ordinary
// retries. Only the writer can distinguish a fresh generation from a stop.
const wsFresh = "regenerate-v1:"
const wsPartial = "partial-v1:"
const wsRetryStopped = "stopped"
const wsRetryPending = "pending:"
const wsReasoningReceipt = "reasoning-v1:"
const wsSequenceReceipt = "sequence-v1:"
const wsToolReceipt = "tool-batch-v1:"

// Bound the work done to validate a rebuilt output. Store a single digest,
// never the individual messages or their count in shared storage.
const wsMaxReceiptItems = 16

// Only v2 writers checked both the original request and channel overrides.
const wsInterrupted = "interrupted-v2:"

// An accepted request may already have performed a hosted search before
// its socket disappeared. Omit optional search on exact recoveries.
const wsCreatedOnly = "created:"

// Older readers must never authorize a delta using only its suffix.
const wsDeltaProof = "history-v2:"

// Retain only completed, client-visible text for at most the lifetime
// of its deduplication record. Bound the in-process cache to 512 items
// of at most 32 KiB each. Never put text in shared storage.
var recentResponseText = hot.NewHotCache[string, []byte](hot.LRU, 512).
	WithTTL(wsClaimTTL).WithJanitor().Build()

type wsRetryStep struct {
	partial string

	first503                               *first503Attempt
	namedStream                            bool
	obs                                    responsesObservation
	replayBlocked, regenerate              bool
	tools, stopped, uncertain              bool
	attempt, receipt, reason               string
	timing                                 *common.ResponsesTiming
	observation                            *responsesWSObservation
	ws                                     bool
	historyDigest                          string
	refusalGroups                          [3]string
	localPublished, recoveryStarted        time.Time
	httpStream, compactSummary             bool
	receiptAge, leaseExtension             time.Duration
	ingressTime                            time.Duration
	codex, interrupted, createdOnly        bool
	tailCount                              int
	prefix                                 wsOutputPrefix
	recoveryClaim                          string
	finalText, replay                      []byte
	key, owner, options, delivered, parent string
	httpReceipt                            string
	input                                  []any
	redis                                  *redis.Client
	stopRenewal                            func()
}

type wsReceipt struct {
	ToolBatch bool `json:",omitempty"`
	ID        string
	Options   string
	Output    string
	wsOutputPrefix
	Parent       string
	History      string `json:",omitempty"`
	InputHash    string
	InputCount   int
	InputTokens  int
	OutputTokens int
	TotalTokens  int
}

// Closed schema for acknowledging text only. Annotations, additional
// content and unknown extensions cannot be restored by an empty terminal.
type wsRetryItem struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Role    string `json:"role"`
	Status  string `json:"status"`
	Phase   string `json:"phase"`
	Content []struct {
		Type        string              `json:"type"`
		Text        string              `json:"text"`
		Annotations []common.RawMessage `json:"annotations"`
		Logprobs    []common.RawMessage `json:"logprobs"`
	} `json:"content"`
}

func (item wsRetryItem) textDigest() string {
	if (item.Status != "" && item.Status != "completed") || (item.Phase != "" && item.Phase != "final_answer") {
		return ""
	}
	if item.Type != "message" || item.Role != "assistant" || len(item.Content) == 0 || len(item.Content) > wsMaxReceiptItems {
		return ""
	}
	var parts []string
	for _, part := range item.Content {
		if part.Type != "output_text" || part.Text == "" || len(part.Annotations) != 0 || len(part.Logprobs) != 0 {
			return ""
		}
		parts = append(parts, part.Text)
	}
	if len(parts) == 1 {
		return common.GenerateHMAC("ws-output:" + parts[0])
	}
	data, err := common.Marshal(parts)
	if err != nil {
		return ""
	}
	return common.GenerateHMAC("ws-output-parts:" + string(data))
}

// A matching batch proves the client already has every call. Store only a
// digest and acknowledge only the terminal, never cache or replay tool items.
// Codex may omit the provider's item ID and completed status in history.
func deliveredToolBatch(items []any) (string, wsOutputPrefix) {
	end := len(items)
	seen := make(map[string]bool)
	var calls [][]string
	for end > 0 {
		item, _ := items[end-1].(map[string]any)
		kind, _ := item["type"].(string)
		arg := "arguments"
		if kind == "custom_tool_call" {
			arg = "input"
		} else if kind != "function_call" {
			break
		}
		id, _ := item["call_id"].(string)
		name, _ := item["name"].(string)
		value, ok := item[arg].(string)
		if !ok || value == "" || id == "" || seen[id] || name == "" {
			return "", wsOutputPrefix{}
		}
		for field, raw := range item {
			switch field {
			case "type", "call_id", "name", arg:
			case "id", "namespace":
				if _, ok := raw.(string); raw != nil && !ok {
					return "", wsOutputPrefix{}
				}
			case "status":
				if raw != nil && raw != "completed" {
					return "", wsOutputPrefix{}
				}
			default:
				return "", wsOutputPrefix{}
			}
		}
		seen[id] = true
		namespace, _ := item["namespace"].(string)
		calls = append(calls, []string{kind, id, namespace, name, value})
		end--
	}
	if len(calls) == 0 {
		return "", wsOutputPrefix{}
	}
	prefix, ok := responsesOutputPrefix(items[:end])
	data, err := common.Marshal(calls)
	if err != nil || !ok {
		return "", wsOutputPrefix{}
	}
	return common.GenerateHMAC("ws-tool-batch:" + string(data)), prefix
}

// Codex omits the item ID and can insert nulls for these optional fields
// when rebuilding history. Never discard an opaque value or a tool item.
func reasoningDigest(item map[string]any) string {
	if item["type"] != "reasoning" {
		return ""
	}
	normalized := make(map[string]any, len(item))
	for k, v := range item {
		switch k {
		case "id":
			continue
		case "content", "encrypted_content":
			if v == nil {
				continue
			}
		case "status":
			if v != "completed" {
				return ""
			}
			// Codex drops the completed marker when rebuilding this item.
			continue
		case "type", "summary":
		default:
			return ""
		}
		normalized[k] = v
	}
	data, err := common.Marshal(normalized)
	if err != nil {
		return ""
	}
	return common.GenerateHMAC("responses-reasoning:" + string(data))
}

// Preserve the old wire format for plain text and a single reasoning item.
// New ordered receipts have a distinct wire prefix so old slots fail closed.
type wsOutputPrefix struct {
	Reasoning string `json:",omitempty"`
	Sequence  string `json:",omitempty"`
}

func (r wsReceipt) receiptMarker() string {
	if r.ToolBatch {
		return wsToolReceipt
	}
	if r.Sequence != "" {
		return wsSequenceReceipt
	}
	if r.Reasoning != "" {
		return wsReasoningReceipt
	}
	return ""
}

// Only complete commentary and verified reasoning may precede a final text.
// Use the same normalization on provider output and Codex's rebuilt history.
func responsesOutputPrefix(items []any) (wsOutputPrefix, bool) {
	if len(items) == 0 {
		return wsOutputPrefix{}, true
	}
	if len(items) >= wsMaxReceiptItems {
		return wsOutputPrefix{}, false
	}
	var ordered strings.Builder
	for _, raw := range items {
		item, _ := raw.(map[string]any)
		switch item["type"] {
		case "reasoning":
			if !common.GetEnvOrDefaultBool("KKAI_RESPONSES_REASONING_RECEIPTS", true) {
				return wsOutputPrefix{}, false
			}
			digest := reasoningDigest(item)
			if digest == "" {
				return wsOutputPrefix{}, false
			}
			if len(items) == 1 {
				return wsOutputPrefix{Reasoning: digest}, true
			}
			ordered.WriteString("r" + digest)
		case "message":
			if item["phase"] != "commentary" {
				return wsOutputPrefix{}, false
			}
			data, err := common.Marshal(item)
			var msg wsRetryItem
			if err != nil || common.UnmarshalStrict(data, &msg) != nil || msg.Phase != "commentary" {
				return wsOutputPrefix{}, false
			}
			msg.Phase = ""
			digest := msg.textDigest()
			if digest == "" {
				return wsOutputPrefix{}, false
			}
			ordered.WriteString("c" + digest)
		default:
			return wsOutputPrefix{}, false
		}
	}
	return wsOutputPrefix{Sequence: common.GenerateHMAC("ws-sequence:" + ordered.String())}, true
}

// Parallel results can arrive in a different order on HTTP fallback. Only
// canonicalize the contiguous batch for admission, never the wire or receipt.
func retryBatchIdentity(input []any) []any {
	if len(input) < 2 {
		return input
	}
	seen := make(map[string]bool)
	for _, raw := range input {
		item, _ := raw.(map[string]any)
		if item["type"] != "function_call_output" && item["type"] != "custom_tool_call_output" {
			break
		}
		id, _ := item["call_id"].(string)
		if id == "" || seen[id] || item["output"] == nil {
			return input
		}
		seen[id] = true
	}
	if len(seen) < 2 {
		return input
	}
	ordered := slices.Clone(input)
	slices.SortFunc(ordered[:len(seen)], func(a, b any) int {
		return strings.Compare(a.(map[string]any)["call_id"].(string), b.(map[string]any)["call_id"].(string))
	})
	return ordered
}

// A reconnect may replace previous_response_id and a delta with the full
// history, including the already delivered answer. Identify the last input
// step, not the entire turn. Each tool result carries its own call ID.
func responsesRetryStep(c *gin.Context, create responsesWSCreateRequest) *wsRetryStep {
	if bytes.Equal(bytes.TrimSpace(create.Generate), []byte("false")) {
		return nil
	}
	user, token := c.GetInt("id"), c.GetInt("token_id")
	if user <= 0 || token <= 0 {
		return nil
	}
	req := create.Request
	if len(req.ClientMetadata) == 0 && create.EventID == "" {
		return nil
	}
	var meta responsesTurn
	var fields map[string]any
	if common.DecodeJsonNumbers(bytes.NewReader(create.Body), &fields) != nil {
		return nil
	}
	var delivered string
	var prefix wsOutputPrefix
	var tailCount int
	var codex, tools bool
	var items []any
	var identity []string
	if common.Unmarshal(req.ClientMetadata, &meta) == nil && meta.Session != "" && meta.Thread != "" && meta.Turn != "" {
		codex = true
		var input any
		if common.DecodeJsonNumbers(bytes.NewReader(req.Input), &input) != nil {
			return nil
		}
		items, _ = input.([]any)
		if len(items) == 0 {
			items = []any{input}
		}
		// Codex may append already delivered output when rebuilding a chain.
		// Keep the original step identity even for an unsupported or partial tail.
		end := len(items)
		for end > 1 {
			last, _ := items[end-1].(map[string]any)
			kind, _ := last["type"].(string)
			if last["role"] != "assistant" && kind != "reasoning" && !strings.HasSuffix(kind, "_call") {
				break
			}
			end--
		}
		tail := items[end:]
		tailCount = len(tail)
		if tailCount > 0 && tailCount <= wsMaxReceiptItems {
			last, _ := tail[tailCount-1].(map[string]any)
			var answer wsRetryItem
			if last["type"] == "message" && last["phase"] != "commentary" {
				data, _ := common.Marshal(last)
				if common.UnmarshalStrict(data, &answer) == nil {
					delivered = answer.textDigest()
				}
				if delivered != "" {
					tail = tail[:tailCount-1]
				}
			}
			if last["type"] == "function_call" || last["type"] == "custom_tool_call" {
				delivered, prefix = deliveredToolBatch(tail)
			} else {
				var valid bool
				prefix, valid = responsesOutputPrefix(tail)
				if !valid || (prefix.Sequence != "" && delivered != "" && answer.Phase != "final_answer") {
					delivered, prefix = "", wsOutputPrefix{}
				}
			}
		}
		items = items[:end]
		// Keep every result of a parallel tool batch, including the call IDs.
		// A shared trailing developer instruction does not identify a step.
		start := end - 1
		foundNewInput := false
		for i := end - 1; i >= 0; i-- {
			item, _ := items[i].(map[string]any)
			kind, _ := item["type"].(string)
			if item["role"] == "assistant" || kind == "reasoning" || strings.HasSuffix(kind, "_call") {
				break
			}
			if item["role"] == "user" && !foundNewInput {
				start = i
				foundNewInput = true
			}
			if strings.HasSuffix(kind, "_output") || item["call_id"] != nil || item["role"] == "tool" {
				tools = true
				start = i
				foundNewInput = true
			}
		}
		stepInput, err := common.Marshal(retryBatchIdentity(items[start:]))
		if err != nil {
			return nil
		}
		identity = []string{"codex", meta.Session, meta.Thread, meta.Turn, common.GenerateHMAC(string(stepInput))}
	} else if create.EventID != "" {
		payload, err := common.Marshal(fields)
		if err != nil {
			return nil
		}
		identity = []string{"event", create.EventID, common.GenerateHMAC(string(payload))}
	} else {
		return nil
	}
	scope, err := common.Marshal([]any{c.GetInt64(string(constant.ContextKeyTenantID)), user, token, req.Model, identity})
	if err != nil {
		return nil
	}
	var summary string
	if codex && tailCount == 0 && req.PreviousResponseID == "" && c.Request != nil &&
		c.Request.Method == http.MethodPost && c.Request.URL.Path == "/v1/responses" && req.IsStream(c.Request) {
		summary = codexSummaryMetadata(fields, items)
	}
	// Keep provider extensions. Only transport metadata and rebuilt history
	// may vary for a safe acknowledgement. Option drift requires new output.
	for _, key := range []string{"input", "previous_response_id", "client_metadata", "stream", "stream_options", "generate", "stream_id", "event_id"} {
		delete(fields, key)
	}
	options, err := common.Marshal(fields)
	if err != nil {
		return nil
	}
	step := &wsRetryStep{
		obs:           responsesObservation{enabled: codex && common.GetEnvOrDefaultBool("KKAI_RESPONSES_WS_SHADOW", true), inputBytes: len(req.Input)},
		replayBlocked: tools || !responsesReplaySafe(fields, items, true),
		key:           "ws:step:" + common.GenerateHMAC(string(scope)), owner: wsRetryPending + strconv.FormatInt(time.Now().Unix(), 10) + ":" + common.NewRequestId(),
		codex: codex, tools: tools, tailCount: tailCount, options: common.GenerateHMAC(string(options)),
		delivered: delivered, prefix: prefix, input: items,
		refusalGroups: [3]string{c.GetString(string(constant.ContextKeyUserGroup)), c.GetString(string(constant.ContextKeyTokenGroup)), c.GetString(string(constant.ContextKeyUsingGroup))},
	}
	if step.obs.enabled {
		step.obs.identify(c, meta, time.Now())
	}
	if req.PreviousResponseID != "" {
		step.parent = common.GenerateHMAC("responses-parent:" + req.PreviousResponseID)
	}
	if summary != "" {
		// Keep the same deduplication key. A changed request must neither
		// consume this summary nor be mistaken for its original input.
		step.compactSummary = true
		step.replayBlocked = true
		step.options = common.GenerateHMAC("compact-summary:" + step.options + ":" + summary)
	}
	if common.RedisEnabled {
		step.redis = common.RDB
		if codex && len(req.ClientMetadata) <= 8192 {
			step.first503 = newFirst503Attempt(c, meta, step.owner)
			step.namedStream = create.StreamID != ""
		}
	}
	return step
}

// Codex requests a text summary on the ordinary Responses endpoint. History
// can include previous tool results, but this request must have no tools.
func codexSummaryMetadata(fields map[string]any, input []any) string {
	client, _ := fields["client_metadata"].(map[string]any)
	raw, _ := client["x-codex-turn-metadata"].(string)
	if raw == "" || len(raw) > 8192 || len(input) == 0 || fields["conversation"] != nil || fields["prompt"] != nil {
		return ""
	}
	if tools, ok := fields["tools"].([]any); fields["tools"] != nil && (!ok || len(tools) != 0) {
		return ""
	}
	if choice := fields["tool_choice"]; choice != nil && choice != "auto" && choice != "none" {
		return ""
	}
	if background := fields["background"]; background != nil && background != false {
		return ""
	}
	var meta struct {
		Kind       string `json:"request_kind"`
		Compaction struct{ Implementation, Strategy, Phase, Trigger string }
	}
	if common.UnmarshalJsonStr(raw, &meta) != nil || meta.Kind != "compaction" {
		return ""
	}
	m := meta.Compaction
	manual := m.Trigger == "manual" && m.Phase == "standalone_turn"
	auto := m.Trigger == "auto" && (m.Phase == "pre_turn" || m.Phase == "mid_turn")
	if m.Implementation != "responses" || m.Strategy != "memento" || (!manual && !auto) {
		return ""
	}
	last, _ := input[len(input)-1].(map[string]any)
	if last["role"] != "user" || (last["type"] != nil && last["type"] != "message") {
		return ""
	}
	for _, rawItem := range input {
		item, _ := rawItem.(map[string]any)
		if item["type"] == "compaction_trigger" || item["tools"] != nil {
			return ""
		}
	}
	return raw
}

// Only local functions and read-only search qualify for exact recovery.
// Other declarations go through the ordinary generation path.
func responsesReplayToolsSafe(value any, namespace, allowSearch bool) bool {
	tools, ok := value.([]any)
	if !ok {
		return value == nil
	}
	for _, raw := range tools {
		tool, _ := raw.(map[string]any)
		switch tool["type"] {
		case "web_search", "web_search_preview":
			if !allowSearch {
				return false
			}
			fallthrough
		case "function", "custom":
			if tool["tools"] != nil {
				return false
			}
		case "namespace":
			if !namespace || tool["tools"] == nil || !responsesReplayToolsSafe(tool["tools"], false, allowSearch) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func responsesReplaySafe(fields map[string]any, input []any, allowSearch bool) bool {
	if (fields["background"] != nil && fields["background"] != false) || fields["conversation"] != nil ||
		fields["prompt"] != nil || fields["previous_response_id"] != nil || !responsesReplayToolsSafe(fields["tools"], true, allowSearch) {
		return false
	}
	if choice, ok := fields["tool_choice"].(map[string]any); ok && !responsesReplayToolsSafe([]any{choice}, false, allowSearch) {
		return false
	}
	// Completed tool history may precede a new user question. Never resend
	// a pending batch, including one injected by a channel override.
	current := true
	for i := len(input) - 1; i >= 0; i-- {
		item, _ := input[i].(map[string]any)
		switch item["type"] {
		case nil, "message", "additional_tools":
		case "function_call", "function_call_output", "custom_tool_call", "custom_tool_call_output":
			if current {
				return false
			}
		default:
			return false
		}
		if (current && (item["role"] == "tool" || item["call_id"] != nil)) || !responsesReplayToolsSafe(item["tools"], true, allowSearch) {
			return false
		}
		if item["role"] == "assistant" {
			current = false
		}
		parts, _ := item["content"].([]any)
		for _, raw := range parts {
			part, _ := raw.(map[string]any)
			if part["file_id"] != nil || part["type"] == "input_file" || part["type"] == "item_reference" {
				return false
			}
		}
	}
	return true
}

// Use the narrower recovery path when possible. If the client or channel
// requires the original tools, process the POST as an ordinary generation.
func (step *wsRetryStep) checkReplay(body []byte) ([]byte, *types.NewAPIError) {
	if !step.codex || step.regenerate || (step.replayBlocked && step.recoveryClaim == "") {
		return nil, nil
	}
	var replacement []byte
	if step.createdOnly {
		var ok bool
		replacement, ok = localReplayBody(body)
		if !ok {
			step.logRetry("http_stream", "regenerating_with_original_tools")
			return nil, nil
		}
		if replacement != nil {
			body = replacement
		}
	}
	var fields map[string]any
	err := common.UnmarshalNoCopy(body, &fields)
	input, array := fields["input"].([]any)
	_, text := fields["input"].(string)
	// A native delta is already bound to a verified parent by inputProof.
	if parent, ok := fields["previous_response_id"].(string); ok && (parent == "" || common.GenerateHMAC("responses-parent:"+parent) == step.parent) {
		delete(fields, "previous_response_id")
	}
	if !step.replayBlocked && err == nil && (array || text) && responsesReplaySafe(fields, input, !step.createdOnly) {
		return replacement, nil
	}
	step.replayBlocked = true
	if step.recoveryClaim != "" {
		step.logRetry("http_stream", "regenerating_with_channel_options")
	}
	return nil, nil
}

// Remove optional hosted search only for this recovery, preserving the
// client's local tools and the exact numeric types in their schemas.
func localReplayBody(body []byte) ([]byte, bool) {
	doc := ojson.NewDoc(body)
	tools := doc.Get("tools").Array()
	local := make([]common.RawMessage, 0, len(tools))
	for _, tool := range tools {
		if kind := tool.Get("type").Str; kind != "web_search" && kind != "web_search_preview" {
			if nested := tool.Get("tools"); nested.Exists() && !responsesReplayToolsSafe(nested.Value(), false, false) {
				return nil, false
			}
			local = append(local, common.RawMessage(tool.Raw))
		}
	}
	choice := doc.Get("tool_choice")
	if choice.Type == ojson.String && choice.Str != "auto" && choice.Str != "none" &&
		(choice.Str != "required" || len(local) != len(tools)) {
		return nil, false
	}
	if len(local) != len(tools) {
		if relaycommon.SetJSONMember(doc, "", "tools", local) != nil {
			return nil, false
		}
		return doc.Bytes(), true
	}
	return nil, true
}

// A POST supplies its own input. A non-Codex WS event is also self-keyed
// by the entire payload. Only replace the exact record observed, never a
// competing request's active lease.
func (step *wsRetryStep) resumeGeneration(ctx context.Context, previous string, create responsesWSCreateRequest, stream *gin.Context) (*responsesWSMessage, *types.NewAPIError) {
	var value string
	var followOnly bool
	var start time.Time
	if stream != nil {
		start = time.Now()
		var apiErr *types.NewAPIError
		value, followOnly, apiErr = step.waitPendingStream(stream, previous, start)
		if apiErr != nil {
			return nil, apiErr
		}
	} else {
		var err error
		value, err = step.awaitSettlement(ctx, previous)
		if err != nil {
			return nil, retryStoreUnavailable()
		}
	}
	if value == wsRetryStopped {
		return nil, stoppedResponsesRequest()
	}
	if strings.HasPrefix(value, wsRefusal) {
		return nil, step.resumeRefusal(value, responsesPending(previous) || followOnly || ctx.Err() != nil)
	}
	if responsesPending(value) {
		return nil, responsesInProgress()
	}
	if step.httpStream || (step.codex && isProtectedReceipt(value)) {
		terminal, apiErr := step.restore(value, create)
		if terminal != nil || apiErr != nil {
			return terminal, apiErr
		}
	}
	if ctx.Err() != nil {
		return nil, types.NewError(ctx.Err(), types.ErrorCodeDoRequestFailed, types.ErrOptionWithSkipRetry())
	}
	if followOnly {
		// Another retry already started the replacement generation.
		return nil, responsesInProgress()
	}
	step.regenerate = !step.httpStream || !step.matchRecovery(value)
	step.recoveryClaim = value
	current, err := step.claim()
	if err != nil {
		return nil, retryStoreUnavailable()
	}
	if current != "" {
		// A concurrent request won. Share the original wait budget and
		// only restore its result. Never compete for a second generation.
		if stream != nil && responsesPending(current) {
			var apiErr *types.NewAPIError
			current, _, apiErr = step.waitPendingStream(stream, current, start)
			if apiErr != nil {
				return nil, apiErr
			}
		}
		if strings.HasPrefix(current, wsRefusal) {
			return nil, step.resumeRefusal(current, true)
		}
		if step.httpStream || (step.codex && isProtectedReceipt(current)) {
			if terminal, apiErr := step.restore(current, create); terminal != nil || apiErr != nil {
				return terminal, apiErr
			}
		}
		return nil, responsesInProgress()
	}
	// Include the wait in the admission log even when a replacement
	// never reaches an upstream completion.
	if step.timing != nil {
		step.timing.Decided = time.Now()
	}
	if step.ws {
		step.logRetry("ws", "regenerating")
	} else if step.regenerate {
		step.logRetry("http", "regenerating")
	} else {
		step.reason = ""
		step.logRetry("http_stream", "resuming_interrupted")
	}
	return nil, nil
}

// BeginResponsesHTTP guards both the ordinary relay and the Responses task
// bridge before pre-consumption. Only a normal streaming request can
// acknowledge a completed answer. A task may never consume a text receipt.
func BeginResponsesHTTP(c *gin.Context, info *relaycommon.RelayInfo, req *dto.OpenAIResponsesRequest, body []byte) (func(), *types.NewAPIError) {
	task := req == nil
	stream := !task && c.Request != nil && req.IsStream(c.Request)
	if req == nil {
		// Task plugins support provider extensions outside the HTTP DTO.
		var source struct {
			Input          common.RawMessage `json:"input"`
			ClientMetadata common.RawMessage `json:"client_metadata"`
			Model          string            `json:"model"`
		}
		if common.UnmarshalNoCopy(body, &source) != nil || len(source.ClientMetadata) == 0 {
			return nil, nil
		}
		req = &dto.OpenAIResponsesRequest{Model: source.Model, Input: source.Input, ClientMetadata: source.ClientMetadata}
	}
	if len(req.ClientMetadata) == 0 {
		return nil, nil
	}
	timing := common.ResponsesTimingFor(c)
	if timing != nil {
		timing.Guard = time.Now()
	}
	if body == nil {
		storage, err := common.GetBodyStorage(c)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeReadRequestBodyFailed, types.ErrOptionWithSkipRetry())
		}
		body, err = storage.Bytes()
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeReadRequestBodyFailed, types.ErrOptionWithSkipRetry())
		}
	}
	create := responsesWSCreateRequest{Request: *req, Body: body}
	step := responsesRetryStep(c, create)
	if step == nil {
		return nil, nil
	}
	step.httpStream = stream
	if step.obs.enabled {
		c.Set("responses_step", step)
	}
	step.timing = timing
	if timing != nil {
		timing.Bytes = len(body)
		// A large POST can arrive before the cutoff but finish validation
		// later. Credit only this request's server-measured ingress time.
		// A stalled upload cannot hold a permission open indefinitely.
		if stream && step.codex && !step.tools && !timing.Arrival.IsZero() && timing.Guard.After(timing.Arrival) {
			step.ingressTime = min(timing.Guard.Sub(timing.Arrival), wsTakeoverTTL)
		}
	}
	previous, err := step.claim()
	if err != nil {
		step.logRetry("http", "store_unavailable")
		return nil, retryStoreUnavailable()
	}
	var terminal *responsesWSMessage
	if previous != "" {
		if task {
			// The asynchronous task plugin owns its own submission lifetime.
			return nil, duplicateResponsesTask(previous)
		}
		var apiErr *types.NewAPIError
		ctx := context.Background()
		if c.Request != nil {
			ctx = c.Request.Context()
		}
		var pendingStream *gin.Context
		if stream && step.codex && !step.compactSummary && !c.Writer.Written() {
			pendingStream = c
		}
		terminal, apiErr = step.resumeGeneration(ctx, previous, create, pendingStream)
		if apiErr != nil {
			if timing != nil {
				timing.Decided = time.Now()
				if errors.Is(ctx.Err(), context.Canceled) {
					timing.ClientGoneMS.Store(timing.Decided.UnixMilli())
				}
			}
			step.logRetry("http", string(apiErr.GetErrorCode()))
			return nil, apiErr
		}
		if pendingStream != nil && terminal == nil && c.Writer.Written() {
			info.ResponsesWaitBytes = c.Writer.Size()
		}
	}
	if timing != nil && timing.Decided.IsZero() {
		timing.Decided = time.Now()
	}
	if terminal != nil {
		info.ResponsesRestored = true
		info.ResponsesWrite = "failed"
		helper.SetEventStreamHeaders(c)
		c.Header("Cache-Control", "no-store")
		if step.replay != nil {
			if err := helper.ResponseChunkData(c, dto.ResponsesStreamResponse{Type: "response.output_item.done"}, string(step.replay)); err != nil {
				step.logRetry("http_stream", "output_write_failed")
				return nil, nil
			}
			step.logRetry("http_stream", "output_written")
		}
		if err := helper.ResponseChunkData(c, dto.ResponsesStreamResponse{Type: "response.completed"}, string(terminal.body)); err == nil {
			helper.Done(c)
			info.ResponsesWrite = "accepted"
			step.logRetry("http_stream", "terminal_written")
		} else {
			step.logRetry("http_stream", "terminal_write_failed")
		}
		return nil, nil
	}
	info.ResponsesRetryGuard = true
	if stream {
		info.ResponsesObserveOutput = step.obs.enabled
		info.ResponsesCheckReplay = func(body []byte) ([]byte, *types.NewAPIError) {
			info.ResponsesBoundary = relaycommon.ResponsesBoundary{}
			return step.checkReplay(body)
		}
		info.ResponsesCompleted = func(data []byte) {
			step.obs.outputChanged = info.ResponsesOutputChanged
			step.httpReceipt = step.completionReceipt(data)
		}
	}
	return func() {
		info.ResponsesCheckReplay = nil
		info.ResponsesCompleted = nil
		// A partial wallet debit on disconnect is not a successful terminal.
		completed := info.StreamStatus != nil && info.StreamStatus.ResponseOutcome() == string(relaycommon.ResponseOutcomeCompleted)
		if stream && info.StreamStatus != nil && !info.ResponsesSettled && !info.ResponsesRefundFailed && !info.MembershipSettlementFailed {
			step.stopped = c.Request.Context().Err() != nil
			step.interrupted = info.StreamStatus.EndedWithoutEvent() || info.ResponsesEarlyFailure
		}
		if stream && step.codex && (!completed || !info.ResponsesSettled) {
			code := common.GetContextKeyString(c, constant.ContextKeyResponsesStreamUpstreamErrorCode)
			missing := common.GetContextKeyString(c, constant.ContextKeyResponsesStreamFailedEventType) == "stream.no_successful_terminal"
			b := info.ResponsesBoundary
			if missing || code == "upstream_stream_read_error" || code == "upstream_http2_stream_error" || code == "upstream_stream_truncated" {
				step.partial = b.Risk
				if step.partial == "" && step.tools {
					step.partial = "result_sent"
				}

			}

		}
		step.uncertain = info.ResponsesBillingUncertain()
		if value := step.refusalReceipt(info); value != "" {
			step.obs.dispatch = "not_sent"
			step.publish(value)
			step.logFinish(value, false)
			return
		}
		if info.ResponsesObservedHTTP {
			step.obs.dispatch = "http_response"
		}
		step.finish(info.ResponsesPossiblySent || info.ResponsesSettled || step.uncertain, info.ResponsesSettled && completed && !step.uncertain, nil)
	}, nil
}

func retryStoreUnavailable() *types.NewAPIError {
	return types.NewErrorWithStatusCode(errors.New("cannot verify response retry state"), types.ErrorCodeUpdateDataError, http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
}

// Never reconstruct an answer from an expired or malformed receipt.
func decodeWSReceipt(value string) (wsReceipt, bool) {
	marker := ""
	payload, delta := strings.CutPrefix(value, wsDeltaProof)
	if !strings.HasPrefix(payload, "{") {
		for _, tag := range []string{wsReasoningReceipt, wsSequenceReceipt, wsToolReceipt} {
			if strings.HasPrefix(payload, tag) {
				marker = tag
				payload = payload[len(tag):]
				break
			}
		}
	}
	var r wsReceipt
	ok := strings.HasPrefix(payload, "{") && common.UnmarshalJsonStr(payload, &r) == nil &&
		r.ID != "" && len(r.ID) <= 256 && r.Output != "" && r.InputHash != "" && r.InputCount > 0 && r.Options != "" &&
		marker == r.receiptMarker() && (r.Reasoning == "" || r.Sequence == "") && delta == (r.Parent != "")
	return r, ok
}

func stoppedResponsesRequest() *types.NewAPIError {
	return types.NewErrorWithStatusCode(errors.New("该次生成已由客户端停止。"), types.ErrorCode("response_cancelled"), http.StatusBadRequest, types.ErrOptionWithSkipRetry())
}

func responsesInProgress() *types.NewAPIError {
	return types.NewErrorWithStatusCode(errors.New("上一次回复还在处理中，请稍候。"), types.ErrorCode("responses_in_progress"), http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
}

func duplicateResponsesTask(previous string) *types.NewAPIError {
	code := types.ErrorCode("responses_outcome_unknown")
	message := "暂时无法确认上一次请求的结果，本次没有重新生成。请稍后查看原对话，若仍没有回复，可手动重试。重新生成可能产生费用。"
	_, completed := decodeWSReceipt(previous)
	switch {
	case strings.HasPrefix(previous, wsRetryPending):
		code = "responses_in_progress"
		message = "上一次请求可能还在处理中，请稍等，先别重复发送。稍后请查看原对话，若仍无回复，可手动重试。重新生成可能产生费用。"
	case completed:
		code = "responses_not_restored"
		message = "上一次回复已生成，但暂时无法恢复显示。请先查看原对话，若找不到回复，可手动重试。重新生成可能产生费用。"
	}
	return types.NewErrorWithStatusCode(errors.New(message), code, http.StatusConflict, types.ErrOptionWithSkipRetry())
}

// Standalone installations without Redis coordinate only within this process.
var localWSSteps sync.Map

type localWSRecord struct {
	value     string
	published time.Time
}

func (step *wsRetryStep) claim() (string, error) {
	budget := wsTakeoverTTL + step.ingressTime
	if step.regenerate {
		budget = wsClaimTTL
	}
	if step.redis == nil {
		if common.RedisEnabled {
			return "", errors.New("retry store unavailable")
		}
		owner := localWSRecord{value: step.owner}
		if step.recoveryClaim != "" {
			before := localWSRecord{step.recoveryClaim, step.localPublished}
			if strings.HasPrefix(before.value, wsRefusal) {
				budget = wsRefusalTTL
			}
			if !before.published.IsZero() && time.Since(before.published) < budget && localWSSteps.CompareAndSwap(step.key, before, owner) {
				return "", nil
			}
			return step.previous(context.Background())
		}
		if v, hit := localWSSteps.LoadOrStore(step.key, owner); hit {
			record := v.(localWSRecord)
			if strings.HasPrefix(record.value, wsRefusal) && time.Since(record.published) >= wsRefusalTTL {
				if localWSSteps.CompareAndSwap(step.key, record, owner) {
					return "", nil
				}
				return step.previous(context.Background())
			}
			step.localPublished = record.published
			return step.readReceipt(record.value, time.Since(record.published)), nil
		}
		return "", nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var ok bool
	var err error
	if step.recoveryClaim == "" && step.first503 != nil {
		ok, err = step.claimWithFirst503(ctx)
	} else if step.recoveryClaim == "" {
		ok, err = step.redis.SetNX(ctx, step.key, step.owner, wsClaimTTL).Result()
	} else {
		step.recoveryStarted = time.Now()
		const take = readStepRecord + `
if value ~= ARGV[1] or ttl <= tonumber(ARGV[3]) then return 0 end
redis.call('SET',KEYS[1],ARGV[2],'PX',ARGV[4])
if detailed then redis.call('DEL',detail) end
return ttl`
		// A new generation may take longer than the old receipt has left.
		// Renew atomically and undo the extension if nothing is sent.
		var ttl int64
		ttl, err = step.redis.Eval(ctx, take, []string{step.key}, step.recoveryClaim, step.owner, (wsClaimTTL - budget).Milliseconds(), wsClaimTTL.Milliseconds()).Int64()
		ok = ttl > 0
		step.leaseExtension = wsClaimTTL - time.Duration(ttl)*time.Millisecond
	}
	if err != nil {
		return "", err
	}
	if !ok {
		return step.previous(ctx)
	}
	// A long generation can outlive the crash-recovery TTL. Renewal cannot
	// extend a successor's claim or an already published completion.
	stepStop := make(chan struct{})
	done := make(chan struct{})
	timer := time.AfterFunc(wsClaimTTL/3, func() {
		defer close(done)
		for {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			n, err := step.redis.Eval(ctx, renewWSClaim, step.leaseKeys(), step.owner, wsClaimTTL.Milliseconds()).Int()
			cancel()
			if err != nil {
				common.SysError("WebSocket retry lease renewal failed")
			}
			if err == nil && n == 0 {
				return
			}
			select {
			case <-time.After(wsClaimTTL / 3):
			case <-stepStop:
				return
			}
		}
	})
	step.stopRenewal = func() {
		if timer.Stop() {
			return
		}
		close(stepStop)
		<-done
	}
	return "", nil
}

// A retry waiting for settlement only reads. A missing key must never
// turn this wait into a new dispatch. Use the Redis clock across slots.
// A rollback reader understands only "stopped". Never expose an
// interruption as a running lease or as permission to regenerate. A new
// reader can use the extension only within the same atomic snapshot and
// lifetime. Claim compares the complete record and consumes it atomically.
const readStepRecord = `
local value=redis.call('GET',KEYS[1])
local ttl=redis.call('PTTL',KEYS[1])
local detail=KEYS[1]..':detail'
local detailed=false
if value=='` + wsRetryStopped + `' and ttl>0 and redis.call('PTTL',detail)==ttl then
 local data=redis.call('GET',detail)
 local partial='` + wsPartial + `'
 if data and string.sub(data,1,#partial)==partial then value=data; detailed=true end
end
`

func (step *wsRetryStep) previous(ctx context.Context) (string, error) {
	if step.redis == nil {
		if value, ok := localWSSteps.Load(step.key); ok {
			record := value.(localWSRecord)
			step.localPublished = record.published
			return step.readReceipt(record.value, time.Since(record.published)), nil
		}
		return wsRetryBlocked, nil
	}
	const read = readStepRecord + ` return {value,ttl}`
	pair, err := step.redis.Eval(ctx, read, []string{step.key}).Slice()
	if err != nil {
		return "", err
	}
	if len(pair) != 2 {
		return "", errors.New("invalid retry receipt")
	}
	ttl, valid := pair[1].(int64)
	if !valid || ttl <= 0 || ttl > wsClaimTTL.Milliseconds() {
		return wsRetryBlocked, nil
	}
	value, valid := pair[0].(string)
	if !valid || value == "" {
		return "", errors.New("invalid retry receipt")
	}
	if strings.HasPrefix(value, wsRefusal) {
		if ttl > wsRefusalTTL.Milliseconds() {
			return "", errors.New("invalid refusal lifetime")
		}
		return step.readReceipt(value, wsRefusalTTL-time.Duration(ttl)*time.Millisecond), nil
	}
	return step.readReceipt(value, wsClaimTTL-time.Duration(ttl)*time.Millisecond), nil
}

func (step *wsRetryStep) readReceipt(value string, age time.Duration) string {
	step.obs.readTag = step.observeRecord(value)
	step.receipt = receiptKind(value)
	if responsesPending(value) {
		return value
	}
	step.receiptAge = age
	// Keep the raw value for CAS. The shorter interruption budget is
	// checked separately when deciding whether to resume or regenerate.
	if age >= wsClaimTTL {
		return wsRetryBlocked
	}
	return value
}

// Renew and settle the overlap marker only for the exact execution owner.
func (step *wsRetryStep) leaseKeys() []string {
	if step.first503 != nil {
		return []string{step.key, step.first503.scope + ":busy"}
	}
	return []string{step.key}
}

const renewWSClaim = `if redis.call('GET',KEYS[1]) ~= ARGV[1] then return 0 end
if KEYS[2] and redis.pcall('SISMEMBER',KEYS[2],ARGV[1])==1 then redis.call('PEXPIRE',KEYS[2],ARGV[2]) end
return redis.call('PEXPIRE',KEYS[1],ARGV[2])`

func (step *wsRetryStep) publish(value string) {
	if step.stopRenewal != nil {
		step.stopRenewal()
		step.stopRenewal = nil
	}
	if step.obs.enabled {
		step.obs.published = "lost"
	}
	handback := value != "" && value == step.recoveryClaim
	ttl := wsClaimTTL
	if strings.HasPrefix(value, wsRefusal) {
		ttl = wsRefusalTTL
	}
	if step.redis == nil {
		key := step.key
		owner := localWSRecord{value: step.owner}
		if value == "" {
			if localWSSteps.CompareAndDelete(key, owner) {
				step.obs.published = "released"
			}
			return
		}
		record := localWSRecord{value, time.Now()}
		if handback {
			record.published = step.localPublished
		}
		if localWSSteps.CompareAndSwap(key, owner, record) {
			step.obs.published = "stored"
			time.AfterFunc(time.Until(record.published.Add(ttl)), func() { localWSSteps.CompareAndDelete(key, record) })
		}
		return
	}
	// Return an undispatched attempt with only its original budget. A lease
	// renewal after a long stall cannot revive an expired permission.
	if handback && time.Since(step.recoveryStarted) >= wsTakeoverTTL {
		value = wsRetryBlocked
		handback = false
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	const finish = `if redis.call('GET',KEYS[1]) ~= ARGV[1] then return 0 end
 local function release()
   if KEYS[2] then redis.pcall('SREM',KEYS[2],ARGV[1]) end
   return 1
 end
 if ARGV[2] == '' then redis.call('DEL',KEYS[1]); return release() end
 local ttl=ARGV[3]
 if ARGV[4]=='1' then
   ttl=redis.call('PTTL',KEYS[1])-tonumber(ARGV[5])
   if ttl<=0 then redis.call('DEL',KEYS[1]); return release() end
 end
 local partial='` + wsPartial + `'
 if string.sub(ARGV[2],1,#partial)==partial then
   redis.call('SET',KEYS[1],'` + wsRetryStopped + `','PX',ttl)
   redis.call('SET',KEYS[1]..':detail',ARGV[2],'PX',ttl)
 else
   redis.call('SET',KEYS[1],ARGV[2],'PX',ttl)
 end
 return release()`
	if n, err := step.redis.Eval(ctx, finish, step.leaseKeys(), step.owner, value, ttl.Milliseconds(), handback, step.leaseExtension.Milliseconds()).Int(); err != nil || n != 1 {
		common.SysError("WebSocket retry receipt could not be published" + step.traceFields())
	} else if value == "" {
		step.obs.published = "released"
	} else {
		step.obs.published = "stored"
	}
}

// Hash items in wire order so the same history can be verified whether it
// arrived in one POST or over a warmup followed by multiple WS tool steps.
// Keep only the digest on the socket.
func responsesHistoryDigest(input []any) string {
	if len(input) == 0 {
		return ""
	}
	return extendResponsesHistory("", input)
}

func extendResponsesHistory(prefix string, items []any) string {
	for _, item := range items {
		b, err := common.Marshal(item)
		if err != nil {
			return ""
		}
		prefix = common.GenerateHMAC("ws-history-v2:" + prefix + ":" + string(b))
	}
	return prefix
}

func validResponseCompletion(kind, id, status string) bool {
	return (kind == "response.completed" || kind == "response.done") && status == "completed" &&
		id != "" && len(id) <= 256 && strings.TrimSpace(id) == id
}

// Bind the next delta to all prior input and output, even across tool steps.
// An unverified parent cannot seed a new chain.
func (step *wsRetryStep) completedHistory(body []byte) (string, string) {
	if step.tailCount != 0 || len(step.input) == 0 || (step.parent != "" && step.historyDigest == "") {
		return "", ""
	}
	var event struct {
		Type     string
		Response struct {
			ID, Status string
			Error      any
			Output     []any
		}
	}
	if common.DecodeJsonNumbers(bytes.NewReader(body), &event) != nil || event.Response.Error != nil ||
		!validResponseCompletion(event.Type, event.Response.ID, event.Response.Status) || len(event.Response.Output) == 0 {
		return "", ""
	}
	prefix := extendResponsesHistory(step.historyDigest, step.input)
	if prefix == "" {
		return "", ""
	}
	return common.GenerateHMAC("responses-parent:" + event.Response.ID), extendResponsesHistory(prefix, event.Response.Output)
}

func (step *wsRetryStep) finish(dispatched, success bool, terminal *responsesWSMessage) {
	if step.obs.enabled {
		step.obs.settled = success
		if step.obs.dispatch == "" {
			step.obs.dispatch = "not_sent"
			if dispatched {
				step.obs.dispatch = "possibly_sent"
			}
		}
	}
	if !dispatched {
		step.publish(step.recoveryClaim)
		step.logFinish(step.recoveryClaim, false)
		return
	}
	value := wsRetryBlocked
	if success && terminal != nil {
		value = step.completionReceipt(terminal.body)
	} else if success && step.httpReceipt != "" {
		value = step.httpReceipt
	}
	if success && step.finalText != nil && value != wsRetryBlocked {
		recentResponseText.Set(common.GenerateHMAC(step.key+value+step.historyDigest), step.finalText)
	}
	if !success && step.interrupted && !step.stopped && !step.replayBlocked && step.codex && step.tailCount == 0 && step.recoveryClaim == "" &&
		(step.parent == "" || step.historyDigest != "") {
		if proof, ok := step.inputProof(); ok {
			data, err := common.Marshal(proof)
			if err == nil {
				value = string(data)
				if step.createdOnly {
					value = wsCreatedOnly + value
				}
				value = wsInterrupted + value
				if proof.Parent != "" {
					value = wsDeltaProof + value
				}
			}
		}
	}
	if success {
		// Even identical upstream output is a newly settled receipt.
		step.recoveryClaim = ""
	}
	if !success && step.ws && step.stopped {
		value = wsRetryStopped
	} else if !success && step.partial != "" {
		value = wsPartial + common.NewRequestId() + ":" + step.partial

	} else if value == wsRetryBlocked {
		// No guarded frames. Preserve normal retry behavior for the
		// transport paths which permit a fresh request.
		prefix := wsFresh
		if !step.codex {
			prefix = wsRetryBlocked + ":"
		} else if !success && step.ws && step.interrupted && step.replayBlocked && step.tailCount == 0 && step.recoveryClaim == "" && step.first503 != nil && first503Mode() != "off" {
			prefix = wsQuietBlock
		}
		value = prefix + common.NewRequestId()
	}
	step.publish(value)
	step.logFinish(value, success)
}

// Verify the entire output, including any commentary or reasoning prefix.
// A tool batch can only be acknowledged if the client supplies it in full.
func (step *wsRetryStep) completionReceipt(body []byte) string {
	var event struct {
		Type     string `json:"type"`
		Response struct {
			ID     string              `json:"id"`
			Status string              `json:"status"`
			Error  any                 `json:"error"`
			Output []common.RawMessage `json:"output"`
			Usage  struct {
				Input  int `json:"input_tokens"`
				Output int `json:"output_tokens"`
				Total  int `json:"total_tokens"`
			} `json:"usage"`
		} `json:"response"`
	}
	step.reason = "invalid_completion"
	if common.UnmarshalNoCopy(body, &event) != nil {
		step.observeCompletion(body, nil, "decode")
		return wsRetryBlocked
	}
	r := event.Response
	if !validResponseCompletion(event.Type, r.ID, r.Status) || r.Error != nil || len(r.Output) < 1 || len(r.Output) > wsMaxReceiptItems || len(step.input) == 0 {
		if step.obs.enabled {
			invalid := "input_empty"
			switch {
			case event.Type != "response.completed" && event.Type != "response.done":
				invalid = "event"
			case r.Status != "completed":
				invalid = "status"
			case !validResponseCompletion(event.Type, r.ID, r.Status):
				invalid = "response_id"
			case r.Error != nil:
				invalid = "response_error"
			case len(r.Output) == 0:
				invalid = "output_empty"
				if r.Output == nil {
					invalid = "output_absent_or_null"
				}
			case len(r.Output) > wsMaxReceiptItems:
				invalid = "output_limit"
			}
			step.observeCompletion(body, r.Output, invalid)
		}
		return wsRetryBlocked
	}
	if step.obs.enabled {
		defer step.observeCompletion(body, r.Output, "")
	}
	if step.codex && !step.compactSummary {
		for i, raw := range r.Output {
			if normalized, ok := receiptOutputItem(raw, i); ok {
				r.Output[i] = normalized
				step.obs.providerMetadata = true
			}
		}
	}
	step.reason = ""
	step.finalText = nil
	var answer wsRetryItem
	var prefix wsOutputPrefix
	var output string
	last := r.Output[len(r.Output)-1]
	kind := ojson.GetBytes(last, "type").Str
	tools := kind == "function_call" || kind == "custom_tool_call"
	if tools && step.codex && !step.compactSummary {
		items := make([]any, len(r.Output))
		for i, raw := range r.Output {
			if common.DecodeJsonNumbers(bytes.NewReader(raw), &items[i]) != nil {
				step.reason = "invalid_tool_batch"
				return wsRetryBlocked
			}
		}
		output, prefix = deliveredToolBatch(items)
		if output == "" {
			step.reason = "unsupported_tool_batch"
			return wsRetryBlocked
		}
	} else {
		if common.UnmarshalStrict(last, &answer) != nil ||
			(step.compactSummary && (answer.Status != "completed" || answer.ID == "")) {
			step.reason = "unsupported_item"
			return wsRetryBlocked
		}
		output = answer.textDigest()
		if output == "" {
			step.reason = "unsupported_content"
			return wsRetryBlocked
		}
	}
	if step.compactSummary && len(r.Output) > 1 {
		step.reason = "unsupported_summary_prefix"
		// Summary retries resend the original history, without reasoning.
		// Verify every preceding item before retaining just the final text.
		if !common.GetEnvOrDefaultBool("KKAI_RESPONSES_REASONING_RECEIPTS", true) {
			return wsRetryBlocked
		}
		for _, raw := range r.Output[:len(r.Output)-1] {
			var reason struct {
				Type, ID  string
				Status    *string
				Summary   []common.RawMessage
				Encrypted *string `json:"encrypted_content"`
			}
			if common.UnmarshalStrict(raw, &reason) != nil || reason.Type != "reasoning" || (reason.Status != nil && *reason.Status != "completed") {
				return wsRetryBlocked
			}
		}
		step.reason = ""
	} else if !tools && len(r.Output) > 1 {
		items := make([]any, len(r.Output)-1)
		for i := range items {
			if common.DecodeJsonNumbers(bytes.NewReader(r.Output[i]), &items[i]) != nil {
				return wsRetryBlocked
			}
		}
		var valid bool
		prefix, valid = responsesOutputPrefix(items)
		if !valid || (prefix.Sequence != "" && (!step.codex || answer.Phase != "final_answer")) {
			step.reason = "unsupported_prefix"
			return wsRetryBlocked
		}
	}
	proof, ok := step.inputProof()
	if !ok {
		step.reason = "missing_input"
		return wsRetryBlocked
	}
	proof.ID, proof.Output, proof.wsOutputPrefix, proof.ToolBatch = r.ID, output, prefix, tools
	proof.InputTokens, proof.OutputTokens, proof.TotalTokens = r.Usage.Input, r.Usage.Output, r.Usage.Total
	data, err := common.Marshal(proof)
	if err != nil {
		return wsRetryBlocked
	}
	if !tools && step.codex && (step.parent == "" || step.historyDigest != "") && len(last) <= 32<<10 && answer.ID != "" {
		// Rebuild only the validated public fields. Do not cache other wire
		// bytes or allow duplicate JSON fields to change replay semantics.
		content := make([]any, len(answer.Content))
		for i, part := range answer.Content {
			content[i] = map[string]any{"type": "output_text", "text": part.Text, "annotations": []string{}}
		}
		visible := map[string]any{"type": "message", "id": answer.ID, "role": "assistant", "status": "completed", "content": content}
		if answer.Phase != "" {
			visible["phase"] = answer.Phase
		}
		if data, err := common.Marshal(visible); err == nil && len(data) <= 32<<10 {
			step.finalText = data
		}
	}
	value := proof.receiptMarker() + string(data)
	if proof.Parent != "" {
		value = wsDeltaProof + value
	}
	return value
}

func (step *wsRetryStep) inputProof() (wsReceipt, bool) {
	input, err := common.Marshal(step.input)
	if err != nil || len(step.input) == 0 {
		return wsReceipt{}, false
	}
	return wsReceipt{Parent: step.parent, History: step.historyDigest, Options: step.options, InputHash: common.GenerateHMAC(string(input)), InputCount: len(step.input)}, true
}

func (step *wsRetryStep) matchesInput(r wsReceipt) bool {
	if r.InputCount <= 0 || len(step.input) < r.InputCount || r.Options != step.options {
		return false
	}
	split := len(step.input) - r.InputCount
	if r.Parent != "" && step.parent == "" {
		if split == 0 || r.History == "" || responsesHistoryDigest(step.input[:split]) != r.History {
			return false
		}
	} else if r.Parent != step.parent || split != 0 {
		return false
	}
	suffix, err := common.Marshal(step.input[split:])
	return err == nil && common.GenerateHMAC(string(suffix)) == r.InputHash
}

func (step *wsRetryStep) matchRecovery(value string) bool {
	payload, delta := strings.CutPrefix(value, wsDeltaProof)
	data, ok := strings.CutPrefix(payload, wsInterrupted)
	data, createdOnly := strings.CutPrefix(data, wsCreatedOnly)
	var r wsReceipt
	if !ok || step.receiptAge >= wsTakeoverTTL+step.ingressTime || step.replayBlocked || !step.codex || step.parent != "" || step.tailCount != 0 ||
		common.UnmarshalJsonStr(data, &r) != nil || delta != (r.Parent != "") || !step.matchesInput(r) {
		return false
	}
	step.createdOnly = createdOnly
	return true
}

// waitPendingStream only joins an ordinary streaming Codex POST. Polling
// and flushing run on the handler goroutine, before any upstream or billing
// work. The deadline covers owner changes as well as a lost claim race.
func (step *wsRetryStep) waitPendingStream(c *gin.Context, value string, start time.Time) (string, bool, *types.NewAPIError) {
	if !responsesPending(value) {
		return value, false, nil
	}
	const interval = 10 * time.Second
	ctx := c.Request.Context()
	wait, cancel := context.WithDeadline(ctx, start.Add(45*time.Second))
	defer cancel()
	nextPing := start.Add((time.Since(start)/interval + 1) * interval)
	ping := time.NewTimer(time.Until(nextPing))
	defer ping.Stop()
	poll := time.NewTimer(100 * time.Millisecond)
	defer poll.Stop()
	delay := 250 * time.Millisecond
	changed := false
	for wait.Err() == nil {
		select {
		case <-wait.Done():
			continue
		case <-ping.C:
			if wait.Err() != nil {
				continue
			}
			// Commit SSE only for slow joins. Until then errors can still
			// carry their original HTTP status.
			helper.SetEventStreamHeaders(c)
			c.Header("Cache-Control", "no-store")
			if err := helper.PingData(c); err != nil {
				return "", false, types.NewError(err, types.ErrorCodeDoRequestFailed, types.ErrOptionWithSkipRetry())
			}
			nextPing = nextPing.Add(interval)
			ping.Reset(time.Until(nextPing))
		case <-poll.C:
			current, err := step.previous(wait)
			if wait.Err() != nil {
				continue
			}
			if err != nil {
				return "", false, retryStoreUnavailable()
			}
			if !responsesPending(current) {
				return current, changed, nil
			}
			changed = changed || current != value
			poll.Reset(delay)
			delay = min(2*delay, time.Second)
		}
	}
	if ctx.Err() != nil {
		return "", false, types.NewError(ctx.Err(), types.ErrorCodeDoRequestFailed, types.ErrOptionWithSkipRetry())
	}
	return "", false, responsesInProgress()
}

// A request that raced the last event can join a completed response. Only
// observe the original owner. Cancellation or a missing key never grants it.
func (step *wsRetryStep) awaitSettlement(ctx context.Context, value string) (string, error) {
	if !responsesPending(value) {
		return value, nil
	}
	timeout := 2500 * time.Millisecond
	delays := []time.Duration{100, 250, 500, 1000}
	if step.compactSummary {
		// Join a late completion on this POST instead of uploading the entire history again.
		timeout = 5 * time.Second
		delays = slices.Repeat([]time.Duration{200}, 25)
	}
	wait, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for _, d := range delays {
		timer := time.NewTimer(d * time.Millisecond)
		select {
		case <-wait.Done():
			timer.Stop()
			return value, nil
		case <-timer.C:
		}
		current, err := step.previous(wait)
		if err != nil || current != value {
			return current, err
		}
	}
	return value, nil
}

func (step *wsRetryStep) restore(value string, create responsesWSCreateRequest) (*responsesWSMessage, *types.NewAPIError) {
	if step.codex {
		if isProtectedReceipt(value) {
			return nil, step.rejectPartial(value)
		}
		if responsesPending(value) {
			return nil, responsesInProgress()
		}
		if value == wsRetryStopped {
			return nil, stoppedResponsesRequest()
		}
	}
	receipt, valid := decodeWSReceipt(value)
	if !valid {
		step.reason = "no_receipt"
		return nil, nil
	}
	inputOK := step.matchesInput(receipt)
	if step.obs.enabled {
		switch {
		case receipt.Options != step.options:
			step.obs.match = "options_mismatch"
		case !inputOK:
			step.obs.match = "input_mismatch"
		case receipt.wsOutputPrefix != step.prefix:
			step.obs.match = "prefix_mismatch"
		case step.delivered != receipt.Output:
			step.obs.match = "output_mismatch"
		default:
			step.obs.match = "matched"
		}
	}
	if !inputOK || receipt.wsOutputPrefix != step.prefix {
		step.reason = "history_mismatch"
		return nil, nil
	}
	if step.delivered != receipt.Output {
		if receipt.ToolBatch || !step.codex || step.delivered != "" || (step.tailCount > 0 && step.prefix == (wsOutputPrefix{})) || step.parent != "" {
			step.reason = "output_mismatch"
			return nil, nil
		}
		item, found, err := recentResponseText.Get(common.GenerateHMAC(step.key + value + receipt.History))
		if err != nil || !found {
			step.reason = "text_cache_miss"
			return nil, nil
		}
		output := map[string]any{"type": "response.output_item.done", "output_index": step.tailCount, "item": common.RawMessage(item)}
		if create.StreamID != "" {
			output["stream_id"] = create.StreamID
		}
		step.replay, err = common.Marshal(output)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeBadResponse, types.ErrOptionWithSkipRetry())
		}
	}
	// A delivered item needs only its terminal. Never repeat text deltas.
	event := map[string]any{"type": "response.completed", "response": map[string]any{"id": receipt.ID, "model": create.Request.Model, "status": "completed", "output": []any{}, "usage": map[string]int{"input_tokens": receipt.InputTokens, "output_tokens": receipt.OutputTokens, "total_tokens": receipt.TotalTokens}}}
	if create.StreamID != "" {
		event["stream_id"] = create.StreamID
	}
	body, err := common.Marshal(event)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeBadResponse, types.ErrOptionWithSkipRetry())
	}
	return &responsesWSMessage{kind: websocket.TextMessage, body: body}, nil
}

func (step *wsRetryStep) resume(ctx context.Context, value string, create responsesWSCreateRequest, state *responsesWSCallState) *types.NewAPIError {
	if !step.codex {
		if state.stopRequested.Load() {
			return stoppedResponsesRequest()
		}
		_, err := step.resumeGeneration(ctx, value, create, nil)
		return err
	}
	joined := responsesPending(value)
	current, readErr := step.awaitSettlement(ctx, value)
	if readErr != nil {
		return retryStoreUnavailable()
	}
	value = current
	if strings.HasPrefix(value, wsRefusal) {
		return step.resumeRefusal(value, joined || state.stopRequested.Load() || ctx.Err() != nil)
	}
	terminal, err := step.restore(value, create)
	if err != nil {
		step.logRetry("ws", string(err.GetErrorCode()))
		return err
	}
	if terminal == nil {
		if state.stopRequested.Load() || ctx.Err() != nil {
			return stoppedResponsesRequest()
		}
		// A cold socket may only carry a delta. Let Codex rebuild its
		// history on HTTP instead of sending that delta on a fresh socket.
		if step.matchRecovery(value) {
			state.retryImmediately = step.createdOnly
			state.first503 = &first503Candidate{step: step, kind: "recovery", expected: value}
			step.logRetry("ws", "awaiting_http_recovery")
		} else {
			state.retryImmediately = true
			step.logRetry("ws", "awaiting_http_regeneration")
			state.first503 = &first503Candidate{step: step, kind: "regeneration", expected: value}
		}
		state.closeCode, state.closeReason = websocket.CloseTryAgainLater, "retry with full input"
		return types.NewErrorWithStatusCode(errors.New("连接暂时中断，正在尝试恢复，请稍候。"), types.ErrorCodeDoRequestFailed, http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
	}
	step.logRetry("ws", "terminal_ready")
	state.terminal = terminal
	// This transport does not own the original upstream response chain.
	// Force the next turn to send its complete history.
	state.closeCode, state.closeReason = websocket.CloseServiceRestart, "completion restored"
	return nil
}
