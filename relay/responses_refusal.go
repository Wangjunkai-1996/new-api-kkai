package relay

import (
	"crypto/hmac"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
)

// Old readers wait on pending: instead of treating an unfamiliar value as
// permission to generate again. This is not an active execution lease.
const responsesRefusal = responsesRetryPending + "refusal-v1:"
const responsesRefusalTTL = 30 * time.Second

func responsesPending(value string) bool {
	return strings.HasPrefix(value, responsesRetryPending) && !strings.HasPrefix(value, responsesRefusal)
}

// The ordinary step key intentionally identifies only the latest tool batch.
// A refusal is much narrower. Compare the whole input and generation options
// before reusing it, and do that work only when writing or reading a refusal.
func (step *responsesRetryState) refusalDigest() string {
	if step.parent != "" || step.tailCount != 0 || step.compactSummary || len(step.input) == 0 {
		return ""
	}
	history := responsesHistoryDigest(step.input)
	if history == "" {
		return ""
	}
	groups, err := common.Marshal(step.refusalGroups)
	if err != nil {
		return ""
	}
	return common.GenerateHMAC("responses-refusal-input:" + step.key + ":" + step.options + ":" + history + ":" + string(groups))
}

func (step *responsesRetryState) refusalReceipt(info *relaycommon.RelayInfo) string {
	if !info.ResponsesRefused || !info.ResponsesObservedHTTP || info.RetryIndex != 0 || step.recoveryClaim != "" ||
		info.ResponsesPossiblySent || info.ResponsesSettled || info.ResponsesBillingUncertain() ||
		info.BillingHasReportedUsage || info.BillingFailureUsage != nil || info.MembershipHasBillableUsage ||
		info.MembershipViolationFee != 0 || info.MembershipChargedQuota != 0 ||
		info.ImageOutputCount != 0 || info.HasSendResponse() || info.ReceivedResponseCount != 0 {
		return ""
	}
	digest := step.refusalDigest()
	if digest == "" {
		return ""
	}
	// Bind the immutable record to its owner generation. A stale CAS must
	// not replace a newer refusal, even if both rejected the same input.
	data := digest + ":" + common.GenerateHMAC(step.owner)
	return responsesRefusal + data + ":" + common.GenerateHMAC("responses-refusal-record:"+step.key+":"+data)
}

func (step *responsesRetryState) resumeRefusal(value string, followOnly bool) *types.NewAPIError {
	record := strings.TrimPrefix(value, responsesRefusal)
	original, rest, _ := strings.Cut(record, ":")
	generation, proof, _ := strings.Cut(rest, ":")
	if len(original) != 64 || len(generation) != 64 ||
		!hmac.Equal([]byte(proof), []byte(common.GenerateHMAC("responses-refusal-record:"+step.key+":"+original+":"+generation))) {
		return retryStoreUnavailable()
	}
	digest := step.refusalDigest()
	if digest == "" {
		return responsesInProgress()
	}
	if digest == original {
		return responsesContinuationUnavailable()
	}
	// A step key alone can represent a cold tool delta. A replacement
	// needs its own complete history, even when previous_response_id is absent.
	if followOnly || !hasRefusalUserTurn(step.input) || (step.tools && completeToolBatchStart(step.input) < 0) {
		return responsesInProgress()
	}
	// A changed full input must still acquire the exact step it observed.
	// The old request was never dispatched, so use ordinary admission.
	step.recoveryClaim, step.regenerate = value, true
	current, err := step.claim()
	if err != nil {
		return retryStoreUnavailable()
	}
	if current != "" {
		return responsesInProgress()
	}
	step.recoveryClaim, step.regenerate = "", false
	return nil
}

func hasRefusalUserTurn(input []any) bool {
	for _, value := range input {
		item, _ := value.(map[string]any)
		if item["role"] == "user" && item["content"] != nil && (item["type"] == nil || item["type"] == "message") {
			return true
		}
	}
	return false
}
