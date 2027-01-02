package relay

import (
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
)

// Fixed labels only. Never emit the receipt, client IDs, input or Redis key.
func (step *responsesRetryState) traceFields() string {
	if step == nil {
		return ""
	}
	fields := " step=" + common.GenerateHMAC("responses-retry-log:" + step.key)[:16]
	if step.reason != "" {
		fields += " reason=" + step.reason
	}
	if step.compactSummary {
		fields += " compaction=summary"
	}
	return fields
}

func receiptKind(value string) string {
	payload := strings.TrimPrefix(value, responsesDeltaProof)
	switch {
	case payload == responsesRetryBlocked || strings.HasPrefix(payload, responsesRetryBlocked+":") || strings.HasPrefix(payload, responsesFresh):
		return "blocked"
	case payload == responsesRetryStopped:
		return "stopped"
	case strings.HasPrefix(payload, responsesRefusal):
		return "refused"
	case strings.HasPrefix(payload, responsesPartial):
		return "partial"
	case strings.HasPrefix(payload, responsesRetryPending):
		return "pending"
	case strings.HasPrefix(payload, responsesInterrupted):
		return "interrupted"
	case strings.HasPrefix(payload, responsesToolReceipt):
		return "tool_batch"
	case strings.HasPrefix(payload, responsesSequenceReceipt):
		return "sequence"
	case strings.HasPrefix(payload, responsesReasoningReceipt):
		return "reasoning"
	case strings.HasPrefix(payload, "{"):
		return "text"
	default:
		return "unknown"
	}
}

func (step *responsesRetryState) logRetry(transport, outcome string) {
	fields := step.traceFields() + step.observationFields()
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
		case step.receiptAge >= responsesTakeoverTTL:
			age = "120_299"
		}
		fields += " receipt=" + step.receipt + " age_s=" + age
	}
	common.SysLog("responses_retry transport=" + transport + " outcome=" + outcome + fields + step.timing.Fields())
}

// Keep dispatch and settlement separate from the existing retry counters.
// A server-side completion does not prove that a client received the answer.
func (step *responsesRetryState) logFinish(value string, success bool) {
	transport := "http"
	if step.httpStream {
		transport = "http_stream"
	}
	outcome := "unconfirmed"
	switch {
	case value == "":
		outcome = "not_dispatched"
	case strings.HasPrefix(value, responsesRefusal):
		outcome = "continuation_refused"
	case value == step.recoveryClaim:
		outcome = "returned_undispatched"
	case success && strings.HasPrefix(value, responsesFresh):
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
	common.SysLog("responses_step transport=" + transport + " outcome=" + outcome + fields + step.timing.Fields())
}
