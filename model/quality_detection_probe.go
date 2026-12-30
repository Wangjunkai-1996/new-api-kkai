package model

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// Retry only the short storage transaction, never the upstream request.
func qualityProbeTx(ctx context.Context, fn func(*gorm.DB) error) error {
	for attempt := 0; ; attempt++ {
		err := DB.WithContext(ctx).Transaction(fn)
		if attempt >= 4 || !isSQLiteBusyError(err) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(5<<attempt) * time.Millisecond):
		}
	}
}

func QualityDetectionActive() bool {
	if !QualityReady() {
		return false
	}
	var count int64
	err := DB.Model(&QualityPolicy{}).Where("tenant_id=0 AND version_slot=0 AND mode<>?", "off").Limit(1).Count(&count).Error
	return err != nil || count > 0
}

func QualityDetectionTargets(ctx context.Context) (map[string]string, error) {
	var targets map[string]string
	err := qualityProbeTx(ctx, func(tx *gorm.DB) error {
		if err := EnsureQualityPoliciesTx(tx, 0, time.Now().UnixMilli()); err != nil {
			return err
		}
		var err error
		targets, err = qualityTargetsTx(tx, nil)
		return err
	})
	return targets, err
}

func qualityLease(tx *gorm.DB, taskID string, row int64, runner string, now int64) error {
	var task SystemTask
	err := lockForUpdate(tx).Select("id").Where("id=? AND task_id=? AND type=? AND locked_by=? AND status=?", row, taskID, SystemTaskTypeGroupCandy, runner, SystemTaskStatusRunning).Take(&task).Error
	if err == nil {
		var lease SystemTaskLock
		err = lockForUpdate(tx).Where("type=? AND task_id=? AND locked_by=? AND locked_until>=?", SystemTaskTypeGroupCandy, taskID, runner, now/1000).Take(&lease).Error
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrSystemTaskLockLost
	}
	return err
}

func (p *QualityPolicy) gap(tx *gorm.DB, reason string, start int64, state string) error {
	if p.Mode == "off" {
		return nil
	}
	if p.GapStartMS > 0 && start < p.GapStartMS {
		// A late conflict may predate an already tracked gap. Retain both
		// review references without moving the original interval boundary.
		if err := OpenQualityGapTx(tx, p.TenantID, p.GroupUID, p.EventID, reason, start, p.GapStartMS); err != nil {
			return err
		}
		if err := DirtyQualityIntervalTx(tx, p.TenantID, p.GroupUID, start, p.GapStartMS); err != nil {
			return err
		}
	}
	if p.GapStartMS == 0 {
		p.GapStartMS, p.GapReason = start, reason
		if err := OpenQualityGapTx(tx, p.TenantID, p.GroupUID, p.EventID, reason, start, 0); err != nil {
			return err
		}
		if err := DirtyQualityIntervalTx(tx, p.TenantID, p.GroupUID, start, 0); err != nil {
			return err
		}
	}
	if p.EvidenceState != "review" {
		p.EvidenceState = state
	}
	return nil
}

func (p *QualityPolicy) closeGap(tx *gorm.DB, end int64) error {
	if p.GapStartMS == 0 {
		return nil
	}
	if end <= p.GapStartMS {
		return ErrQualityConflict
	}
	if err := OpenQualityGapTx(tx, p.TenantID, p.GroupUID, p.EventID, p.GapReason, p.GapStartMS, end); err != nil {
		return err
	}
	if err := DirtyQualityIntervalTx(tx, p.TenantID, p.GroupUID, p.GapStartMS, 0); err != nil {
		return err
	}
	p.EvidenceState, p.GapStartMS, p.GapReason = "ok", 0, ""
	return nil
}

// The expected boundary is relative to the last completion. Grace determines
// when to create a review, never an artificial recovery time.
func (p *QualityPolicy) missingProbe(now int64) (reason string, start int64, state string) {
	base := p.LastCheckedAtMS
	if base == 0 {
		base = p.EffectiveAtMS
	}
	valid := p.LastValidAtMS
	if valid == 0 {
		valid = p.EffectiveAtMS
	}
	if p.LastStatus == "failed" && now-valid >= p.ReviewSeconds*1000 {
		return "probe_failures", valid + qualityIntervalMS, "review"
	}
	if now-base > p.GapSeconds*1000 {
		state := "gap"
		if now-base >= p.ReviewSeconds*1000 {
			state = "review"
		}
		return "probe_missing", base + qualityIntervalMS, state
	}
	return "", 0, ""
}

func (p *QualityPolicy) detectMissing(tx *gorm.DB, now int64) error {
	if p.Mode == "off" {
		return nil
	}
	if reason, start, state := p.missingProbe(now); start != 0 {
		return p.gap(tx, reason, start, state)
	}
	if p.GapStartMS > 0 && now-p.GapStartMS >= p.ReviewSeconds*1000 {
		p.EvidenceState = "review"
	}
	return nil
}

func (p *QualityPolicy) sweep(tx *gorm.DB, now int64) (bool, error) {
	var pending []QualityProbe
	err := lockForUpdate(tx).Where("tenant_id=? AND group_uid=? AND state=?", p.TenantID, p.GroupUID, "running").Find(&pending).Error
	if err != nil {
		return false, err
	}
	return p.sweepPending(tx, now, pending)
}

func (p *QualityPolicy) sweepPending(tx *gorm.DB, now int64, pending []QualityProbe) (bool, error) {
	state := p.EvidenceState
	running := false
	stalled := false
	for _, probe := range pending {
		err := qualityLease(tx, probe.TaskID, probe.TaskRowID, probe.Runner, now)
		if err == nil {
			running = true
			stalled = stalled || now-probe.StartedAtMS > 60_000
			continue
		}
		if !errors.Is(err, ErrSystemTaskLockLost) {
			return false, err
		}
		if err := qualityCAS(tx.Model(&probe).Where("state=?", "running").Updates(map[string]any{"state": "lost", "reason": "lease_lost"})); err != nil {
			return false, err
		}
		base := p.LastCheckedAtMS
		if base == 0 {
			base = p.EffectiveAtMS
		}
		if err := p.gap(tx, "lease_lost", min(probe.StartedAtMS, base+qualityIntervalMS), "gap"); err != nil {
			return false, err
		}
	}
	if !running || stalled {
		if err := p.detectMissing(tx, now); err != nil {
			return false, err
		}
	}
	if state != p.EvidenceState {
		if err := p.updateEvent(tx, nil); err != nil {
			return false, err
		}
		if err := p.save(tx); err != nil {
			return false, err
		}
	}
	return running, nil
}

func BeginQualityProbe(ctx context.Context, task *SystemTask, runner, group, name string) (*QualityProbe, error) {
	var probe QualityProbe
	err := qualityProbeTx(ctx, func(tx *gorm.DB) error {
		probe = QualityProbe{}
		targets, err := qualityTargetsTx(tx, nil)
		if err != nil {
			return err
		}
		if name == "" || targets[group] != name {
			return ErrQualityConflict
		}
		var p QualityPolicy
		if err := lockForUpdate(tx).Where("tenant_id=0 AND group_key=? AND version_slot=0", group).Take(&p).Error; err != nil {
			return err
		}
		if p.GroupKey != group || p.Model != name || p.RuleVersion != qualityRule {
			return ErrQualityConflict
		}
		err = lockForUpdate(tx).Where("tenant_id=0 AND group_uid=? AND task_id=?", p.GroupUID, task.TaskID).Take(&probe).Error
		if err == nil {
			if probe.State == "completed" && probe.TaskRowID == task.ID {
				return nil
			}
			return ErrQualityConflict
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		now := time.Now().UnixMilli()
		running, err := p.sweep(tx, now)
		if err != nil {
			return err
		}
		if running || now < p.EffectiveAtMS {
			return ErrQualityConflict
		}
		if err := qualityLease(tx, task.TaskID, task.ID, runner, now); err != nil {
			return err
		}
		probe = QualityProbe{TenantID: p.TenantID, GroupUID: p.GroupUID, GroupKey: group, Model: name, PolicyVersion: p.PolicyVersion, RuleVersion: p.RuleVersion, QuestionVersion: qualityQuestion, TaskID: task.TaskID, TaskRowID: task.ID, Runner: runner, PlannedAtMS: task.CreatedAt * 1000, StartedAtMS: now, State: "running", ProbeID: common.GetUUID()}
		return tx.Create(&probe).Error
	})
	return &probe, err
}

func FinishQualityProbe(ctx context.Context, probe QualityProbe) error {
	var conflict bool
	err := qualityProbeTx(ctx, func(tx *gorm.DB) error {
		conflict = false
		p, err := lockQualityPolicy(tx, 0, probe.GroupUID)
		if err != nil {
			return err
		}
		var stored QualityProbe
		if err := lockForUpdate(tx).Where("tenant_id=0 AND group_uid=? AND probe_id=?", p.GroupUID, probe.ProbeID).Take(&stored).Error; err != nil {
			return err
		}
		if stored.Runner != probe.Runner || stored.TaskID != probe.TaskID || stored.TaskRowID != probe.TaskRowID {
			return ErrSystemTaskLockLost
		}
		if stored.State == "completed" {
			if stored.Status == probe.Status && stored.CheckedAtMS == probe.CheckedAtMS && stored.Answer == probe.Answer && stored.ArchiveAnswer == probe.ArchiveAnswer {
				return nil
			}
			conflict = true
			return p.quarantine(tx, &stored, "probe_conflict")
		}
		if stored.State != "running" {
			return ErrSystemTaskLockLost
		}
		if err := qualityLease(tx, stored.TaskID, stored.TaskRowID, stored.Runner, time.Now().UnixMilli()); err != nil {
			return err
		}
		switch probe.Status {
		case "passed", "degraded", "suspected", "failed":
		default:
			return ErrQualityInvalid
		}
		stored.CheckedAtMS, stored.Status, stored.Answer, stored.ArchiveAnswer = probe.CheckedAtMS, probe.Status, probe.Answer, probe.ArchiveAnswer
		stored.State = "completed"
		if stored.Status == "failed" {
			stored.Answer = ""
			stored.Reason = "incomplete"
			if stored.ArchiveAnswer != "" {
				stored.Reason = "no_number"
			}
		}
		if stored.PolicyVersion != p.PolicyVersion || stored.Model != p.Model || stored.RuleVersion != p.RuleVersion || stored.CheckedAtMS < stored.StartedAtMS || stored.CheckedAtMS < p.LastCheckedAtMS ||
			stored.CheckedAtMS == p.LastCheckedAtMS && (stored.Status != p.LastStatus || stored.TaskRowID <= p.LastTaskRowID) {
			stored.State, stored.Reason = "review", "probe_order"
			conflict = true
			if err := p.quarantine(tx, &stored, stored.Reason); err != nil {
				return err
			}
		} else if err := p.apply(tx, &stored); err != nil {
			return err
		}
		return qualityCAS(tx.Model(&QualityProbe{}).Where("id=? AND state=?", stored.ID, "running").Select("*").Omit("id").Updates(&stored))
	})
	if err == nil && conflict {
		return ErrQualityConflict
	}
	return err
}

// Freeze the affected interval between stable boundaries. The observation is
// retained for adjudication without overwriting an already credited event.
func (p *QualityPolicy) quarantine(tx *gorm.DB, probe *QualityProbe, reason string) error {
	at := max(1, probe.CheckedAtMS)
	var prev, next QualityProbe
	q := func() *gorm.DB {
		return tx.Where("tenant_id=? AND group_uid=? AND state=? AND status IN ?", p.TenantID, p.GroupUID, "completed", []string{"passed", "degraded"})
	}
	if err := q().Where("checked_at_ms<?", at).Order("checked_at_ms DESC").Limit(1).Find(&prev).Error; err != nil {
		return err
	}
	if err := q().Where("checked_at_ms>?", at).Order("checked_at_ms").Limit(1).Find(&next).Error; err != nil {
		return err
	}
	start := prev.CheckedAtMS
	if start == 0 {
		start = min(at, p.EffectiveAtMS)
	}
	if next.CheckedAtMS > 0 || p.Mode == "off" {
		end := next.CheckedAtMS
		if end == 0 {
			end = max(at+1, p.EffectiveAtMS)
		}
		if err := OpenQualityGapTx(tx, p.TenantID, p.GroupUID, probe.EventID, reason, start, end); err != nil {
			return err
		}
		return DirtyQualityIntervalTx(tx, p.TenantID, p.GroupUID, start, end)
	}
	if err := p.gap(tx, reason, start, "review"); err != nil {
		return err
	}
	if err := p.updateEvent(tx, nil); err != nil {
		return err
	}
	return p.save(tx)
}

func (p *QualityPolicy) apply(tx *gorm.DB, probe *QualityProbe) error {
	now := probe.CheckedAtMS
	if err := p.detectMissing(tx, now); err != nil {
		return err
	}
	if probe.Status != "failed" {
		if err := p.closeGap(tx, now); err != nil {
			return err
		}
		p.LastValidAtMS = now
	}
	p.LastCheckedAtMS, p.LastTaskRowID, p.LastStatus = now, probe.TaskRowID, probe.Status
	if p.Mode == "off" {
		return p.save(tx)
	}
	if p.EventID == "" && probe.Status == "degraded" && p.Mode == "covered" {
		e := QualityEvent{TenantID: p.TenantID, GroupUID: p.GroupUID, GroupKey: p.GroupKey, EventID: common.GetUUID(), StartProbeID: probe.ProbeID, StartAtMS: now, ConfirmedUntilMS: now, Revision: 1, PolicyVersion: p.PolicyVersion, EvidenceState: p.EvidenceState}
		if err := tx.Create(&e).Error; err != nil {
			return err
		}
		p.EventID, probe.EventID = e.EventID, e.EventID
		if err := DirtyQualityIntervalTx(tx, p.TenantID, p.GroupUID, now, 0); err != nil {
			return err
		}
	} else if p.EventID != "" {
		if err := p.updateEvent(tx, probe); err != nil {
			return err
		}
		if p.Mode == "closing" && p.EventID == "" {
			return p.publish(tx, "off", 0, "recovered", now)
		}
	}
	return p.save(tx)
}

func (p *QualityPolicy) updateEvent(tx *gorm.DB, probe *QualityProbe) error {
	if p.EventID == "" {
		return nil
	}
	var e QualityEvent
	if err := lockForUpdate(tx).Where("tenant_id=? AND group_uid=? AND event_id=? AND end_at_ms=0", p.TenantID, p.GroupUID, p.EventID).Take(&e).Error; err != nil {
		return err
	}
	before := e.ConfirmedUntilMS
	if probe != nil {
		probe.EventID = e.EventID
		if probe.Status == "passed" {
			if probe.CheckedAtMS <= e.StartAtMS {
				return ErrQualityConflict
			}
			e.EndAtMS, e.EndProbeID, p.EventID = probe.CheckedAtMS, probe.ProbeID, ""
		}
		if p.GapStartMS == 0 {
			e.ConfirmedUntilMS = probe.CheckedAtMS
		}
	}
	if p.GapStartMS > 0 {
		e.ConfirmedUntilMS = max(e.StartAtMS, min(p.GapStartMS, p.LastCheckedAtMS))
	}
	e.EvidenceState = p.EvidenceState
	e.Revision++
	if err := qualityCAS(tx.Model(&QualityEvent{}).Where("id=? AND revision=?", e.ID, e.Revision-1).Select("*").Omit("id").Updates(&e)); err != nil {
		return err
	}
	// A debit at or after a late recovery may have already been marked
	// pending while the event was still open. Reclassify that tail too.
	return DirtyQualityIntervalTx(tx, p.TenantID, p.GroupUID, min(before, e.ConfirmedUntilMS), 0)
}

// QualityProbeHistory uses bounded per-group index scans even on MySQL 5.7,
// where window functions aren't available. No runner or private archive fields
// are selected for the status page.
func QualityProbeHistory(policies []QualityPolicy, now int64, limit int) ([]QualityProbe, error) {
	var history []QualityProbe
	for len(policies) > 0 {
		n := min(len(policies), 32)
		parts := make([]string, 0, n)
		args := make([]any, 0, n)
		for _, p := range policies[:n] {
			if p.TenantID != 0 || p.Model == "" {
				continue
			}
			q := DB.Model(&QualityProbe{}).Select("group_uid, group_key, model, probe_id, checked_at_ms, task_row_id, status, answer").
				Where("tenant_id=0 AND group_uid=? AND model=? AND state=? AND checked_at_ms<=?", p.GroupUID, p.Model, "completed", now).
				Order("checked_at_ms DESC, task_row_id DESC, probe_id DESC").Limit(limit)
			parts = append(parts, "SELECT * FROM (?) AS recent")
			args = append(args, q)
		}
		policies = policies[n:]
		if len(parts) == 0 {
			continue
		}
		var rows []QualityProbe
		if err := DB.Raw(strings.Join(parts, " UNION ALL "), args...).Scan(&rows).Error; err != nil {
			return nil, err
		}
		history = append(history, rows...)
	}
	return history, nil
}

// RefreshQualityPolicies reconciles options even when the candy scheduler is
// idle. Ownership is fenced before any write and immediately before commit.
// Alerts contain only opaque group IDs and are emitted after commit.
func RefreshQualityPolicies(ctx context.Context, fence MembershipRecoveryLeaderFence, nowMS int64) error {
	if !QualityReady() {
		return nil
	}
	var alerts []QualityPolicy
	err := qualityProbeTx(ctx, func(tx *gorm.DB) error {
		alerts = nil
		if err := RequireMembershipRecoveryLeaderTx(tx, fence); err != nil {
			return err
		}
		if err := reconcileQualityCatalogTx(tx, 0, nowMS, nil, &alerts); err != nil {
			return err
		}
		return RequireMembershipRecoveryLeaderTx(tx, fence)
	})
	if err != nil {
		return err
	}
	for _, p := range alerts {
		common.SysLog(common.LogText("quality detection group=%s evidence=%s reason=%s", p.GroupUID, p.EvidenceState, p.GapReason))
	}
	return nil
}
