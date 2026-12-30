package model

import (
	"context"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestQualityGuaranteeSimulationAndSettlement(t *testing.T) {
	for _, tracked := range []bool{false, true} {
		t.Run("tracking="+strconv.FormatBool(tracked), func(t *testing.T) {
			testQualitySimulationAndSettlement(t, tracked)
		})
	}
}

func testQualitySimulationAndSettlement(t *testing.T, tracked bool) {
	t.Helper()
	ctx := context.Background()
	start := time.Date(2025, 12, 26, 10, 5, 0, 0, QualityZone).UnixMilli()
	db, p := qualityDetectionFixture(t, start-60000)
	t.Setenv("WALLET_REFUND_TRACKING_ENABLED", strconv.FormatBool(tracked))
	require.NoError(t, db.Migrator().CreateTable(&User{}, &KKAIJobLease{}, &MembershipBillingRecord{}))
	require.NoError(t, db.Create(&User{Id: 17, Username: "q", Quota: 1000}).Error)
	if tracked {
		require.NoError(t, db.AutoMigrate(&Task{}, &KKAIImageGeneration{}, &Midjourney{}))
		require.NoError(t, db.AutoMigrate(WalletRefundSchemaModels()...))
		require.NoError(t, InstallWalletRefundTrigger(db))
		require.NoError(t, db.Create(&WalletRefundFundingAccount{UserID: 17, Ready: true}).Error)
		require.NoError(t, db.Create(&WalletRefundFundingLot{UserID: 17, SourceKind: "topup", SourceKey: "fund", TotalQuota: 1000, AvailableQuota: 1000}).Error)
	}
	checkLot := func(available int64) {
		t.Helper()
		if tracked {
			var lot WalletRefundFundingLot
			require.NoError(t, db.Where("user_id = ?", 17).Take(&lot).Error)
			require.EqualValues(t, available, lot.AvailableQuota)
			require.EqualValues(t, 1000-available, lot.ConsumedQuota)
		}
	}
	require.NoError(t, db.Create(&KKAIJobLease{LeaseName: "quality", Holder: "writer", LeaseUntil: time.Now().Unix() + 60, Fence: 3}).Error)
	fence := MembershipRecoveryLeaderFence{Name: "quality", Holder: "writer", Fence: 3}
	debit := func(id string, sent int64) {
		o := QualityOrigin{UserID: 17, GroupKey: "default", Model: "gpt-5", BusinessKey: "relay:" + id, RequestID: id}
		c, _, err := StartQualityReservation(o, "wallet", 40)
		require.NoError(t, err)
		require.NotNil(t, c)
		attempt, err := BeginQualityAttempt(o, "wallet", 0)
		require.NoError(t, err)
		attempt.UpdatedAtMS = sent - 1
		require.NoError(t, FinishQualityAttempt(attempt, sent, false))
		_, err = ChangeQualityReservation(c.ChargeID, 30, "settle", true)
		require.NoError(t, err)
	}
	applyDetection(t, db, p, "degraded", start)
	debit("simulation", start)
	applyDetection(t, db, p, "passed", start+300000)
	require.Empty(t, p.EventID)
	cmd := QualityCommand{GroupUID: p.GroupUID, Day: QualityDay(start), Reason: "verify route", ExpectedVersion: p.PolicyVersion}
	raw, err := ExecuteQualityCommand(ctx, 7, "simulate", "", "sim", cmd)
	require.NoError(t, err)
	retry, err := ExecuteQualityCommand(ctx, 7, "simulate", "", "sim", cmd)
	require.NoError(t, err)
	assert.Equal(t, raw, retry)
	cmd.Reason = "different"
	_, err = ExecuteQualityCommand(ctx, 7, "simulate", "", "sim", cmd)
	require.ErrorIs(t, err, ErrQualityConflict)
	require.NoError(t, RunQualitySimulation(ctx, fence))
	var sim QualitySimulation
	require.NoError(t, db.First(&sim).Error)
	require.Equal(t, "completed", sim.State)
	assert.EqualValues(t, 30, sim.PendingQuota)
	require.Zero(t, sim.ReviewCount)
	require.EqualValues(t, 30, sim.WalletQuota)
	require.Equal(t, sim.PendingQuota, sim.WalletQuota+sim.MembershipQuota+sim.SubscriptionQuota)
	var u User
	require.NoError(t, db.First(&u, 17).Error)
	assert.EqualValues(t, 970, u.Quota)
	checkLot(970)
	for _, v := range []any{&QualityCredit{}, &QualityStatement{}, &QualityNotification{}, &QualityEvent{}} {
		var n int64
		require.NoError(t, db.Model(v).Count(&n).Error)
		assert.Zero(t, n)
	}
	verify := QualityCommand{ExpectedVersion: sim.Version, Reason: "ledger matched"}
	_, err = ExecuteQualityCommand(ctx, 7, "verify", sim.ID, "verify", verify)
	require.NoError(t, err)
	enable := QualityCommand{ExpectedVersion: p.PolicyVersion, Reason: "verified", Action: "enable", SimulationID: sim.ID}
	added := Ability{Group: "default", Model: "gpt-realtime", Enabled: true, ChannelId: 1}
	require.NoError(t, db.Create(&added).Error)
	_, err = ExecuteQualityCommand(ctx, 7, "groups", p.GroupUID, "stale", enable)
	require.Error(t, err)
	require.NoError(t, db.Delete(&added).Error)
	_, err = ExecuteQualityCommand(ctx, 7, "groups", p.GroupUID, "start", enable)
	require.NoError(t, err)
	p, err = lockQualityPolicy(db, 0, p.GroupUID)
	require.NoError(t, err)
	require.Equal(t, "covered", p.Mode)
	// Dispatch must precede the real settlement clock.
	start = max(p.EffectiveAtMS, time.Now().UnixMilli())
	applyDetection(t, db, p, "degraded", start)
	debit("live", start)
	applyDetection(t, db, p, "passed", start+300000)
	due, err := qualityDue(QualityDay(start), "01:00")
	require.NoError(t, err)
	paused := true
	_, err = ExecuteQualityCommand(ctx, 7, "settings", "", "pause", QualityCommand{Paused: &paused, Reason: "pause", ExpectedVersion: 1})
	require.NoError(t, err)
	require.NoError(t, RunQualitySettlement(ctx, fence, due))
	require.NoError(t, db.First(&u, 17).Error)
	assert.EqualValues(t, 940, u.Quota)
	checkLot(940)
	paused = false
	_, err = ExecuteQualityCommand(ctx, 7, "settings", "", "resume", QualityCommand{Paused: &paused, Reason: "resume", ExpectedVersion: 2})
	require.NoError(t, err)
	require.NoError(t, RunQualitySettlement(ctx, fence, due+5000))
	require.NoError(t, db.First(&u, 17).Error)
	assert.EqualValues(t, 970, u.Quota)
	checkLot(970)
	r := QualityReader{DB: db, UserID: 17, Visible: map[string]string{"default": ""}}
	var e QualityEvent
	require.NoError(t, db.First(&e).Error)
	probe, err := r.Probe(e.StartProbeID)
	require.NoError(t, err)
	require.NotEmpty(t, probe.StatementID)
	entries, err := r.Charges(QualityFilter{StatementID: probe.StatementID}, &common.PageInfo{Page: 1, PageSize: 10})
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, "live", entries[0].RequestID)
	require.NotNil(t, entries[0].NetQuota)
	assert.EqualValues(t, 0, *entries[0].NetQuota)
	r.Visible = nil
	_, err = r.Probe(e.StartProbeID)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	entries, err = r.Charges(QualityFilter{ChargeID: entries[0].ChargeID}, &common.PageInfo{Page: 1, PageSize: 10})
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Empty(t, entries[0].GroupKey)
	assert.Empty(t, entries[0].EventID)
}

func TestQualityReviewResolvesAtNextDailyRun(t *testing.T) {
	t.Setenv("WALLET_REFUND_TRACKING_ENABLED", "false")
	db := qualityRegressionDB(t)
	raw, err := os.ReadFile("../docs/kkai/gpt-quality-guarantee/development/fixtures/case-328.json")
	require.NoError(t, err)
	var f mixed328Fixture
	require.NoError(t, common.Unmarshal(raw, &f))
	due, err := qualityDue(f.Day, "01:00")
	require.NoError(t, err)
	_, fence := seedMixed328(t, db, f, due/1000+259200)
	start := f.Probes[2].CheckedAtMS
	require.NoError(t, OpenQualityGapTx(db, 0, f.GroupUID, "mixed", "late_probe", start, start+1))
	require.NoError(t, RunQualitySettlement(t.Context(), fence, due))
	var n QualityNotification
	require.NoError(t, db.First(&n).Error)
	require.EqualValues(t, 1090000, n.CreditedQuota)
	var r QualityReview
	require.NoError(t, db.First(&r).Error)
	resolve := func() error {
		return db.Transaction(func(tx *gorm.DB) error {
			_, err := applyQualityCommand(tx, 7, "resolve", r.ID, QualityCommand{ExpectedVersion: r.Version, Action: "confirm_eligible", Evidence: "probe/archive"}, due+1, &QualitySettings{})
			return err
		})
	}
	require.NoError(t, resolve())
	require.ErrorIs(t, resolve(), ErrQualityConflict)
	require.NoError(t, RunQualitySettlement(t.Context(), fence, due+1))
	var counts int64
	require.NoError(t, db.Model(&QualityCredit{}).Count(&counts).Error)
	require.EqualValues(t, 2, counts)
	require.NoError(t, RunQualitySettlement(t.Context(), fence, due+86400000))
	var notices []QualityNotification
	require.NoError(t, db.Order("delivery_day").Find(&notices).Error)
	require.Len(t, notices, 2)
	require.EqualValues(t, 550000, notices[1].CreditedQuota)
	require.EqualValues(t, 1640000, n.CreditedQuota+notices[1].CreditedQuota)
}
