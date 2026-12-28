package service

import (
	"cmp"
	"slices"
	"time"

	"github.com/QuantumNous/new-api/model"
)

type GroupQuality struct {
	CoverageBlocked bool   `json:"coverage_blocked,omitempty"`
	GroupUID        string `json:"group_uid"`
	Mode            string `json:"mode"`
	EventID         string `json:"event_id,omitempty"`
	PolicyVersion   int64  `json:"policy_version,string"`
	EffectiveAtMS   int64  `json:"effective_at_ms"`
	EvidenceState   string `json:"evidence_state"`
}

func qualityGroupStatuses(now time.Time, groups []string, checks map[string]*GroupCandyCheck) map[string]*GroupQuality {
	if !model.QualityReady() || len(groups) == 0 {
		return nil
	}
	var policies []model.QualityPolicy
	if err := model.DB.Where("tenant_id=0 AND group_key IN ? AND version_slot=0", groups).Find(&policies).Error; err != nil {
		for _, check := range checks {
			check.Unavailable = true
		}
		return nil
	}
	active, scopeErr := model.ActiveQualityTargets(model.DB, policies)
	result := make(map[string]*GroupQuality)
	for _, p := range policies {
		if p.Model == "" {
			continue
		}
		evidence := p.EvidenceState
		// Surface scheduler outages even if no instance has run the next sweep yet.
		if p.Mode != "off" {
			base := p.LastCheckedAtMS
			if base == 0 {
				base = p.EffectiveAtMS
			}
			elapsed := now.UnixMilli() - base
			if elapsed >= p.ReviewSeconds*1000 {
				evidence = "review"
			} else if elapsed > p.GapSeconds*1000 && evidence == "ok" {
				evidence = "gap"
			}
		}
		mode := p.Mode
		blocked := mode != "off" && (scopeErr != nil || !active[p.GroupKey])
		if blocked {
			// Older clients render a badge solely from mode. Mask only
			// this public projection; keep the policy and event intact.
			mode, evidence = "off", "review"
		}
		result[p.GroupKey] = &GroupQuality{CoverageBlocked: blocked, GroupUID: p.GroupUID, Mode: mode, EventID: p.EventID, PolicyVersion: p.PolicyVersion, EffectiveAtMS: p.EffectiveAtMS, EvidenceState: evidence}
	}
	rows, err := model.QualityProbeHistory(policies, now.UnixMilli(), kkaiGroupRecentEventLimit)
	if err != nil {
		for _, check := range checks {
			check.Unavailable = true
		}
		return nil
	}
	mergeQualityHistory(checks, result, rows)
	return result
}

func mergeQualityHistory(checks map[string]*GroupCandyCheck, quality map[string]*GroupQuality, rows []model.QualityProbe) {
	slices.SortFunc(rows, func(a, b model.QualityProbe) int {
		return cmp.Or(cmp.Compare(a.CheckedAtMS, b.CheckedAtMS), cmp.Compare(a.TaskRowID, b.TaskRowID), cmp.Compare(a.ProbeID, b.ProbeID))
	})
	for key, check := range checks {
		if quality[key] == nil {
			continue
		}
		// New task summaries mirror a probe and must not be counted twice.
		check.RecentEvents = slices.DeleteFunc(check.RecentEvents, func(e CandyEvent) bool { return e.ProbeID != "" })
	}
	for _, p := range rows {
		check := checks[p.GroupKey]
		if check == nil || check.Model != p.Model || quality[p.GroupKey] == nil || quality[p.GroupKey].GroupUID != p.GroupUID {
			continue
		}
		check.RecentEvents = append(check.RecentEvents, CandyEvent{ProbeID: p.ProbeID, CheckedAtMS: p.CheckedAtMS, Timestamp: p.CheckedAtMS / 1000, Status: p.Status, Answer: p.Answer})
	}
	for _, check := range checks {
		items := check.RecentEvents
		slices.SortStableFunc(items, func(a, b CandyEvent) int { return cmp.Compare(a.Timestamp, b.Timestamp) })
		check.RecentEvents = items[max(0, len(items)-kkaiGroupRecentEventLimit):]
	}
}
