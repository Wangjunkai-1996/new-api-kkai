package relay

import (
	"fmt"
	"regexp"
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

var responsesLogVersion = regexp.MustCompile(`^[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}(-(alpha|beta|rc)\.[0-9]{1,3}(\.[0-9]{1,3})?)?$`)

// Count successful upgrades once, including connections that never send a
// create. The handshake precedes per-frame authentication and channel binding.
func observeResponsesHandshake(c *gin.Context) *responsesWSShadow {
	if !common.GetEnvOrDefaultBool("KKAI_RESPONSES_WS_SHADOW", true) {
		return nil
	}
	opened := time.Now().UnixMilli()
	h := c.Request.Header
	client := inspectResponsesClient(h)
	version := client.version
	if len(version) > 32 || !responsesLogVersion.MatchString(version) {
		version = "other"
		if len(h.Values("User-Agent")) == 0 {
			version = "missing"
		}
	}
	uaClass := "parsed"
	product, _, _ := strings.Cut(h.Get("User-Agent"), " ")
	origin, _, hasVersion := strings.Cut(product, "/")
	switch {
	case len(h.Values("User-Agent")) == 0:
		uaClass = "missing"
	case len(h.Values("User-Agent")) > 1:
		uaClass = "multiple"
	case origin == "" || !hasVersion:
		uaClass = "product_format"
	case version == "other":
		uaClass = "version_format"
	}
	originClass := "matched"
	switch {
	case len(h.Values("Originator")) == 0:
		originClass = "missing"
	case len(h.Values("Originator")) > 1:
		originClass = "multiple"
	case !client.originOK:
		originClass = "mismatch"
	}
	turn := handshakeTurn(c)
	fields := fmt.Sprintf(" shadow=v1 opened_ms=%d version=%s allowed=%t origin_ok=%t request_ok=%t turn_ok=%t redis=%t",
		opened, version, client.allowed, client.originOK, client.requestOK, turn != "", common.RedisEnabled && common.RDB != nil)
	_, first503Class := first503Client(h)
	fields += " ua_class=" + uaClass + " origin_class=" + originClass + " first503_client=" + first503Class + " first503_mode=" + first503Mode()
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
		if !completeShadowToolBatch(step.input) {
			// A user question immediately after a complete local batch
			// still lacks server-side delivery proof. Never grant a hint.
			last, _ := step.input[len(step.input)-1].(map[string]any)
			if last["role"] == "user" && (last["type"] == nil || last["type"] == "message") && last["call_id"] == nil &&
				completeShadowToolBatch(step.input[:len(step.input)-1]) {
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
func completeShadowToolBatch(input []any) bool {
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
			return false
		}
		switch item["output"].(type) {
		case string, []any:
		default:
			return false
		}
		results[id] = strings.TrimSuffix(kind, "_output")
		end--
	}
	if len(results) == 0 || end < len(results) {
		return false
	}
	start := end - len(results)
	for _, raw := range input[start:end] {
		call, _ := raw.(map[string]any)
		id, _ := call["call_id"].(string)
		if results[id] == "" || results[id] != call["type"] {
			return false
		}
	}
	if start > 0 {
		prev, _ := input[start-1].(map[string]any)
		kind, _ := prev["type"].(string)
		if strings.HasSuffix(kind, "_call") {
			return false
		}
	}
	digest, _ := deliveredToolBatch(input[start:end])
	return digest != ""
}
