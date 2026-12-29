package model

import (
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// A window is only evidence for first activation. It never changes policy
// effective time, charge attribution or the settlement worker's day bounds.
type QualityWindow struct {
	Start int64 `json:"start_ms"`
	End   int64 `json:"end_ms"`
}

const windowAction = "simulation_window"

func windowID(id string) bool { return strings.HasPrefix(id, "w_") }

func initialWindowReady(p QualityPolicy, now int64) bool {
	return p.PolicyVersion == 1 && p.Mode == "off" && p.EvidenceState == "ok" &&
		p.EventID == "" && p.GapStartMS == 0 && p.LastStatus == "passed" &&
		p.LastCheckedAtMS > 0 && p.LastCheckedAtMS <= now && now-p.LastCheckedAtMS <= p.GapSeconds*1000
}

func windowProbe(b QualityProbe, p QualityPolicy) bool {
	return b.Status == "passed" && b.Model == p.Model && b.GroupKey == p.GroupKey && b.RuleVersion == p.RuleVersion
}

// Split on missed or inconclusive probes and at in-flight GPT requests.
// Candidate intervals are half open, with a successful probe at BOTH
// edges and at least one interior observation. Prefer the newest tie.
// Never search for a different sample because a financial check failed.
func selectQualityWindow(p QualityPolicy, probes []QualityProbe, pending []int64) (QualityWindow, error) {
	var best QualityWindow
	first, j := 0, 0
	for i, b := range probes {
		if !windowProbe(b, p) {
			first = i + 1
			continue
		}
		if i == first {
			continue
		}
		prev := probes[i-1].CheckedAtMS
		for j < len(pending) && pending[j] < prev {
			j++
		}
		if b.CheckedAtMS <= prev || b.CheckedAtMS-prev > p.GapSeconds*1000 || (j < len(pending) && pending[j] < b.CheckedAtMS) {
			first = i
			continue
		}
		start := probes[first].CheckedAtMS
		if i-first >= 2 && b.CheckedAtMS-start >= best.End-best.Start {
			best = QualityWindow{Start: start, End: b.CheckedAtMS}
		}
	}
	if best.End <= best.Start {
		return best, ErrQualityCoverage
	}
	return best, nil
}

func stageInitialWindow(tx *gorm.DB, p QualityPolicy, s *QualitySimulation, actor int, now int64) error {
	if s.Day != QualityDay(now) || p.configureThresholds() != nil || !initialWindowReady(p, now) {
		return ErrQualityCoverage
	}
	day, err := time.ParseInLocation(time.DateOnly, s.Day, QualityZone)
	if err != nil {
		return ErrQualityInvalid
	}
	var probes []QualityProbe
	if err := tx.Select("checked_at_ms,status,model,group_key,rule_version").Where("tenant_id=0 AND group_uid=? AND policy_version=? AND state=? AND checked_at_ms>=? AND checked_at_ms<=?", p.GroupUID, p.PolicyVersion, "completed", max(day.UnixMilli(), p.EffectiveAtMS), now).Order("checked_at_ms,id").Limit(501).Find(&probes).Error; err != nil {
		return err
	}
	if len(probes) < 3 || len(probes) > 500 || probes[len(probes)-1].CheckedAtMS != p.LastCheckedAtMS {
		return ErrQualityCoverage
	}
	var pending []int64
	if err := tx.Model(&QualityCharge{}).Where("tenant_id=0 AND group_uid=? AND sent_at_ms>=? AND sent_at_ms<? AND gpt=? AND state=?", p.GroupUID, probes[0].CheckedAtMS, p.LastCheckedAtMS, true, "awaiting_charge").Order("sent_at_ms").Limit(10001).Pluck("sent_at_ms", &pending).Error; err != nil {
		return err
	}
	if len(pending) > 10000 {
		return ErrQualityCoverage
	}
	w, err := selectQualityWindow(p, probes, pending)
	if err != nil {
		return err
	}
	s.ID = "w_" + s.ID

	// Persist the server-selected bounds in the existing append-only operation
	// log in the same transaction. A missing entry must never mean "whole day".
	data, err := common.Marshal(w)
	if err != nil {
		return err
	}
	return tx.Create(&QualityOperation{ActorID: actor, Action: windowAction, OperationKey: s.ID, Input: s.GroupUID, Result: string(data)}).Error
}

// Batch the metadata read for a full admin page and fail closed on ambiguity.
type simulationView struct {
	QualitySimulation
	Window *QualityWindow `json:"window,omitempty"`
}

func attachQualityWindows(tx *gorm.DB, rows []simulationView) error {
	ids := make([]string, 0, len(rows))
	for _, s := range rows {
		if windowID(s.ID) {
			ids = append(ids, s.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	var ops []QualityOperation
	if err := tx.Where("tenant_id=0 AND action=? AND operation_key IN ?", windowAction, ids).Limit(len(ids) + 1).Find(&ops).Error; err != nil {
		return err
	}
	if len(ops) != len(ids) {
		return ErrQualityCoverage
	}
	byID := make(map[string]QualityOperation, len(ops))
	for _, op := range ops {
		byID[op.OperationKey] = op
	}
	for i := range rows {
		s := &rows[i]
		if !windowID(s.ID) {
			continue
		}
		op, ok := byID[s.ID]
		var w QualityWindow
		if !ok || op.Input != s.GroupUID || common.UnmarshalJsonStr(op.Result, &w) != nil || w.Start <= 0 || w.Start >= w.End || QualityDay(w.Start) != s.Day || QualityDay(w.End) != s.Day {
			return ErrQualityCoverage
		}
		s.Window = &w
	}
	return nil
}

func checkWindowProbes(p QualityPolicy, w QualityWindow, probes []QualityProbe) error {
	if len(probes) < 3 || probes[0].CheckedAtMS != w.Start || probes[len(probes)-1].CheckedAtMS != w.End {
		return ErrQualityCoverage
	}
	for i, b := range probes {
		if !windowProbe(b, p) || i > 0 && (b.CheckedAtMS <= probes[i-1].CheckedAtMS || b.CheckedAtMS-probes[i-1].CheckedAtMS > p.GapSeconds*1000) {
			return ErrQualityCoverage
		}
	}
	return nil
}
