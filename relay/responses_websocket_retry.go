package relay

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/redis/go-redis/v9"
)

// Only the gateway that claimed this step can publish a receipt. No prompt,
// assistant text, API key or client-provided identifier is stored in Redis.
const wsReceiptTTL = 2 * time.Minute
const wsClaimTTL = 30 * time.Minute
const wsRetryBlocked = "blocked"

type wsRetryStep struct {
	key, owner, options, delivered, parent string
	input                                  []any
	redis                                  *redis.Client
	stopRenewal                            func()
}

type wsReceipt struct {
	ID           string
	Options      string
	Output       string
	Parent       string
	InputHash    string
	InputCount   int
	InputTokens  int
	OutputTokens int
	TotalTokens  int
}

type wsRetryItem struct {
	Type    string `json:"type"`
	Role    string `json:"role"`
	Status  string `json:"status"`
	Phase   string `json:"phase"`
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
}

func (item wsRetryItem) textDigest() string {
	if (item.Status != "" && item.Status != "completed") || (item.Phase != "" && item.Phase != "final_answer") {
		return ""
	}
	if item.Type != "message" || item.Role != "assistant" || len(item.Content) != 1 || item.Content[0].Type != "output_text" || item.Content[0].Text == "" {
		return ""
	}
	return common.GenerateHMAC("ws-output:" + item.Content[0].Text)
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
	var items []any
	var identity []string
	if common.Unmarshal(req.ClientMetadata, &meta) == nil && meta.Session != "" && meta.Thread != "" && meta.Turn != "" {
		var input any
		if common.DecodeJsonNumbers(bytes.NewReader(req.Input), &input) != nil {
			return nil
		}
		items, _ = input.([]any)
		if len(items) == 0 {
			items = []any{input}
		}
		// Codex may append already delivered output when rebuilding a chain.
		// Only an exact single text answer can authorize a completion receipt.
		end := len(items)
		for end > 1 {
			last, _ := items[end-1].(map[string]any)
			kind, _ := last["type"].(string)
			if last["role"] != "assistant" && kind != "reasoning" && !strings.HasSuffix(kind, "_call") {
				break
			}
			if end == len(items) {
				data, _ := common.Marshal(last)
				var answer wsRetryItem
				if common.Unmarshal(data, &answer) == nil {
					delivered = answer.textDigest()
				}
			} else if kind != "reasoning" {
				delivered = ""
			}
			end--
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
	step := &wsRetryStep{key: "ws:step:" + common.GenerateHMAC(string(scope)), owner: common.NewRequestId(), options: common.GenerateHMAC(string(options)), delivered: delivered, input: items}
	if req.PreviousResponseID != "" {
		step.parent = common.GenerateHMAC("responses-parent:" + req.PreviousResponseID)
	}
	if common.RedisEnabled {
		step.redis = common.RDB
	}
	return step
}

// BeginResponsesHTTP guards both the ordinary relay and the Responses task
// bridge before pre-consumption. An HTTP retry cannot acknowledge a WS stream.
func BeginResponsesHTTP(c *gin.Context, info *relaycommon.RelayInfo, req *dto.OpenAIResponsesRequest, body []byte) (func(), *types.NewAPIError) {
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
	step := responsesRetryStep(c, responsesWSCreateRequest{Request: *req, Body: body})
	if step == nil {
		return nil, nil
	}
	previous, err := step.claim()
	if err != nil {
		return nil, retryStoreUnavailable()
	}
	if previous != "" {
		return nil, duplicateResponsesRequest()
	}
	info.ResponsesRetryGuard = true
	return func() {
		// A partial wallet debit on disconnect is not a successful terminal.
		completed := !info.IsStream || (info.StreamStatus != nil && info.StreamStatus.ResponseOutcome() == string(relaycommon.ResponseOutcomeCompleted))
		step.finish(info.ResponsesPossiblySent, info.ResponsesSettled && completed && !info.BillingOutcomeUnknown, nil)
	}, nil
}

func retryStoreUnavailable() *types.NewAPIError {
	return types.NewErrorWithStatusCode(errors.New("cannot verify response retry state"), types.ErrorCodeUpdateDataError, http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
}

func duplicateResponsesRequest() *types.NewAPIError {
	return types.NewErrorWithStatusCode(errors.New("duplicate response.create: the original request is pending or its completion cannot be safely restored. No new generation was started"), types.ErrorCodeInvalidRequest, http.StatusConflict, types.ErrOptionWithSkipRetry())
}

// Standalone installations without Redis coordinate only within this process.
var localWSSteps sync.Map

func (step *wsRetryStep) claim() (string, error) {
	if step.redis == nil {
		if common.RedisEnabled {
			return "", errors.New("retry store unavailable")
		}
		if value, hit := localWSSteps.LoadOrStore(step.key, step.owner); hit {
			return value.(string), nil
		}
		// The owning request always releases or replaces the claim in its defer.
		return "", nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	ok, err := step.redis.SetNX(ctx, step.key, step.owner, wsClaimTTL).Result()
	if err != nil {
		return "", err
	}
	if !ok {
		// Use Redis's clock across slots. After two minutes the key only
		// prevents a second dispatch, even with a matching answer.
		const previous = `if redis.call('PTTL',KEYS[1]) <= tonumber(ARGV[1]) then return ARGV[2] end
 return redis.call('GET',KEYS[1])`
		value, err := step.redis.Eval(ctx, previous, []string{step.key}, (wsClaimTTL - wsReceiptTTL).Milliseconds(), wsRetryBlocked).Text()
		if err == nil && value == "" {
			err = errors.New("invalid retry receipt")
		}
		return value, err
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

func (step *wsRetryStep) finish(dispatched, success bool, terminal *responsesWSMessage) {
	if !dispatched {
		step.publish("")
		return
	}
	// Unknown outcomes stay fenced. Only a completed, settled plain text
	// message can be acknowledged without replaying content or tool calls.
	var event struct {
		Type     string `json:"type"`
		Response struct {
			ID     string        `json:"id"`
			Status string        `json:"status"`
			Output []wsRetryItem `json:"output"`
			Usage  struct {
				Input  int `json:"input_tokens"`
				Output int `json:"output_tokens"`
				Total  int `json:"total_tokens"`
			} `json:"usage"`
		} `json:"response"`
	}
	var receipt wsReceipt
	if success && terminal != nil && common.Unmarshal(terminal.body, &event) == nil && event.Type == "response.completed" {
		r := event.Response
		if r.ID != "" && len(r.ID) <= 256 && r.Status == "completed" && len(r.Output) == 1 {
			if input, err := common.Marshal(step.input); err == nil {
				receipt = wsReceipt{
					ID: r.ID, Parent: step.parent, Options: step.options, Output: r.Output[0].textDigest(),
					InputHash: common.GenerateHMAC(string(input)), InputCount: len(step.input),
					InputTokens: r.Usage.Input, OutputTokens: r.Usage.Output, TotalTokens: r.Usage.Total,
				}
			}
		}
	}
	if receipt.Output == "" {
		step.publish(wsRetryBlocked)
		return
	}
	data, _ := common.Marshal(receipt)
	step.publish(string(data))
}

func (step *wsRetryStep) resume(value string, create responsesWSCreateRequest, state *responsesWSCallState) *types.NewAPIError {
	var receipt wsReceipt
	matched := step.delivered != "" && common.UnmarshalJsonStr(value, &receipt) == nil && receipt.ID != "" &&
		receipt.Options == step.options && receipt.Output == step.delivered &&
		receipt.InputCount > 0 && len(step.input) >= receipt.InputCount &&
		(step.parent == "" || step.parent == receipt.Parent) &&
		(len(step.input) == receipt.InputCount || (receipt.Parent != "" && step.parent == ""))
	if matched {
		suffix, err := common.Marshal(step.input[len(step.input)-receipt.InputCount:])
		matched = err == nil && common.GenerateHMAC(string(suffix)) == receipt.InputHash
	}
	if !matched {
		return duplicateResponsesRequest()
	}
	// The client already supplied the exact answer. Acknowledge only the
	// missing terminal. Replaying output items would duplicate the answer.
	event := map[string]any{"type": "response.completed", "response": map[string]any{"id": receipt.ID, "model": create.Request.Model, "status": "completed", "output": []any{}, "usage": map[string]int{"input_tokens": receipt.InputTokens, "output_tokens": receipt.OutputTokens, "total_tokens": receipt.TotalTokens}}}
	if create.StreamID != "" {
		event["stream_id"] = create.StreamID
	}
	body, err := common.Marshal(event)
	if err != nil {
		return types.NewError(err, types.ErrorCodeBadResponse, types.ErrOptionWithSkipRetry())
	}
	state.terminal = &responsesWSMessage{kind: websocket.TextMessage, body: body}
	// This transport does not own the original upstream response chain.
	// Force the next turn to send its complete history.
	state.closeCode, state.closeReason = websocket.CloseServiceRestart, "completion restored"
	return nil
}
