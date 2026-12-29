package model

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

const (
	logOtherAdminInfoKey    = "admin_info"
	logOtherRootInfoKey     = "root_info"
	logOtherAuditInfoKey    = "audit_info"
	logOtherContentPartsKey = "content_parts"
)

// legacySensitiveLogOtherKeys are historical top-level fields that must never
// be written via SetPublic and must be stripped from user-visible projections.
var legacySensitiveLogOtherKeys = []string{
	"channel_id",
	"channel_name",
	"channel_type",
	"reject_reason",
}

type logOtherVisibility int

const (
	logOtherVisibilityUser logOtherVisibility = iota
	logOtherVisibilityAdmin
	logOtherVisibilityRoot
)

// LogOther separates usage-log metadata by the audience allowed to see it.
// Its maps stay private so callers cannot accidentally place privileged fields
// in the user-visible top level.
type LogOther struct {
	public    map[string]any
	adminInfo map[string]any
	rootInfo  map[string]any
	auditInfo map[string]any
}

func NewLogOther() *LogOther {
	return &LogOther{}
}

func isReservedLogOtherKey(key string) bool {
	switch key {
	case logOtherAdminInfoKey, logOtherRootInfoKey, logOtherAuditInfoKey:
		return true
	default:
		return slices.Contains(legacySensitiveLogOtherKeys, key)
	}
}

// SetPublic records metadata that log owners may receive from self/token log APIs.
// It rejects role-scoped and legacy-sensitive keys so new writers cannot recreate
// the historical channel/reject-reason leak.
func (o *LogOther) SetPublic(key string, value any) bool {
	if o == nil || key == "" || isReservedLogOtherKey(key) {
		return false
	}
	if o.public == nil {
		o.public = make(map[string]any)
	}
	o.public[key] = value
	return true
}

func (o *LogOther) MergePublic(values map[string]any) {
	for key, value := range values {
		o.SetPublic(key, value)
	}
}

// setContent stores structured content under content_parts, which the web
// console renders in the viewer's language, and returns the English text kept
// in the content column for exports and API callers.
func (o *LogOther) setContent(content any) string {
	var parts []*common.Message
	switch value := content.(type) {
	case nil:
		return ""
	case string:
		return value
	case *common.Message:
		if value != nil {
			parts = []*common.Message{value}
		}
	case []*common.Message:
		parts = value
	case map[string]any:
		// A single structured message also survives an outbox round trip.
		data, err := common.Marshal(value)
		var message common.Message
		if err != nil || common.Unmarshal(data, &message) != nil || message.Key == "" {
			return ""
		}
		parts = []*common.Message{&message}
	default:
		// Outbox JSON decoding restores structured messages as generic arrays.
		data, err := common.Marshal(content)
		if err != nil || common.Unmarshal(data, &parts) != nil {
			return ""
		}
	}
	if len(parts) == 0 {
		return ""
	}
	o.SetPublic(logOtherContentPartsKey, parts)
	texts := make([]string, 0, len(parts))
	for _, part := range parts {
		if part != nil {
			texts = append(texts, part.Error())
		}
	}
	return strings.Join(texts, ", ")
}

// ForSettlement isolates changes to the final amount and derived savings from
// the original usage snapshot. A rolled-back attempt may be retried at a
// different available balance.
func (o *LogOther) ForSettlement(charged int) *LogOther {
	if o == nil {
		return NewLogOther()
	}
	result := *o
	result.public = maps.Clone(o.public)
	result.adminInfo = maps.Clone(o.adminInfo)
	if result.adminInfo["violation_fee"] == true {
		result.SetAdmin("fee_quota", charged)
	}
	return &result
}

func (o *LogOther) SetAdmin(key string, value any) bool {
	if o == nil || key == "" {
		return false
	}
	if o.adminInfo == nil {
		o.adminInfo = make(map[string]any)
	}
	o.adminInfo[key] = value
	return true
}

func (o *LogOther) MergeAdmin(values map[string]any) {
	for key, value := range values {
		o.SetAdmin(key, value)
	}
}

func (o *LogOther) SetRoot(key string, value any) bool {
	if o == nil || key == "" {
		return false
	}
	if o.rootInfo == nil {
		o.rootInfo = make(map[string]any)
	}
	o.rootInfo[key] = value
	return true
}

func (o *LogOther) MergeRoot(values map[string]any) {
	for key, value := range values {
		o.SetRoot(key, value)
	}
}

func (o *LogOther) SetAudit(key string, value any) bool {
	if o == nil || key == "" {
		return false
	}
	if o.auditInfo == nil {
		o.auditInfo = make(map[string]any)
	}
	o.auditInfo[key] = value
	return true
}

func (o *LogOther) MergeAudit(values map[string]any) {
	for key, value := range values {
		o.SetAudit(key, value)
	}
}

func copyLogOtherMap(values map[string]any) map[string]any {
	if len(values) == 0 {
		return nil
	}
	copyValues := make(map[string]any, len(values))
	maps.Copy(copyValues, values)
	return copyValues
}

func (o *LogOther) toMap() map[string]any {
	result := make(map[string]any)
	if o == nil {
		return result
	}

	maps.Copy(result, o.public)
	if adminInfo := copyLogOtherMap(o.adminInfo); len(adminInfo) > 0 {
		result[logOtherAdminInfoKey] = adminInfo
	}
	if auditInfo := copyLogOtherMap(o.auditInfo); len(auditInfo) > 0 {
		result[logOtherAuditInfoKey] = auditInfo
	}
	if rootInfo := copyLogOtherMap(o.rootInfo); len(rootInfo) > 0 {
		result[logOtherRootInfoKey] = rootInfo
	}
	return result
}

func (o *LogOther) jsonString() string {
	if o == nil {
		return ""
	}
	data, err := common.Marshal(o.toMap())
	if err != nil {
		common.SysError(common.LogText("failed to marshal log other: %s", err.Error()))
		return ""
	}
	return string(data)
}

// JSONString returns the complete stored representation, including all
// privileged scopes. API projections must use the role-specific formatter.
func (o *LogOther) JSONString() string {
	return o.jsonString()
}

// Snapshot returns a detached top-level view for tests and read-only
// inspection. Mutating it cannot add or replace fields in LogOther.
func (o *LogOther) Snapshot() map[string]any {
	if o == nil {
		return nil
	}
	return o.toMap()
}

func (o *LogOther) MarshalJSON() ([]byte, error) {
	return common.Marshal(o.toMap())
}

// UnmarshalJSON restores the scoped maps used by LogOther. The fields are
// intentionally private so the type can enforce visibility when new metadata
// is written; implementing the inverse here keeps those guarantees intact
// when a consume-log payload is persisted and read back from an outbox.
func (o *LogOther) UnmarshalJSON(data []byte) error {
	if o == nil {
		return nil
	}
	var values map[string]json.RawMessage
	if err := common.Unmarshal(data, &values); err != nil {
		return err
	}

	o.public = nil
	o.adminInfo = nil
	o.rootInfo = nil
	o.auditInfo = nil
	for key, raw := range values {
		switch key {
		case logOtherAdminInfoKey:
			var scoped map[string]any
			if err := common.Unmarshal(raw, &scoped); err != nil {
				return err
			}
			if len(scoped) > 0 {
				if o.adminInfo == nil {
					o.adminInfo = make(map[string]any)
				}
				maps.Copy(o.adminInfo, scoped)
			}
			continue
		case logOtherRootInfoKey:
			var scoped map[string]any
			if err := common.Unmarshal(raw, &scoped); err != nil {
				return err
			}
			if len(scoped) > 0 {
				if o.rootInfo == nil {
					o.rootInfo = make(map[string]any)
				}
				maps.Copy(o.rootInfo, scoped)
			}
			continue
		case logOtherAuditInfoKey:
			var scoped map[string]any
			if err := common.Unmarshal(raw, &scoped); err != nil {
				return err
			}
			if len(scoped) > 0 {
				if o.auditInfo == nil {
					o.auditInfo = make(map[string]any)
				}
				maps.Copy(o.auditInfo, scoped)
			}
			continue
		default:
			if slices.Contains(legacySensitiveLogOtherKeys, key) {
				var value any
				if err := common.Unmarshal(raw, &value); err != nil {
					return err
				}
				if o.adminInfo == nil {
					o.adminInfo = make(map[string]any)
				}
				o.adminInfo[key] = value
				continue
			} else {
				if o.public == nil {
					o.public = make(map[string]any)
				}
				var value any
				if err := common.Unmarshal(raw, &value); err != nil {
					return err
				}
				o.public[key] = value
				continue
			}
		}
	}
	return nil
}

func normalizeLegacyRejectReason(values map[string]json.RawMessage) bool {
	rejectReason, ok := values["reject_reason"]
	if !ok {
		return false
	}

	adminInfo := make(map[string]json.RawMessage)
	if rawAdminInfo, exists := values[logOtherAdminInfoKey]; exists {
		_ = common.Unmarshal(rawAdminInfo, &adminInfo)
	}
	if adminInfo == nil {
		adminInfo = make(map[string]json.RawMessage)
	}
	if _, exists := adminInfo["reject_reason"]; !exists {
		adminInfo["reject_reason"] = rejectReason
	}
	encodedAdminInfo, err := common.Marshal(adminInfo)
	if err != nil {
		return false
	}
	values[logOtherAdminInfoKey] = encodedAdminInfo
	delete(values, "reject_reason")
	return true
}

// formatLogOtherJSON applies the role projection while keeping untouched JSON
// values as RawMessage. This preserves integers larger than JavaScript's safe
// range instead of round-tripping them through float64.
func formatLogOtherJSON(value string, visibility logOtherVisibility, useActualPricing bool) string {
	if value == "" {
		return ""
	}

	var values map[string]json.RawMessage
	if err := common.UnmarshalJsonStr(value, &values); err != nil {
		if visibility == logOtherVisibilityRoot {
			return value
		}
		return "{}"
	}

	changed := false
	var adminInfo map[string]json.RawMessage
	_ = common.Unmarshal(values[logOtherAdminInfoKey], &adminInfo)
	if useActualPricing {
		var actualExpression string
		if common.Unmarshal(adminInfo["actual_expr_b64"], &actualExpression) == nil && actualExpression != "" {
			values["expr_b64"] = adminInfo["actual_expr_b64"]
			changed = true
		}
	}
	streamStatus := values["stream_status"]
	if raw, exists := adminInfo["stream_status"]; exists {
		streamStatus = raw
	} else if len(streamStatus) > 0 && visibility != logOtherVisibilityUser {
		// Preserve legacy raw diagnostics for operators before sanitizing the
		// public summary consumed by both customer and admin UIs.
		if adminInfo == nil {
			adminInfo = make(map[string]json.RawMessage)
		}
		adminInfo["stream_status"] = streamStatus
		values[logOtherAdminInfoKey], _ = common.Marshal(adminInfo)
		changed = true
	}
	if len(streamStatus) > 0 {
		delete(values, "stream_status")
		if summary := publicStreamStatus(streamStatus); summary != nil {
			values["stream_status"] = summary
		}
		changed = true
	}
	if visibility == logOtherVisibilityUser {
		for _, key := range []string{logOtherAdminInfoKey, logOtherRootInfoKey, logOtherAuditInfoKey} {
			if _, exists := values[key]; exists {
				delete(values, key)
				changed = true
			}
		}
		for _, key := range legacySensitiveLogOtherKeys {
			if _, exists := values[key]; exists {
				delete(values, key)
				changed = true
			}
		}
	} else {
		changed = normalizeLegacyRejectReason(values) || changed
		if visibility == logOtherVisibilityAdmin {
			if _, exists := values[logOtherRootInfoKey]; exists {
				delete(values, logOtherRootInfoKey)
				changed = true
			}
		}
	}

	if !changed {
		return value
	}
	formatted, err := common.Marshal(values)
	if err != nil {
		if visibility == logOtherVisibilityRoot {
			return value
		}
		return "{}"
	}
	return string(formatted)
}

// publicStreamStatus allows only protocol enums and a count. Raw upstream
// errors can contain request content, endpoints or credentials and stay admin-only.
func publicStreamStatus(raw json.RawMessage) json.RawMessage {
	var source map[string]json.RawMessage
	if err := common.Unmarshal(raw, &source); err != nil {
		return nil
	}
	var status string
	if common.Unmarshal(source["status"], &status) != nil || (status != "ok" && status != "error") {
		return nil
	}
	summary := map[string]any{"status": status}
	var endReason string
	if common.Unmarshal(source["end_reason"], &endReason) == nil {
		switch endReason {
		case "done", "timeout", "client_gone", "scanner_error", "handler_stop", "eof", "panic", "ping_fail":
			summary["end_reason"] = endReason
		}
	}
	var responseStatus string
	if common.Unmarshal(source["response_status"], &responseStatus) == nil {
		switch responseStatus {
		case "completed", "failed", "incomplete", "cancelled":
			summary["response_status"] = responseStatus
		}
	}
	var errorCount int
	if common.Unmarshal(source["error_count"], &errorCount) == nil && errorCount >= 0 {
		summary["error_count"] = errorCount
	}
	encoded, _ := common.Marshal(summary)
	return encoded
}
