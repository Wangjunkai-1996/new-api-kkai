package relay

import (
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
)

// Fixed labels only. Never emit the receipt, client IDs, input or Redis key.
func (step *wsRetryStep) traceFields() string {
	if step == nil {
		return ""
	}
	fields := " step=" + common.GenerateHMAC("responses-retry-log:" + step.key)[:16]
	if step.reason != "" {
		fields += " reason=" + step.reason
	}
	if step.attempt != "" {
		fields += " attempt=" + step.attempt
	}
	if step.compactSummary {
		fields += " compaction=summary"
	}
	return fields
}

func receiptKind(value string) string {
	payload := strings.TrimPrefix(value, wsDeltaProof)
	switch {
	case payload == wsRetryBlocked || strings.HasPrefix(payload, wsRetryBlocked+":") || strings.HasPrefix(payload, wsFresh):
		return "blocked"
	case payload == wsRetryStopped:
		return "stopped"
	case strings.HasPrefix(payload, wsRefusal):
		return "refused"
	case strings.HasPrefix(payload, wsPartial):
		return "partial"
	case strings.HasPrefix(payload, wsRetryPending):
		return "pending"
	case strings.HasPrefix(payload, wsInterrupted):
		return "interrupted"
	case strings.HasPrefix(payload, wsToolReceipt):
		return "tool_batch"
	case strings.HasPrefix(payload, wsSequenceReceipt):
		return "sequence"
	case strings.HasPrefix(payload, wsReasoningReceipt):
		return "reasoning"
	case strings.HasPrefix(payload, "{"):
		return "text"
	default:
		return "unknown"
	}
}

func (step *wsRetryStep) logRetry(transport, outcome string) {
	fields := step.traceFields() + step.observationFields()
	if step.observation != nil && (outcome == "awaiting_http_regeneration" || outcome == "awaiting_http_recovery") {
		fields += step.observation.stepFields(step)
	}
	if step.obs.match != "" {
		fields += " receipt_match=" + step.obs.match
	}
	if step.receipt != "" {
		age := "lt120"
		switch {
		case step.receipt == "pending":
			age = "pending"
		case step.receiptAge >= 10*time.Minute:
			age = "ge600"
		case step.receiptAge >= 5*time.Minute:
			age = "300_599"
		case step.receiptAge >= wsTakeoverTTL:
			age = "120_299"
		}
		fields += " receipt=" + step.receipt + " age_s=" + age
	}
	common.SysLog("responses_retry transport=" + transport + " outcome=" + outcome + fields + step.timing.Fields())
}

// Keep dispatch and settlement separate from the existing retry counters.
// A server-side completion does not prove that a client received the answer.
func (step *wsRetryStep) logFinish(value string, success bool) {
	if !step.codex {
		return
	}
	transport := "http"
	if step.ws {
		transport = "ws"
	} else if step.httpStream {
		transport = "http_stream"
	}
	outcome := "unconfirmed"
	switch {
	case value == "":
		outcome = "not_dispatched"
	case strings.HasPrefix(value, wsRefusal):
		outcome = "continuation_refused"
	case value == step.recoveryClaim:
		outcome = "returned_undispatched"
	case success && strings.HasPrefix(value, wsFresh):
		outcome = "completed_unsupported"
	case success:
		outcome = "completed"
	case step.stopped:
		outcome = "stop_requested"
	case step.recoveryClaim != "":
		outcome = "recovery_unconfirmed"
	case step.interrupted && step.replayBlocked:
		outcome = "unsafe_to_repeat"
	case step.interrupted && receiptKind(value) == "interrupted":
		outcome = "interrupted_no_output"
	}
	fields := step.traceFields() + " receipt=" + receiptKind(value)
	if step.obs.enabled {
		fields += step.observationFields() + " publish=" + step.obs.published
		fields += " dispatch=" + step.obs.dispatch + " settled_completion=" + strconv.FormatBool(step.obs.settled)
		if step.obs.published == "stored" {
			if tag := step.observeRecord(value); tag != "" {
				fields += " obs_write=" + tag
			}
		}
		if step.obs.tail != "" {
			fields += " output_count=" + strconv.Itoa(step.obs.items) + " output_kind=" + step.obs.tail + " output_changed=" + strconv.FormatBool(step.obs.outputChanged)
			if step.obs.detail != "" {
				fields += " receipt_detail=" + step.obs.detail
			}
		}
	}
	if step.tools {
		fields += " tools=true"
	}
	if step.uncertain {
		fields += " billing_uncertain=true"
	}
	if step.observation != nil {
		finished := time.Now().UnixMilli()
		fields += step.observation.stepFields(step) + " finished_ms=" + strconv.FormatInt(finished, 10)
	}
	common.SysLog("responses_step transport=" + transport + " outcome=" + outcome + fields + step.timing.Fields())
}
