package model

import (
	"database/sql"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func bridgeFixture(t *testing.T) (*gorm.DB, QualityOrigin, UserSubscription, MembershipRecoveryLeaderFence) {
	t.Helper()
	if os.Getenv("QUALITY_REGRESSION_postgres_PORT") == "" {
		t.Skip("requires a disposable PostgreSQL regression schema")
	}
	db, o, sub := qualityAsyncFixture(t)
	require.NoError(t, db.Migrator().DropTable(qualityV2LedgerModels()...))
	t.Setenv("KKAI_QUALITY_V2_BRIDGE", "0")
	require.Error(t, InitQuality(db))
	t.Setenv("KKAI_QUALITY_V2_BRIDGE", "1")
	require.ErrorIs(t, InitQuality(db), ErrQualityCoverage)
	assert.Equal(t, "unready", QualityRuntimeMode())
	require.NoError(t, db.Model(&QualitySettings{}).Where("tenant_id=0").Update("paused", true).Error)
	require.NoError(t, InitQuality(db))
	require.True(t, QualityReady())
	assert.Equal(t, "bridge", QualityRuntimeMode())
	require.NoError(t, db.Migrator().CreateTable(&KKAIJobLease{}))
	fence := MembershipRecoveryLeaderFence{Name: "bridge", Holder: "elected", Fence: 3}
	require.NoError(t, db.Create(&KKAIJobLease{LeaseName: fence.Name, Holder: fence.Holder, LeaseUntil: time.Now().Unix() + 90, Fence: fence.Fence}).Error)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(4)
	return db, o, sub, fence
}

func expandBridgeFixture(t *testing.T, db *gorm.DB) {
	t.Helper()
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Migrator().CreateTable(qualityV2LedgerModels()...); err != nil {
			return err
		}
		if err := CheckQualitySchema(tx); err != nil {
			return err
		}
		return TryQualityCutover(tx)
	}))
}

func TestQualityBridgeFence(t *testing.T) {
	db, _, _, _ := bridgeFixture(t)
	tx := db.Begin()
	defer tx.Rollback()
	v2, err := qualityV2Tx(tx)
	require.NoError(t, err)
	require.False(t, v2)
	// A writer in progress wins. The entire attempted expansion rolls back.
	err = db.Transaction(func(m *gorm.DB) error {
		if err := m.Migrator().CreateTable(qualityV2LedgerModels()...); err != nil {
			return err
		}
		return TryQualityCutover(m)
	})
	require.ErrorContains(t, err, "billing transaction in progress")
	require.NoError(t, tx.Commit().Error)
	for _, table := range qualityV2LedgerModels() {
		assert.False(t, db.Migrator().HasTable(table))
	}
	require.NoError(t, CheckQualityV1Schema(db))
	_, err = qualityV2Tx(db)
	require.ErrorIs(t, err, ErrQualityCoverage)
	err = db.Transaction(func(tx *gorm.DB) error {
		_, err := qualityV2Tx(tx)
		return err
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	require.ErrorIs(t, err, ErrQualityCoverage)

	// Begin a request before commit. Its statement after the lock has to
	// observe the new schema even when it read the old layout earlier.
	waiter := db.Begin()
	defer waiter.Rollback()
	v2, err = qualityBridgeLayout(waiter)
	require.NoError(t, err)
	require.False(t, v2)
	var pid int
	require.NoError(t, waiter.Raw("SELECT pg_backend_pid()").Scan(&pid).Error)
	ddl := db.Begin()
	defer ddl.Rollback()
	require.NoError(t, ddl.Migrator().CreateTable(qualityV2LedgerModels()...))
	require.NoError(t, CheckQualitySchema(ddl))
	require.NoError(t, TryQualityCutover(ddl))
	type outcome struct {
		expanded bool
		err      error
	}
	done := make(chan outcome, 1)
	go func() {
		expanded, err := qualityV2Tx(waiter)
		done <- outcome{expanded, err}
	}()
	// Observe the real wait, not a sleep intended to approximate the race.
	waiting := assert.Eventually(t, func() bool {
		var blocked bool
		err := db.Raw("SELECT EXISTS (SELECT 1 FROM pg_locks WHERE pid=? AND locktype='advisory' AND NOT granted)", pid).Scan(&blocked).Error
		return err == nil && blocked
	}, 3*time.Second, 10*time.Millisecond)
	err = ddl.Commit().Error
	result := <-done
	require.True(t, waiting)
	require.NoError(t, err)
	require.NoError(t, result.err)
	require.True(t, result.expanded)
	require.NoError(t, waiter.Commit().Error)
	assert.False(t, qualityBridgeActive())
	assert.True(t, qualityMaintenance())
	assert.Equal(t, "bridge", QualityRuntimeMode())
}

func TestQualityBridgeSubscriptionAndDispatchAcrossExpansion(t *testing.T) {
	db, o, sub, fence := bridgeFixture(t)
	ctx := t.Context()
	c, _, err := StartQualityReservation(o, "subscription", 20)
	require.NoError(t, err)
	a, err := BeginQualityAttempt(o, "subscription", int64(sub.Id))
	require.NoError(t, err)
	require.NotNil(t, a)
	sent := time.Now().UnixMilli()
	require.NoError(t, FinishQualityAttempt(a, sent, false))
	require.NoError(t, FinishQualityAttempt(a, sent, false))
	require.ErrorIs(t, FinishQualityAttempt(a, sent+1, false), ErrQualityReview)
	more, err := RunQualitySettlementPage(ctx, fence, sent)
	require.NoError(t, err)
	assert.False(t, more)
	resume := false
	unpause := QualityCommand{ExpectedVersion: 1, Paused: &resume, Reason: "blocked"}
	_, err = ExecuteQualityCommand(ctx, 7, "settings", "", "guard", unpause)
	require.ErrorIs(t, err, ErrQualityConflict)
	expandBridgeFixture(t, db)
	// Late settlement uses the original hold; a later turn writes directly.
	c, err = ChangeQualityReservation(c.ChargeID, 12, "settle", true)
	require.NoError(t, err)
	require.EqualValues(t, 12, c.ChargedQuota)
	o.RequestID = "second"
	o.BusinessKey = "relay:second"
	a, err = BeginQualityAttempt(o, "wallet", 0)
	require.NoError(t, err)
	require.NoError(t, FinishQualityAttempt(a, time.Now().UnixMilli(), false))
	var proofs int64
	require.NoError(t, db.Model(&QualityDispatchProof{}).Count(&proofs).Error)
	assert.EqualValues(t, 1, proofs)
	require.NoError(t, InitQuality(db))
	require.NoError(t, RunQualitySettlement(ctx, fence, sent))
	require.ErrorIs(t, requireBridgeDrained(db), ErrQualityConflict)
	t.Setenv("KKAI_QUALITY_V2_BRIDGE", "0")
	require.NoError(t, InitQuality(db))
	assert.Equal(t, "v2", QualityRuntimeMode())
	_, err = ExecuteQualityCommand(ctx, 7, "settings", "", "guard", unpause)
	require.ErrorIs(t, err, ErrQualityConflict)
	stale := fence
	stale.Fence++
	require.ErrorIs(t, RunQualitySettlement(ctx, stale, sent), ErrMembershipRecoveryFenceLost)
	require.NoError(t, RunQualitySettlement(ctx, fence, sent))
	require.NoError(t, requireBridgeDrained(db))
	require.NoError(t, db.Model(&QualityDispatchProof{}).Count(&proofs).Error)
	assert.EqualValues(t, 2, proofs)
	require.NoError(t, CheckQualityChargeEvidence(db, *c))
	require.NoError(t, db.Take(&sub, sub.Id).Error)
	assert.EqualValues(t, 12, sub.AmountUsed)
	ledgerAmounts(t, db, 100, 88, 12)
	var count int64
	require.NoError(t, db.Model(&QualityCredit{}).Count(&count).Error)
	assert.Zero(t, count)
}

func TestQualityBridgeAsyncHoldAcrossReset(t *testing.T) {
	db, o, sub, fence := bridgeFixture(t)
	ctx := t.Context()
	task := Task{UserId: o.UserID, Group: o.GroupKey}
	require.NoError(t, db.Create(&task).Error)
	_, err := ReserveTaskBilling(ctx, task.ID, TaskBillingReservationRequest{Quota: 20, TokenID: o.TokenID, Source: "subscription"})
	require.NoError(t, err)
	_, err = IncreaseTaskBillingReservation(ctx, task.ID, 30)
	require.NoError(t, err)
	_, err = AdminResetUserSubscriptionsByPlan(o.UserID, sub.PlanId, false)
	require.NoError(t, err)
	expandBridgeFixture(t, db)
	// Standby starts on v2 before the first writer drains the receipts.
	t.Setenv("KKAI_QUALITY_V2_BRIDGE", "0")
	require.NoError(t, InitQuality(db))
	other := seedImageBillingGeneration(t, db, o.UserID)
	_, err = ReserveImageGenerationBilling(ctx, db, other.ID, "subscription", 7)
	require.NoError(t, err)
	for _, applied := range []bool{true, false} {
		m, err := RefundTaskBilling(ctx, task.ID)
		require.NoError(t, err)
		assert.Equal(t, applied, m.Applied)
	}
	require.NoError(t, RunQualitySettlement(ctx, fence, time.Now().UnixMilli()))
	require.NoError(t, requireBridgeDrained(db))
	var funding []QualityAsyncFunding
	require.NoError(t, db.Where("business_key=?", fmt.Sprintf("task:%d", task.ID)).Order("revision").Find(&funding).Error)
	require.NotEmpty(t, funding)
	for i, f := range funding {
		assert.Equal(t, int64(i+1), f.Revision)
	}
	assert.Equal(t, "released", funding[len(funding)-1].State)
	require.NoError(t, db.Take(&sub, sub.Id).Error)
	assert.EqualValues(t, 7, sub.AmountUsed)
	ledgerAmounts(t, db, 100, 100, 0)
}

func TestQualityBridgePartialOrConflictingReceipts(t *testing.T) {
	db, o, _, fence := bridgeFixture(t)
	tx := db.Begin()
	defer tx.Rollback()
	require.NoError(t, tx.Migrator().CreateTable(&QualityDispatchProof{}))
	_, err := qualityV2Tx(tx)
	require.ErrorIs(t, err, ErrQualityCoverage)
	require.NoError(t, tx.Rollback().Error)
	a, err := BeginQualityAttempt(o, "wallet", 0)
	require.NoError(t, err)
	sent := time.Now().UnixMilli()
	require.NoError(t, FinishQualityAttempt(a, sent, false))
	expandBridgeFixture(t, db)
	t.Setenv("KKAI_QUALITY_V2_BRIDGE", "0")
	require.NoError(t, InitQuality(db))
	conflict := transportQualityProof(a, sent+1)
	require.NoError(t, db.Create(&conflict).Error)
	require.ErrorIs(t, RunQualitySettlement(t.Context(), fence, sent), ErrQualityReview)
	require.ErrorIs(t, requireBridgeDrained(db), ErrQualityConflict)
	var cfg QualitySettings
	require.NoError(t, db.Take(&cfg).Error)
	assert.True(t, cfg.Paused)
	ledgerAmounts(t, db, 100, 100, 0)
}

func TestQualityBridgeReadiness(t *testing.T) {
	db, o, _, _ := bridgeFixture(t)
	sqlText, err := os.ReadFile("../scripts/kkai/quality-bridge-readiness.sql")
	require.NoError(t, err)
	ctx := t.Context()
	g := seedImageBillingGeneration(t, db, o.UserID)
	_, err = ReserveImageGenerationBilling(ctx, db, g.ID, "subscription", 9)
	require.NoError(t, err)
	_, _, err = StartQualityReservation(o, "subscription", 7)
	require.NoError(t, err)
	task := Task{UserId: o.UserID, Group: o.GroupKey}
	require.NoError(t, db.Create(&task).Error)
	_, err = ReserveTaskBilling(ctx, task.ID, TaskBillingReservationRequest{Quota: 20, TokenID: o.TokenID, Source: "subscription"})
	require.NoError(t, err)
	_, err = IncreaseTaskBillingReservation(ctx, task.ID, 25)
	require.NoError(t, err)
	// One reservation was made by the original binary without a Key snapshot.
	r := MembershipBillingRecord{GroupKey: o.GroupKey, RequestID: "before", UserID: o.UserID, TokenID: o.TokenID, Source: MembershipWalletSource,
		ReservedQuota: 3, TokenReserved: 3, TokenQuotaDebited: true, State: "reserved"}
	require.NoError(t, db.Create(&r).Error)
	type readiness struct {
		OpenHolds       int64
		MissingHolds    int64
		PendingReceipts int64
		Paused          bool
	}
	for _, expected := range []int64{1, 0} {
		var row readiness
		require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
			return tx.Raw(string(sqlText)).Scan(&row).Error
		}, &sql.TxOptions{ReadOnly: true}))
		assert.EqualValues(t, 3+expected, row.OpenHolds)
		assert.Equal(t, expected, row.MissingHolds)
		assert.GreaterOrEqual(t, row.PendingReceipts, int64(4))
		assert.True(t, row.Paused)
		if expected == 1 {
			_, err = ReleaseMembershipBilling(r.RequestID)
			require.NoError(t, err)
		}
	}
}

func TestQualityBridgeKeyAndDelayedDispatch(t *testing.T) {
	db, o, _, fence := bridgeFixture(t)
	o.BusinessKey = "membership:" + o.RequestID
	r := MembershipBillingRecord{GroupKey: o.GroupKey, RequestID: o.RequestID, UserID: o.UserID, TokenID: o.TokenID, Source: MembershipWalletSource,
		ReservedQuota: 20, TokenReserved: 20, TokenQuotaDebited: true, State: "reserved"}
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&r).Error; err != nil {
			return err
		}
		if err := tx.Model(&User{}).Where("id=?", o.UserID).Update("quota", 80).Error; err != nil {
			return err
		}
		if err := tx.Model(&Token{}).Where("id=?", o.TokenID).Updates(map[string]any{"remain_quota": 80, "used_quota": 20}).Error; err != nil {
			return err
		}
		var token Token
		if err := tx.Take(&token, o.TokenID).Error; err != nil {
			return err
		}
		return recordQualityKeyHold(tx, o.BusinessKey, &token, 20)
	}))
	a, err := BeginQualityAttempt(o, "wallet", 0)
	require.NoError(t, err)
	require.NotNil(t, a)
	sent := time.Now().UnixMilli()
	expandBridgeFixture(t, db)
	// The upstream callback belongs to the original attempt even though
	// the acknowledgement arrived on the other side of the DDL commit.
	require.NoError(t, FinishQualityAttempt(a, sent, false))
	require.NoError(t, FinishQualityAttempt(a, sent, false))
	for range 2 {
		_, err = SettleMembershipBilling(o.RequestID, 12)
		require.NoError(t, err)
	}
	ledgerAmounts(t, db, 88, 88, 12)
	t.Setenv("KKAI_QUALITY_V2_BRIDGE", "0")
	require.NoError(t, InitQuality(db))
	require.NoError(t, RunQualitySettlement(t.Context(), fence, sent))
	require.NoError(t, requireBridgeDrained(db))
	var proofs []QualityDispatchProof
	require.NoError(t, db.Find(&proofs).Error)
	require.Len(t, proofs, 1)
	assert.Equal(t, a.ChargeID, proofs[0].ChargeID)
	assert.Equal(t, sent, proofs[0].SentAtMS)
	ledgerAmounts(t, db, 88, 88, 12)
}

func TestQualityBridgePreexistingHoldCannotReleaseNewPeriod(t *testing.T) {
	db, o, sub, _ := bridgeFixture(t)
	// A task created on the older v1 binary has no period receipt.
	task := Task{UserId: o.UserID, Group: o.GroupKey, Quota: 20, PrivateData: TaskPrivateData{
		BillingSource: "subscription", SubscriptionId: sub.Id, BillingState: TaskBillingStateReserved,
	}}
	require.NoError(t, db.Create(&task).Error)
	_, err := AdminResetUserSubscriptionsByPlan(o.UserID, sub.PlanId, false)
	require.NoError(t, err)
	other := seedImageBillingGeneration(t, db, o.UserID)
	_, err = ReserveImageGenerationBilling(t.Context(), db, other.ID, "subscription", 30)
	require.NoError(t, err)
	_, err = RefundTaskBilling(t.Context(), task.ID)
	require.ErrorIs(t, err, ErrQualityReview)
	require.NoError(t, db.Take(&sub, sub.Id).Error)
	assert.EqualValues(t, 30, sub.AmountUsed)
}

func TestQualityBridgeBusinessRefundReplay(t *testing.T) {
	db, o, _, fence := bridgeFixture(t)
	ctx := t.Context()
	task := Task{UserId: o.UserID, Group: o.GroupKey, Status: TaskStatusSuccess}
	require.NoError(t, db.Create(&task).Error)
	_, err := ReserveTaskBilling(ctx, task.ID, TaskBillingReservationRequest{Quota: 40, TokenID: o.TokenID, Source: "wallet"})
	require.NoError(t, err)
	o.BusinessKey = fmt.Sprintf("task:%d", task.ID)
	a, err := BeginQualityAttempt(o, "wallet", 0)
	require.NoError(t, err)
	require.NotNil(t, a)
	require.NoError(t, FinishQualityAttempt(a, time.Now().UnixMilli(), false))
	require.NoError(t, CompleteTaskBillingRecovery(ctx, task.ID))
	_, err = AdjustTaskBilling(ctx, task.ID, 25)
	require.NoError(t, err)
	ledgerAmounts(t, db, 75, 75, 25)
	expandBridgeFixture(t, db)
	t.Setenv("KKAI_QUALITY_V2_BRIDGE", "0")
	require.NoError(t, InitQuality(db))
	require.NoError(t, RunQualitySettlement(ctx, fence, time.Now().UnixMilli()))
	require.NoError(t, requireBridgeDrained(db))
	_, err = AdjustTaskBilling(ctx, task.ID, 25)
	require.NoError(t, err)
	ledgerAmounts(t, db, 75, 75, 25)
	c, err := FindQualityAttempt(o)
	require.NoError(t, err)
	assert.EqualValues(t, 40, c.ChargedQuota)
	assert.EqualValues(t, 15, c.OtherRefundedQuota)
	assert.Zero(t, c.RefundedQuota)
	// V1 proved a net adjustment, not the allocation breakdown. Never
	// manufacture the missing v2 receipt or issue a second credit.
	require.ErrorIs(t, CheckQualityChargeEvidence(db, *c), ErrQualityReview)
	var n int64
	require.NoError(t, db.Model(&QualityBusinessRefund{}).Count(&n).Error)
	assert.Zero(t, n)
}

func TestQualityBridgeRequiresDetection(t *testing.T) {
	db, _, _, _ := bridgeFixture(t)
	for _, layout := range []string{"v1", "v2"} {
		if layout == "v2" {
			expandBridgeFixture(t, db)
		}
		t.Run(layout, func(t *testing.T) {
			t.Setenv("KKAI_QUALITY_ENABLED", "0")
			require.ErrorIs(t, InitQuality(db), ErrQualityCoverage)
			assert.Equal(t, "unready", QualityRuntimeMode())
		})
		require.NoError(t, InitQuality(db))
		assert.Equal(t, "bridge", QualityRuntimeMode())
	}
}

func TestQualityBridgeFundingReplay(t *testing.T) {
	for _, scenario := range []string{"identical", "conflicting"} {
		t.Run(scenario, func(t *testing.T) {
			db, o, _, fence := bridgeFixture(t)
			task := Task{UserId: o.UserID, Group: o.GroupKey}
			require.NoError(t, db.Create(&task).Error)
			_, err := ReserveTaskBilling(t.Context(), task.ID, TaskBillingReservationRequest{Quota: 20, TokenID: o.TokenID, Source: "subscription"})
			require.NoError(t, err)
			f, err := readBridgeFunding(db, 0, fmt.Sprintf("task:%d", task.ID))
			require.NoError(t, err)
			require.NotNil(t, f)
			expandBridgeFixture(t, db)
			t.Setenv("KKAI_QUALITY_V2_BRIDGE", "0")
			require.NoError(t, InitQuality(db))
			// Simulate a restored revision whose transfer marker is still pending.
			if scenario == "conflicting" {
				f.KeyUsedQuota++
			}
			require.NoError(t, db.Create(f).Error)
			moved, err := transferBridgeReceipts(t.Context(), fence)
			if scenario == "conflicting" {
				require.ErrorIs(t, err, ErrQualityReview)
				require.ErrorIs(t, requireBridgeDrained(db), ErrQualityConflict)
			} else {
				require.NoError(t, err)
				assert.True(t, moved)
				require.NoError(t, requireBridgeDrained(db))
				moved, err = transferBridgeReceipts(t.Context(), fence)
				require.NoError(t, err)
				assert.False(t, moved)
			}
			var stored []QualityAsyncFunding
			require.NoError(t, db.Find(&stored).Error)
			assert.Equal(t, []QualityAsyncFunding{*f}, stored)
			var cfg QualitySettings
			require.NoError(t, db.Take(&cfg).Error)
			assert.True(t, cfg.Paused)
		})
	}
}

func TestQualityBridgeRejectsAmbiguousEvidence(t *testing.T) {
	for _, action := range []string{bridgeDispatchAction, bridgeFundingAction} {
		t.Run(action, func(t *testing.T) {
			db, o, _, fence := bridgeFixture(t)
			if action == bridgeDispatchAction {
				a, err := BeginQualityAttempt(o, "wallet", 0)
				require.NoError(t, err)
				require.NoError(t, FinishQualityAttempt(a, time.Now().UnixMilli(), false))
			} else {
				task := Task{UserId: o.UserID, Group: o.GroupKey}
				require.NoError(t, db.Create(&task).Error)
				_, err := ReserveTaskBilling(t.Context(), task.ID, TaskBillingReservationRequest{Quota: 20, TokenID: o.TokenID, Source: "subscription"})
				require.NoError(t, err)
			}
			var op QualityOperation
			require.NoError(t, db.Take(&op, "action=?", action).Error)
			require.NotEmpty(t, op.Result)
			// A decoder that keeps only the last UserID would accept this.
			require.NoError(t, db.Model(&op).Update("result", `{"UserID":-1,`+op.Result[1:]).Error)
			expandBridgeFixture(t, db)
			t.Setenv("KKAI_QUALITY_V2_BRIDGE", "0")
			require.NoError(t, InitQuality(db))
			_, err := transferBridgeReceipts(t.Context(), fence)
			require.ErrorIs(t, err, ErrQualityReview)
			require.ErrorIs(t, requireBridgeDrained(db), ErrQualityConflict)
			for _, table := range []any{&QualityAsyncFunding{}, &QualityDispatchProof{}, &QualityCredit{}} {
				var n int64
				require.NoError(t, db.Model(table).Count(&n).Error)
				assert.Zero(t, n)
			}
		})
	}
}
