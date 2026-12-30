package model

import (
	"context"
	"errors"
	"math"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// An archived probe can arrive after a request was first classified.
func DirtyQualityIntervalTx(tx *gorm.DB, tenantID int, uid string, start, end int64) error {
	q := tx.Model(&QualityCharge{}).Where("tenant_id=? AND group_uid=? AND sent_at_ms>=? AND refunded_quota=0", tenantID, uid, start)
	if end > 0 {
		q = q.Where("sent_at_ms<?", end)
	}
	return q.UpdateColumn("next_check_ms", 0).Error
}

func qualityDecision(c QualityCharge, event *QualityEvent, excluded string, review bool) (string, string, int64) {
	if c.SentAtMS <= 0 || c.GroupUID == "" || c.State == "review" {
		return "review", "missing_evidence", 0
	}
	if !c.GPT {
		return "excluded", "non_gpt", 0
	}
	if c.State == "released" {
		return "excluded", "no_charge", 0
	}
	if review {
		return "review", "missing_evidence", 0
	}
	if event == nil {
		return "excluded", excluded, 0
	}
	if c.State == "awaiting_charge" {
		return "awaiting_charge", "", 0
	}
	if c.State != "settled" || c.ChargedQuota < 0 || c.ChargedQuota > math.MaxInt32 || c.OtherRefundedQuota < 0 || c.OtherRefundedQuota > c.ChargedQuota || c.RefundedQuota < 0 || c.RefundedQuota > c.ChargedQuota-c.OtherRefundedQuota {
		return "review", "invalid_charge", 0
	}
	if c.ChargedQuota == 0 {
		return "excluded", "no_charge", 0
	}
	if c.RefundedQuota != 0 {
		return "review", "unmatched_credit", 0
	}
	if c.OtherRefundedQuota == c.ChargedQuota {
		return "excluded", "already_refunded", 0
	}
	return "pending", "", c.ChargedQuota - c.OtherRefundedQuota
}

func qualityDue(day, clock string) (int64, error) {
	d, err := time.ParseInLocation("2006-01-02 15:04", day+" "+clock, QualityZone)
	if err != nil {
		return 0, err
	}
	return d.AddDate(0, 0, 1).UnixMilli(), nil
}

// A late debit or review joins the next scheduled run. A missed run that
// was already eligible can catch up immediately, without changing its day.
func qualityPayAfter(due, evidence int64) int64 {
	if evidence <= due {
		return due
	}
	d := time.UnixMilli(due).In(QualityZone)
	at := time.UnixMilli(evidence).In(QualityZone)
	slot := time.Date(at.Year(), at.Month(), at.Day(), d.Hour(), d.Minute(), 0, 0, QualityZone)
	if slot.Before(at) {
		slot = slot.AddDate(0, 0, 1)
	}
	return slot.UnixMilli()
}

func (p *QualityPolicy) qualityEvidence(tx *gorm.DB, c QualityCharge, now int64) (*QualityEvent, string, bool, int64, error) {
	var resolvedAt int64
	if p == nil || p.GroupUID != c.GroupUID || p.TenantID != c.TenantID || p.VersionSlot != 0 {
		return nil, "", true, 0, ErrQualityConflict
	}
	var reviews []QualityReview
	if err := lockForUpdate(tx).Where("tenant_id=? AND group_uid=? AND (charge_id=? OR (charge_id='' AND reason<>'model_unresolved' AND start_at_ms<=? AND (end_at_ms=0 OR end_at_ms>?)))", c.TenantID, c.GroupUID, c.ChargeID, c.SentAtMS, c.SentAtMS).Find(&reviews).Error; err != nil {
		return nil, "", true, 0, err
	}
	var events []QualityEvent
	if err := lockForUpdate(tx).Where("tenant_id=? AND group_uid=? AND start_at_ms<=? AND (end_at_ms=0 OR end_at_ms>?)", c.TenantID, c.GroupUID, c.SentAtMS, c.SentAtMS).Limit(2).Find(&events).Error; err != nil {
		return nil, "", true, 0, err
	}
	var e *QualityEvent
	if len(events) > 0 {
		e = &events[0]
	}
	if len(events) > 1 || c.SentAtMS > now || c.GroupKey != p.GroupKey {
		return e, "", true, resolvedAt, nil
	}
	var confirmed, denied bool
	for _, r := range reviews {
		resolvedAt = max(resolvedAt, r.ResolvedAtMS)
		switch r.State {
		case "open":
			return e, "", true, resolvedAt, nil
		case "confirm_excluded":
			denied = true
		case "confirm_eligible":
			confirmed = true
		}
	}
	if denied {
		return nil, "not_covered", confirmed, resolvedAt, nil
	}
	if e != nil {
		// A missed probe casts doubt from the expected next sample, not
		// from the last red itself. Use the same boundary as the detector
		// even when this transaction precedes the next gap sweep.
		if e.EndAtMS == 0 && !confirmed {
			_, start, _ := p.missingProbe(now)
			if p.GapStartMS > 0 && (start == 0 || p.GapStartMS < start) {
				start = p.GapStartMS
			}
			if start > 0 && c.SentAtMS >= start {
				return e, "", true, resolvedAt, nil
			}
			// Grace delays opening a gap. It cannot guarantee coverage:
			// a delayed or lost sample can backdate a gap to its due time.
			base := p.LastValidAtMS
			if base == 0 {
				base = p.EffectiveAtMS
			}
			if base == 0 {
				base = p.LastCheckedAtMS
			}
			if c.SentAtMS >= base+qualityIntervalMS {
				return e, "awaiting_probe", false, resolvedAt, nil
			}
		}
		return e, "", false, resolvedAt, nil
	}
	var history QualityPolicy
	err := tx.Where("tenant_id=? AND group_uid=? AND version_slot>0 AND effective_at_ms<=?", c.TenantID, c.GroupUID, c.SentAtMS).Order("version_slot DESC").Take(&history).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, "", true, 0, err
	}
	if history.Mode != "covered" && history.Mode != "closing" {
		return nil, "not_covered", false, resolvedAt, nil
	}
	if confirmed {
		for _, r := range reviews {
			if r.State == "confirm_eligible" && r.ChargeID == "" && r.EndAtMS > r.StartAtMS {
				return &QualityEvent{EventID: r.EventID, PolicyVersion: history.PolicyVersion, StartAtMS: r.StartAtMS, EndAtMS: r.EndAtMS}, "", false, resolvedAt, nil
			}
		}
	}
	var prior int64
	if err = tx.Model(&QualityEvent{}).Where("tenant_id=? AND group_uid=? AND end_at_ms>0 AND end_at_ms<=?", c.TenantID, c.GroupUID, c.SentAtMS).Limit(1).Count(&prior).Error; err != nil {
		return nil, "", true, 0, err
	}
	if prior > 0 {
		return nil, "at_or_after_end", false, resolvedAt, nil
	}
	return nil, "before_start", false, resolvedAt, nil
}

func qualityStatementState(tx *gorm.DB, s *QualityStatement) error {
	var states []string
	if err := tx.Model(&QualityRefundItem{}).Where("statement_id=? AND tenant_id=? AND user_id=?", s.StatementID, s.TenantID, s.UserID).Distinct("state").Pluck("state", &states).Error; err != nil {
		return err
	}
	var paid, review, pending bool
	for _, state := range states {
		switch state {
		case "credited":
			paid = true
		case "review":
			review = true
		case "pending", "awaiting_charge":
			pending = true
		}
	}
	switch {
	case paid && (review || pending):
		s.State = "partial"
	case paid:
		s.State = "credited"
	case review:
		s.State = "review"
	case pending:
		s.State = "pending"
	default:
		s.State = "excluded"
	}
	s.Revision++
	return tx.Save(s).Error
}

// A distinct value in the existing due index separates paused, already-due
// payments from terminal charges. Evidence changes still wake either via zero.
const pausedQualityDueMS int64 = math.MaxInt64 - 1
const qualityResumePage = 10
const qualityReviewRetryMS = 5 * 60 * 1000

const parkedQualityReviewSQL = "state='review' AND next_check_ms=? AND sent_at_ms<=0 AND group_uid<>'' AND charged_quota>0 AND refunded_quota=0 AND settled_at_ms>0"

// Older workers parked completed debits with no dispatch time as if
// they were uncharged attempts. Reclaim just those reviews, under the fence.
func (c *QualityCharge) missingQualityDispatch() bool {
	return c.State == "review" && c.ChargedQuota > 0 && c.RefundedQuota == 0 && c.SettledAtMS > 0 && c.GroupUID != "" && c.SentAtMS <= 0
}

func openQualityItemReviewTx(tx *gorm.DB, c *QualityCharge, item *QualityRefundItem, reason string) error {
	r := QualityReview{ID: common.GetUUID(), TenantID: c.TenantID, GroupUID: c.GroupUID, EventID: item.EventID,
		ChargeID: c.ChargeID, Reason: reason, StartAtMS: c.SentAtMS, State: "open", Version: 1}
	// Keep the original review identity if the route was lost. This evidence
	// is for reconciliation only. Never restore payment eligibility from it.
	if r.StartAtMS <= 0 {
		r.StartAtMS = item.SentAtMS
	}
	if r.GroupUID == "" && item.EventID != "" {
		if err := tx.Model(&QualityEvent{}).Select("group_uid").Where("tenant_id=? AND event_id=?", c.TenantID, item.EventID).Scan(&r.GroupUID).Error; err != nil {
			return err
		}
	}
	return upsertQualityReview(tx, r)
}

func holdQualityPostingTx(tx *gorm.DB, c *QualityCharge, item *QualityRefundItem, now int64) error {
	if c.missingQualityDispatch() {
		// Leave the limited legacy queue so the next page can make progress.
		c.NextCheckMS = now + qualityReviewRetryMS
	}
	if err := openQualityItemReviewTx(tx, c, item, "funding_conflict"); err != nil {
		return err
	}
	// Only withdraw the pending amount. Keep posted credits and all routing evidence.
	if item.State != "pending" && item.State != "awaiting_charge" {
		return nil
	}
	err := qualityChanged(tx.Model(item).Updates(map[string]any{
		"state": "review", "reason": "funding_conflict", "pending_quota": 0,
	}))
	if err != nil || item.StatementID == "" {
		return err
	}
	var st QualityStatement
	err = lockForUpdate(tx).Take(&st, "tenant_id=? AND user_id=? AND statement_id=?", c.TenantID, c.UserID, item.StatementID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return qualityStatementState(tx, &st)
}

func processQualityCharge(tx *gorm.DB, c *QualityCharge, policy *QualityPolicy, cfg QualitySettings, now int64, failed bool, approved *qualityTrialItem) error {
	// Park terminal rows outside the ready range. Funding and detection
	// changes wake the same original charge in their committing transaction.
	resuming := c.NextCheckMS == pausedQualityDueMS
	c.NextCheckMS = math.MaxInt64
	var item QualityRefundItem
	err := lockForUpdate(tx).Where("tenant_id=? AND charge_id=?", c.TenantID, c.ChargeID).Take(&item).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		item = QualityRefundItem{ItemID: common.GetUUID(), ChargeID: c.ChargeID, TenantID: c.TenantID, UserID: c.UserID}
	} else if err != nil {
		return err
	}
	if item.UserID != c.UserID {
		return ErrQualityConflict
	}
	// A retry can leave the group after a provisional receipt. Only discard
	// an unpaid item, even if the original dispatch or charge total was lost.
	withdrawn := c.GroupUID == "" || c.SentAtMS <= 0 && !c.missingQualityDispatch()
	if item.hasPosting() || withdrawn && (item.State != "" || c.RefundedQuota != 0 || c.KeyRestoredQuota != 0) {
		err := checkQualityCreditHistory(tx, c, &item)
		if errors.Is(err, ErrQualityReview) {
			return holdQualityPostingTx(tx, c, &item, now)
		}
		if err != nil || item.State == "credited" {
			return err
		}
	}
	if withdrawn {
		if item.State == "" {
			return nil
		}
		if item.StatementID == "" {
			return tx.Delete(&item).Error
		}
		var prev QualityStatement
		if err = lockForUpdate(tx).Take(&prev, "tenant_id=? AND user_id=? AND statement_id=?", c.TenantID, c.UserID, item.StatementID).Error; err != nil {
			return err
		}
		if err = tx.Delete(&item).Error; err != nil {
			return err
		}
		if err := dirtyQualityBatchDays(tx, item, QualityRefundItem{}); err != nil {
			return err
		}
		return qualityStatementState(tx, &prev)
	}
	wasReview := c.State == "review"
	if !failed && approved == nil {
		if err := autoRecheckQualityCharge(tx, c, &item, now); err != nil {
			return err
		}
	}
	old := item
	var e *QualityEvent
	var reason string
	var resolvedAt int64
	review := c.State == "review"
	if !review {
		e, reason, review, resolvedAt, err = policy.qualityEvidence(tx, *c, now)
		if err != nil {
			return err
		}
	}
	item.CheckedMS = now
	item.SentAtMS = c.SentAtMS
	item.Day = QualityDay(c.SentAtMS)
	if c.missingQualityDispatch() {
		// Temporary display day only. Eligibility always requires actual dispatch.
		item.Day = QualityDay(c.SettledAtMS)
	}
	item.EventID = ""
	item.PolicyVersion = 0
	if e != nil {
		item.EventID = e.EventID
		item.PolicyVersion = e.PolicyVersion
	}
	item.State, item.Reason, item.PendingQuota = qualityDecision(*c, e, reason, review)
	if failed && item.State == "pending" {
		item.State = "review"
		item.Reason = "funding_conflict"
		item.PendingQuota = 0
	}
	if item.State == "review" && (!review || item.Reason == "funding_conflict") {
		if err = openQualityItemReviewTx(tx, c, &item, item.Reason); err != nil {
			return err
		}
	}
	var st QualityStatement
	if item.State != "excluded" || old.StatementID != "" && item.Day == old.Day {
		err = lockForUpdate(tx).Where("tenant_id=? AND user_id=? AND day=?", c.TenantID, c.UserID, item.Day).Take(&st).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			due, err := qualityDue(item.Day, cfg.SettlementTime)
			if err != nil {
				return err
			}
			st = QualityStatement{TenantID: c.TenantID, UserID: c.UserID, Day: item.Day, StatementID: common.GetUUID(), DueAtMS: due}
		} else if err != nil {
			return err
		}
		item.StatementID = st.StatementID
	}
	if item.State == "excluded" {
		item.StatementID = ""
	}
	if err = tx.Save(&item).Error; err != nil {
		return err
	}
	if old.StatementID != "" && old.Day != item.Day {
		var prev QualityStatement
		if err = lockForUpdate(tx).Take(&prev, "tenant_id=? AND statement_id=? AND user_id=?", c.TenantID, old.StatementID, c.UserID).Error; err != nil {
			return err
		}
		if err = qualityStatementState(tx, &prev); err != nil {
			return err
		}
	}
	payAfter := qualityPayAfter(st.DueAtMS, max(c.SettledAtMS, resolvedAt))
	// A pending item checked after it was already payable survived a
	// pause (including v1), or a deferred retry. Dirtying its schedule
	// must not bypass the bounded recovery queue.
	// Dispatch recovery can move the debit to another day. Never post in
	// that transaction: the next pass takes the settled origin lock first.
	catchUp := wasReview || !resuming && old.State == "pending" && old.CheckedMS >= payAfter
	payable := item.State == "pending" && now >= payAfter && !cfg.Paused && !catchUp
	waitProbe := reason == "awaiting_probe"
	if payable && !waitProbe && e != nil && e.EndAtMS == 0 {
		// A result can be in flight when the catalog sweep skips a
		// locked group. Do not pay across an unresolved probe boundary.
		var running int64
		if err := tx.Model(&QualityProbe{}).Where("tenant_id=? AND group_uid=? AND state='running' AND started_at_ms<=?", c.TenantID, c.GroupUID, c.SentAtMS).Count(&running).Error; err != nil {
			return err
		}
		waitProbe = running > 0
	}
	if approved != nil && (!payable || waitProbe || e == nil || e.EndAtMS == 0 || trialItem(item) != *approved || trialItem(old) != *approved) {
		return ErrQualityConflict
	}
	if payable && !waitProbe {
		if err := postQualityRefundTx(tx, c, &item, now); err != nil {
			return err
		}
	}
	switch item.State {
	case "pending":
		c.NextCheckMS = payAfter
		if waitProbe {
			c.NextCheckMS = now + 15000
		} else if (cfg.Paused || catchUp) && c.NextCheckMS <= now {
			c.NextCheckMS = pausedQualityDueMS
		}
	case "review", "awaiting_charge":
		c.NextCheckMS = now + qualityReviewRetryMS
	}
	// A later delivery may clear a previous day's final pending item.
	// Reconcile any affected batches without reopening their credits.
	if err := dirtyQualityBatchDays(tx, old, item); err != nil {
		return err
	}
	old.CheckedMS = now
	if st.StatementID != "" && old != item {
		return qualityStatementState(tx, &st)
	}
	return nil
}

// Payment, the final item, batch totals and delivery request commit together.
// The caller owns the fenced transaction and has checked eligibility.
func postQualityRefundTx(tx *gorm.DB, c *QualityCharge, item *QualityRefundItem, now int64) error {
	var batch QualityBatch
	day := QualityDay(now)
	err := lockForUpdate(tx).Where("tenant_id=? AND day=? AND delivery_day=?", c.TenantID, item.Day, day).Take(&batch).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		batch = QualityBatch{TenantID: c.TenantID, Day: item.Day, DeliveryDay: day, BatchID: common.GetUUID()}
	} else if err != nil {
		return err
	}
	if err := creditQualityFundsTx(tx, c, item, batch.BatchID, now); err != nil {
		return err
	}
	if c.RefundedQuota != item.PendingQuota || batch.RefundedQuota > math.MaxInt64-c.RefundedQuota {
		return ErrQualityReview
	}
	item.BatchID = batch.BatchID
	item.KeyRestoredQuota = c.KeyRestoredQuota
	item.State = "credited"
	item.PendingQuota = 0
	if err = tx.Save(item).Error; err != nil {
		return err
	}
	batch.Version++
	batch.CreditedCount++
	batch.RefundedQuota += c.RefundedQuota
	batch.State = "running"
	if err = tx.Save(&batch).Error; err != nil {
		return err
	}
	out := QualityOutbox{ChargeID: c.ChargeID, TenantID: c.TenantID, UserID: c.UserID, StatementID: item.StatementID, Quota: c.RefundedQuota, Pending: true, DeliveryDay: batch.DeliveryDay}
	return tx.Create(&out).Error
}

// Take the common lease first. A lock on one payer, message or batch
// must not consume the entire worker deadline while holding this lease.
// SET LOCAL is scoped to this transaction, including on pooled connections.
func beginQualityWorkTx(tx *gorm.DB, fence MembershipRecoveryLeaderFence) error {
	if err := RequireMembershipRecoveryLeaderTx(tx, fence); err != nil {
		return err
	}
	if tx.Dialector.Name() == "postgres" {
		return tx.Exec("SET LOCAL lock_timeout = '40ms'").Error
	}
	return nil
}

// Serialize short transactions with the existing database lease fence. The
// charge is itself the durable work identity; an interrupted page needs no ack.
func processQualityTx(ctx context.Context, fence MembershipRecoveryLeaderFence, chargeID string, now int64, failed, resume bool) error {
	return processQualityDebitTx(ctx, fence, chargeID, now, failed, resume, 0)
}

func processQualityDebitTx(ctx context.Context, fence MembershipRecoveryLeaderFence, chargeID string, now int64, failed, resume bool, trialVersion int64) error {
	if qualityMaintenance() {
		return ErrQualityConflict
	}
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := beginQualityWorkTx(tx, fence); err != nil {
			return err
		}
		var cfg QualitySettings
		if err := lockForUpdate(tx).Take(&cfg, "tenant_id=0").Error; err != nil {
			return err
		}
		if trialVersion != 0 && (cfg.Paused || cfg.Version != trialVersion) {
			return nil
		}
		var trial *qualityTrial
		var approved *qualityTrialItem
		if !cfg.Paused {
			var err error
			trial, err = qualityTrialTx(tx, cfg)
			if err != nil {
				return err
			}
			if trialVersion != 0 && trial == nil {
				return ErrQualityConflict
			}
			if trial != nil {
				if trialVersion != trial.Version {
					return nil
				}
				if max(now, time.Now().UnixMilli()) >= trial.ExpiresAtMS {
					return stopQualityTrial(tx, &cfg)
				}
				// Only the next approved debit may advance this durable list.
				// A previously selected normal page cannot slip payments in.
				if trial.Items[0].ChargeID != chargeID {
					return nil
				}
				approved = &trial.Items[0]
			}
		}
		// Detector updates hold the group lock before waking charges. Follow
		// that order here, then verify routing again after locking the debit.
		var route QualityCharge
		if err := tx.Select("tenant_id", "group_uid", "business_key", "user_id", "state", "gpt", "refunded_quota").Take(&route, "tenant_id=0 AND charge_id=?", chargeID).Error; err != nil {
			return err
		}
		var policy *QualityPolicy
		if route.GroupUID != "" {
			var err error
			policy, err = lockQualityPolicy(tx, 0, route.GroupUID)
			if err != nil {
				return err
			}
		}
		if !failed && route.State == "settled" && route.GPT && route.RefundedQuota == 0 {
			if err := lockQualityOriginTx(tx, &route); err != nil {
				return err
			}
		}
		var c QualityCharge
		if err := lockForUpdate(tx).Take(&c, "tenant_id=0 AND charge_id=?", chargeID).Error; err != nil {
			return err
		}

		parkedReview := c.NextCheckMS == math.MaxInt64 && c.missingQualityDispatch()
		resuming := resume && c.NextCheckMS == pausedQualityDueMS && !cfg.Paused
		if c.GroupUID != route.GroupUID || c.BusinessKey != route.BusinessKey || c.UserID != route.UserID || c.State != route.State || c.GPT != route.GPT || c.RefundedQuota != route.RefundedQuota || c.NextCheckMS > now && !parkedReview && !resuming && approved == nil {
			return nil
		}
		if approved != nil {
			c.NextCheckMS = pausedQualityDueMS
		}
		if err := processQualityCharge(tx, &c, policy, cfg, now, failed, approved); err != nil {
			return err
		}
		if trial != nil {
			if c.RefundedQuota != approved.Quota || c.RefundedQuota <= 0 || time.Now().UnixMilli() >= trial.ExpiresAtMS {
				return ErrQualityConflict
			}
			if err := trial.advance(tx, &cfg); err != nil {
				return err
			}
		}
		if err := tx.Model(&c).UpdateColumn("next_check_ms", c.NextCheckMS).Error; err != nil {
			return err
		}
		return RequireMembershipRecoveryLeaderTx(tx, fence)
	})
}

// An outbox row is a delivery request, never the authority for an amount.
// Reconcile allocation credits against the debit before publishing its receipt.
func checkQualityDelivery(tx *gorm.DB, row QualityOutbox) error {
	var total int64
	err := tx.Table("quality_credits a").
		Joins("JOIN quality_refund_items i ON i.tenant_id=a.tenant_id AND i.user_id=a.user_id AND i.charge_id=a.charge_id AND i.item_id=a.item_id AND i.batch_id=a.batch_id").
		Joins("JOIN quality_charges c ON c.tenant_id=a.tenant_id AND c.user_id=a.user_id AND c.charge_id=a.charge_id").
		Joins("JOIN quality_batches b ON b.tenant_id=a.tenant_id AND b.batch_id=a.batch_id AND b.day=i.day").
		Where("a.tenant_id=0 AND a.user_id=? AND a.charge_id=? AND i.statement_id=? AND i.state=? AND b.delivery_day=?", row.UserID, row.ChargeID, row.StatementID, "credited", row.DeliveryDay).
		Where("c.refunded_quota=? AND c.charged_quota-c.other_refunded_quota=c.refunded_quota", row.Quota).
		Select("COALESCE(SUM(a.quota),0)").Scan(&total).Error
	if err != nil {
		return err
	}
	if total <= 0 || total != row.Quota {
		return ErrQualityConflict
	}
	return nil
}

// A failed row remains eligible for retry. Delay it only after its original
// transaction has rolled back, and never overwrite a concurrent completion.
func deferQualityWork(ctx context.Context, fence MembershipRecoveryLeaderFence, id string, now int64, outbox bool) error {
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := beginQualityWorkTx(tx, fence); err != nil {
			return err
		}
		retry := now + time.Minute.Milliseconds()
		var err error
		if outbox {
			err = tx.Model(&QualityOutbox{}).Where("tenant_id=0 AND charge_id=? AND pending=? AND retry_at_ms<=?", id, true, now).UpdateColumn("retry_at_ms", retry).Error
		} else {
			// Legacy missing-dispatch rows sit outside the due range. Back
			// them off too, without reviving a completed debit.
			err = tx.Model(&QualityCharge{}).Where("tenant_id=0 AND charge_id=?", id).
				Where("next_check_ms<=? OR next_check_ms=? OR ("+parkedQualityReviewSQL+")", now, pausedQualityDueMS, int64(math.MaxInt64)).
				UpdateColumn("next_check_ms", retry).Error
		}
		if err != nil {
			return err
		}
		return RequireMembershipRecoveryLeaderTx(tx, fence)
	})
}

func deliverQualityOutbox(ctx context.Context, fence MembershipRecoveryLeaderFence, out QualityOutbox, now int64) error {
	var c QualityCharge
	if err := DB.WithContext(ctx).Take(&c, "tenant_id=0 AND user_id=? AND charge_id=?", out.UserID, out.ChargeID).Error; err != nil {
		return err
	}
	if err := refreshQualityRefundCacheContext(ctx, &c); err != nil {
		return err
	}
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := beginQualityWorkTx(tx, fence); err != nil {
			return err
		}
		var row QualityOutbox
		if err := lockForUpdate(tx).Take(&row, "charge_id=? AND tenant_id=0", out.ChargeID).Error; err != nil {
			return err
		}
		if !row.Pending || row.RetryAtMS > now {
			return nil
		}
		if err := checkQualityDelivery(tx, row); err != nil {
			return err
		}
		var n QualityNotification
		err := lockForUpdate(tx).Where("tenant_id=0 AND user_id=? AND delivery_day=?", row.UserID, row.DeliveryDay).Take(&n).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			n = QualityNotification{ID: common.GetUUID(), UserID: row.UserID, DeliveryDay: row.DeliveryDay}
		} else if err != nil {
			return err
		}
		if row.Quota <= 0 || n.CreditedQuota > math.MaxInt64-row.Quota {
			return ErrQualityConflict
		}
		n.Revision++
		n.CreditedQuota += row.Quota
		if err = tx.Save(&n).Error; err != nil {
			return err
		}
		row.Pending = false
		row.RetryAtMS = 0
		row.NotificationID = n.ID
		if err := tx.Save(&row).Error; err != nil {
			return err
		}
		return RequireMembershipRecoveryLeaderTx(tx, fence)
	})
}

// Discovery runs in autocommit. Locked rows do not consume the page limit,
// and these locks end with the SELECT. A candidate must still pass all
// checks in its own transaction, beginning with the leader fence.
func qualityQueueCandidates(db *gorm.DB) *gorm.DB {
	if db.Dialector.Name() == "postgres" {
		return db.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).Session(&gorm.Session{})
	}
	return db
}

func drainQualityOutbox(ctx context.Context, fence MembershipRecoveryLeaderFence, now int64) (bool, error) {
	// Keep room for both recovered deliveries and newly credited charges.
	// Ordering by retry_at_ms alone lets a steady stream of zeros starve
	// every delayed notification forever.
	db := qualityQueueCandidates(DB.WithContext(ctx))
	var due, fresh []QualityOutbox
	if err := db.Where("tenant_id=0 AND pending=? AND retry_at_ms>0 AND retry_at_ms<=?", true, now).Order("retry_at_ms,delivery_day,charge_id").Limit(100).Find(&due).Error; err != nil {
		return false, err
	}
	if err := db.Where("tenant_id=0 AND pending=? AND retry_at_ms=0", true).Order("delivery_day,charge_id").Limit(100 - min(50, len(due))).Find(&fresh).Error; err != nil {
		return false, err
	}
	entries := append(due[:min(len(due), 100-len(fresh))], fresh...)
	var first error
	for _, out := range entries {
		err := deliverQualityOutbox(ctx, fence, out, now)
		if err == nil {
			continue
		}
		if errors.Is(err, ErrMembershipRecoveryFenceLost) || ctx.Err() != nil {
			return false, errors.Join(err, ctx.Err())
		}
		retryErr := deferQualityWork(ctx, fence, out.ChargeID, now, true)
		if errors.Is(retryErr, ErrMembershipRecoveryFenceLost) || ctx.Err() != nil {
			return false, errors.Join(err, retryErr, ctx.Err())
		}
		if first == nil {
			first = errors.Join(err, retryErr)
		}
	}
	return len(entries) == 100, first
}

func RunQualitySettlement(ctx context.Context, fence MembershipRecoveryLeaderFence, now int64) error {
	_, err := RunQualitySettlementPage(ctx, fence, now)
	return err
}

// RunQualitySettlementPage reports whether either queue filled its bounded page.
func RunQualitySettlementPage(ctx context.Context, fence MembershipRecoveryLeaderFence, now int64) (bool, error) {
	if qualityMaintenance() {
		return false, nil
	}
	if copied, err := transferBridgeReceipts(ctx, fence); err != nil || copied {
		return copied, err
	}
	db := DB.WithContext(ctx)
	queue := qualityQueueCandidates(db)
	// Reserve half a page for scheduled debits during sustained ingestion.
	// Fill unused space from either queue so idle workers still drain bursts.
	var due, fresh, parked, resumed []string
	// This read only limits discovery. processQualityTx locks the settings
	// again so a subsequent pause stops even an already selected page.
	var cfg QualitySettings
	if err := db.Select("paused", "version").Take(&cfg, "tenant_id=0").Error; err != nil {
		return false, err
	}
	if !cfg.Paused {
		trial, err := qualityTrialTx(db, cfg)
		if err != nil {
			return false, err
		}
		if trial != nil {
			return false, trial.run(ctx, fence, now)
		}
		if err := queue.Model(&QualityCharge{}).Where("tenant_id=0 AND next_check_ms=?", pausedQualityDueMS).
			Order("charge_id").Limit(qualityResumePage).Pluck("charge_id", &resumed).Error; err != nil {
			return false, err
		}
	}
	limit := 100 - len(resumed)
	if err := queue.Model(&QualityCharge{}).Where("tenant_id=0 AND "+parkedQualityReviewSQL, int64(math.MaxInt64)).Order("updated_at_ms,charge_id").Limit(10).Pluck("charge_id", &parked).Error; err != nil {
		return false, err
	}
	scheduled := queue.Model(&QualityCharge{}).Where("tenant_id=0 AND next_check_ms>0 AND next_check_ms<=?", now).Order("next_check_ms,charge_id")
	if err := scheduled.Limit(limit).Pluck("charge_id", &due).Error; err != nil {
		return false, err
	}
	if err := queue.Model(&QualityCharge{}).Where("tenant_id=0 AND next_check_ms=0").Order("charge_id").Limit(limit-min(limit/2, len(due))).Pluck("charge_id", &fresh).Error; err != nil {
		return false, err
	}
	ids := append(resumed, due[:min(len(due), limit-len(fresh))]...)
	ids = append(ids, fresh...)
	ids = append(ids, parked...)
	var err error
	var first error
	for index, id := range ids {
		resume := index < len(resumed)
		err = processQualityTx(ctx, fence, id, now, false, resume)
		if errors.Is(err, ErrQualityReview) {
			err = processQualityTx(ctx, fence, id, now, true, resume)
		}
		if errors.Is(err, ErrMembershipRecoveryFenceLost) || ctx.Err() != nil {
			return false, errors.Join(err, ctx.Err())
		}
		if err != nil {
			retryErr := deferQualityWork(ctx, fence, id, now, false)
			if errors.Is(retryErr, ErrMembershipRecoveryFenceLost) || ctx.Err() != nil {
				return false, errors.Join(err, retryErr, ctx.Err())
			}
			if first == nil {
				first = errors.Join(err, retryErr)
			}
		}
	}

	more, deliveryErr := drainQualityOutbox(ctx, fence, now)
	if errors.Is(deliveryErr, ErrMembershipRecoveryFenceLost) || ctx.Err() != nil {
		return false, errors.Join(deliveryErr, ctx.Err())
	}
	// A constantly full queue must not keep already paid batches running
	// indefinitely. Later credits reopen and reconcile their own batch.
	return more || len(ids) >= 100 || len(parked) == 10 || len(resumed) == qualityResumePage, errors.Join(first, deliveryErr, finishQualityBatches(db, fence))
}

func dirtyQualityBatchDays(tx *gorm.DB, old, current QualityRefundItem) error {
	if old.Day == current.Day && old.State == current.State {
		return nil
	}
	var days []string
	for _, item := range []QualityRefundItem{old, current} {
		switch item.State {
		case "pending", "awaiting_charge", "review":
			days = append(days, item.Day)
		}
	}
	if len(days) == 0 {
		return nil
	}
	return tx.Model(&QualityBatch{}).Where("tenant_id=0 AND day IN ? AND state IN ?", days, []string{"completed", "partial"}).
		Updates(map[string]any{"state": "running", "version": gorm.Expr("version+1")}).Error
}

const readyQualityBatchSQL = `tenant_id=0 AND state='running' AND NOT EXISTS (
	SELECT 1 FROM quality_refund_items i JOIN quality_outboxes o ON o.tenant_id=i.tenant_id AND o.charge_id=i.charge_id
	WHERE i.tenant_id=0 AND i.day=quality_batches.day AND i.batch_id=quality_batches.batch_id AND o.pending)`

// The cursor advances even over a full page of days awaiting classification.
// Selectors do not authorize writes. Every candidate is rechecked under its
// own fence and row lock so an invalid batch cannot roll back a healthy one.
func finishQualityBatches(db *gorm.DB, fence MembershipRecoveryLeaderFence) error {
	var first error
	var cursor string
	for completed := 0; completed < 100; {
		var ids []string
		q := db.Model(&QualityBatch{}).Where(readyQualityBatchSQL)
		if cursor != "" {
			q = q.Where("batch_id>?", cursor)
		}
		if err := q.Order("batch_id").Limit(100).Pluck("batch_id", &ids).Error; err != nil {
			return errors.Join(first, err)
		}
		for _, id := range ids {
			cursor = id
			done, err := finishQualityBatch(db, fence, id)
			if errors.Is(err, ErrMembershipRecoveryFenceLost) || db.Statement.Context.Err() != nil {
				return errors.Join(first, err, db.Statement.Context.Err())
			}
			if first == nil {
				first = err
			}
			if done {
				completed++
				if completed == 100 {
					return first
				}
			}
		}
		if len(ids) < 100 {
			break
		}
	}
	// Even an empty pass must detect lease loss.
	return errors.Join(first, db.Transaction(func(tx *gorm.DB) error {
		return RequireMembershipRecoveryLeaderTx(tx, fence)
	}))
}

func finishQualityBatch(db *gorm.DB, fence MembershipRecoveryLeaderFence, id string) (bool, error) {
	var done, conflict bool
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := beginQualityWorkTx(tx, fence); err != nil {
			return err
		}
		var b QualityBatch
		err := lockForUpdate(tx).Where(readyQualityBatchSQL).Take(&b, "batch_id=?", id).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		var count int64
		if err := tx.Model(&QualityRefundItem{}).Where("tenant_id=0 AND day=? AND state IN ?", b.Day, []string{"pending", "awaiting_charge", "review"}).Count(&count).Error; err != nil {
			return err
		}
		day, dateErr := time.ParseInLocation(time.DateOnly, b.Day, QualityZone)
		if dateErr == nil && count == 0 {
			// A full page can leave unclassified debits without an item.
			var waiting []string
			from, until := day.UnixMilli(), day.AddDate(0, 0, 1).UnixMilli()
			if err := tx.Model(&QualityCharge{}).Where("tenant_id=0 AND refunded_quota=0 AND charged_quota>0 AND group_uid<>''").
				Where("((state='settled' AND gpt=? AND next_check_ms<? OR state='review') AND sent_at_ms>=? AND sent_at_ms<? OR state='review' AND sent_at_ms<=0 AND settled_at_ms>=? AND settled_at_ms<?)", true, int64(math.MaxInt64), from, until, from, until).
				Limit(1).Pluck("charge_id", &waiting).Error; err != nil {
				return err
			}
			if len(waiting) > 0 {
				return nil
			}
		}
		var credited struct{ Charges, Total int64 }
		if err := tx.Model(&QualityCredit{}).Where("tenant_id=0 AND batch_id=?", b.BatchID).
			Select("COUNT(DISTINCT charge_id) AS charges, COALESCE(SUM(quota),0) AS total").Scan(&credited).Error; err != nil {
			return err
		}
		// Preserve all financial fields. The existing partial-batch retry
		// action can resume reconciliation after the discrepancy is fixed.
		conflict = dateErr != nil || credited.Total != b.RefundedQuota || credited.Charges != b.CreditedCount
		state := "completed"
		if count > 0 || conflict {
			state = "partial"
		}
		if err := qualityChanged(tx.Model(&b).Where("state='running'").Updates(map[string]any{"state": state, "version": gorm.Expr("version+1")})); err != nil {
			return err
		}
		done = true
		return RequireMembershipRecoveryLeaderTx(tx, fence)
	})
	if err != nil {
		return false, err
	}
	if conflict {
		return true, ErrQualityConflict
	}
	return done, nil
}
