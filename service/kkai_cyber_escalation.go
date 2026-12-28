package service

import (
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

const (
	cyberKeyCooldown  = "key_cooldown_60s"
	cyberUserCooldown = "user_cooldown_10m"
	cyberUserHour     = "user_cooldown_1h"
)

// The caller holds the user lock and has verified both fingerprints. Only
// synchronous guard decisions produce these action names. Older rules, stream
// events, failed transactions and blocked retries cannot contribute strikes.
func applyCyberEscalation(tx *gorm.DB, input *normalizedRiskAction, incident *model.KKAIPolicyIncident, result *RiskActionResult) (string, error) {
	var recent []model.KKAIPolicyIncident
	err := tx.Select("created_at", "user_disabled").
		Where("user_id = ? AND source = ? AND rule_version = ? AND created_at > ?",
			input.UserID, RiskSourceUpstreamPolicy, kkaiPolicyRuleVersion, incident.CreatedAt-86400).
		Where("action_taken IN ?", []string{cyberKeyCooldown, cyberUserCooldown, cyberUserHour, "disable_user"}).
		Order("id DESC").Limit(9).Find(&recent).Error
	if err != nil {
		return "", err
	}
	tenMinutes, hour, day := 1, 1, 1
	for _, prior := range recent {
		// Re-enabling a suspended account starts a fresh review period.
		if prior.UserDisabled {
			break
		}
		age := incident.CreatedAt - prior.CreatedAt
		if age < int64(10*time.Minute/time.Second) {
			tenMinutes++
		}
		if age < int64(time.Hour/time.Second) {
			hour++
		}
		day++
	}
	switch {
	case day >= 10:
		// The request itself can never authorize disabling a user. Derive
		// that decision here, after counting committed, verified incidents.
		var metadata map[string]any
		if err := common.UnmarshalJsonStr(incident.Metadata, &metadata); err != nil {
			return "", err
		}
		metadata["client_token_action_allowed"] = true
		incident.Metadata, err = normalizeRiskMetadata(metadata)
		if err != nil {
			return "", err
		}
		incident.Decision = RiskDecisionDisable
		input.Actions.DisableUser = true
		// Privileged accounts retain the existing ban exemption.
		result.CooldownSeconds = 3600
		return "disable_user", nil
	case hour >= 5:
		result.CooldownSeconds = 3600
		return cyberUserHour, nil
	case tenMinutes >= 3:
		result.CooldownSeconds = 600
		return cyberUserCooldown, nil
	default:
		result.CooldownSeconds = 60
		return cyberKeyCooldown, nil
	}
}
