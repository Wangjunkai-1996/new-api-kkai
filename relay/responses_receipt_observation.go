package relay

import (
	"cmp"
	"fmt"
	"strings"
	"time"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/gin-gonic/gin"
)

// Diagnostics never participate in a claim or become part of a stored receipt.
// Tags are scoped to the authenticated step. Missing evidence is not equality.
type responsesObservation struct {
	enabled                      bool
	inputBytes                   int
	published, readTag, inputTag string
	threadTag, turnTag           string
	requestTag                   string
	providerMetadata             bool
	outputChanged                bool
	dispatch, match              string
	settled                      bool
	detail, tail                 string
	items                        int
}

// Correlate HTTP attempts only within the same authenticated context
// and UTC day. This short tag has no role in deduplication or routing.
func observedResponsesThread(c *gin.Context, meta responsesTurn, now time.Time) string {
	if len(meta.Session) > 256 || len(meta.Thread) > 256 || meta.Thread == "" || meta.Session == "" {
		return ""
	}
	data, err := common.Marshal([]any{now.UTC().Format("2006-01-02"), c.GetInt64(string(constant.ContextKeyTenantID)), c.GetInt("id"), c.GetInt("token_id"), meta.Session, meta.Thread})
	if err != nil {
		return ""
	}
	return common.GenerateHMAC("responses-observed-thread:" + string(data))[:16]
}

func responsesRequestTag(id string) string {
	if id == "" {
		return "unknown"
	}
	return common.GenerateHMAC("responses-request:" + id)[:24]
}

func (obs *responsesObservation) identify(c *gin.Context, meta responsesTurn, now time.Time) {
	obs.requestTag = responsesRequestTag(c.GetString(common.RequestIdKey))
	obs.threadTag = observedResponsesThread(c, meta, now)
	if obs.threadTag == "" {
		return
	}
	if meta.Turn != "" && len(meta.Turn) <= 256 {
		obs.turnTag = common.GenerateHMAC("responses-turn:" + obs.threadTag + ":" + meta.Turn)[:24]
	}
}

func (obs *responsesObservation) identity() string {
	return " obs_thread=" + cmp.Or(obs.threadTag, "unknown") + " obs_turn=" + cmp.Or(obs.turnTag, "unknown")
}

func (step *responsesRetryState) observeRecord(value string) string {
	if !step.obs.enabled || value == "" || value == responsesRetryBlocked || responsesPending(value) || value == responsesRetryStopped {
		return ""
	}
	return common.GenerateHMAC("responses-observed-record:" + step.key + ":" + value)[:16]
}

func (step *responsesRetryState) observedInput() string {
	if step.obs.inputTag != "" {
		return step.obs.inputTag
	}
	switch {
	case step.obs.inputBytes > 1<<20 || len(step.input) > 2048:
		return "oversize"
	case step.parent != "" && step.historyDigest == "":
		return "unknown_parent"
	case len(step.input) == 0:
		return "empty"
	}
	history := extendResponsesHistory(step.historyDigest, step.input)
	if history == "" {
		return "unknown"
	}
	step.obs.inputTag = common.GenerateHMAC("responses-observed-input:" + step.key + ":" + history)[:16]
	return step.obs.inputTag
}

func (step *responsesRetryState) observationFields() string {
	if !step.obs.enabled {
		return ""
	}
	size := "lt64k"
	switch {
	case step.obs.inputBytes >= 4<<20:
		size = "ge4m"
	case step.obs.inputBytes >= 1<<20:
		size = "1m_4m"
	case step.obs.inputBytes >= 64<<10:
		size = "64k_1m"
	}
	fields := fmt.Sprintf(" obs_size=%s obs_input=%s obs_options=%s obs_tail=%t", size, step.observedInput(), common.GenerateHMAC("responses-observed-options:" + step.key + ":" + step.options)[:16], step.tailCount != 0)
	if step.obs.providerMetadata {
		fields += " receipt_metadata=validated"
	}
	fields += step.obs.identity()
	if step.obs.requestTag != "" {
		fields += " request=" + step.obs.requestTag
	}
	if step.obs.readTag != "" {
		fields += " obs_read=" + step.obs.readTag
	}
	return fields
}

func (step *responsesRetryState) observeCompletion(body []byte, output []common.RawMessage, invalid string) {
	if !step.obs.enabled {
		return
	}
	obs := &step.obs
	obs.items = min(len(output), responsesMaxReceiptItems+1)
	obs.tail = "none"
	obs.detail = invalid
	if len(output) == 0 {
		return
	}
	if len(body) > 1<<20 {
		obs.tail = "oversize"
		if invalid == "" {
			obs.detail = "oversize"
		}
		return
	}
	last := ojson.GetBytesNoCopy(output[len(output)-1], "type").Str
	obs.tail = "other"
	switch last {
	case "message", "function_call", "custom_tool_call", "reasoning", "web_search_call", "mcp_call", "tool_search_call":
		obs.tail = strings.Clone(last)
	}
	if invalid != "" || step.reason == "" {
		return
	}
	if step.reason == "missing_input" || step.reason == "invalid_tool_batch" {
		obs.detail = step.reason
		return
	}
	obs.detail = receiptRejectionDetail(output, step.reason)
}

// Inspect only a rejected, bounded output. No free-form field, key, type,
// argument, ID, error text, or receipt data is returned to the logger.
func receiptRejectionDetail(output []common.RawMessage, reason string) string {
	if len(output) == 0 || len(output) > responsesMaxReceiptItems {
		return "count"
	}
	seen := make(map[string]bool)
	prefix := false
	for i := len(output) - 1; i >= 0; i-- {
		item := ojson.GetBytesNoCopy(output[i], "@this")
		if !item.IsObject() {
			return "item_type"
		}
		kind := item.Get("type").Str
		switch kind {
		case "function_call", "custom_tool_call":
			if prefix || (reason != "unsupported_tool_batch" && reason != unverifiedToolOutput) {
				return "interleaved_tool"
			}
			arg := "arguments"
			if kind == "custom_tool_call" {
				arg = "input"
			}
			id := item.Get("call_id").Str
			if item.Get("call_id").Type != ojson.String && item.Get("call_id").Exists() {
				return "tool_call_id_type"
			}
			if id == "" {
				return "tool_call_id"
			}
			if seen[id] {
				return "tool_duplicate_id"
			}
			seen[id] = true
			if name := item.Get("name"); name.Exists() && name.Type != ojson.String {
				return "tool_name_type"
			}
			if item.Get("name").Str == "" {
				return "tool_name"
			}
			if !item.Get(arg).Exists() {
				return "tool_argument_missing"
			}
			if item.Get(arg).Type != ojson.String {
				return "tool_argument_type"
			}
			if item.Get(arg).Str == "" {
				return "tool_argument_empty"
			}
			if s := item.Get("status"); s.Exists() && s.Type != ojson.Null && s.Str != "completed" {
				return "tool_status"
			}
			for _, key := range []string{"metadata", "provider_metadata"} {
				if m := item.Get(key); m.Type != ojson.Null && !m.IsObject() {
					return "tool_" + key + "_type"
				}
			}
			if d := observedExtra(item, "type", "call_id", "name", "id", "namespace", "status", arg, "metadata", "provider_metadata"); d != "" {
				return "tool_" + d
			}
			for _, key := range []string{"namespace", "id"} {
				if f := item.Get(key); f.Exists() && f.Type != ojson.Null && f.Type != ojson.String {
					return "tool_field_type"
				}
			}
		case "reasoning":
			prefix = true
			if i == len(output)-1 {
				return "reasoning_tail"
			}
			if !common.GetEnvOrDefaultBool("KKAI_RESPONSES_REASONING_RECEIPTS", true) {
				return "reasoning_disabled"
			}
			if s := item.Get("status"); s.Exists() && s.Str != "completed" && !(reason == "unsupported_summary_prefix" && s.Type == ojson.Null) {
				if s.Type == ojson.Null {
					return "reasoning_status_null"
				}
				return "reasoning_status"
			}
			if d := observedExtra(item, "type", "id", "summary", "content", "encrypted_content", "status"); d != "" {
				return "reasoning_" + d
			}
		case "message":
			prefix = true
			pos := "message_"
			if i < len(output)-1 {
				pos = "commentary_"
				if item.Get("phase").Str != "commentary" {
					return "prefix_phase"
				}
			}
			if d := observedExtra(item, "type", "id", "role", "content", "phase", "status"); d != "" {
				return pos + d
			}
			if phase := item.Get("phase"); i == len(output)-1 && phase.Str != "" && phase.Str != "final_answer" {
				return "message_phase"
			}
			if item.Get("role").Str != "assistant" {
				return pos + "role"
			}
			if s := item.Get("status"); s.Exists() && s.Str != "" && s.Str != "completed" {
				return pos + "status"
			}
			content := item.Get("content")
			if !content.IsArray() {
				return pos + "content_type"
			}
			partCount := 0
			detail := ""
			content.ForEach(func(_, part ojson.Result) bool {
				partCount++
				switch {
				case partCount > responsesMaxReceiptItems:
					detail = "part_limit"
				case part.Get("type").Str != "output_text":
					detail = "part_type"
				case part.Get("text").Str == "":
					detail = "text"
				case part.Get("annotations.#").Int() > 0:
					detail = "annotations"
				case part.Get("logprobs.#").Int() > 0:
					detail = "logprobs"
				default:
					if d := observedExtra(part, "type", "text", "annotations", "logprobs"); d != "" {
						detail = "part_" + d
					}
				}
				return detail == ""
			})
			if partCount == 0 {
				return pos + "empty"
			}
			if detail != "" {
				return pos + detail
			}
			if reason == "unsupported_item" {
				return pos + "schema"
			}
		default:
			if i == len(output)-1 {
				return "other_tail"
			}
			return "other_prefix"
		}
	}
	return "schema"
}

func observedExtra(item ojson.Result, allowed ...string) string {
	reason := ""
	var seen uint32
	item.ForEach(func(k, v ojson.Result) bool {
		for i, key := range allowed {
			if k.Str == key {
				if seen&(1<<i) != 0 {
					reason = "duplicate_field"
					return false
				}
				seen |= 1 << i
				return true
			}
		}
		// Group known optional extensions by a fixed category, not by raw key.
		switch k.Str {
		case "output_index", "index":
			reason = "position"
		case "created_at", "completed_at", "started_at":
			reason = "timing"
		case "metadata", "provider_metadata":
			reason = "metadata"
		case "obfuscation", "padding":
			reason = "padding"
		case "execution", "tool_call_id", "tool_name", "tool_type":
			reason = "execution"
		case "end_turn":
			reason = "turn_marker"
		case "caller":
			reason = "caller_extension"
		case "channel":
			reason = "channel_extension"
		case "quality", "size":
			reason = "image_extension"
		default:
			reason = "unknown"
		}
		if v.Type == ojson.Null {
			reason += "_null"
		} else {
			reason += "_value"
		}
		return false
	})
	return reason
}
