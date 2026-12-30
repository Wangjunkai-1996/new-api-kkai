package model

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

type QualityCommand struct {
	ChargeIDs        []string `json:"charge_ids,omitempty"`
	SentAtMS         int64    `json:"sent_at_ms,omitempty"`
	PriorEpochOnly   bool     `json:"prior_epoch_only,omitempty"`
	InitialWindow    bool     `json:"initial_window,omitempty"`
	Action           string   `json:"action"`
	GroupUID         string   `json:"group_uid"`
	Day              string   `json:"day"`
	SimulationID     string   `json:"simulation_id"`
	Reason           string   `json:"reason"`
	Evidence         string   `json:"evidence"`
	ExpectedVersion  int64    `json:"expected_version,string"`
	SettlementTime   string   `json:"settlement_time"`
	Paused           *bool    `json:"paused"`
	PromotionEnabled *bool    `json:"promotion_enabled"`
}
type QualityGroup struct {
	SupportsInitialWindow bool `json:"supports_initial_window,omitempty"`
	QualityPolicy
	CoveredModels []string `json:"covered_models"`
	BlockedReason string   `json:"blocked_reason,omitempty"`
}

// A non-GPT model is outside the guarantee. Only an unresolved model or
// a GPT route with incomplete attribution blocks the group's coverage.
func qualityCoverableModel(name string) (bool, error) {
	gpt, err := QualityModelClass(name)
	if err != nil || gpt && strings.Contains(strings.ToLower(name), "realtime") {
		return false, ErrQualityCoverage
	}
	return gpt, nil
}

// ActiveQualityTargets excludes groups without full GPT coverage. Check exact keys
// in Go too, because some databases compare group and model names case-insensitively.
func ActiveQualityTargets(db *gorm.DB, policies []QualityPolicy) (map[string]bool, error) {
	targets := make(map[string]string, len(policies))
	keys := make([]string, 0, len(policies))
	for _, p := range policies {
		if ok, err := qualityCoverableModel(p.Model); err == nil && ok {
			targets[p.GroupKey] = p.Model
			keys = append(keys, p.GroupKey)
		}
	}
	if len(keys) == 0 {
		return nil, nil
	}
	var abilities []Ability
	if err := db.Model(&Ability{}).Distinct("group", "model", "enabled").Where(map[string]any{"group": keys}).Find(&abilities).Error; err != nil {
		return nil, err
	}
	active := make(map[string]bool, len(keys))
	for _, a := range abilities {
		target, ok := targets[a.Group]
		if !ok {
			continue
		}
		if _, err := qualityCoverableModel(a.Model); err != nil {
			// A second model can be added after activation. Do not let
			// the order of ability rows re-enable an uncovered group.
			delete(targets, a.Group)
			delete(active, a.Group)
		} else if a.Enabled && target == a.Model {
			active[a.Group] = true
		}
	}
	return active, nil
}

func QualityGroups(ctx context.Context) ([]QualityGroup, error) {
	db := DB.WithContext(ctx)
	var policies []QualityPolicy
	if err := db.Where("tenant_id=0 AND version_slot=0 AND model<>''").Order("group_key").Find(&policies).Error; err != nil {
		return nil, err
	}
	keys := make([]string, len(policies))
	for i, p := range policies {
		keys[i] = p.GroupKey
	}
	models, err := ConfiguredGroupModels(ctx, keys)
	if err != nil {
		return nil, err
	}
	active, err := ActiveQualityTargets(db, policies)
	if err != nil {
		return nil, err
	}
	rows := make([]QualityGroup, len(policies))
	for i, p := range policies {
		row := QualityGroup{QualityPolicy: p, CoveredModels: []string{}}
		for _, m := range models[p.GroupKey] {
			ok, err := qualityCoverableModel(m)
			if err != nil {
				row.BlockedReason = "UNCLASSIFIED_MODEL"
			}
			if ok {
				row.CoveredModels = append(row.CoveredModels, m)
			}
		}
		if common.BatchUpdateEnabled || !active[p.GroupKey] || !slices.Contains(row.CoveredModels, p.Model) {
			row.BlockedReason = "MISSING_CHARGE_COVERAGE"
		}
		if p.EvidenceState != "ok" {
			row.BlockedReason = "MISSING_EVIDENCE"
		}
		row.SupportsInitialWindow = p.Mode == "off" && p.PolicyVersion == 1 && row.BlockedReason == ""
		rows[i] = row
	}
	return rows, nil
}

func QualityPromotion(db *gorm.DB) bool {
	if !QualityReady() || qualityMaintenance() || common.BatchUpdateEnabled {
		return false
	}
	var cfg QualitySettings
	if db.Take(&cfg, "tenant_id=0").Error != nil || !cfg.PromotionEnabled || cfg.Paused {
		return false
	}
	if trial, err := qualityTrialTx(db, cfg); err != nil || trial != nil {
		return false
	}
	var policies []QualityPolicy
	now := time.Now().UnixMilli()
	if db.Select("group_key", "model").
		Where("tenant_id=0 AND version_slot=0 AND mode=? AND evidence_state=? AND rule_version=?", "covered", "ok", qualityRule).
		Where("last_valid_at_ms>0 AND last_checked_at_ms<=? AND last_checked_at_ms + gap_seconds * 1000 >= ?", now, now).
		Find(&policies).Error != nil {
		return false
	}
	active, err := ActiveQualityTargets(db, policies)
	return err == nil && len(active) > 0
}

func QualityAdminRead(db *gorm.DB, kind, id, group, state string, page *common.PageInfo) (any, error) {
	q := db.Where("tenant_id=0")
	if kind == "settings" {
		var cfg QualitySettings
		err := q.Take(&cfg).Error
		if err != nil || cfg.Paused {
			return cfg, err
		}
		trial, err := qualityTrialTx(db, cfg)
		if err != nil || trial == nil {
			return cfg, err
		}
		return struct {
			QualitySettings
			Trial *qualityTrial `json:"trial"`
		}{cfg, trial}, nil
	}
	if group != "" && kind != "batches" {
		q = q.Where("group_uid=?", group)
	}
	if state != "" && kind != "events" {
		q = q.Where("state=?", state)
	}
	var err error
	switch kind {
	case "events":
		if id != "" {
			var e QualityEvent
			err = q.Take(&e, "event_id=?", id).Error
			return e, err
		}
		if state == "active" {
			q = q.Where("end_at_ms=0")
		} else if state == "closed" {
			q = q.Where("end_at_ms>0")
		}
		_, err = qualityPage[QualityEvent](q.Model(&QualityEvent{}).Order("start_at_ms DESC,id DESC"), page)
	case "reviews":
		type reviewView struct {
			QualityReview
			RequestID   string `json:"request_id,omitempty"`
			SettledAtMS int64  `gorm:"column:settled_at_ms" json:"settled_at_ms,omitempty"`
		}
		reviews := db.Table("(?) AS r", q.Model(&QualityReview{})).
			Select("r.*, c.request_id,c.settled_at_ms").
			Joins("LEFT JOIN quality_charges c ON c.tenant_id=r.tenant_id AND c.group_uid=r.group_uid AND c.charge_id=r.charge_id")
		if id != "" {
			var r reviewView
			err = reviews.Take(&r, "r.id=?", id).Error
			return r, err
		}
		_, err = qualityPage[reviewView](reviews.Order("r.start_at_ms DESC,r.id DESC"), page)
	case "simulations":
		if id != "" {
			var s QualitySimulation
			if err := q.Take(&s, "id=?", id).Error; err != nil {
				return nil, err
			}
			rows := []simulationView{{QualitySimulation: s}}
			if err := attachQualityWindows(db, rows); err != nil {
				return nil, err
			}
			return rows[0], nil
		}
		rows, e := qualityPage[QualitySimulation](q.Model(&QualitySimulation{}).Order("day DESC,id DESC"), page)
		if e != nil {
			return nil, e
		}
		views := make([]simulationView, len(rows))
		for i := range rows {
			views[i].QualitySimulation = rows[i]
		}
		if err := attachQualityWindows(db, views); err != nil {
			return nil, err
		}
		page.Items = views
	case "batches":
		return qualityBatchRead(db, q, id, page)
	default:
		return nil, ErrQualityInvalid
	}
	return page, err
}

type qualitySimulationGap struct{ start, end int64 }

// A later completion can reveal a gap that started before the charge. Build
// half-open intervals first, sharing the production clock without writing reviews.
func qualitySimulationGaps(probes []QualityProbe, policy QualityPolicy, through int64) []qualitySimulationGap {
	p := QualityPolicy{EffectiveAtMS: policy.EffectiveAtMS, GapSeconds: policy.GapSeconds, ReviewSeconds: policy.ReviewSeconds}
	var gaps []qualitySimulationGap
	var open int64
	observe := func(now int64) {
		if _, start, _ := p.missingProbe(now); start > 0 && (open == 0 || start < open) {
			open = start
		}
	}
	for _, b := range probes {
		observe(b.CheckedAtMS)
		if b.Status != "failed" {
			if open > 0 {
				gaps = append(gaps, qualitySimulationGap{open, b.CheckedAtMS})
				open = 0
			}
			p.LastValidAtMS = b.CheckedAtMS
		}
		p.LastCheckedAtMS, p.LastStatus = b.CheckedAtMS, b.Status
	}
	observe(through)
	if open > 0 {
		gaps = append(gaps, qualitySimulationGap{open, through + 1})
	}
	return gaps
}

// A day is replayed against the candidate policy, not the formal event table.
// Freeze ordered facts and the model catalog so an old approval cannot be
// applied after a change in attribution, pricing evidence or probe results.
func simulateQuality(tx *gorm.DB, s *QualitySimulation, p QualityPolicy) error {
	day, err := time.ParseInLocation(time.DateOnly, s.Day, QualityZone)
	if err != nil || s.PolicyVersion != p.PolicyVersion || p.GroupUID != s.GroupUID {
		return ErrQualityConflict
	}
	start, end := day.UnixMilli(), day.AddDate(0, 0, 1).UnixMilli()
	if p.EffectiveAtMS >= end {
		return ErrQualityCoverage
	}
	if p.Mode == "off" {
		// Enabling reads the current thresholds, not the values from registration.
		if err := p.configureThresholds(); err != nil {
			return ErrQualityCoverage
		}
	}
	var cfg QualitySettings
	if err := tx.Select("settlement_time").Take(&cfg, "tenant_id=0").Error; err != nil {
		return err
	}
	due, err := qualityDue(s.Day, cfg.SettlementTime)
	if err != nil || s.ProjectedAtMS < due {
		return ErrQualityConflict
	}

	// Retain intervening failures and suspected results after the last
	// decisive sample. A gap straddling midnight may be known only later.
	var previous []QualityProbe
	base := tx.Where("tenant_id=0 AND group_uid=? AND policy_version=? AND state=?", p.GroupUID, p.PolicyVersion, "completed").Session(&gorm.Session{})
	var window *QualityWindow
	if windowID(s.ID) {
		rows := []simulationView{{QualitySimulation: *s}}
		if err := attachQualityWindows(tx, rows); err != nil {
			return err
		}
		window = rows[0].Window
		now := time.Now().UnixMilli()
		if window == nil || !initialWindowReady(p, now) || window.Start < max(start, p.EffectiveAtMS) || window.End > p.LastCheckedAtMS || s.Day != QualityDay(now) {
			return ErrQualityCoverage
		}
		start, end = window.Start, window.End
	} else if err := base.Where("status IN ? AND checked_at_ms<?", []string{"degraded", "passed"}, start).Order("checked_at_ms DESC,id DESC").Limit(1).Find(&previous).Error; err != nil {
		return err
	}
	from := start
	if len(previous) > 0 {
		from = previous[0].CheckedAtMS
	}
	through := min(time.Now().UnixMilli(), end+p.ReviewSeconds*1000)
	if window != nil {
		through = end
	}
	var probes []QualityProbe
	if err := base.Where("checked_at_ms>=? AND checked_at_ms<=?", from, through).Order("checked_at_ms,id").Limit(501).Find(&probes).Error; err != nil {
		return err
	}
	if len(probes) > 500 {
		return ErrQualityCoverage
	}
	if window != nil {
		if err := checkWindowProbes(p, *window, probes); err != nil {
			return err
		}
	}
	var abilities []Ability
	if err := tx.Where(map[string]any{"group": p.GroupKey}).Order("model,channel_id").Find(&abilities).Error; err != nil {
		return err
	}
	// A missing write may precede settlement by days. Settlement can
	// exclude a later window, never establish the consumption day. Keep
	// unknown and orphaned reviews visible for every possible window.
	var open int64
	windowStart := max(start, p.EffectiveAtMS)
	if err := tx.Model(&QualityReview{}).
		Where("tenant_id=0 AND group_uid=? AND state='open'", p.GroupUID).
		Where(`(charge_id='' AND reason<>'model_unresolved' AND start_at_ms<? AND (end_at_ms=0 OR end_at_ms>?))
			OR (charge_id<>'' AND NOT EXISTS (
				SELECT 1 FROM quality_charges c WHERE c.tenant_id=quality_reviews.tenant_id
				AND c.group_uid=quality_reviews.group_uid AND c.charge_id=quality_reviews.charge_id
				AND ((c.settled_at_ms>0 AND c.settled_at_ms<?)
					OR (c.sent_at_ms>0 AND quality_reviews.reason NOT IN ('ambiguous_dispatch','rejected_dispatch','missing_response_id')
						AND (c.sent_at_ms<? OR c.sent_at_ms>=?)))))`, end, windowStart, windowStart, windowStart, end).
		Count(&open).Error; err != nil {
		return err
	}
	s.Count = 0
	s.InputDigest = ""
	s.Matched = 0
	missing, err := QualityMissingCharges(tx, p.GroupKey, windowStart, end)
	if err != nil {
		return err
	}
	s.ReviewCount = int(open + missing)
	s.VerifiedCount = 0
	s.ReplayQuota = 0
	s.PendingQuota = 0
	s.WalletQuota, s.MembershipQuota, s.SubscriptionQuota = 0, 0, 0
	if len(probes) == 0 || len(abilities) == 0 || common.BatchUpdateEnabled {
		s.ReviewCount++
	}
	active := map[string]bool{}
	for _, a := range abilities {
		if a.Enabled {
			active[a.Model] = true
		}
		if _, err := qualityCoverableModel(a.Model); err != nil || a.Group != p.GroupKey {
			s.ReviewCount++
		}
	}
	if covered, err := qualityCoverableModel(p.Model); err != nil || !covered || !active[p.Model] {
		s.ReviewCount++
	}
	gaps := qualitySimulationGaps(probes, p, through)
	var event *QualityEvent
	var last int64
	j := 0
	// Read a consistent snapshot in deterministic order. Carry probe and
	// event state across pages, even when many dispatches share a millisecond.
	digest := sha256.New()
	digest.Write([]byte("quality-simulation-v2\n"))
	if window != nil {
		fmt.Fprintf(digest, "window:%d/%d\n", start, end)
	}
	const pageSize = 500
	fromMS := max(start, p.EffectiveAtMS)
	var afterID string
	for {
		q := tx.Where("tenant_id=0 AND group_uid=? AND sent_at_ms>=? AND sent_at_ms<?", p.GroupUID, fromMS, end)
		if s.Count > 0 {
			// Combined with sent_at_ms >= fromMS above, this is the strict
			// successor of the last (timestamp, charge_id) pair.
			q = q.Where("(sent_at_ms>? OR charge_id>?)", fromMS, afterID)
		}
		var charges []QualityCharge
		if err := q.Order("sent_at_ms,charge_id").Limit(pageSize).Find(&charges).Error; err != nil {
			return err
		}
		if len(charges) == 0 {
			break
		}
		page, err := loadQualityEvidence(tx, charges, true)
		if err != nil {
			return err
		}
		for _, c := range charges {
			s.Count++
			// The public JSON deliberately omits internal attribution and key
			// accounting. Bind them too, without persisting any raw evidence.
			data, err := common.Marshal([]any{
				c, c.BusinessKey, c.UserID, c.Attempt, c.RetryIndex, c.AccountID, c.Epoch, c.PriorEpochQuota,
				c.WalletUsageID, c.Tracked, c.ReservedQuota, c.AssessedQuota, c.TokenID, c.KeyUnlimited,
				c.KeyBudget, c.KeyBudgetKnown, c.KeyChargedQuota, c.KeyUsedQuota, c.KeyReviewReason, c.ReviewReason, c.SettledAtMS,
			})
			if err != nil {
				return err
			}
			digest.Write(data)
			digest.Write([]byte{'\n'})
			for j < len(probes) && probes[j].CheckedAtMS <= c.SentAtMS {
				b := probes[j]
				j++
				if b.Status == "degraded" && event == nil {
					event = &QualityEvent{StartAtMS: b.CheckedAtMS}
				}
				if b.Status == "passed" {
					event = nil
				}
				if b.Status == "degraded" || b.Status == "passed" || b.Status == "suspected" && last != 0 {
					last = b.CheckedAtMS
				}
			}
			for len(gaps) > 0 && c.SentAtMS >= gaps[0].end {
				gaps = gaps[1:]
			}
			gap := last == 0 || len(gaps) > 0 && c.SentAtMS >= gaps[0].start
			state, _, amount := qualityDecision(c, event, "not_covered", gap)
			if c.GPT && c.State != "released" && state != "review" {
				quota, wallet, err := page.replay(c, s.ProjectedAtMS/1000)
				switch {
				case errors.Is(err, ErrQualityReview), errors.Is(err, ErrQualityWalletFrozen), !active[c.Model], c.GroupKey != p.GroupKey:
					state = "review"
				case err != nil:
					return err
				case quota > 0:
					if quota > math.MaxInt64-s.ReplayQuota || wallet < 0 || wallet > quota {
						return ErrQualityCoverage
					}
					// Bind the route per debit even on a healthy day. Two
					// changed destinations can cancel in the aggregate.
					fmt.Fprintf(digest, "route:%d/%d\n", quota, wallet)
					s.VerifiedCount++
					s.ReplayQuota += quota
					if state == "pending" {
						s.WalletQuota += wallet
						if c.Source == "membership" {
							s.MembershipQuota += quota - wallet
						}
						if c.Source == "subscription" {
							s.SubscriptionQuota += quota - wallet
						}
					}
				}
			}
			switch state {
			case "review", "awaiting_charge":
				s.ReviewCount++
			case "pending":
				if amount > math.MaxInt64-s.PendingQuota {
					return ErrQualityCoverage
				}
				s.PendingQuota += amount
				s.Matched++
			}
		}
		if len(charges) < pageSize {
			break
		}
		tail := charges[len(charges)-1]
		fromMS, afterID = tail.SentAtMS, tail.ChargeID
	}

	for _, v := range []any{p.GroupUID, p.PolicyVersion, p.Model, p.RuleVersion, p.GapSeconds, p.ReviewSeconds, cfg.SettlementTime, os.Getenv("KKAI_QUALITY_MODEL_ALIASES"), abilities, probes, s.Count, s.Matched, s.ReviewCount, s.PendingQuota, s.VerifiedCount, s.ReplayQuota, s.ProjectedAtMS, s.WalletQuota, s.MembershipQuota, s.SubscriptionQuota} {
		data, err := common.Marshal(v)
		if err != nil {
			return err
		}
		fmt.Fprintf(digest, "%d:", len(data))
		digest.Write(data)
	}
	s.InputDigest = fmt.Sprintf("%x", digest.Sum(nil))
	return nil
}

func RunQualitySimulation(ctx context.Context, fence MembershipRecoveryLeaderFence) error {
	if qualityMaintenance() {
		return nil
	}
	db := DB.WithContext(ctx)
	var jobs []QualitySimulation
	if err := db.Where("tenant_id=0 AND state=?", "queued").Order("day,id").Limit(1).Find(&jobs).Error; err != nil {
		return err
	}
	if len(jobs) == 0 {
		return nil
	}
	sim := jobs[0]
	sim.State = "completed"
	err := db.Transaction(func(tx *gorm.DB) error {
		var p QualityPolicy
		if err := tx.Take(&p, "tenant_id=0 AND group_uid=? AND version_slot=0", sim.GroupUID).Error; err != nil {
			return err
		}
		return simulateQuality(tx, &sim, p)
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		if !errors.Is(err, ErrQualityConflict) && !errors.Is(err, ErrQualityCoverage) {
			return err
		}
		sim = jobs[0]
		sim.State = "blocked"
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if err := RequireMembershipRecoveryLeaderTx(tx, fence); err != nil {
			return err
		}
		sim.Version++
		return qualityCAS(tx.Model(&QualitySimulation{}).Where("id=? AND tenant_id=0 AND state=? AND version=?", sim.ID, "queued", sim.Version-1).Select("*").Updates(&sim))
	})
}

func qualityVerifyTx(tx *gorm.DB, sim *QualitySimulation, p QualityPolicy) error {
	before := sim.InputDigest
	if before == "" || sim.ProjectedAtMS <= 0 || common.BatchUpdateEnabled || p.EvidenceState != "ok" {
		return ErrQualityCoverage
	}
	if err := simulateQuality(tx, sim, p); err != nil {
		return err
	}
	if before != sim.InputDigest {
		return ErrQualityConflict
	}
	if sim.Count == 0 || sim.ReviewCount != 0 || sim.VerifiedCount == 0 {
		return ErrQualityCoverage
	}
	return nil
}

// Replaying a large day while holding the global settings lock would
// stall settlement and lease renewal. Lock the simulation itself first,
// then recheck the configuration under lock immediately before approval.
// A concurrent update either fails repeatable read or changes the locked row.
func verifyQualityApprovalTx(tx *gorm.DB, sim *QualitySimulation, cfg QualitySettings) error {
	var p QualityPolicy
	if err := tx.Take(&p, "tenant_id=0 AND group_uid=? AND version_slot=0", sim.GroupUID).Error; err != nil {
		return err
	}
	if err := qualityVerifyTx(tx, sim, p); err != nil {
		return err
	}
	var current QualitySettings
	if err := lockForUpdate(tx).Take(&current, "tenant_id=0").Error; err != nil {
		return err
	}
	locked, err := lockQualityPolicy(tx, 0, sim.GroupUID)
	if err != nil {
		return err
	}
	if current != cfg || *locked != p {
		return ErrQualityConflict
	}
	return nil
}

func applyQualityCommand(tx *gorm.DB, actor int, op, id string, in QualityCommand, now int64, cfg *QualitySettings) (any, error) {
	switch op {
	case "trial":
		return startQualityTrial(tx, cfg, in, now)
	case "settings":
		if cfg.Version != in.ExpectedVersion {
			return nil, ErrQualityConflict
		}
		if !cfg.Paused {
			trial, err := qualityTrialTx(tx, *cfg)
			if err != nil {
				return nil, err
			}
			if trial != nil {
				if in.Paused == nil || !*in.Paused || in.PromotionEnabled != nil || in.SettlementTime != "" {
					return nil, ErrQualityConflict
				}
				return cfg, stopQualityTrial(tx, cfg)
			}
		}
		if in.Paused != nil && !*in.Paused {
			if err := requireBridgeDrained(tx); err != nil {
				return nil, err
			}
		}
		if in.SettlementTime != "" {
			if _, err := time.Parse("15:04", in.SettlementTime); err != nil || len(in.SettlementTime) != 5 {
				return nil, ErrQualityInvalid
			}
			cfg.SettlementTime = in.SettlementTime
		}
		if in.Paused != nil {
			// The worker drains overdue payments in bounded pages. Never
			// rewrite every pending charge while holding the settings lock.
			cfg.Paused = *in.Paused
		}
		if in.PromotionEnabled != nil {
			cfg.PromotionEnabled = *in.PromotionEnabled
		}
		cfg.Version++
		return cfg, tx.Model(&QualitySettings{}).Where("tenant_id=0").Select("*").Updates(cfg).Error
	case "simulate":
		if _, err := time.Parse(time.DateOnly, in.Day); err != nil || in.GroupUID == "" || in.Day > QualityDay(now) {
			return nil, ErrQualityInvalid
		}
		p, err := lockQualityPolicy(tx, 0, in.GroupUID)
		if err != nil {
			return nil, err
		}
		if p.PolicyVersion != in.ExpectedVersion {
			return nil, ErrQualityConflict
		}
		due, err := qualityDue(in.Day, cfg.SettlementTime)
		if err != nil {
			return nil, err
		}
		sim := QualitySimulation{ProjectedAtMS: max(due, now), ID: common.GetUUID(), GroupUID: in.GroupUID, Day: in.Day, Version: 1, PolicyVersion: p.PolicyVersion, State: "queued"}
		if in.InitialWindow {
			if err := stageInitialWindow(tx, *p, &sim, actor, now); err != nil {
				return nil, err
			}
		}
		return sim, tx.Create(&sim).Error
	case "verify":
		var sim QualitySimulation
		if err := lockForUpdate(tx).Take(&sim, "tenant_id=0 AND id=?", id).Error; err != nil {
			return nil, err
		}
		if windowID(id) != in.InitialWindow || sim.State != "completed" || sim.Version != in.ExpectedVersion {
			return nil, ErrQualityConflict
		}
		if err := verifyQualityApprovalTx(tx, &sim, *cfg); err != nil {
			return nil, err
		}
		sim.State = "verified"
		sim.VerifiedAtMS = time.Now().UnixMilli()
		sim.VerifiedBy = actor
		sim.Version++
		return sim, tx.Save(&sim).Error
	case "groups":
		if in.Action == "enable" {
			if cfg.Paused || in.SimulationID == "" || windowID(in.SimulationID) != in.InitialWindow {
				return nil, ErrQualityCoverage
			}
			var sim QualitySimulation
			if err := lockForUpdate(tx).Take(&sim, "tenant_id=0 AND id=? AND group_uid=? AND state=?", in.SimulationID, id, "verified").Error; err != nil {
				return nil, err
			}
			if sim.GroupUID != id {
				return nil, ErrQualityConflict
			}
			if err := verifyQualityApprovalTx(tx, &sim, *cfg); err != nil {
				return nil, err
			}
			now = time.Now().UnixMilli()
		}
		return ChangeQualityPolicyTx(tx, 0, id, in.Action, in.ExpectedVersion, actor, in.Reason, now)
	case "retry":
		var b QualityBatch
		if err := lockForUpdate(tx).Take(&b, "tenant_id=0 AND batch_id=?", id).Error; err != nil {
			return nil, err
		}
		if b.Version != in.ExpectedVersion || b.State != "partial" {
			return nil, ErrQualityConflict
		}
		retry := tx.Model(&QualityRefundItem{}).Select("charge_id").Where("tenant_id=0 AND day=? AND state IN ?", b.Day, []string{"review", "pending", "awaiting_charge"})
		if err := tx.Model(&QualityCharge{}).Where("tenant_id=0 AND next_check_ms<>? AND charge_id IN (?)", pausedQualityDueMS, retry).UpdateColumn("next_check_ms", 0).Error; err != nil {
			return nil, err
		}
		b.Version++
		b.State = "running"
		return b, tx.Save(&b).Error
	case "resolve":
		var r QualityReview
		if err := lockForUpdate(tx).Take(&r, "tenant_id=0 AND id=?", id).Error; err != nil {
			return nil, err
		}
		if r.Version != in.ExpectedVersion || r.State != "open" {
			return nil, ErrQualityConflict
		}
		if len(strings.TrimSpace(in.Evidence)) < 1 || len(in.Evidence) > 191 || !slices.Contains([]string{"recheck", "confirm_excluded", "confirm_eligible"}, in.Action) {
			return nil, ErrQualityInvalid
		}
		if r.ChargeID != "" {
			if in.Action != "recheck" {
				return nil, ErrQualityInvalid
			}
		} else if r.Reason == "model_unresolved" {
			// Pre-fix gaps have no associated debit or reliable eligibility range.
			// Retire the marker without granting coverage to any interval.
			if in.Action != "recheck" {
				return nil, ErrQualityInvalid
			}
			var policy QualityPolicy
			if err := tx.Select("model").Take(&policy, "tenant_id=0 AND group_uid=? AND version_slot=0", r.GroupUID).Error; err != nil {
				return nil, err
			}
			if _, err := QualityModelClass(policy.Model); err != nil {
				return nil, err
			}
			r.EndAtMS = now
		} else if r.EndAtMS <= r.StartAtMS || in.Action == "recheck" {
			return nil, ErrQualityInvalid
		}
		if r.ChargeID == "" && (in.SentAtMS != 0 || in.PriorEpochOnly) {
			return nil, ErrQualityInvalid
		}
		r.State = in.Action
		r.ResolvedAtMS = now
		r.ActorID = actor
		r.Version++
		r.Evidence = in.Evidence
		if r.ChargeID != "" {
			if err := recheckQualityCharge(tx, &r, in); err != nil {
				return nil, err
			}
			return r, nil
		}
		if err := tx.Save(&r).Error; err != nil {
			return nil, err
		}
		if r.Reason == "model_unresolved" {
			return r, nil
		}
		return r, DirtyQualityIntervalTx(tx, 0, r.GroupUID, r.StartAtMS, r.EndAtMS)
	}
	return nil, ErrQualityInvalid
}

func ExecuteQualityCommand(ctx context.Context, actor int, op, id, key string, in QualityCommand) ([]byte, error) {
	if qualityMaintenance() {
		return nil, ErrQualityConflict
	}
	key = strings.TrimSpace(key)
	in.Reason = strings.TrimSpace(in.Reason)
	if in.SentAtMS != 0 || in.PriorEpochOnly || op != "trial" && len(in.ChargeIDs) != 0 {
		return nil, ErrQualityInvalid
	}
	if in.InitialWindow && op != "simulate" && op != "verify" && !(op == "groups" && in.Action == "enable") {
		return nil, ErrQualityInvalid
	}
	if actor <= 0 || key == "" || len(key) > 80 || in.Reason == "" || len(in.Reason) > 512 || in.ExpectedVersion <= 0 {
		return nil, ErrQualityInvalid
	}
	body, err := common.Marshal([]any{id, in})
	if err != nil {
		return nil, err
	}
	var result []byte
	var opts *sql.TxOptions
	if op == "verify" || op == "groups" && in.Action == "enable" || op == "simulate" && in.InitialWindow {
		opts = &sql.TxOptions{Isolation: sql.LevelRepeatableRead}
	}
	err = DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if (op == "retry" || op == "trial") && tx.Dialector.Name() == "postgres" {
			if err := tx.Exec("SET LOCAL lock_timeout = '40ms'").Error; err != nil {
				return err
			}
		}
		var cfg QualitySettings
		settings := tx
		if opts == nil {
			settings = lockForUpdate(tx)
		}
		if err := settings.Take(&cfg, "tenant_id=0").Error; err != nil {
			return err
		}
		var prev QualityOperation
		err := tx.Where("tenant_id=0 AND actor_id=? AND action=? AND operation_key=?", actor, op, key).Take(&prev).Error
		if err == nil {
			if prev.Input != string(body) || prev.OperationKey != key {
				return ErrQualityConflict
			}
			result = []byte(prev.Result)
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		value, err := applyQualityCommand(tx, actor, op, id, in, time.Now().UnixMilli(), &cfg)
		if err != nil {
			return err
		}
		result, err = common.Marshal(value)
		if err != nil {
			return err
		}
		return tx.Create(&QualityOperation{ActorID: actor, Action: op, OperationKey: key, Input: string(body), Result: string(result)}).Error
	}, opts)
	return result, err
}
