package relay

import (
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
)

// Keep only bounded labels and digests on the socket. A shadow observation
// cannot populate a claim, a turn marker or an HTTP hint.
type responsesWSShadow struct {
	fields, client, turn string
}

type responsesWSObservation struct {
	*responsesWSShadow
	inputBytes                           int
	frameOK, bound, signed, disconnected bool
}

// Count successful upgrades once, including connections that never send a
// create. The handshake precedes per-frame authentication and channel binding.
func observeResponsesHandshake(c *gin.Context) *responsesWSShadow {
	if !common.GetEnvOrDefaultBool("KKAI_RESPONSES_WS_SHADOW", true) {
		return nil
	}
	opened := time.Now().UnixMilli()
	h := c.Request.Header
	client := inspectResponsesClient(h)
	turn, turnClass := inspectResponsesTurn(c)
	fields := fmt.Sprintf(" shadow=v1 opened_ms=%d version=%s allowed=%t origin_ok=%t request_ok=%t turn_ok=%t redis=%t",
		opened, client.version, client.identity != "", client.originClass == "matched" || client.originClass == "normalized", client.requestOK, turn != "", common.RedisEnabled && common.RDB != nil)
	fields += fmt.Sprintf(" upgrade_ms=%d", c.GetInt64("responses_upgrade_ms"))
	fields += " ua_class=" + client.uaClass + " origin_class=" + client.originClass + " turn_class=" + turnClass + " first503_client=" + client.reason + " first503_mode=" + first503Mode()
	if turn != "" {
		fields += " turn_tag=" + common.GenerateHMAC("responses-shadow-turn:" + turn)[:16]
	}
	common.SysLog("responses_ws_handshake" + fields)
	return &responsesWSShadow{fields: fields, client: client.identity, turn: turn}
}

// Only the signed refusal branch supplies signed=true. Local failures and
// ordinary pre-accept errors can also end up classified as not_dispatched.
func (s *responsesWSShadow) observe(c *gin.Context, req *dto.OpenAIResponsesRequest, bound, signed, disconnected bool) *responsesWSObservation {
	var meta responsesTurn
	match := s.turn != "" && len(req.ClientMetadata) <= 8192 && common.Unmarshal(req.ClientMetadata, &meta) == nil && meta.key(c) == s.turn
	return &responsesWSObservation{responsesWSShadow: s, inputBytes: len(req.Input), frameOK: match,
		bound: bound, signed: signed, disconnected: disconnected}
}

// logFinish runs after the normal retry claim has been released or published.
// Do not keep the claim open while comparing a potentially large history.
func (s *responsesWSObservation) stepFields(step *wsRetryStep) string {
	fields := s.fields + fmt.Sprintf(" frame_ok=%t bound=%t signed=%t stopped=%t disconnected=%t",
		s.frameOK, s.bound, s.signed, step.stopped, s.disconnected)
	if !s.signed || step.stopped || s.disconnected || step.uncertain {
		return fields
	}
	if s.client != "" && s.frameOK {
		fields += " client_tag=" + common.GenerateHMAC("responses-shadow-client:" + step.key + ":" + s.client)[:16]
	}
	// No extra history work on successful requests. Limit both serialized
	// bytes and the number of per-item digest operations on signed refusals.
	switch {
	case s.inputBytes > 1<<20 || len(step.input) > 2048:
		return fields + " shape=oversize"
	case step.tailCount != 0 || len(step.input) == 0:
		return fields + " shape=tail"
	case step.parent != "" && step.historyDigest == "":
		return fields + " shape=unknown_parent"
	case step.parent != "":
		fields += " shape=delta"
	case step.tools:
		if completeToolBatchStart(step.input) < 0 {
			// A user question immediately after a complete local batch
			// still lacks server-side delivery proof. Never grant a hint.
			last, _ := step.input[len(step.input)-1].(map[string]any)
			if last["role"] == "user" && (last["type"] == nil || last["type"] == "message") && last["call_id"] == nil &&
				completeToolBatchStart(step.input[:len(step.input)-1]) >= 0 {
				return fields + " shape=tool_followup"
			}
			return fields + " shape=incomplete_batch"
		}
		fields += " shape=batch"
	default:
		last, _ := step.input[len(step.input)-1].(map[string]any)
		if last["role"] != "user" || (last["type"] != nil && last["type"] != "message") {
			return fields + " shape=other"
		}
		fields += " shape=user"
	}
	history := extendResponsesHistory(step.historyDigest, step.input)
	if history == "" {
		return fields
	}
	return fields + " input_tag=" + common.GenerateHMAC("responses-shadow-input:" + step.key + ":" + step.options + ":" + history)[:16]
}

// Count only a contiguous, complete set of local results. Reconstructed
// history must show the matching calls, including every parallel sibling.
func completeToolBatchStart(input []any) int {
	end := len(input)
	for end > 0 {
		item, _ := input[end-1].(map[string]any)
		if item["role"] != "developer" || item["call_id"] != nil || (item["type"] != nil && item["type"] != "message") {
			break
		}
		end--
	}
	results := make(map[string]string)
	for end > 0 {
		item, _ := input[end-1].(map[string]any)
		kind, _ := item["type"].(string)
		if kind != "function_call_output" && kind != "custom_tool_call_output" {
			break
		}
		id, _ := item["call_id"].(string)
		if id == "" || results[id] != "" || len(results) >= wsMaxReceiptItems ||
			(item["status"] != nil && item["status"] != "completed") {
			return -1
		}
		switch item["output"].(type) {
		case string, []any:
		default:
			return -1
		}
		results[id] = strings.TrimSuffix(kind, "_output")
		end--
	}
	if len(results) == 0 || end < len(results) {
		return -1
	}
	start := end - len(results)
	for _, raw := range input[start:end] {
		call, _ := raw.(map[string]any)
		id, _ := call["call_id"].(string)
		if results[id] == "" || results[id] != call["type"] {
			return -1
		}
	}
	if start > 0 {
		prev, _ := input[start-1].(map[string]any)
		kind, _ := prev["type"].(string)
		if strings.HasSuffix(kind, "_call") {
			return -1
		}
	}
	digest, _ := deliveredToolBatch(input[start:end])
	if digest == "" {
		return -1
	}
	return start
}
