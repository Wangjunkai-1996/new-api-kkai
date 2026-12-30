package model

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func qualityAsyncFixture(t *testing.T) (*gorm.DB, QualityOrigin, UserSubscription) {
	t.Helper()
	db, origin := ledgerFixture(t)
	require.NoError(t, db.AutoMigrate(&Task{}, &KKAIImageGeneration{}, &KKAIOutboxEvent{}))
	plan := SubscriptionPlan{Id: 7031, Title: "async", TotalAmount: 100, QuotaResetPeriod: SubscriptionResetNever}
	require.NoError(t, db.Create(&plan).Error)
	now := time.Now()
	sub := UserSubscription{
		Id: 33, UserId: origin.UserID, PlanId: plan.Id, AmountTotal: 100, Status: "active",
		StartTime: now.Add(-time.Hour).Unix(), EndTime: now.Add(time.Hour).Unix(),
	}
	require.NoError(t, db.Create(&sub).Error)
	return db, origin, sub
}

func TestQualityAsyncUndispatchedReleaseAfterReset(t *testing.T) {
	for _, kind := range []string{"task", "image"} {
		t.Run(kind, func(t *testing.T) {
			db, o, sub := qualityAsyncFixture(t)
			t.Setenv("KKAI_QUALITY_ENABLED", "0")
			require.NoError(t, InitQuality(db))
			require.False(t, QualityReady())
			var id int64
			if kind == "task" {
				task := Task{UserId: o.UserID, Group: o.GroupKey}
				require.NoError(t, db.Create(&task).Error)
				id = task.ID
				_, err := ReserveTaskBilling(t.Context(), id, TaskBillingReservationRequest{Quota: 20, TokenID: o.TokenID, Source: "subscription"})
				require.NoError(t, err)
			} else {
				id = seedImageBillingGeneration(t, db, o.UserID).ID
				_, err := ReserveImageGenerationBilling(t.Context(), db, id, "subscription", 20)
				require.NoError(t, err)
			}
			_, err := AdminResetUserSubscriptionsByPlan(sub.UserId, sub.PlanId, false)
			require.NoError(t, err)
			other := seedImageBillingGeneration(t, db, o.UserID)
			_, err = ReserveImageGenerationBilling(t.Context(), db, other.ID, "subscription", 7)
			require.NoError(t, err)
			for _, applied := range []bool{true, false} {
				if kind == "task" {
					m, err := RefundTaskBilling(t.Context(), id)
					require.NoError(t, err)
					assert.Equal(t, applied, m.Applied)
				} else {
					m, err := RefundImageGenerationBilling(t.Context(), db, id)
					require.NoError(t, err)
					assert.Equal(t, applied, m.Applied)
				}
			}
			require.NoError(t, db.First(&sub, sub.Id).Error)
			assert.EqualValues(t, 7, sub.AmountUsed)
			ledgerAmounts(t, db, 100, 100, 0)
			var receipts []QualityAsyncFunding
			require.NoError(t, db.Where("business_key=?", fmt.Sprintf("%s:%d", kind, id)).Order("revision").Find(&receipts).Error)
			require.NotEmpty(t, receipts)
			last := receipts[len(receipts)-1]
			assert.Equal(t, "released", last.State)
			assert.Zero(t, last.Quota)
			assert.Zero(t, last.KeyChargedQuota)
			assert.Empty(t, last.ChargeID)
			var count int64
			require.NoError(t, db.Model(&QualityCredit{}).Count(&count).Error)
			assert.Zero(t, count)
		})
	}
}

func TestQualityAsyncRetryBeforeDispatch(t *testing.T) {
	for _, tc := range []struct {
		name        string
		target, old int
		resetAgain  bool
	}{
		{"mixed_decrease", 25, 20, false},
		{"release_beyond_current", 12, 12, false},
		{"second_reset_without_delta", 30, 30, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, o, sub := qualityAsyncFixture(t)
			task := Task{UserId: o.UserID, Group: o.GroupKey, Status: TaskStatusSuccess}
			require.NoError(t, db.Create(&task).Error)
			_, err := ReserveTaskBilling(t.Context(), task.ID, TaskBillingReservationRequest{Quota: 20, TokenID: o.TokenID, Source: "subscription"})
			require.NoError(t, err)
			reset := func() {
				_, err := AdminResetUserSubscriptionsByPlan(o.UserID, sub.PlanId, false)
				require.NoError(t, err)
				other := seedImageBillingGeneration(t, db, o.UserID)
				_, err = ReserveImageGenerationBilling(t.Context(), db, other.ID, "subscription", 7)
				require.NoError(t, err)
			}
			reset()
			for _, applied := range []bool{true, false} {
				m, err := IncreaseTaskBillingReservation(t.Context(), task.ID, 30)
				require.NoError(t, err)
				assert.Equal(t, applied, m.Applied)
			}
			o.BusinessKey = fmt.Sprintf("task:%d", task.ID)
			a, err := BeginQualityAttempt(o, "subscription", int64(sub.Id))
			require.NoError(t, err)
			require.NotNil(t, a)
			require.NoError(t, FinishQualityAttempt(a, time.Now().UnixMilli(), false))
			if tc.resetAgain {
				reset()
			}
			_, err = AdjustTaskBilling(t.Context(), task.ID, tc.target)
			require.NoError(t, err)
			require.NoError(t, CompleteTaskBillingRecovery(t.Context(), task.ID))
			require.NoError(t, CompleteTaskBillingRecovery(t.Context(), task.ID))
			require.NoError(t, db.First(&sub, sub.Id).Error)
			assert.EqualValues(t, 7+tc.target-tc.old, sub.AmountUsed)
			var c QualityCharge
			require.NoError(t, db.Take(&c, "charge_id=?", a.ChargeID).Error)
			require.Equal(t, "settled", c.State)
			assert.EqualValues(t, tc.old, c.PriorEpochQuota)
			assert.EqualValues(t, tc.target, c.ChargedQuota)
			assert.EqualValues(t, tc.target, c.KeyChargedQuota)
			var f QualityAsyncFunding
			require.NoError(t, db.Take(&f, "charge_id=? AND state='settled'", c.ChargeID).Error)
			assert.Equal(t, c.PriorEpochQuota, f.PriorEpochQuota)
			assert.Equal(t, c.KeyUsedQuota, f.KeyUsedQuota)
			ledgerItem(t, db, &c)
			for range 2 {
				_, err = ledgerRefund(t, db, &c)
				require.NoError(t, err)
			}
			require.NoError(t, db.First(&sub, sub.Id).Error)
			assert.EqualValues(t, 7, sub.AmountUsed)
			ledgerAmounts(t, db, int64(100+tc.old), 100, 0)
		})
	}
}

func TestQualityAsyncImageZeroDeltaAcrossReset(t *testing.T) {
	db, o, sub := qualityAsyncFixture(t)
	g := seedImageBillingGeneration(t, db, o.UserID)
	_, err := ReserveImageGenerationBilling(t.Context(), db, g.ID, "subscription", 20)
	require.NoError(t, err)
	_, err = AdminResetUserSubscriptionsByPlan(o.UserID, sub.PlanId, false)
	require.NoError(t, err)
	other := seedImageBillingGeneration(t, db, o.UserID)
	_, err = ReserveImageGenerationBilling(t.Context(), db, other.ID, "subscription", 35)
	require.NoError(t, err)
	o.BusinessKey, o.TokenID = fmt.Sprintf("image:%d", g.ID), 0
	a, err := BeginQualityAttempt(o, "subscription", int64(sub.Id))
	require.NoError(t, err)
	require.NotNil(t, a)
	require.NoError(t, FinishQualityAttempt(a, time.Now().UnixMilli(), false))
	prepareImageBillingAccounting(t, db, g, 20, false)
	_, err = SettleImageGenerationBilling(t.Context(), db, g.ID, 20)
	require.NoError(t, err)
	var c QualityCharge
	require.NoError(t, db.Take(&c, "charge_id=?", a.ChargeID).Error)
	require.Equal(t, "settled", c.State)
	assert.EqualValues(t, 20, c.PriorEpochQuota)
	ledgerItem(t, db, &c)
	_, err = ledgerRefund(t, db, &c)
	require.NoError(t, err)
	require.NoError(t, db.First(&sub, sub.Id).Error)
	assert.EqualValues(t, 35, sub.AmountUsed)
	ledgerAmounts(t, db, 120, 100, 0)
}

func TestQualityAsyncImageLegacyResetRequiresOriginalReserve(t *testing.T) {
	for _, complete := range []bool{true, false} {
		t.Run(fmt.Sprintf("receipt_%t", complete), func(t *testing.T) {
			db, o, sub := qualityAsyncFixture(t)
			g := seedImageBillingGeneration(t, db, o.UserID)
			_, err := ReserveImageGenerationBilling(t.Context(), db, g.ID, "subscription", 20)
			require.NoError(t, err)
			o.BusinessKey, o.TokenID = fmt.Sprintf("image:%d", g.ID), 0
			// Simulate an in-flight legacy image. Only the original reservation
			// outbox and the first dispatch survived the upgrade.
			require.NoError(t, db.Where("business_key=?", o.BusinessKey).Delete(&QualityAsyncFunding{}).Error)
			if !complete {
				require.NoError(t, db.Where("topic=?", KKAIOutboxTopicImageBillingCacheReconcile).Delete(&KKAIOutboxEvent{}).Error)
			}
			a, err := BeginQualityAttempt(o, "subscription", int64(sub.Id))
			require.NoError(t, err)
			require.NotNil(t, a)
			require.NoError(t, FinishQualityAttempt(a, time.Now().UnixMilli(), false))
			_, err = AdminResetUserSubscriptionsByPlan(o.UserID, sub.PlanId, false)
			require.NoError(t, err)
			require.NoError(t, db.Model(&sub).UpdateColumn("amount_used", 7).Error)
			_, err = RefundImageGenerationBilling(t.Context(), db, g.ID)
			if complete {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, ErrQualityReview)
			}
			require.NoError(t, db.First(&sub, sub.Id).Error)
			assert.EqualValues(t, 7, sub.AmountUsed)
			ledgerAmounts(t, db, 100, 100, 0)
			require.NoError(t, db.First(&g, g.ID).Error)
			if complete {
				assert.Equal(t, ImageGenerationBillingStateRefunded, g.BillingState)
			} else {
				assert.Equal(t, ImageGenerationBillingStateReserved, g.BillingState)
			}
		})
	}
}

func TestQualityAsyncRetryRollbackAndGroupChange(t *testing.T) {
	db, o, sub := qualityAsyncFixture(t)
	task := Task{UserId: o.UserID, Group: o.GroupKey}
	require.NoError(t, db.Create(&task).Error)
	_, err := ReserveTaskBilling(t.Context(), task.ID, TaskBillingReservationRequest{Quota: 20, TokenID: o.TokenID, Source: "subscription"})
	require.NoError(t, err)
	o.BusinessKey = fmt.Sprintf("task:%d", task.ID)
	a, err := BeginQualityAttempt(o, "subscription", int64(sub.Id))
	require.NoError(t, err)
	require.NotNil(t, a)
	o.GroupKey, o.RetryIndex = "outside", 1
	b, err := BeginQualityAttempt(o, "subscription", int64(sub.Id))
	require.NoError(t, err)
	require.NotNil(t, b)
	require.Empty(t, b.GroupUID)
	_, err = AdminResetUserSubscriptionsByPlan(o.UserID, sub.PlanId, false)
	require.NoError(t, err)
	require.NoError(t, db.Model(&sub).UpdateColumn("amount_used", 7).Error)
	require.NoError(t, db.Model(&Token{}).Where("id=?", o.TokenID).Updates(map[string]any{"remain_quota": 1, "used_quota": 0}).Error)
	_, err = IncreaseTaskBillingReservation(t.Context(), task.ID, 30)
	require.ErrorIs(t, err, ErrTaskBillingInsufficientToken)
	require.NoError(t, db.First(&sub, sub.Id).Error)
	assert.EqualValues(t, 7, sub.AmountUsed)
	_, err = RefundTaskBilling(t.Context(), task.ID)
	require.NoError(t, err)
	ledgerAmounts(t, db, 100, 1, 0)
	var f QualityAsyncFunding
	require.NoError(t, db.Take(&f, "charge_id=? AND state='released'", a.ChargeID).Error)
	assert.Equal(t, "limit_changed", f.KeyReviewReason)
	assert.EqualValues(t, 20, f.KeyChargedQuota)
	assert.Zero(t, f.Quota)
	require.NoError(t, db.First(&sub, sub.Id).Error)
	assert.EqualValues(t, 7, sub.AmountUsed)
}

func TestQualityAsyncMaintenanceRetainsDebitAndAdvancesEpoch(t *testing.T) {
	db, o, sub := qualityAsyncFixture(t)
	c, _, err := StartQualityReservation(o, "subscription", 20)
	require.NoError(t, err)
	a, err := BeginQualityAttempt(o, "subscription", int64(sub.Id))
	require.NoError(t, err)
	require.NoError(t, FinishQualityAttempt(a, time.Now().UnixMilli(), false))
	c, err = ChangeQualityReservation(c.ChargeID, 20, "settle", true)
	require.NoError(t, err)
	t.Setenv("KKAI_QUALITY_ENABLED", "0")
	require.NoError(t, InitQuality(db))
	require.False(t, QualityReady())
	require.NoError(t, db.Create(&SubscriptionPreConsumeRecord{UserId: o.UserID, RequestId: "old-released", Status: "refunded"}).Error)
	require.NoError(t, db.Model(&SubscriptionPreConsumeRecord{}).Where("user_id=?", o.UserID).UpdateColumn("updated_at", 1).Error)
	removed, err := CleanupSubscriptionPreConsumeRecords(1)
	require.NoError(t, err)
	assert.EqualValues(t, 1, removed)
	var kept SubscriptionPreConsumeRecord
	require.NoError(t, db.Take(&kept, "request_id=?", o.RequestID).Error)
	assert.Equal(t, "settled", kept.Status)
	plan := SubscriptionPlan{Id: 7032, Title: "periodic", QuotaResetPeriod: SubscriptionResetCustom, QuotaResetCustomSeconds: 3600}
	require.NoError(t, db.Create(&plan).Error)
	now := time.Now().Unix()
	require.NoError(t, db.Model(&sub).Updates(map[string]any{"plan_id": plan.Id, "last_reset_time": now - 3700, "next_reset_time": now - 100}).Error)
	n, err := ResetDueSubscriptions(10)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.NoError(t, db.Model(&sub).UpdateColumn("amount_used", 35).Error)
	t.Setenv("KKAI_QUALITY_ENABLED", "1")
	require.NoError(t, InitQuality(db))
	ledgerItem(t, db, c)
	_, err = ledgerRefund(t, db, c)
	require.NoError(t, err)
	require.NoError(t, db.First(&sub, sub.Id).Error)
	assert.EqualValues(t, 35, sub.AmountUsed)
	ledgerAmounts(t, db, 120, 100, 0)
}

func TestQualityAsyncDeletedSubscription(t *testing.T) {
	for _, tc := range []struct {
		name        string
		target      int
		omitReserve bool
	}{
		{"release", 0, false},
		{"decrease", 12, false},
		{"increase", 30, false},
		{"missing_receipt", 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, o, sub := qualityAsyncFixture(t)
			task := Task{UserId: o.UserID, Group: o.GroupKey, Status: TaskStatusSuccess}
			require.NoError(t, db.Create(&task).Error)
			_, err := ReserveTaskBilling(t.Context(), task.ID, TaskBillingReservationRequest{Quota: 20, TokenID: o.TokenID, Source: "subscription"})
			require.NoError(t, err)
			g := seedImageBillingGeneration(t, db, o.UserID)
			_, err = ReserveImageGenerationBilling(t.Context(), db, g.ID, "subscription", 20)
			require.NoError(t, err)
			_, err = AdminDeleteUserSubscription(sub.Id)
			require.NoError(t, err)
			if tc.omitReserve {
				require.NoError(t, db.Where("subscription_id=?", sub.Id).Delete(&QualityAsyncFunding{}).Error)
			}
			var taskErr, imageErr error
			if tc.target == 0 {
				_, taskErr = RefundTaskBilling(t.Context(), task.ID)
				_, imageErr = RefundImageGenerationBilling(t.Context(), db, g.ID)
			} else if tc.target > 20 {
				_, taskErr = AdjustTaskBilling(t.Context(), task.ID, tc.target)
				// Images cannot exceed their original authorization even before
				// settlement attempts to look up the deleted subscription.
				imageErr = PrepareImageGenerationAccounting(t.Context(), db, g.ID, ImageGenerationAccountingPayload{
					TargetQuota: tc.target, OutputCount: 1,
					LogParams: RecordConsumeLogParams{ChannelId: 1, ModelName: g.Model, TokenId: g.TokenID, Quota: tc.target},
				})
			} else {
				_, taskErr = AdjustTaskBilling(t.Context(), task.ID, tc.target)
				prepareImageBillingAccounting(t, db, g, tc.target, false)
				_, imageErr = SettleImageGenerationBilling(t.Context(), db, g.ID, tc.target)
			}
			require.ErrorIs(t, db.First(&UserSubscription{}, sub.Id).Error, gorm.ErrRecordNotFound)
			if tc.omitReserve || tc.target > 20 {
				require.ErrorIs(t, taskErr, ErrQualityReview)
				if tc.target > 20 {
					require.ErrorIs(t, imageErr, ErrImageBillingStateConflict)
				} else {
					require.ErrorIs(t, imageErr, ErrQualityReview)
				}
				ledgerAmounts(t, db, 100, 80, 20)
				return
			}
			require.NoError(t, taskErr)
			require.NoError(t, imageErr)
			if tc.target > 0 {
				require.NoError(t, CompleteTaskBillingRecovery(t.Context(), task.ID))
			}
			ledgerAmounts(t, db, 100, 100-tc.target, tc.target)
			var finals []QualityAsyncFunding
			require.NoError(t, db.Where("state IN ?", []string{"settled", "released"}).Find(&finals).Error)
			require.Len(t, finals, 2)
			for _, f := range finals {
				assert.EqualValues(t, tc.target, f.Quota)
				assert.EqualValues(t, tc.target, f.PriorEpochQuota)
			}
			var decreases []QualityAsyncFunding
			require.NoError(t, db.Where("delta < 0").Find(&decreases).Error)
			require.Len(t, decreases, 2)
			for _, f := range decreases {
				assert.Zero(t, f.Applied)
			}
		})
	}
}
