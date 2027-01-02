package relay

import (
	"cmp"
	"fmt"
	"time"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

// Snapshot the protocol before HTTP error rendering. The existing step and
// billing records remain authoritative. Derive user outcomes offline.
type ResponsesResult struct {
	request, terminal, write string
	attempts                 int
	step                     *responsesRetryState
	restored                 bool
	info                     *relaycommon.RelayInfo
}

func (r *ResponsesResult) capture(info *relaycommon.RelayInfo) {
	r.info = info
	if info == nil {
		return
	}
	snap := info.StreamStatus.OutcomeSnapshot()
	r.terminal = string(snap.Response)
	if snap.ExpectsTerminal && r.terminal == "" {
		r.terminal = "missing"
	}
	if snap.Response == relaycommon.ResponseOutcomeIncomplete && (snap.IncompleteReason == "max_tokens" || snap.IncompleteReason == "max_output_tokens") {
		r.terminal = "token_limit"
	}
}

func (r *ResponsesResult) Dispatch(c *gin.Context, info *relaycommon.RelayInfo, err *types.NewAPIError) {
	r.capture(info)
	r.attempts++
	if err != nil && common.GetEnvOrDefaultBool("KKAI_RESPONSES_HTTP_LOGS", true) {
		common.SysLog(fmt.Sprintf("responses_dispatch request=%s ordinal=%d link=%s upstream_status=%d terminal=%s write=%s error=true", responsesRequestTag(c.GetString(common.RequestIdKey)), r.attempts, cmp.Or(info.ResponsesLink, "unknown"), info.ResponsesHTTPStatus, cmp.Or(r.terminal, "unknown"), cmp.Or(info.ResponsesWrite, "unknown")))
	}
}

func (r *ResponsesResult) FinishHTTP(c *gin.Context, info *relaycommon.RelayInfo, apiErr *types.NewAPIError) {
	r.request = responsesRequestTag(c.GetString(common.RequestIdKey))
	raw, _ := c.Get("responses_step")
	r.step, _ = raw.(*responsesRetryState)
	if info != nil {
		r.info, r.write, r.restored = info, info.ResponsesWrite, info.ResponsesRestored
	}
	cancelled := c.Request != nil && c.Request.Context().Err() != nil
	status := c.Writer.Status()
	if !common.GetEnvOrDefaultBool("KKAI_RESPONSES_HTTP_LOGS", true) {
		return
	}
	var code int
	var fields string
	if r.info != nil {
		fields = fmt.Sprintf(" settled=%t billing_uncertain=%t", r.info.ResponsesSettled, r.info.ResponsesBillingUncertain())
		if r.attempts > 0 && apiErr == nil {
			fields += fmt.Sprintf(" link=%s upstream_status=%d", cmp.Or(r.info.ResponsesLink, "unknown"), r.info.ResponsesHTTPStatus)
		}
	}
	if s := r.step; s != nil && s.obs.enabled {
		fields += s.traceFields() + s.obs.identity() + fmt.Sprintf(" regenerate=%t resume=%t", s.regenerate, s.receipt == "interrupted")
	}
	if apiErr != nil {
		code = apiErr.StatusCode
		fields += fmt.Sprintf(" safety_stop=%t", apiErr.GetErrorCode() == "responses_outcome_unknown")
	}
	common.SysLog(fmt.Sprintf("responses_result finished_us=%d transport=http request=%s%s dispatches=%d terminal=%s write=%s restored=%t context_closed_or_stop=%t status=%d error_status=%d failed=%t", time.Now().UnixMicro(), r.request, fields, r.attempts, cmp.Or(r.terminal, "unknown"), cmp.Or(r.write, "unknown"), r.restored, cancelled, status, code, apiErr != nil))
}
