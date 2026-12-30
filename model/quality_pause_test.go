package model

import (
	"context"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setQualityPaused(t *testing.T, version int64, pause bool, key string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	_, err := ExecuteQualityCommand(ctx, 7, "settings", "", key, QualityCommand{Paused: &pause, Reason: key, ExpectedVersion: version})
	require.NoError(t, err)
}

func TestQualityPausedRecovery(t *testing.T) {
	db, fence, due := workerFaultFixture(t, 23)
	ctx := t.Context()
	setQualityPaused(t, 1, true, "stop")
	require.NoError(t, RunQualitySettlement(ctx, fence, due))
	// No timer writes on unchanged days, even after the old retry interval.
	require.NoError(t, RunQualitySettlement(ctx, fence, due+120000))
	var n int64
	require.NoError(t, db.Model(&QualityRefundItem{}).Where("state='pending' AND checked_ms=? AND pending_quota=3", due).Count(&n).Error)
	require.EqualValues(t, 23, n)
	checkWorkerAccounting(t, db, 0, 0)
	if db.Dialector.Name() == "postgres" {
		pool, err := db.DB()
		require.NoError(t, err)
		pool.SetMaxOpenConns(3)
		lock := db.Begin()
		require.NoError(t, lock.Error)
		defer lock.Rollback()
		require.NoError(t, lockForUpdate(lock).Take(&QualityCharge{}, "charge_id=?", "bill-00000").Error)
		setQualityPaused(t, 2, false, "resume")
		more, err := RunQualitySettlementPage(ctx, fence, due+120001)
		require.NoError(t, err)
		assert.True(t, more)
		checkWorkerAccounting(t, db, 10, 10)
		require.NoError(t, lock.Rollback().Error)
	} else {
		setQualityPaused(t, 2, false, "resume")
		require.NoError(t, RunQualitySettlement(ctx, fence, due+120001))
		checkWorkerAccounting(t, db, 10, 10)
	}
	setQualityPaused(t, 3, true, "stop-again")
	// Command replay and a stale picked row cannot undo the newer pause.
	setQualityPaused(t, 2, false, "resume")
	require.NoError(t, processQualityTx(ctx, fence, "bill-00022", due+150000, false, true))
	require.NoError(t, RunQualitySettlement(ctx, fence, due+150000))
	checkWorkerAccounting(t, db, 10, 10)
	// V1 used a one-minute retry. A dirty notification resets the same
	// field to zero. Neither can bypass the paced catch-up queue.
	require.NoError(t, db.Model(&QualityCharge{}).Where("refunded_quota=0").UpdateColumn("next_check_ms", due+150001).Error)
	require.NoError(t, db.Model(&QualityCharge{}).Where("charge_id='bill-00022'").UpdateColumn("next_check_ms", 0).Error)
	setQualityPaused(t, 4, false, "restart")
	stale := fence
	stale.Fence++
	require.ErrorIs(t, RunQualitySettlement(ctx, stale, due+150001), ErrMembershipRecoveryFenceLost)
	checkWorkerAccounting(t, db, 10, 10)
	require.NoError(t, RunQualitySettlement(ctx, fence, due+150002))
	checkWorkerAccounting(t, db, 10, 10)
	require.NoError(t, RunQualitySettlement(ctx, fence, due+165002))
	checkWorkerAccounting(t, db, 20, 20)
	for range 2 {
		require.NoError(t, RunQualitySettlement(ctx, fence, due+180000))
	}
	checkWorkerAccounting(t, db, 23, 23)
	var b QualityBatch
	require.NoError(t, db.Take(&b).Error)
	assert.Equal(t, "completed", b.State)
	assert.EqualValues(t, 69, b.RefundedQuota)
}

func TestQualityPausedRechecksEvidenceAndLateSettlement(t *testing.T) {
	db, f, due := workerFaultFixture(t, 2)
	ctx := t.Context()
	setQualityPaused(t, 1, true, "pause")
	require.NoError(t, RunQualitySettlement(ctx, f, due))
	// A new incident boundary must invalidate already parked items.
	var e QualityEvent
	require.NoError(t, db.Take(&e).Error)
	require.NoError(t, db.Model(&e).UpdateColumn("start_at_ms", e.StartAtMS+1).Error)
	require.NoError(t, DirtyQualityIntervalTx(db, 0, e.GroupUID, e.StartAtMS-1, e.EndAtMS))
	require.NoError(t, RunQualitySettlement(ctx, f, due+1000))
	var n int64
	require.NoError(t, db.Model(&QualityRefundItem{}).Where("state='excluded' AND pending_quota=0").Count(&n).Error)
	require.EqualValues(t, 2, n)
	require.NoError(t, db.Model(&e).UpdateColumn("start_at_ms", e.StartAtMS-1).Error)
	require.NoError(t, DirtyQualityIntervalTx(db, 0, e.GroupUID, e.StartAtMS, e.EndAtMS))
	require.NoError(t, db.Model(&QualityCharge{}).Where("charge_id=?", "bill-00001").UpdateColumn("settled_at_ms", due+1).Error)
	require.NoError(t, db.Model(&QualityBillingReceipt{}).Where("business_key=?", "relay:bill-00001").UpdateColumn("settled_at_ms", due+1).Error)
	require.NoError(t, RunQualitySettlement(ctx, f, due+2000))
	checkWorkerAccounting(t, db, 0, 0)
	setQualityPaused(t, 2, false, "resume")
	remove := installQualityOutboxFault(t, db, "BEFORE INSERT", "", "payment rollback")
	require.ErrorContains(t, RunQualitySettlement(ctx, f, due+3000), "payment rollback")
	remove()
	checkWorkerAccounting(t, db, 0, 0)
	require.NoError(t, RunQualitySettlement(ctx, f, due+63000))
	checkWorkerAccounting(t, db, 0, 0)
	require.NoError(t, RunQualitySettlement(ctx, f, due+78000))
	checkWorkerAccounting(t, db, 1, 1)
	require.NoError(t, RunQualitySettlement(ctx, f, due+86400000))
	ledgerAmounts(t, db, 106, 100, 0)
	var notices []QualityNotification
	require.NoError(t, db.Order("delivery_day").Find(&notices).Error)
	require.Len(t, notices, 2)
	for i, notice := range notices {
		assert.Equal(t, QualityDay(due+int64(i)*86400000), notice.DeliveryDay)
		assert.EqualValues(t, 3, notice.CreditedQuota)
		assert.EqualValues(t, 1, notice.Revision)
	}
}

func TestQualityPausedRecoveryPreservesPostingBeforeCleanup(t *testing.T) {
	for _, tc := range []struct {
		name, batch string
		key         int64
	}{
		{"lost_group_with_statement", "historic", 0},
		{"lost_dispatch_without_statement", "", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, fence, due := workerFaultFixture(t, 1)
			setQualityPaused(t, 1, true, "pause")
			require.NoError(t, RunQualitySettlement(t.Context(), fence, due))
			var item QualityRefundItem
			var charge QualityCharge
			require.NoError(t, db.Take(&item).Error)
			require.NoError(t, db.Take(&charge).Error)
			require.NotEmpty(t, item.StatementID)
			item.BatchID, item.KeyRestoredQuota = tc.batch, tc.key
			missing := map[string]any{"group_uid": "", "next_check_ms": 0}
			if tc.key != 0 {
				item.StatementID = ""
				item.State, item.PendingQuota = "awaiting_charge", 0
				missing = map[string]any{"sent_at_ms": 0, "next_check_ms": 0}
			} else {
				require.NoError(t, db.Create(&QualityBatch{BatchID: item.BatchID, Day: item.Day, DeliveryDay: QualityDay(due), State: "partial"}).Error)
			}
			require.NoError(t, db.Save(&item).Error)
			require.NoError(t, db.Model(&QualityCharge{}).Where("charge_id=?", charge.ChargeID).Updates(missing).Error)
			require.NoError(t, RunQualitySettlement(t.Context(), fence, due+1))
			var kept QualityRefundItem
			require.NoError(t, db.Take(&kept, "item_id=?", item.ItemID).Error)
			item.State, item.Reason, item.PendingQuota = "review", "funding_conflict", 0
			assert.Equal(t, item, kept)
			var review QualityReview
			require.NoError(t, db.Take(&review, "charge_id=? AND state='open' AND reason='funding_conflict'", charge.ChargeID).Error)
			assert.Equal(t, charge.GroupUID, review.GroupUID)
			assert.Equal(t, charge.SentAtMS, review.StartAtMS)
			if item.StatementID != "" {
				reader := QualityReader{DB: db, UserID: item.UserID}
				page := &common.PageInfo{Page: 1, PageSize: 10}
				bills, err := reader.Statements(QualityFilter{StatementID: item.StatementID}, page)
				require.NoError(t, err)
				require.Len(t, bills, 1)
				assert.Equal(t, "review", bills[0].State)
				assert.Zero(t, bills[0].PendingQuota)
				assert.EqualValues(t, 1, bills[0].ReviewCount)
				_, err = QualityAdminRead(db, "batches", "", "", "", page)
				require.NoError(t, err)
				batches := page.Items.([]QualityBatchView)
				require.Len(t, batches, 1)
				assert.Zero(t, batches[0].DayPendingQuota)
				assert.EqualValues(t, 1, batches[0].DayReviewCount)
			}

			// Restoring the route must not turn an incomplete posting into a new payment.
			require.NoError(t, db.Model(&charge).Updates(map[string]any{
				"group_uid": charge.GroupUID, "sent_at_ms": charge.SentAtMS, "next_check_ms": 0,
			}).Error)
			setQualityPaused(t, 2, false, "resume")
			for range 2 {
				require.NoError(t, RunQualitySettlement(t.Context(), fence, due+1000))
			}
			require.NoError(t, db.Take(&kept, "item_id=?", item.ItemID).Error)
			assert.Equal(t, item, kept)
			var count int64
			require.NoError(t, db.Model(&QualityReview{}).Where("charge_id=?", charge.ChargeID).Count(&count).Error)
			assert.EqualValues(t, 1, count)
			checkWorkerAccounting(t, db, 0, 0)
		})
	}
}

func TestQualityPausedRecoveryWithdrawsOnlyUnpaidItems(t *testing.T) {
	db, fence, due := workerFaultFixture(t, 2)
	setQualityPaused(t, 1, true, "pause")
	require.NoError(t, RunQualitySettlement(t.Context(), fence, due))
	var old QualityRefundItem
	require.NoError(t, db.Take(&old, "charge_id=?", "bill-00000").Error)
	// An orphaned allocation protects the original item even without a batch marker.
	require.NoError(t, db.Create(&QualityCredit{CreditID: "prior", ChargeID: old.ChargeID, ItemID: old.ItemID,
		UserID: old.UserID, BatchID: "historic", Quota: 3, AllocationKey: "balance"}).Error)
	require.NoError(t, db.Model(&QualityCharge{}).Where("tenant_id=0").Updates(map[string]any{"group_uid": "", "next_check_ms": 0}).Error)
	require.NoError(t, RunQualitySettlement(t.Context(), fence, due+1))
	var items []QualityRefundItem
	require.NoError(t, db.Find(&items).Error)
	old.State, old.Reason, old.PendingQuota = "review", "funding_conflict", 0
	assert.Equal(t, []QualityRefundItem{old}, items)
	var reviews []QualityReview
	require.NoError(t, db.Find(&reviews).Error)
	require.Len(t, reviews, 1)
	assert.Equal(t, old.ChargeID, reviews[0].ChargeID)
	assert.Equal(t, "funding_conflict", reviews[0].Reason)
	ledgerAmounts(t, db, 100, 100, 0)
}

func TestQualityPausedRecoveryRejectsUnmatchedPosting(t *testing.T) {
	for _, source := range []string{"credit", "outbox", "key", "credited_item"} {
		t.Run(source, func(t *testing.T) {
			db, f, due := workerFaultFixture(t, 1)
			setQualityPaused(t, 1, true, "stop")
			require.NoError(t, RunQualitySettlement(t.Context(), f, due))
			var item QualityRefundItem
			require.NoError(t, db.Take(&item).Error)
			switch source {
			case "credit":
				require.NoError(t, db.Create(&QualityCredit{ChargeID: item.ChargeID, ItemID: item.ItemID, CreditID: "historic", UserID: item.UserID, BatchID: "prior", AllocationKey: "different-lot", Quota: 1}).Error)
			case "outbox":
				require.NoError(t, db.Create(&QualityOutbox{ChargeID: item.ChargeID, UserID: item.UserID, Quota: 3}).Error)
			case "credited_item":
				require.NoError(t, db.Model(&item).UpdateColumn("state", "credited").Error)
			case "key":
				require.NoError(t, db.Model(&QualityCharge{}).Where("charge_id=?", item.ChargeID).UpdateColumn("key_restored_quota", 1).Error)
			}
			setQualityPaused(t, 2, false, "resume")
			for range 2 {
				require.NoError(t, RunQualitySettlement(t.Context(), f, due+1000))
			}
			ledgerAmounts(t, db, 100, 100, 0)
			require.NoError(t, db.Take(&item).Error)
			if source == "credited_item" {
				assert.Equal(t, "credited", item.State)
				var review QualityReview
				require.NoError(t, db.Take(&review, "charge_id=?", item.ChargeID).Error)
				assert.Equal(t, "open", review.State)
				assert.Equal(t, "funding_conflict", review.Reason)
			} else {
				assert.Equal(t, "review", item.State)
				assert.Equal(t, "funding_conflict", item.Reason)
			}
			var c QualityCharge
			require.NoError(t, db.Take(&c).Error)
			assert.Zero(t, c.RefundedQuota)
			var batches int64
			require.NoError(t, db.Model(&QualityBatch{}).Count(&batches).Error)
			assert.Zero(t, batches)
		})
	}
}

func TestQualityLedgerMissingBudgetDoesNotRestoreKey(t *testing.T) {
	db, o := ledgerFixture(t)
	c, _, err := StartQualityReservation(o, "wallet", 20)
	require.NoError(t, err)
	a, err := BeginQualityAttempt(o, "wallet", 0)
	require.NoError(t, err)
	a.UpdatedAtMS = 1000 - 1
	require.NoError(t, FinishQualityAttempt(a, 1000, false))
	c, err = SettleQualityReservation(c.ChargeID, 20, o)
	require.NoError(t, err)
	ledgerItem(t, db, c)
	require.NoError(t, db.Model(c).UpdateColumn("key_budget_known", false).Error)
	for range 2 {
		restored, err := ledgerRefund(t, db, c)
		require.NoError(t, err)
		assert.Zero(t, restored)
		assert.Equal(t, "missing_key_budget", c.KeyReviewReason)
		ledgerAmounts(t, db, 100, 80, 20)
	}
}

func TestQualityLedgerResetWithoutEpoch(t *testing.T) {
	db, o := ledgerFixture(t)
	now := time.Now().Unix()
	plan := SubscriptionPlan{Id: 31152, Title: "old", QuotaResetPeriod: SubscriptionResetNever}
	require.NoError(t, db.Create(&plan).Error)
	sub := UserSubscription{Id: 11, UserId: 17, PlanId: plan.Id, StartTime: now - 1000, EndTime: now + 3600, AmountTotal: 60, Status: "active"}
	require.NoError(t, db.Create(&sub).Error)
	c, _, err := StartQualityReservation(o, "subscription", 10)
	require.NoError(t, err)
	a, err := BeginQualityAttempt(o, "subscription", 11)
	require.NoError(t, err)
	a.UpdatedAtMS = now*1000 - 1
	require.NoError(t, FinishQualityAttempt(a, now*1000, false))
	c, err = SettleQualityReservation(c.ChargeID, 10, o)
	require.NoError(t, err)
	ledgerItem(t, db, c)
	require.NoError(t, db.Where("business_key=?", o.BusinessKey).Delete(&QualityAsyncFunding{}).Error)
	_, err = ledgerRefund(t, db, c)
	require.ErrorIs(t, err, ErrQualityReview)
	// A v1 maintainer reset usage without advancing the epoch. Fifteen
	// units charged after that reset belong to unrelated consumption.
	require.NoError(t, db.Model(&sub).Updates(map[string]any{"last_reset_time": c.SettledAtMS/1000 + 1, "amount_used": 15}).Error)
	for range 2 {
		err = db.Transaction(func(tx *gorm.DB) error {
			return ledgerRefundTx(tx, c, c.SettledAtMS+2000)
		})
		require.NoError(t, err)
	}
	require.NoError(t, db.First(&sub, 11).Error)
	assert.EqualValues(t, 15, sub.AmountUsed)
	ledgerAmounts(t, db, 110, 100, 0)
}

func TestQualityPausedRejectsLegacyNumberedTurn(t *testing.T) {
	db, f, due := workerFaultFixture(t, 1)
	key := "realtime:old-session:1:2"
	require.NoError(t, db.Model(&QualityCharge{}).Where("charge_id=?", "bill-00000").UpdateColumn("business_key", key).Error)
	require.NoError(t, db.Model(&QualityBillingReceipt{}).Where("business_key=?", "relay:bill-00000").UpdateColumn("business_key", key).Error)
	setQualityPaused(t, 1, true, "pause")
	require.NoError(t, RunQualitySettlement(t.Context(), f, due))
	setQualityPaused(t, 2, false, "resume")
	require.NoError(t, RunQualitySettlement(t.Context(), f, due+1000))
	checkWorkerAccounting(t, db, 0, 0)
	var r QualityReview
	require.NoError(t, db.Take(&r).Error)
	assert.Equal(t, "funding_conflict", r.Reason)
}

func TestQualityWalletEnrollmentWhilePaused(t *testing.T) {
	start := time.Now().Add(-time.Hour).UnixMilli()
	db, p, f := qualityRecoveryFixture(t, start, false)
	c := qualityRecoveryDebit(t, "earlier", start+1, 30)
	applyDetection(t, db, p, "passed", start+300000)
	due := qualityRecoveryDue(t, c.SettledAtMS)
	require.NoError(t, db.AutoMigrate(WalletRefundSchemaModels()...))
	require.NoError(t, db.Create(&WalletRefundFundingAccount{UserID: 17, Ready: true}).Error)
	require.ErrorIs(t, RunQualitySettlement(t.Context(), f, due), ErrQualityWalletFrozen)
	var user User
	require.NoError(t, db.First(&user, 17).Error)
	assert.EqualValues(t, 70, user.Quota)
	t.Setenv("WALLET_REFUND_TRACKING_ENABLED", "true")
	require.NoError(t, RunQualitySettlement(t.Context(), f, due+61000))
	var item QualityRefundItem
	require.NoError(t, db.Take(&item).Error)
	assert.Equal(t, "review", item.State)
	require.NoError(t, db.First(&user, 17).Error)
	assert.EqualValues(t, 70, user.Quota)
}

func TestQualityWalletLegacyTaskBudgetAndReplay(t *testing.T) {
	for _, kind := range []string{"legacy", "reset", "unchanged"} {
		t.Run(kind, func(t *testing.T) {
			db, _, _ := qualityRecoveryFixture(t, time.Now().Add(-time.Hour).UnixMilli(), false)
			require.NoError(t, db.AutoMigrate(&Task{}, &KKAIOutboxEvent{}, &Token{}))
			require.NoError(t, db.Create(&Token{Id: 42, UserId: 17, RemainQuota: 100}).Error)
			task := Task{ID: 221, UserId: 17, Group: "default", Status: TaskStatusSuccess}
			require.NoError(t, db.Create(&task).Error)
			_, err := ReserveTaskBilling(t.Context(), task.ID, TaskBillingReservationRequest{Quota: 40, TokenID: 42, Source: "wallet"})
			require.NoError(t, err)
			if kind == "legacy" {
				require.NoError(t, db.Where("business_key=?", "task:221").Delete(&QualityAsyncFunding{}).Error)
			}
			if kind != "unchanged" {
				require.NoError(t, db.Model(&Token{}).Where("id=42").UpdateColumn("remain_quota", 200).Error)
			}
			require.NoError(t, CompleteTaskBillingRecovery(t.Context(), task.ID))
			for _, n := range []int{25, 10, 25, 10} {
				_, err = AdjustTaskBilling(t.Context(), task.ID, n)
				require.NoError(t, err)
			}
			var user User
			var token Token
			require.NoError(t, db.First(&user, 17).Error)
			require.NoError(t, db.First(&token, 42).Error)
			assert.EqualValues(t, 90, user.Quota)
			if kind == "unchanged" {
				assert.Equal(t, 90, token.RemainQuota)
				assert.Equal(t, 10, token.UsedQuota)
			} else {
				assert.Equal(t, 200, token.RemainQuota)
				assert.Equal(t, 40, token.UsedQuota)
			}
			var rows []QualityBusinessRefund
			require.NoError(t, db.Order("id").Find(&rows).Error)
			require.Len(t, rows, 2)
			for _, r := range rows {
				assert.EqualValues(t, 15, r.Quota)
				if kind != "unchanged" {
					assert.NotEmpty(t, r.KeyReviewReason)
				}
			}
		})
	}
}

func TestQualityWalletFirstKeyDebitAfterZeroEstimate(t *testing.T) {
	for _, route := range []string{"retry", "adjust_reset"} {
		t.Run(route, func(t *testing.T) {
			db, _, _ := qualityRecoveryFixture(t, time.Now().Add(-time.Hour).UnixMilli(), false)
			require.NoError(t, db.AutoMigrate(&Task{}, &KKAIOutboxEvent{}, &Token{}))
			require.NoError(t, db.Create(&Token{Id: 42, UserId: 17, RemainQuota: 100}).Error)
			task := Task{ID: 221, UserId: 17, Group: "default"}
			require.NoError(t, db.Create(&task).Error)
			_, err := ReserveTaskBilling(t.Context(), task.ID, TaskBillingReservationRequest{TokenID: 42, Source: "wallet"})
			require.NoError(t, err)
			if route == "retry" {
				_, err = IncreaseTaskBillingReservation(t.Context(), task.ID, 20)
			} else {
				_, err = AdjustTaskBilling(t.Context(), task.ID, 20)
			}
			require.NoError(t, err)
			var token Token
			require.NoError(t, db.First(&token, 42).Error)
			require.Equal(t, 80, token.RemainQuota)
			if route == "adjust_reset" {
				require.NoError(t, db.Model(&token).UpdateColumn("remain_quota", 200).Error)
			}
			for range 2 {
				_, err = RefundTaskBilling(t.Context(), task.ID)
				require.NoError(t, err)
			}
			var user User
			require.NoError(t, db.First(&user, 17).Error)
			require.NoError(t, db.First(&token, 42).Error)
			assert.EqualValues(t, 100, user.Quota)
			var last QualityAsyncFunding
			require.NoError(t, db.Where("business_key=?", "task:221").Order("revision DESC").Take(&last).Error)
			assert.EqualValues(t, -20, last.Delta)
			if route == "retry" {
				assert.Equal(t, 100, token.RemainQuota)
				assert.Zero(t, token.UsedQuota)
				assert.EqualValues(t, -20, last.KeyDelta)
			} else {
				assert.Equal(t, 200, token.RemainQuota)
				assert.Equal(t, 20, token.UsedQuota)
				assert.Zero(t, last.KeyDelta)
				assert.Equal(t, "limit_changed", last.KeyReviewReason)
			}
		})
	}
}

func TestQualityPausedRealtimeParentProof(t *testing.T) {
	db, f, due := workerFaultFixture(t, 2)
	require.NoError(t, db.Where("tenant_id=0").Delete(&QualityDispatchProof{}).Error)
	for _, table := range []any{&QualityCharge{}, &QualityBillingReceipt{}} {
		require.NoError(t, db.Model(table).Where("user_id=17").UpdateColumn("model", "gpt-voice").Error)
	}
	var c QualityCharge
	require.NoError(t, db.Take(&c, "charge_id=?", "bill-00001").Error)
	c.UpdatedAtMS = c.SentAtMS - 1
	proof := transportQualityProof(&c, c.SentAtMS)
	require.NoError(t, db.Create(&proof).Error)
	setQualityPaused(t, 1, true, "pause")
	require.NoError(t, RunQualitySettlement(t.Context(), f, due))
	setQualityPaused(t, 2, false, "resume")
	require.NoError(t, RunQualitySettlement(t.Context(), f, due+1000))
	checkWorkerAccounting(t, db, 1, 1)
	var r QualityReview
	require.NoError(t, db.Take(&r).Error)
	assert.Equal(t, "bill-00000", r.ChargeID)
	assert.Equal(t, "funding_conflict", r.Reason)
}

func TestQualityOpenEventWaitsForRunningProbe(t *testing.T) {
	db, f, due := workerFaultFixture(t, 1)
	sent := due - 2*time.Hour.Milliseconds()
	require.NoError(t, db.Model(&QualityPolicy{}).Where("group_uid=?", "uid1").Updates(map[string]any{"last_checked_at_ms": sent - qualityIntervalMS + 15000, "last_valid_at_ms": sent - qualityIntervalMS + 15000}).Error)
	event := db.Model(&QualityEvent{}).Where("event_id=?", "worker-event")
	require.NoError(t, event.Updates(map[string]any{"start_at_ms": sent - qualityIntervalMS, "end_at_ms": 0}).Error)
	probe := QualityProbe{GroupUID: "uid1", State: "running", StartedAtMS: sent - 10000}
	require.NoError(t, db.Create(&probe).Error)
	require.NoError(t, RunQualitySettlement(t.Context(), f, due))
	checkWorkerAccounting(t, db, 0, 0)
	var item QualityRefundItem
	require.NoError(t, db.Take(&item).Error)
	assert.Equal(t, "pending", item.State)
	require.NoError(t, db.Model(&probe).UpdateColumn("state", "done").Error)
	require.NoError(t, db.Model(&QualityEvent{}).Where("event_id=?", "worker-event").UpdateColumn("end_at_ms", sent).Error)
	require.NoError(t, RunQualitySettlement(t.Context(), f, due+16000))
	require.NoError(t, db.Take(&item).Error)
	assert.Equal(t, "excluded", item.State)
	checkWorkerAccounting(t, db, 0, 0)
}

func TestQualityLedgerSubscriptionResetEvidence(t *testing.T) {
	for _, kind := range []string{"same_second", "new_epoch"} {
		t.Run(kind, func(t *testing.T) {
			db, o := ledgerFixture(t)
			now := time.Now().Unix()
			plan := SubscriptionPlan{Id: 31152, Title: "first", QuotaResetPeriod: SubscriptionResetNever}
			require.NoError(t, db.Create(&plan).Error)
			sub := UserSubscription{Id: 11, UserId: 17, PlanId: plan.Id, StartTime: now, EndTime: now + 3600, AmountTotal: 60, Status: "active"}
			require.NoError(t, db.Create(&sub).Error)
			c, _, err := StartQualityReservation(o, "subscription", 10)
			require.NoError(t, err)
			a, err := BeginQualityAttempt(o, "subscription", 11)
			require.NoError(t, err)
			a.UpdatedAtMS = now*1000 - 1
			require.NoError(t, FinishQualityAttempt(a, now*1000, false))
			c, err = SettleQualityReservation(c.ChargeID, 10, o)
			require.NoError(t, err)
			ledgerItem(t, db, c)
			if kind == "new_epoch" {
				require.NoError(t, db.Where("business_key=?", o.BusinessKey).Delete(&QualityAsyncFunding{}).Error)
				_, err = qualityEpochTx(db, sub.Id, true)
				require.NoError(t, err)
				require.NoError(t, db.Model(&sub).Updates(map[string]any{"last_reset_time": 0, "amount_used": 15}).Error)
			} else {
				require.NoError(t, db.Model(&sub).UpdateColumn("last_reset_time", c.SettledAtMS/1000).Error)
			}
			_, err = ledgerRefund(t, db, c)
			require.NoError(t, err)
			require.NoError(t, db.First(&sub, 11).Error)
			if kind == "new_epoch" {
				assert.EqualValues(t, 15, sub.AmountUsed)
				ledgerAmounts(t, db, 110, 100, 0)
			} else {
				assert.Zero(t, sub.AmountUsed)
				ledgerAmounts(t, db, 100, 100, 0)
			}
		})
	}
}

func TestQualityPausedPaidEvidenceDrift(t *testing.T) {
	db, f, due := workerFaultFixture(t, 2)
	require.NoError(t, RunQualitySettlement(t.Context(), f, due))
	checkWorkerAccounting(t, db, 2, 2)
	require.NoError(t, db.Where("charge_id=?", "bill-00000").Delete(&QualityOutbox{}).Error)
	require.NoError(t, db.Model(&QualityCredit{}).Where("charge_id=?", "bill-00001").UpdateColumn("batch_id", "another-batch").Error)
	require.NoError(t, db.Model(&QualityCharge{}).Where("tenant_id=0").UpdateColumn("next_check_ms", 0).Error)
	require.NoError(t, RunQualitySettlement(t.Context(), f, due+15000))
	checkWorkerAccounting(t, db, 2, 2)
	var reviews int64
	require.NoError(t, db.Model(&QualityReview{}).Where("state='open' AND reason='funding_conflict'").Count(&reviews).Error)
	assert.EqualValues(t, 2, reviews)
}

func TestQualityOpenEventDelayedProbeGrace(t *testing.T) {
	db, f, due := workerFaultFixture(t, 1)
	due -= time.Hour.Milliseconds()
	last := due - 360000
	sent := last + qualityIntervalMS + 5000
	require.NoError(t, db.Model(&QualityPolicy{}).Where("group_uid=?", "uid1").Updates(map[string]any{"last_checked_at_ms": last, "last_valid_at_ms": last, "gap_seconds": 420}).Error)
	require.NoError(t, db.Model(&QualityEvent{}).Where("event_id=?", "worker-event").Updates(map[string]any{"start_at_ms": last, "end_at_ms": 0, "confirmed_until_ms": last}).Error)
	require.NoError(t, db.Model(&QualityCharge{}).Where("user_id=17").Updates(map[string]any{"sent_at_ms": sent, "settled_at_ms": sent + 1}).Error)
	require.NoError(t, db.Model(&QualityBillingReceipt{}).Where("user_id=17").Updates(map[string]any{"observed_at_ms": sent, "sent_at_ms": sent, "settled_at_ms": sent + 1}).Error)
	require.NoError(t, db.Model(&QualitySettings{}).Where("tenant_id=0").UpdateColumn("settlement_time", "00:00").Error)
	probe := QualityProbe{GroupUID: "uid1", State: "running", StartedAtMS: sent + 15000}
	require.NoError(t, db.Create(&probe).Error)
	// The late probe is still inside the 420-second grace period at midnight.
	require.NoError(t, RunQualitySettlement(t.Context(), f, due))
	checkWorkerAccounting(t, db, 0, 0)
	var item QualityRefundItem
	require.NoError(t, db.Take(&item).Error)
	require.Equal(t, "pending", item.State)
	require.NoError(t, db.Model(&probe).UpdateColumn("state", "lost").Error)
	require.NoError(t, db.Model(&QualityPolicy{}).Where("group_uid=?", "uid1").UpdateColumn("gap_start_ms", last+qualityIntervalMS).Error)
	require.NoError(t, RunQualitySettlement(t.Context(), f, due+16000))
	require.NoError(t, db.Take(&item).Error)
	assert.Equal(t, "review", item.State)
	checkWorkerAccounting(t, db, 0, 0)
}

func TestQualityPausedLegacyAliasRequiresUniqueHTTPRoute(t *testing.T) {
	db, f, due := workerFaultFixture(t, 6)
	require.NoError(t, db.Migrator().CreateTable(&Log{}))
	require.NoError(t, db.Where("tenant_id=0").Delete(&QualityDispatchProof{}).Error)
	for _, table := range []any{&QualityCharge{}, &QualityBillingReceipt{}} {
		require.NoError(t, db.Model(table).Where("user_id=17").UpdateColumn("model", "gpt-voice").Error)
	}
	for _, v := range []struct{ id, path string }{
		{"bill-00000", "/v1/realtime"}, {"bill-00001", "/v1/responses"},
		{"bill-00002", "/v1/chat/completions"}, {"bill-00002", "/v1/realtime"},
		{"bill-00003", "/v1/responses"}, {"bill-00004", "/v1/responses"}, {"bill-00005", "/v1/responses"},
	} {
		log := Log{RequestId: v.id, Type: LogTypeConsume, UserId: 17, Quota: 3, CreatedAt: (due - 2*time.Hour.Milliseconds()) / 1000, Other: `{"request_path":"` + v.path + `"}`}
		switch v.id {
		case "bill-00003":
			log.Quota = 2
		case "bill-00004":
			log.Other = `{"request_path":"/v1/realtime","request_path":"/v1/responses"}`
		case "bill-00005":
			log.Other = `{"request_path":"/v1/responses"`
		}
		require.NoError(t, db.Create(&log).Error)
	}
	require.NoError(t, RunQualitySettlement(t.Context(), f, due))
	if db.Dialector.Name() != "postgres" {
		// Only same-database PostgreSQL logs can attest a legacy HTTP route.
		// Without this proof even the single matching log must stay in review.
		checkWorkerAccounting(t, db, 0, 0)
		var reviews int64
		require.NoError(t, db.Model(&QualityReview{}).Where("state='open'").Count(&reviews).Error)
		require.EqualValues(t, 6, reviews)
		return
	}
	checkWorkerAccounting(t, db, 1, 1)
	var credit QualityCredit
	require.NoError(t, db.Take(&credit).Error)
	assert.Equal(t, "bill-00001", credit.ChargeID)
	var reviews int64
	require.NoError(t, db.Model(&QualityReview{}).Where("state='open'").Count(&reviews).Error)
	assert.EqualValues(t, 5, reviews)
}

func TestQualityWalletKeyBudgetAtFirstDebit(t *testing.T) {
	for _, changed := range []string{"before_debit", "after_debit"} {
		t.Run(changed, func(t *testing.T) {
			db, o := ledgerFixture(t)
			require.NoError(t, db.AutoMigrate(&Task{}, &KKAIOutboxEvent{}))
			task := Task{ID: 221, UserId: 17, Group: "g1", Status: TaskStatusSuccess}
			require.NoError(t, db.Create(&task).Error)
			_, err := ReserveTaskBilling(t.Context(), task.ID, TaskBillingReservationRequest{TokenID: 5, Source: "wallet"})
			require.NoError(t, err)
			o.BusinessKey = "task:221"
			a, err := BeginQualityAttempt(o, "wallet", 0)
			require.NoError(t, err)
			require.NoError(t, FinishQualityAttempt(a, time.Now().UnixMilli(), false))
			if changed == "before_debit" {
				require.NoError(t, db.Model(&Token{}).Where("id=5").UpdateColumn("remain_quota", 200).Error)
			}
			_, err = AdjustTaskBilling(t.Context(), task.ID, 20)
			require.NoError(t, err)
			if changed == "after_debit" {
				require.NoError(t, db.Model(&Token{}).Where("id=5").UpdateColumn("remain_quota", 180).Error)
			}
			require.NoError(t, CompleteTaskBillingRecovery(t.Context(), task.ID))
			c, err := FindQualityAttempt(o)
			require.NoError(t, err)
			ledgerItem(t, db, c)
			_, err = ledgerRefund(t, db, c)
			require.NoError(t, err)
			if changed == "before_debit" {
				ledgerAmounts(t, db, 100, 200, 0)
				assert.EqualValues(t, 20, c.KeyRestoredQuota)
			} else {
				ledgerAmounts(t, db, 100, 180, 20)
				assert.Equal(t, "limit_changed", c.KeyReviewReason)
			}
		})
	}
}
