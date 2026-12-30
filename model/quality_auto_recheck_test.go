package model

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestQualityAutoRecheckLateDispatch(t *testing.T) {
	for _, scenario := range []string{"confirmed", "outside_event", "wrong_attempt", "archive", "wrong_amount", "posting", "ambiguous"} {
		t.Run(scenario, func(t *testing.T) {
			start := time.Now().Add(-48 * time.Hour).UnixMilli()
			db, p, fence := qualityRecoveryFixture(t, start, false)
			o := QualityOrigin{UserID: 17, GroupKey: "default", Model: "gpt-5", BusinessKey: "relay:late", RequestID: "late"}
			c, _, err := StartQualityReservation(o, "wallet", 10)
			require.NoError(t, err)
			a, err := BeginQualityAttempt(o, "wallet", 0)
			require.NoError(t, err)
			a.UpdatedAtMS = start
			if scenario == "ambiguous" {
				require.NoError(t, FinishQualityAttempt(a, start+1, true))
			}
			c, err = SettleQualityReservation(c.ChargeID, 30, o)
			require.NoError(t, err)
			applyDetection(t, db, p, "passed", start+300000)
			due := qualityRecoveryDue(t, c.SettledAtMS)
			require.NoError(t, RunQualitySettlement(t.Context(), fence, due))
			var original QualityBillingReceipt
			require.NoError(t, db.Take(&original).Error)
			sent := start + 1
			if scenario == "outside_event" {
				sent = start + 300000
			}
			require.ErrorIs(t, FinishQualityAttempt(a, sent, false), ErrQualityReview)
			switch scenario {
			case "wrong_attempt":
				require.NoError(t, db.Model(&QualityDispatchProof{}).Where("charge_id=?", c.ChargeID).UpdateColumn("attempt", 2).Error)
			case "archive":
				require.NoError(t, db.Model(&QualityDispatchProof{}).Where("charge_id=?", c.ChargeID).Updates(map[string]any{"origin": "archive", "reference": "archive/1", "model_version": "1"}).Error)
			case "wrong_amount":
				require.NoError(t, db.Model(&original).UpdateColumn("charged_quota", 31).Error)
			case "posting":
				require.NoError(t, db.Create(&QualityOutbox{ChargeID: c.ChargeID, UserID: 17, Quota: 30}).Error)
			}
			for _, at := range []int64{due + 300001, due + 86400000, due + 2*86400000} {
				require.NoError(t, RunQualitySettlement(t.Context(), fence, at))
			}
			var review QualityReview
			var item QualityRefundItem
			var user User
			var credits []QualityCredit
			var notices []QualityNotification
			require.NoError(t, db.Take(&review).Error)
			require.NoError(t, db.Take(&item).Error)
			require.NoError(t, db.First(&user, 17).Error)
			require.NoError(t, db.Find(&credits).Error)
			require.NoError(t, db.Find(&notices).Error)
			if scenario != "confirmed" && scenario != "outside_event" {
				assert.Equal(t, "open", review.State)
				assert.Equal(t, "review", item.State)
				assert.Empty(t, credits)
				assert.Empty(t, notices)
				assert.EqualValues(t, 70, user.Quota)
				return
			}
			require.Equal(t, "recheck", review.State)
			assert.Zero(t, review.ActorID)
			assert.NotEmpty(t, review.Evidence)
			assert.Equal(t, QualityDay(sent), item.Day)
			var after QualityBillingReceipt
			require.NoError(t, db.Take(&after).Error)
			assert.Equal(t, original, after)
			missing, err := QualityMissingCharges(db, p.GroupKey, original.ObservedAtMS, original.ObservedAtMS+1)
			require.NoError(t, err)
			assert.Zero(t, missing)
			if scenario == "outside_event" {
				assert.Equal(t, "excluded", item.State)
				assert.Empty(t, credits)
				assert.Empty(t, notices)
				assert.EqualValues(t, 70, user.Quota)
				return
			}
			assert.Equal(t, "credited", item.State)
			require.Len(t, credits, 1)
			assert.EqualValues(t, 30, credits[0].Quota)
			assert.EqualValues(t, 100, user.Quota)
			require.Len(t, notices, 1)
			assert.EqualValues(t, 30, notices[0].CreditedQuota)
			assert.EqualValues(t, 1, notices[0].Revision)
		})
	}
}

func TestQualityAutoRecheckFunding(t *testing.T) {
	db, f, due := workerFaultFixture(t, 2)
	ctx := t.Context()
	const id = "bill-00000"
	require.NoError(t, db.Model(&QualityBillingReceipt{}).Where("request_id=?", id).UpdateColumn("charged_quota", 4).Error)
	require.NoError(t, RunQualitySettlement(ctx, f, due))
	require.NoError(t, RunQualitySettlement(ctx, f, due+300001))
	checkWorkerAccounting(t, db, 1, 1)
	var r QualityReview
	require.NoError(t, db.Take(&r, "charge_id=?", id).Error)
	require.Equal(t, "open", r.State)
	setQualityPaused(t, 1, true, "pause")
	require.NoError(t, db.Model(&QualityBillingReceipt{}).Where("request_id=?", id).UpdateColumn("charged_quota", 3).Error)
	require.NoError(t, RunQualitySettlement(ctx, f, due+600002))
	require.NoError(t, db.Take(&r, "charge_id=?", id).Error)
	require.Equal(t, "recheck", r.State)
	assert.Zero(t, r.ActorID)
	assert.NotEmpty(t, r.Evidence)
	require.NoError(t, RunQualitySettlement(ctx, f, due+86400000))
	checkWorkerAccounting(t, db, 1, 1)
	setQualityPaused(t, 2, false, "resume-fixture")
	require.NoError(t, RunQualitySettlement(ctx, f, due+86400001))
	require.NoError(t, db.Model(&QualityCharge{}).Where("charge_id=?", id).UpdateColumn("next_check_ms", 0).Error)
	require.NoError(t, RunQualitySettlement(ctx, f, due+86400002))
	ledgerAmounts(t, db, 106, 100, 0)
	var credits []QualityCredit
	require.NoError(t, db.Find(&credits).Error)
	require.Len(t, credits, 2)
	assert.NotEqual(t, credits[0].ChargeID, credits[1].ChargeID)
	var notices []QualityNotification
	require.NoError(t, db.Find(&notices).Error)
	require.Len(t, notices, 2)
	for _, n := range notices {
		assert.EqualValues(t, 3, n.CreditedQuota)
		assert.EqualValues(t, 1, n.Revision)
	}
}

func TestQualityAutoRecheckSettledDebitAfterFailure(t *testing.T) {
	start := time.Now().Add(-time.Hour).UnixMilli()
	db, p, f := qualityRecoveryFixture(t, start, false)
	o := QualityOrigin{UserID: 17, GroupKey: "default", Model: "gpt-5", BusinessKey: "relay:retry", RequestID: "retry"}
	c, _, err := StartQualityReservation(o, "wallet", 10)
	require.NoError(t, err)
	a, err := BeginQualityAttempt(o, "wallet", 0)
	require.NoError(t, err)
	a.UpdatedAtMS = start
	require.NoError(t, FinishQualityAttempt(a, start+1, false))
	applyDetection(t, db, p, "passed", start+300000)
	require.NoError(t, reviewFailedQualityDebit(c.ChargeID, o))
	due := qualityRecoveryDue(t, time.Now().UnixMilli())
	require.NoError(t, RunQualitySettlement(t.Context(), f, due))
	var r QualityReview
	require.NoError(t, db.Take(&r).Error)
	assert.Equal(t, "open", r.State)
	var u User
	require.NoError(t, db.Take(&u, 17).Error)
	assert.EqualValues(t, 90, u.Quota)
	// Only the original billing flow can commit the debit.
	_, err = SettleQualityReservation(c.ChargeID, 30, o)
	require.NoError(t, err)
	for _, at := range []int64{due + 1, due + 300002, due + 86400000, due + 2*86400000} {
		require.NoError(t, RunQualitySettlement(t.Context(), f, at))
	}
	require.NoError(t, db.Take(&r).Error)
	assert.Equal(t, "recheck", r.State)
	var credits []QualityCredit
	require.NoError(t, db.Find(&credits).Error)
	require.Len(t, credits, 1)
	assert.EqualValues(t, 30, credits[0].Quota)
	require.NoError(t, db.Take(&u, 17).Error)
	assert.EqualValues(t, 100, u.Quota)
}

func TestQualityAutoRecheckSubscriptionRequiresExpiredEntitlement(t *testing.T) {
	start := time.Now().Add(-time.Hour).UnixMilli()
	db, p, f := qualityRecoveryFixture(t, start, false)
	require.NoError(t, db.AutoMigrate(&Task{}, &UserSubscription{}))
	sub := UserSubscription{Id: 33, UserId: 17, AmountUsed: 7, AmountTotal: 100, EndTime: time.Now().Add(7 * 24 * time.Hour).Unix(), Status: "active"}
	require.NoError(t, db.Create(&sub).Error)
	task := Task{ID: 221, UserId: 17, Group: "default", Status: TaskStatusSuccess, Quota: 20, PrivateData: TaskPrivateData{BillingSource: "subscription", SubscriptionId: 33, BillingState: TaskBillingStateCompleted}}
	require.NoError(t, db.Create(&task).Error)
	o := QualityOrigin{UserID: 17, GroupKey: "default", Model: "gpt-5", BusinessKey: "task:221", RequestID: "async"}
	a, err := BeginQualityAttempt(o, "subscription", 33)
	require.NoError(t, err)
	a.UpdatedAtMS = start
	require.NoError(t, FinishQualityAttempt(a, start+1, false))
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return captureQualityTaskTx(tx, &task, false) }))
	applyDetection(t, db, p, "passed", start+300000)
	due := qualityRecoveryDue(t, time.Now().UnixMilli())
	require.NoError(t, RunQualitySettlement(t.Context(), f, due))
	var r QualityReview
	require.NoError(t, db.Take(&r).Error)
	assert.Equal(t, "async_reset", r.Reason)
	assert.Equal(t, "open", r.State)
	var u User
	require.NoError(t, db.Take(&u, 17).Error)
	assert.EqualValues(t, 100, u.Quota)
	require.NoError(t, db.Model(&sub).Updates(map[string]any{"status": "expired", "end_time": due / 1000}).Error)
	for _, at := range []int64{due + 300001, due + 86400000, due + 2*86400000} {
		require.NoError(t, RunQualitySettlement(t.Context(), f, at))
	}
	require.NoError(t, db.Take(&sub, 33).Error)
	assert.EqualValues(t, 7, sub.AmountUsed)
	require.NoError(t, db.Take(&u, 17).Error)
	assert.EqualValues(t, 120, u.Quota)
	var credits []QualityCredit
	require.NoError(t, db.Find(&credits).Error)
	require.Len(t, credits, 1)
	assert.Equal(t, "wallet", credits[0].Destination)
	assert.EqualValues(t, 20, credits[0].Quota)
}

func TestQualityAutoRecheckLegacyRouteDrift(t *testing.T) {
	db, f, due := workerFaultFixture(t, 1)
	if db.Dialector.Name() != "postgres" {
		t.Skip("legacy HTTP proof requires co-located PostgreSQL logs")
	}
	require.NoError(t, db.Migrator().CreateTable(&Log{}))
	require.NoError(t, db.Where("tenant_id=0").Delete(&QualityDispatchProof{}).Error)
	ctx := t.Context()
	require.NoError(t, RunQualitySettlement(ctx, f, due))
	log := Log{RequestId: "bill-00000", Type: LogTypeConsume, UserId: 17, Quota: 3, CreatedAt: (due - 2*time.Hour.Milliseconds()) / 1000, Other: `{"request_path":"/v1/responses"}`}
	require.NoError(t, db.Create(&log).Error)
	require.NoError(t, RunQualitySettlement(ctx, f, due+300001))
	var item QualityRefundItem
	require.NoError(t, db.Take(&item).Error)
	require.Equal(t, "pending", item.State)
	// A duplicate that arrives after the first recheck must stop posting.
	duplicate := log
	duplicate.Id = 0
	require.NoError(t, db.Create(&duplicate).Error)
	require.NoError(t, RunQualitySettlement(ctx, f, due+86400000))
	require.NoError(t, db.Take(&item).Error)
	require.Equal(t, "review", item.State)
	checkWorkerAccounting(t, db, 0, 0)
	require.NoError(t, db.Delete(&duplicate).Error)
	require.NoError(t, RunQualitySettlement(ctx, f, due+86400000+300001))
	require.NoError(t, RunQualitySettlement(ctx, f, due+2*86400000))
	require.NoError(t, RunQualitySettlement(ctx, f, due+3*86400000))
	checkWorkerAccounting(t, db, 1, 1)
}
