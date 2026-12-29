package model

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestQualityBatchReconciliationIsolatesConflict(t *testing.T) {
	start := time.Now().Add(-time.Hour).UnixMilli()
	db, p, f := qualityRecoveryFixture(t, start, false)
	c := qualityRecoveryDebit(t, "good", start+1, 20)
	applyDetection(t, db, p, "passed", start+300000)
	due := qualityRecoveryDue(t, c.SettledAtMS)
	require.NoError(t, RunQualitySettlement(t.Context(), f, due))
	var good QualityBatch
	require.NoError(t, db.Take(&good).Error)
	require.NoError(t, db.Model(&good).UpdateColumn("state", "running").Error)
	for _, bad := range []QualityBatch{
		{BatchID: "bad-total", Day: "2025-01-01", DeliveryDay: "2025-01-02", State: "running", RefundedQuota: 41, CreditedCount: 1},
		{BatchID: "bad-date", Day: "invalid", DeliveryDay: "2025-01-02", State: "running"},
	} {
		require.NoError(t, db.Create(&bad).Error)
	}
	require.ErrorIs(t, finishQualityBatches(db, f), ErrQualityConflict)
	var rows []QualityBatch
	require.NoError(t, db.Order("batch_id").Find(&rows).Error)
	require.Len(t, rows, 3)
	for _, r := range rows {
		if r.BatchID == good.BatchID {
			assert.Equal(t, "completed", r.State)
			assert.EqualValues(t, 20, r.RefundedQuota)
			continue
		}
		assert.Equal(t, "partial", r.State)
		if r.BatchID == "bad-total" {
			assert.EqualValues(t, 41, r.RefundedQuota)
			assert.EqualValues(t, 1, r.CreditedCount)
		}
	}
	require.NoError(t, finishQualityBatches(db, f))
	var credits []QualityCredit
	require.NoError(t, db.Find(&credits).Error)
	require.Len(t, credits, 1)
	assert.EqualValues(t, 20, credits[0].Quota)
	f.Fence++
	require.ErrorIs(t, finishQualityBatches(db, f), ErrMembershipRecoveryFenceLost)
}

func TestQualityBatchReconciliationScansPastWaitingPage(t *testing.T) {
	start := time.Date(2025, 1, 1, 8, 0, 0, 0, QualityZone)
	db, _, f := qualityRecoveryFixture(t, start.UnixMilli(), false)
	qualityRecoveryDebit(t, "queued", start.UnixMilli()+1, 20)
	// Repeated deliveries for one consumption day all await the same
	// unclassified debit. A later day still needs to be reconciled.
	rows := make([]QualityBatch, 0, 101)
	for i := 0; i < 100; i++ {
		rows = append(rows, QualityBatch{BatchID: fmt.Sprintf("waiting-%03d", i), Day: "2025-01-01", DeliveryDay: start.AddDate(0, 0, i+1).Format(time.DateOnly), State: "running"})
	}
	rows = append(rows, QualityBatch{BatchID: "z-ready", Day: "2025-01-02", DeliveryDay: "2025-06-01", State: "running"})
	require.NoError(t, db.Create(&rows).Error)
	require.NoError(t, finishQualityBatches(db, f))
	var good QualityBatch
	require.NoError(t, db.Take(&good, "batch_id=?", "z-ready").Error)
	assert.Equal(t, "completed", good.State)
	var waiting int64
	require.NoError(t, db.Model(&QualityBatch{}).Where("state='running'").Count(&waiting).Error)
	assert.EqualValues(t, 100, waiting)
}

func TestQualityPostgresLockedWorkDoesNotBlockOtherPayers(t *testing.T) {
	if os.Getenv("QUALITY_REGRESSION_postgres_PORT") == "" {
		t.Skip("requires isolated PostgreSQL fixture")
	}
	for _, kind := range []string{"user", "charge", "outbox"} {
		t.Run(kind, func(t *testing.T) {
			start := time.Now().Add(-time.Hour).UnixMilli()
			db, p, f := qualityRecoveryFixture(t, start, false)
			pool, err := db.DB()
			require.NoError(t, err)
			pool.SetMaxOpenConns(3)
			require.NoError(t, db.Create(&User{Id: 18, Username: "other", AffCode: "other", Quota: 100}).Error)
			a := qualityRecoveryDebit(t, "locked", start+1, 20)
			o := QualityOrigin{UserID: 18, GroupKey: "default", Model: "gpt-5", RequestID: "free", BusinessKey: "relay:free"}
			b, _, err := StartQualityReservation(o, "wallet", 0)
			require.NoError(t, err)
			attempt, err := BeginQualityAttempt(o, "wallet", 0)
			require.NoError(t, err)
			attempt.UpdatedAtMS = start + 2 - 1
			require.NoError(t, FinishQualityAttempt(attempt, start+2, false))
			b, err = SettleQualityReservation(b.ChargeID, 30, o)
			require.NoError(t, err)
			applyDetection(t, db, p, "passed", start+300000)
			due := qualityRecoveryDue(t, b.SettledAtMS)
			// Scheduled rows precede fresh rows on both queues.
			require.NoError(t, db.Model(a).UpdateColumn("next_check_ms", due).Error)
			if kind == "outbox" {
				for _, c := range []*QualityCharge{a, b} {
					require.NoError(t, processQualityTx(t.Context(), f, c.ChargeID, due, false, false))
				}
				require.NoError(t, db.Model(&QualityOutbox{}).Where("charge_id=?", a.ChargeID).UpdateColumn("retry_at_ms", due).Error)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			lock := db.WithContext(ctx).Begin()
			require.NoError(t, lock.Error)
			defer lock.Rollback()
			switch kind {
			case "user":
				require.NoError(t, lockForUpdate(lock).Take(&User{}, 17).Error)
			case "charge":
				require.NoError(t, lockForUpdate(lock).Take(&QualityCharge{}, "charge_id=?", a.ChargeID).Error)
			case "outbox":
				require.NoError(t, lockForUpdate(lock).Take(&QualityOutbox{}, "charge_id=?", a.ChargeID).Error)
			}
			err = RunQualitySettlement(ctx, f, due)
			if kind == "user" {
				// The payer lock can only be discovered inside the transaction.
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			require.NoError(t, ctx.Err())
			var healthy QualityOutbox
			require.NoError(t, db.Take(&healthy, "charge_id=?", b.ChargeID).Error)
			assert.False(t, healthy.Pending)
			assert.EqualValues(t, 30, healthy.Quota)
			var original QualityCharge
			require.NoError(t, db.Take(&original, "charge_id=?", a.ChargeID).Error)
			if kind == "user" {
				assert.Greater(t, original.NextCheckMS, due)
			}
			if kind != "outbox" {
				assert.Zero(t, original.RefundedQuota)
			}
			require.NoError(t, lock.Rollback().Error)
			require.NoError(t, RunQualitySettlement(ctx, f, due+60000))
			require.NoError(t, RunQualitySettlement(ctx, f, due+120000))
			for _, user := range []int{17, 18} {
				var u User
				require.NoError(t, db.First(&u, user).Error)
				assert.EqualValues(t, 100, u.Quota)
				var n QualityNotification
				require.NoError(t, db.Take(&n, "user_id=?", user).Error)
				assert.EqualValues(t, 1, n.Revision)
				assert.Equal(t, map[int]int64{17: 20, 18: 30}[user], n.CreditedQuota)
			}
			var credits []QualityCredit
			require.NoError(t, db.Find(&credits).Error)
			assert.Len(t, credits, 2)
		})
	}
}

func TestQualityPostgresSkipsLockedQueuePage(t *testing.T) {
	if os.Getenv("QUALITY_REGRESSION_postgres_PORT") == "" {
		t.Skip("requires isolated PostgreSQL fixture")
	}
	for _, kind := range []string{"charge", "outbox"} {
		t.Run(kind, func(t *testing.T) {
			db, fence, due := workerFaultFixture(t, 101)
			require.Equal(t, "postgres", db.Dialector.Name())
			pool, err := db.DB()
			require.NoError(t, err)
			pool.SetMaxOpenConns(3)
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			var queue any = &QualityCharge{}
			if kind == "outbox" {
				queue = &QualityOutbox{}
				for i := 0; i < 101; i++ {
					require.NoError(t, processQualityTx(ctx, fence, fmt.Sprintf("bill-%05d", i), due, false, false))
				}
			}
			lock := db.WithContext(ctx).Begin()
			require.NoError(t, lock.Error)
			defer lock.Rollback()
			var locked []string
			require.NoError(t, lockForUpdate(lock).Model(queue).Order("charge_id").Limit(100).Pluck("charge_id", &locked).Error)
			require.Len(t, locked, 100)
			for range 2 {
				require.NoError(t, RunQualitySettlement(ctx, fence, due))
				var delivered []string
				require.NoError(t, db.Model(&QualityOutbox{}).Where("pending=?", false).Pluck("charge_id", &delivered).Error)
				require.Equal(t, []string{"bill-00100"}, delivered)
			}
			if kind == "charge" {
				checkWorkerAccounting(t, db, 1, 1)
			} else {
				checkWorkerAccounting(t, db, 101, 1)
			}
			require.NoError(t, lock.Rollback().Error)
			for range 2 {
				require.NoError(t, RunQualitySettlement(ctx, fence, due))
			}
			checkWorkerAccounting(t, db, 101, 101)
		})
	}
}
