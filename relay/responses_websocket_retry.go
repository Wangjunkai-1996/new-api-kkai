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
const wsReceiptTTL = 2 * time.Minute
const wsClaimTTL = 30 * time.Minute
const wsRetryBlocked = "blocked"
const wsRetryPending = "pending:"
const wsReasoningReceipt = "reasoning-v1:"
const wsSequenceReceipt = "sequence-v1:"

// Bound the work done to validate a rebuilt output. Store a single digest,
// never the individual messages or their count in shared storage.
const wsMaxReceiptItems = 16

const wsInterrupted = "interrupted-v1:"

// Only a completed, client-visible text item is eligible. Keep at most
// 16 MiB of short-lived items within this process, never in shared storage.
var recentResponseText = hot.NewHotCache[string, []byte](hot.LRU, 512).
	WithTTL(wsReceiptTTL).WithJanitor().Build()

type wsRetryStep struct {
	historyDigest                          string
	codex, interrupted                     bool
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
	ID      string
	Options string
	Output  string
	wsOutputPrefix
	Parent       string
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
	if item.Type != "message" || item.Role != "assistant" || len(item.Content) != 1 || item.Content[0].Type != "output_text" || item.Content[0].Text == "" {
		return ""
	}
	if len(item.Content[0].Annotations) > 0 || len(item.Content[0].Logprobs) > 0 {
		return ""
	}
	return common.GenerateHMAC("ws-output:" + item.Content[0].Text)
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

func (p wsOutputPrefix) marker() string {
	if p.Sequence != "" {
		return wsSequenceReceipt
	}
	if p.Reasoning != "" {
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
	var meta struct {
		Session string `json:"session_id"`
		Thread  string `json:"thread_id"`
		Turn    string `json:"turn_id"`
	}
	var fields map[string]any
	if common.DecodeJsonNumbers(bytes.NewReader(create.Body), &fields) != nil {
		return nil
	}
	var delivered string
	var prefix wsOutputPrefix
	var tailCount int
	var codex bool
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
			var valid bool
			prefix, valid = responsesOutputPrefix(tail)
			if !valid || (prefix.Sequence != "" && delivered != "" && answer.Phase != "final_answer") {
				// An unrecognized tail can neither match nor receive cached text.
				delivered, prefix = "", wsOutputPrefix{}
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
	// Keep provider extensions. Only transport metadata and rebuilt history
	// may vary for a safe acknowledgement. Option drift remains a conflict.
	for _, key := range []string{"input", "previous_response_id", "client_metadata", "stream", "stream_options", "generate", "stream_id", "event_id"} {
		delete(fields, key)
	}
	options, err := common.Marshal(fields)
	if err != nil {
		return nil
	}
	step := &wsRetryStep{
		key: "ws:step:" + common.GenerateHMAC(string(scope)), owner: wsRetryPending + strconv.FormatInt(time.Now().Unix(), 10) + ":" + common.NewRequestId(),
		codex: codex, tailCount: tailCount, options: common.GenerateHMAC(string(options)),
		delivered: delivered, prefix: prefix, input: items,
	}
	if req.PreviousResponseID != "" {
		step.parent = common.GenerateHMAC("responses-parent:" + req.PreviousResponseID)
	}
	if common.RedisEnabled {
		step.redis = common.RDB
	}
	return step
}

// BeginResponsesHTTP guards both the ordinary relay and the Responses task
// bridge before pre-consumption. Only a normal streaming request can
// acknowledge a completed answer. A task may never consume a text receipt.
func BeginResponsesHTTP(c *gin.Context, info *relaycommon.RelayInfo, req *dto.OpenAIResponsesRequest, body []byte) (func(), *types.NewAPIError) {
	stream := req != nil && c.Request != nil && req.IsStream(c.Request)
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
	previous, err := step.claim()
	if err == nil && stream && previous != "" && step.codex {
		previous, err = step.awaitSettlement(c.Request.Context(), previous)
		if err == nil && step.canRecover(previous) && c.Request.Context().Err() == nil {
			// Only one full-history HTTP fallback may replace an interrupted
			// attempt. A second disconnect cannot mint another permission.
			step.recoveryClaim = previous
			previous, err = step.claim()
			if err == nil && previous == "" {
				step.logRetry("http_stream", "resuming_interrupted")
			}
		}
	}
	if err != nil {
		return nil, retryStoreUnavailable()
	}
	if previous != "" {
		if !stream {
			apiErr := duplicateResponsesRequest(previous)
			step.logRetry("http", string(apiErr.GetErrorCode()))
			return nil, apiErr
		}
		terminal, apiErr := step.restore(previous, create)
		if apiErr != nil {
			step.logRetry("http_stream", string(apiErr.GetErrorCode()))
			return nil, apiErr
		}
		info.ResponsesRestored = true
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
			step.logRetry("http_stream", "terminal_written")
		} else {
			step.logRetry("http_stream", "terminal_write_failed")
		}
		return nil, nil
	}
	info.ResponsesRetryGuard = true
	if stream {
		info.ResponsesCompleted = func(data []byte) {
			step.httpReceipt = step.completionReceipt(data)
		}
	}
	return func() {
		info.ResponsesCompleted = nil
		// A partial wallet debit on disconnect is not a successful terminal.
		completed := info.StreamStatus != nil && info.StreamStatus.ResponseOutcome() == string(relaycommon.ResponseOutcomeCompleted)
		if stream && info.StreamStatus != nil && info.StreamStatus.EndedWithoutEvent() && !info.ResponsesSettled {
			step.interrupted = true
		}
		uncertain := info.ResponsesBillingUncertain()
		step.finish(info.ResponsesPossiblySent || info.ResponsesSettled || uncertain, info.ResponsesSettled && completed && !uncertain, nil)
	}, nil
}

// Only log duplicate decisions, never a raw request, token, response ID or
// Redis key. A server-side write is not proof of delivery to the user.
func (step *wsRetryStep) logRetry(transport, outcome string) {
	tag := common.GenerateHMAC("responses-retry-log:" + step.key)[:16]
	common.SysLog("responses_retry transport=" + transport + " outcome=" + outcome + " step=" + tag)
}

func retryStoreUnavailable() *types.NewAPIError {
	return types.NewErrorWithStatusCode(errors.New("cannot verify response retry state"), types.ErrorCodeUpdateDataError, http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
}

// An old owner token, an expired receipt or corrupt data cannot establish
// that the answer was generated. All of them still prevent a fresh dispatch.
func decodeWSReceipt(value string) (wsReceipt, bool) {
	marker := ""
	payload := value
	if !strings.HasPrefix(value, "{") {
		for _, tag := range []string{wsReasoningReceipt, wsSequenceReceipt} {
			if strings.HasPrefix(value, tag) {
				marker = tag
				payload = value[len(tag):]
				break
			}
		}
	}
	var r wsReceipt
	ok := strings.HasPrefix(payload, "{") && common.UnmarshalJsonStr(payload, &r) == nil &&
		r.ID != "" && len(r.ID) <= 256 && r.Output != "" && r.InputHash != "" && r.InputCount > 0 && r.Options != "" &&
		marker == r.marker() && (r.Reasoning == "" || r.Sequence == "")
	return r, ok
}

func duplicateResponsesRequest(previous string) *types.NewAPIError {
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

func (step *wsRetryStep) claim() (string, error) {
	if step.redis == nil {
		if common.RedisEnabled {
			return "", errors.New("retry store unavailable")
		}
		if step.recoveryClaim != "" {
			if localWSSteps.CompareAndSwap(step.key, step.recoveryClaim, step.owner) {
				return "", nil
			}
			return step.previous(context.Background())
		}
		if value, hit := localWSSteps.LoadOrStore(step.key, step.owner); hit {
			return value.(string), nil
		}
		// The owning request always releases or replaces the claim in its defer.
		return "", nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var ok bool
	var err error
	if step.recoveryClaim == "" {
		ok, err = step.redis.SetNX(ctx, step.key, step.owner, wsClaimTTL).Result()
	} else {
		const take = `if redis.call('GET',KEYS[1]) ~= ARGV[1] or redis.call('PTTL',KEYS[1]) <= tonumber(ARGV[3]) then return 0 end
redis.call('SET',KEYS[1],ARGV[2],'PX',ARGV[4])
return 1`
		ok, err = step.redis.Eval(ctx, take, []string{step.key}, step.recoveryClaim, step.owner, (wsClaimTTL - wsReceiptTTL).Milliseconds(), wsClaimTTL.Milliseconds()).Bool()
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
			n, err := step.redis.Eval(ctx, renewWSClaim, []string{step.key}, step.owner, wsClaimTTL.Milliseconds()).Int()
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
func (step *wsRetryStep) previous(ctx context.Context) (string, error) {
	if step.redis == nil {
		if value, ok := localWSSteps.Load(step.key); ok {
			return value.(string), nil
		}
		return wsRetryBlocked, nil
	}
	const read = `local value = redis.call('GET',KEYS[1])
if not value then return ARGV[2] end
if string.sub(value,1,string.len(ARGV[3])) == ARGV[3] then return value end
if redis.call('PTTL',KEYS[1]) <= tonumber(ARGV[1]) then return ARGV[2] end
return value`
	value, err := step.redis.Eval(ctx, read, []string{step.key}, (wsClaimTTL - wsReceiptTTL).Milliseconds(), wsRetryBlocked, wsRetryPending).Text()
	if err == nil && value == "" {
		return "", errors.New("invalid retry receipt")
	}
	return value, err
}

const renewWSClaim = `if redis.call('GET',KEYS[1]) ~= ARGV[1] then return 0 end
return redis.call('PEXPIRE',KEYS[1],ARGV[2])`

func (step *wsRetryStep) publish(value string) {
	if step.stopRenewal != nil {
		step.stopRenewal()
		step.stopRenewal = nil
	}
	if step.redis == nil {
		key := step.key
		if value == "" {
			localWSSteps.CompareAndDelete(key, step.owner)
			return
		}
		if localWSSteps.CompareAndSwap(key, step.owner, value) {
			if value != wsRetryBlocked {
				time.AfterFunc(wsReceiptTTL, func() { localWSSteps.CompareAndSwap(key, value, wsRetryBlocked) })
			}
			time.AfterFunc(wsClaimTTL, func() {
				// Both timers may be ready when a suspended process resumes.
				if !localWSSteps.CompareAndDelete(key, value) {
					localWSSteps.CompareAndDelete(key, wsRetryBlocked)
				}
			})
		}
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	const finish = `if redis.call('GET',KEYS[1]) ~= ARGV[1] then return 0 end
 if ARGV[2] == '' then return redis.call('DEL',KEYS[1]) end
 redis.call('SET',KEYS[1],ARGV[2],'PX',ARGV[3])
 return 1`
	if n, err := step.redis.Eval(ctx, finish, []string{step.key}, step.owner, value, wsClaimTTL.Milliseconds()).Int(); err != nil || n != 1 {
		common.SysError("WebSocket retry receipt could not be published")
	}
}

// The process-local cache key binds a delta to its exact warmup input.
// A matching last step or parent ID alone is not sufficient to supply text.
func responsesHistoryDigest(input []any) string {
	data, err := common.Marshal(input)
	if err != nil || len(input) == 0 {
		return ""
	}
	return common.GenerateHMAC("ws-history:" + string(data))
}

func (step *wsRetryStep) finish(dispatched, success bool, terminal *responsesWSMessage) {
	if !dispatched {
		step.publish(step.recoveryClaim)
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
	if !success && step.interrupted && step.codex && step.tailCount == 0 && step.recoveryClaim == "" {
		if proof, ok := step.inputProof(); ok {
			data, err := common.Marshal(proof)
			if err == nil {
				value = wsInterrupted + string(data)
			}
		}
	}
	step.publish(value)
}

// A completion proves one final text answer and every preceding output item.
// Never acknowledge a partial sequence or replay a tool.
func (step *wsRetryStep) completionReceipt(body []byte) string {
	var event struct {
		Type     string `json:"type"`
		Response struct {
			ID     string              `json:"id"`
			Status string              `json:"status"`
			Output []common.RawMessage `json:"output"`
			Usage  struct {
				Input  int `json:"input_tokens"`
				Output int `json:"output_tokens"`
				Total  int `json:"total_tokens"`
			} `json:"usage"`
		} `json:"response"`
	}
	if common.UnmarshalNoCopy(body, &event) != nil || event.Type != "response.completed" {
		return wsRetryBlocked
	}
	r := event.Response
	if r.ID == "" || len(r.ID) > 256 || r.Status != "completed" || len(r.Output) < 1 || len(r.Output) > wsMaxReceiptItems || len(step.input) == 0 {
		return wsRetryBlocked
	}
	var answer wsRetryItem
	if common.UnmarshalStrict(r.Output[len(r.Output)-1], &answer) != nil {
		return wsRetryBlocked
	}
	output := answer.textDigest()
	if output == "" {
		return wsRetryBlocked
	}
	var prefix wsOutputPrefix
	if len(r.Output) > 1 {
		items := make([]any, len(r.Output)-1)
		for i := range items {
			if common.DecodeJsonNumbers(bytes.NewReader(r.Output[i]), &items[i]) != nil {
				return wsRetryBlocked
			}
		}
		var valid bool
		prefix, valid = responsesOutputPrefix(items)
		if !valid || (prefix.Sequence != "" && (!step.codex || answer.Phase != "final_answer")) {
			return wsRetryBlocked
		}
	}
	proof, ok := step.inputProof()
	if !ok {
		return wsRetryBlocked
	}
	proof.ID, proof.Output, proof.wsOutputPrefix = r.ID, output, prefix
	proof.InputTokens, proof.OutputTokens, proof.TotalTokens = r.Usage.Input, r.Usage.Output, r.Usage.Total
	data, err := common.Marshal(proof)
	if err != nil {
		return wsRetryBlocked
	}
	item := r.Output[len(r.Output)-1]
	if step.codex && (step.parent == "" || step.historyDigest != "") && len(item) <= 32<<10 && answer.ID != "" {
		// Rebuild only the validated public fields. Do not cache other wire
		// bytes or allow duplicate JSON fields to change replay semantics.
		visible := map[string]any{"type": "message", "id": answer.ID, "role": "assistant", "status": "completed",
			"content": []any{map[string]any{"type": "output_text", "text": answer.Content[0].Text, "annotations": []string{}}}}
		if answer.Phase != "" {
			visible["phase"] = answer.Phase
		}
		if data, err := common.Marshal(visible); err == nil && len(data) <= 32<<10 {
			step.finalText = data
		}
	}
	return prefix.marker() + string(data)
}

func (step *wsRetryStep) inputProof() (wsReceipt, bool) {
	input, err := common.Marshal(step.input)
	if err != nil || len(step.input) == 0 {
		return wsReceipt{}, false
	}
	return wsReceipt{Parent: step.parent, Options: step.options, InputHash: common.GenerateHMAC(string(input)), InputCount: len(step.input)}, true
}

func (step *wsRetryStep) matchesInput(r wsReceipt) bool {
	if r.InputCount <= 0 || len(step.input) < r.InputCount || r.Options != step.options ||
		(step.parent != "" && step.parent != r.Parent) ||
		(len(step.input) != r.InputCount && (r.Parent == "" || step.parent != "")) {
		return false
	}
	suffix, err := common.Marshal(step.input[len(step.input)-r.InputCount:])
	return err == nil && common.GenerateHMAC(string(suffix)) == r.InputHash
}

func (step *wsRetryStep) canRecover(value string) bool {
	data, ok := strings.CutPrefix(value, wsInterrupted)
	var r wsReceipt
	return ok && step.codex && step.parent == "" && step.tailCount == 0 &&
		common.UnmarshalJsonStr(data, &r) == nil && step.matchesInput(r) &&
		(r.Parent == "" || len(step.input) > r.InputCount)
}

// A request that raced the last event can join a completed response. Only
// observe the original owner. Cancellation or a missing key never grants it.
func (step *wsRetryStep) awaitSettlement(ctx context.Context, value string) (string, error) {
	if !strings.HasPrefix(value, wsRetryPending) {
		return value, nil
	}
	wait, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	for _, d := range []time.Duration{100, 250, 500, 1000} {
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
	// Give a stream retrying a live turn a chance to reconnect instead
	// of making Codex stop on the first conflict. A crashed owner must
	// not keep a client retrying indefinitely.
	if stamp, pending := strings.CutPrefix(value, wsRetryPending); pending && step.codex {
		start, _, _ := strings.Cut(stamp, ":")
		if sec, err := strconv.ParseInt(start, 10, 64); err == nil {
			if age := time.Since(time.Unix(sec, 0)); age >= 0 && age < 30*time.Second {
				return nil, types.NewErrorWithStatusCode(errors.New("上一次回复还在处理中，请稍候。如果对话没有自动恢复，请稍后手动重试。"), types.ErrorCode("responses_in_progress"), http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
			}
		}
	}
	receipt, valid := decodeWSReceipt(value)
	if !valid || !step.matchesInput(receipt) || receipt.wsOutputPrefix != step.prefix {
		return nil, duplicateResponsesRequest(value)
	}
	if step.delivered != receipt.Output {
		if !step.codex || step.delivered != "" || (step.tailCount > 0 && step.prefix == (wsOutputPrefix{})) || step.parent != "" {
			return nil, duplicateResponsesRequest(value)
		}
		history := ""
		if receipt.Parent != "" {
			// matchesInput only verified the delta. Bind the rest of the
			// rebuilt input to the exact warmup observed by the owner.
			history = responsesHistoryDigest(step.input[:len(step.input)-receipt.InputCount])
			if history == "" {
				return nil, duplicateResponsesRequest(value)
			}
		}
		item, found, err := recentResponseText.Get(common.GenerateHMAC(step.key + value + history))
		if err != nil || !found {
			return nil, duplicateResponsesRequest(value)
		}
		output := map[string]any{"type": "response.output_item.done", "output_index": step.tailCount, "item": common.RawMessage(item)}
		if create.StreamID != "" {
			output["stream_id"] = create.StreamID
		}
		step.replay, err = common.Marshal(output)
		if err != nil {
			return nil, duplicateResponsesRequest(value)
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
	if step.codex {
		current, readErr := step.awaitSettlement(ctx, value)
		if readErr != nil {
			return retryStoreUnavailable()
		}
		value = current
		if step.canRecover(value) {
			state.closeCode, state.closeReason = websocket.CloseTryAgainLater, "retry with full input"
			step.logRetry("ws", "awaiting_http_recovery")
			return types.NewErrorWithStatusCode(errors.New("连接暂时中断，正在尝试恢复，请稍候。"), types.ErrorCodeDoRequestFailed, http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
		}
	}
	terminal, err := step.restore(value, create)
	if err != nil {
		step.logRetry("ws", string(err.GetErrorCode()))
		return err
	}
	step.logRetry("ws", "terminal_ready")
	state.terminal = terminal
	// This transport does not own the original upstream response chain.
	// Force the next turn to send its complete history.
	state.closeCode, state.closeReason = websocket.CloseServiceRestart, "completion restored"
	return nil
}
