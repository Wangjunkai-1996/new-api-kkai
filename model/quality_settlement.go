package model

import (
	"context"
	"errors"
	"math"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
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

func qualityEvidence(tx *gorm.DB, c QualityCharge, now int64) (*QualityEvent, string, bool, int64, error) {
	var resolvedAt int64
	var p QualityPolicy
	if err := lockForUpdate(tx).Where("tenant_id=? AND group_uid=? AND version_slot=0", c.TenantID, c.GroupUID).Take(&p).Error; err != nil {
		return nil, "", true, 0, err
	}
	var reviews []QualityReview
	if err := lockForUpdate(tx).Where("tenant_id=? AND group_uid=? AND (charge_id=? OR (charge_id='' AND start_at_ms<=? AND (end_at_ms=0 OR end_at_ms>?)))", c.TenantID, c.GroupUID, c.ChargeID, c.SentAtMS, c.SentAtMS).Find(&reviews).Error; err != nil {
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

func processQualityCharge(tx *gorm.DB, c *QualityCharge, cfg QualitySettings, now int64, failed bool) error {
	// Park terminal rows outside the ready range. Funding and detection
	// changes wake the same original charge in their committing transaction.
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
	if c.GroupUID == "" || c.SentAtMS <= 0 {
		// A retried attempt can leave the group after a provisional receipt.
		if item.StatementID != "" {
			var prev QualityStatement
			if err = lockForUpdate(tx).Take(&prev, "tenant_id=? AND user_id=? AND statement_id=?", c.TenantID, c.UserID, item.StatementID).Error; err != nil {
				return err
			}
			if item.State == "credited" {
				return ErrQualityConflict
			}
			if err = tx.Delete(&item).Error; err != nil {
				return err
			}
			return qualityStatementState(tx, &prev)
		}
		if item.State != "" && item.State != "credited" {
			return tx.Delete(&item).Error
		}
		return nil
	}
	if item.State == "credited" {
		return nil
	}
	old := item
	e, reason, review, resolvedAt, err := qualityEvidence(tx, *c, now)
	if err != nil {
		return err
	}
	item.CheckedMS = now
	item.SentAtMS = c.SentAtMS
	item.Day = QualityDay(c.SentAtMS)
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
		r := QualityReview{ID: common.GetUUID(), GroupUID: c.GroupUID, TenantID: c.TenantID, EventID: item.EventID, ChargeID: c.ChargeID, Reason: item.Reason, StartAtMS: c.SentAtMS, State: "open", Version: 1}
		if err = upsertQualityReview(tx, r); err != nil {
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
		if item.State != "excluded" {
			item.StatementID = st.StatementID
		} else {
			item.StatementID = ""
		}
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
	if item.State == "pending" && now >= payAfter && !cfg.Paused {
		var batch QualityBatch
		err = lockForUpdate(tx).Where("tenant_id=? AND day=? AND delivery_day=?", c.TenantID, item.Day, QualityDay(now)).Take(&batch).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			batch = QualityBatch{TenantID: c.TenantID, Day: item.Day, DeliveryDay: QualityDay(now), BatchID: common.GetUUID()}
		} else if err != nil {
			return err
		}
		restored, err := ApplyQualityRefundTx(tx, c, batch.BatchID, now)
		if err != nil {
			return err
		}
		if c.RefundedQuota != item.PendingQuota || batch.RefundedQuota > math.MaxInt64-c.RefundedQuota {
			return ErrQualityReview
		}
		item.BatchID = batch.BatchID
		item.KeyRestoredQuota = restored
		item.State = "credited"
		item.PendingQuota = 0
		if err = tx.Save(&item).Error; err != nil {
			return err
		}
		batch.Version++
		batch.CreditedCount++
		batch.RefundedQuota += c.RefundedQuota
		batch.State = "running"
		if err = tx.Save(&batch).Error; err != nil {
			return err
		}
		out := QualityOutbox{ChargeID: c.ChargeID, TenantID: c.TenantID, UserID: c.UserID, StatementID: st.StatementID, Quota: c.RefundedQuota, Pending: true, DeliveryDay: batch.DeliveryDay}
		if err = tx.Create(&out).Error; err != nil {
			return err
		}
	}
	switch item.State {
	case "pending":
		c.NextCheckMS = payAfter
		if cfg.Paused && c.NextCheckMS <= now {
			c.NextCheckMS = now + 60000
		}
	case "review", "awaiting_charge":
		c.NextCheckMS = now + 300000
	}
	old.CheckedMS = now
	if st.StatementID != "" && old != item {
		return qualityStatementState(tx, &st)
	}
	return nil
}

// Serialize short transactions with the existing database lease fence. The
// charge is itself the durable work identity; an interrupted page needs no ack.
func processQualityTx(ctx context.Context, fence MembershipRecoveryLeaderFence, chargeID string, now int64, failed bool) error {
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := RequireMembershipRecoveryLeaderTx(tx, fence); err != nil {
			return err
		}
		var cfg QualitySettings
		if err := lockForUpdate(tx).Take(&cfg, "tenant_id=0").Error; err != nil {
			return err
		}
		// Detector updates hold the group lock before waking charges. Follow
		// that order here, then verify routing again after locking the debit.
		var route QualityCharge
		if err := tx.Select("group_uid").Take(&route, "tenant_id=0 AND charge_id=?", chargeID).Error; err != nil {
			return err
		}
		if route.GroupUID != "" {
			if _, err := lockQualityPolicy(tx, 0, route.GroupUID); err != nil {
				return err
			}
		}
		var c QualityCharge
		if err := lockForUpdate(tx).Take(&c, "tenant_id=0 AND charge_id=?", chargeID).Error; err != nil {
			return err
		}

		if c.NextCheckMS > now || c.GroupUID != route.GroupUID {
			return nil
		}
		if err := processQualityCharge(tx, &c, cfg, now, failed); err != nil {
			return err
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
		if err := RequireMembershipRecoveryLeaderTx(tx, fence); err != nil {
			return err
		}
		retry := now + time.Minute.Milliseconds()
		var err error
		if outbox {
			err = tx.Model(&QualityOutbox{}).Where("tenant_id=0 AND charge_id=? AND pending=? AND retry_at_ms<=?", id, true, now).UpdateColumn("retry_at_ms", retry).Error
		} else {
			err = tx.Model(&QualityCharge{}).Where("tenant_id=0 AND charge_id=? AND next_check_ms<=?", id, now).UpdateColumn("next_check_ms", retry).Error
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
		if err := RequireMembershipRecoveryLeaderTx(tx, fence); err != nil {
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

func drainQualityOutbox(ctx context.Context, fence MembershipRecoveryLeaderFence, now int64) (bool, error) {
	// Keep room for both recovered deliveries and newly credited charges.
	// Ordering by retry_at_ms alone lets a steady stream of zeros starve
	// every delayed notification forever.
	db := DB.WithContext(ctx)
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
		if retryErr := deferQualityWork(ctx, fence, out.ChargeID, now, true); retryErr != nil {
			return false, errors.Join(err, retryErr)
		}
		if first == nil {
			first = err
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
	db := DB.WithContext(ctx)
	// Reserve half a page for scheduled debits during sustained ingestion.
	// Fill unused space from either queue so idle workers still drain bursts.
	var due, fresh []string
	scheduled := db.Model(&QualityCharge{}).Where("tenant_id=0 AND next_check_ms>0 AND next_check_ms<=?", now).Order("next_check_ms,charge_id")
	if err := scheduled.Limit(100).Pluck("charge_id", &due).Error; err != nil {
		return false, err
	}
	if err := db.Model(&QualityCharge{}).Where("tenant_id=0 AND next_check_ms=0").Order("charge_id").Limit(100-min(50, len(due))).Pluck("charge_id", &fresh).Error; err != nil {
		return false, err
	}
	ids := append(due[:min(len(due), 100-len(fresh))], fresh...)
	var err error
	var first error
	for _, id := range ids {
		err = processQualityTx(ctx, fence, id, now, false)
		if errors.Is(err, ErrQualityReview) {
			err = processQualityTx(ctx, fence, id, now, true)
		}
		if errors.Is(err, ErrMembershipRecoveryFenceLost) || ctx.Err() != nil {
			return false, errors.Join(err, ctx.Err())
		}
		if err != nil {
			if retryErr := deferQualityWork(ctx, fence, id, now, false); retryErr != nil {
				return false, errors.Join(err, retryErr)
			}
			if first == nil {
				first = err
			}
		}
	}

	more, deliveryErr := drainQualityOutbox(ctx, fence, now)
	if errors.Is(deliveryErr, ErrMembershipRecoveryFenceLost) || ctx.Err() != nil {
		return false, errors.Join(deliveryErr, ctx.Err())
	}
	// A constantly full queue must not keep already paid batches running
	// indefinitely. Later credits reopen and reconcile their own batch.
	return more || len(ids) == 100, errors.Join(first, deliveryErr, finishQualityBatches(db, fence))
}

func finishQualityBatches(db *gorm.DB, fence MembershipRecoveryLeaderFence) error {
	return db.Transaction(func(tx *gorm.DB) error {
		if err := RequireMembershipRecoveryLeaderTx(tx, fence); err != nil {
			return err
		}
		var bs []QualityBatch
		if err := lockForUpdate(tx).Where("tenant_id=0 AND state=?", "running").
			Where("NOT EXISTS (SELECT 1 FROM quality_refund_items i JOIN quality_outboxes o ON o.tenant_id=i.tenant_id AND o.charge_id=i.charge_id WHERE i.tenant_id=0 AND i.day=quality_batches.day AND i.batch_id=quality_batches.batch_id AND o.pending=?)", true).
			Order("delivery_day,batch_id").Limit(100).Find(&bs).Error; err != nil {
			return err
		}
		for _, b := range bs {
			var count int64
			if err := tx.Model(&QualityRefundItem{}).Where("tenant_id=0 AND day=? AND state IN ?", b.Day, []string{"pending", "awaiting_charge", "review"}).Count(&count).Error; err != nil {
				return err
			}
			// A full page can leave unclassified debits without an item.
			// Do not report a completed day while those debits are queued.
			if count == 0 {
				day, err := time.ParseInLocation(time.DateOnly, b.Day, QualityZone)
				if err != nil {
					return err
				}
				var waiting []string
				if err := tx.Model(&QualityCharge{}).Where("tenant_id=0 AND next_check_ms<? AND sent_at_ms>=? AND sent_at_ms<?", int64(math.MaxInt64), day.UnixMilli(), day.AddDate(0, 0, 1).UnixMilli()).
					Where("state=? AND gpt=? AND refunded_quota=0 AND charged_quota>0 AND group_uid<>''", "settled", true).
					Limit(1).Pluck("charge_id", &waiting).Error; err != nil {
					return err
				}
				if len(waiting) > 0 {
					continue
				}
			}
			var credited struct{ Charges, Total int64 }
			if err := tx.Model(&QualityCredit{}).Where("tenant_id=0 AND batch_id=?", b.BatchID).
				Select("COUNT(DISTINCT charge_id) AS charges, COALESCE(SUM(quota),0) AS total").Scan(&credited).Error; err != nil {
				return err
			}
			if credited.Total != b.RefundedQuota || credited.Charges != b.CreditedCount {
				return ErrQualityConflict
			}
			b.State = "completed"
			if count > 0 {
				b.State = "partial"
			}
			b.Version++
			if err := tx.Save(&b).Error; err != nil {
				return err
			}
		}
		return RequireMembershipRecoveryLeaderTx(tx, fence)
	})
}
