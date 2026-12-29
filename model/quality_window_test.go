package model

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func TestInitialWindowSelection(t *testing.T) {
	p := QualityPolicy{Model: "gpt-5", GroupKey: "a", RuleVersion: qualityRule, GapSeconds: 420}
	at := func(n int64) int64 { return 1 + n*300000 }
	var probes []QualityProbe
	for _, n := range []int64{0, 1, 2, 4, 5, 6, 7, 8} {
		probes = append(probes, QualityProbe{Status: "passed", CheckedAtMS: at(n), Model: p.Model, GroupKey: p.GroupKey, RuleVersion: p.RuleVersion})
	}
	w, err := selectQualityWindow(p, probes, []int64{at(7)})
	require.NoError(t, err)
	require.Equal(t, QualityWindow{at(4), at(7)}, w)
	w, err = selectQualityWindow(p, probes, []int64{at(6) - 1})
	require.NoError(t, err)
	require.Equal(t, QualityWindow{at(6), at(8)}, w)
	require.Error(t, checkWindowProbes(p, QualityWindow{at(0), at(8)}, probes))
	probes[1].Status = "suspected"
	probes[5].RuleVersion = "old"
	_, err = selectQualityWindow(p, probes, nil)
	require.ErrorIs(t, err, ErrQualityCoverage)
}

func TestInitialWindowLifecycle(t *testing.T) {
	t.Setenv("WALLET_REFUND_TRACKING_ENABLED", "false")
	ctx := t.Context()
	now := time.Now().UnixMilli()
	start := now - 1000000
	if QualityDay(start) != QualityDay(now) {
		t.Skip("today has not had three probe intervals yet")
	}
	db, p := qualityDetectionFixture(t, start-60000)
	ok := func(e error) { t.Helper(); require.NoError(t, e) }
	ok(db.Migrator().CreateTable(&User{}, &KKAIJobLease{}, &MembershipBillingRecord{}))
	ok(db.Create(&User{Id: 17, Username: "tester", Quota: 5000}).Error)
	ok(db.Create(&KKAIJobLease{LeaseName: "quality", Holder: "writer", LeaseUntil: time.Now().Unix() + 60, Fence: 3}).Error)
	fence := MembershipRecoveryLeaderFence{Name: "quality", Holder: "writer", Fence: 3}
	for i := int64(0); i <= 3; i++ {
		b := QualityProbe{GroupUID: p.GroupUID, GroupKey: p.GroupKey, PolicyVersion: p.PolicyVersion, Model: p.Model, RuleVersion: p.RuleVersion, ProbeID: common.GetUUID(), TaskID: common.GetUUID(), TaskRowID: i + 1, CheckedAtMS: start + i*300000, Status: "passed", State: "completed"}
		ok(p.apply(db, &b))
		ok(db.Create(&b).Error)
	}
	add := func(id string, at int64) {
		c := QualityCharge{ChargeID: id, UserID: 17, RequestID: id, BusinessKey: "relay:" + id, Attempt: 1, AssessedQuota: 10, SettledAtMS: at + 1, GroupUID: p.GroupUID, GroupKey: p.GroupKey, Model: p.Model, GPT: true, SentAtMS: at, Source: "wallet", State: "settled", ChargedQuota: 10}
		ok(db.Create(&c).Error)
		ok(db.Create(qualityReceipt(&c)).Error)
		proofc := testQualityTransport(c)
		require.NoError(t, db.Create(&proofc).Error)
	}
	add("early", start-1)
	add("start", start)
	add("end", start+900000)
	cmd := QualityCommand{GroupUID: p.GroupUID, Day: QualityDay(now), ExpectedVersion: 1, InitialWindow: true, Reason: "first"}
	simulate := func(key string) simulationView {
		a, e := ExecuteQualityCommand(ctx, 7, "simulate", "", key, cmd)
		ok(e)
		b, e := ExecuteQualityCommand(ctx, 7, "simulate", "", key, cmd)
		ok(e)
		require.Equal(t, a, b)
		var row QualitySimulation
		ok(common.Unmarshal(a, &row))
		ok(RunQualitySimulation(ctx, fence))
		raw, e := QualityAdminRead(db, "simulations", row.ID, "", "", nil)
		ok(e)
		s := raw.(simulationView)
		require.Equal(t, "completed", s.State)
		return s
	}
	s := simulate("initial")
	require.Equal(t, &QualityWindow{start, start + 900000}, s.Window)
	require.Equal(t, 1, s.Count)
	require.Equal(t, 1, s.VerifiedCount)
	require.Zero(t, s.ReviewCount)
	require.EqualValues(t, 10, s.ReplayQuota)
	page := &common.PageInfo{Page: 1, PageSize: 10}
	_, err := QualityAdminRead(db, "simulations", "", p.GroupUID, "", page)
	ok(err)
	require.Equal(t, s.Window, page.Items.([]simulationView)[0].Window)
	verify := QualityCommand{ExpectedVersion: s.Version, Reason: "review"}
	_, err = ExecuteQualityCommand(ctx, 7, "verify", s.ID, "old-ui", verify)
	require.Error(t, err)
	verify.InitialWindow = true
	// A missing or mismatched window must never fall back to full-day approval.
	var bounds QualityOperation
	ok(db.Take(&bounds, "action=? AND operation_key=?", windowAction, s.ID).Error)
	ok(db.Delete(&bounds).Error)
	_, err = ExecuteQualityCommand(ctx, 7, "verify", s.ID, "missing-window", verify)
	require.ErrorIs(t, err, ErrQualityCoverage)
	ok(db.Create(&bounds).Error)
	ok(db.Model(&bounds).Update("input", "another-group").Error)
	_, err = ExecuteQualityCommand(ctx, 7, "verify", s.ID, "wrong-group", verify)
	require.ErrorIs(t, err, ErrQualityCoverage)
	ok(db.Model(&bounds).Update("input", p.GroupUID).Error)
	add("outside", now-1)
	_, err = ExecuteQualityCommand(ctx, 7, "verify", s.ID, "check", verify)
	ok(err)
	enable := QualityCommand{Action: "enable", InitialWindow: true, SimulationID: s.ID, ExpectedVersion: 1, Reason: "verified"}
	add("late", start+500)
	_, err = ExecuteQualityCommand(ctx, 7, "groups", p.GroupUID, "late", enable)
	require.ErrorIs(t, err, ErrQualityConflict)
	s = simulate("fresh")
	require.Equal(t, 2, s.VerifiedCount)
	_, err = ExecuteQualityCommand(ctx, 7, "verify", s.ID, "check2", verify)
	ok(err)
	enable.SimulationID = s.ID
	_, err = ExecuteQualityCommand(ctx, 7, "groups", p.GroupUID, "active", enable)
	ok(err)
	active, err := lockQualityPolicy(db, 0, p.GroupUID)
	ok(err)
	require.Equal(t, "covered", active.Mode)
	require.GreaterOrEqual(t, active.EffectiveAtMS, now)
	cmd.ExpectedVersion = active.PolicyVersion
	_, err = ExecuteQualityCommand(ctx, 7, "simulate", "", "already-active", cmd)
	require.Error(t, err)
	due, err := qualityDue(cmd.Day, "01:00")
	ok(err)
	ok(RunQualitySettlement(ctx, fence, due))
	for _, v := range []any{&QualityCredit{}, &QualityEvent{}, &QualityNotification{}} {
		var n int64
		ok(db.Model(v).Count(&n).Error)
		require.Zero(t, n)
	}
	var user User
	ok(db.First(&user, 17).Error)
	require.EqualValues(t, 5000, user.Quota)
}
