package model

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func qualityDetectionFixture(t *testing.T, now int64) (*gorm.DB, *QualityPolicy) {
	t.Helper()
	t.Setenv("KKAI_QUALITY_PROBE_GAP_SECONDS", "420")
	t.Setenv("KKAI_QUALITY_PROBE_REVIEW_SECONDS", "900")
	db := qualityTestDB(t, "sqlite")
	require.NoError(t, db.Migrator().CreateTable(&Option{}, &Ability{}, &SystemTask{}, &SystemTaskLock{}))
	require.NoError(t, db.Create(&[]Option{{Key: "GroupRatio", Value: `{"default":1,"vip":1}`}, {Key: GroupCandyModelsOption, Value: `{"default":"gpt-5","vip":"gpt-5"}`}}).Error)
	require.NoError(t, db.Create(&Ability{Group: "default", Model: "gpt-5", Enabled: true, ChannelId: 1}).Error)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return EnsureQualityPoliciesTx(tx, 0, now) }))
	var p QualityPolicy
	require.NoError(t, db.Where("group_key=? AND version_slot=0", "default").Take(&p).Error)
	require.Equal(t, "off", p.Mode)
	return db, &p
}

func changeDetection(t *testing.T, db *gorm.DB, p *QualityPolicy, action string, now int64) *QualityPolicy {
	t.Helper()
	var out *QualityPolicy
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var err error
		out, err = ChangeQualityPolicyTx(tx, 0, p.GroupUID, action, p.PolicyVersion, 7, "test", now)
		return err
	}))
	return out
}

func applyDetection(t *testing.T, db *gorm.DB, p *QualityPolicy, status string, at int64) {
	t.Helper()
	probe := QualityProbe{GroupUID: p.GroupUID, GroupKey: p.GroupKey, Model: p.Model, TaskID: common.GetUUID(), TaskRowID: p.LastTaskRowID + 1, ProbeID: common.GetUUID(), Status: status, State: "completed", PolicyVersion: p.PolicyVersion, CheckedAtMS: at}
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		if err := p.apply(tx, &probe); err != nil {
			return err
		}
		return tx.Create(&probe).Error
	}))
}

func TestQualityDetectionClosingAndGuards(t *testing.T) {
	const base int64 = 1800000000000
	db, p := qualityDetectionFixture(t, base)
	applyDetection(t, db, p, "degraded", base+1000)
	require.Empty(t, p.EventID)
	p = changeDetection(t, db, p, "enable", base+2000)
	firstVersion := p.PolicyVersion
	applyDetection(t, db, p, "degraded", base+300000)
	first := p.EventID
	require.NotEmpty(t, first)
	p = changeDetection(t, db, p, "disable", base+420000)
	require.Equal(t, "closing", p.Mode)
	again := changeDetection(t, db, p, "disable", base+421000)
	require.Equal(t, p.PolicyVersion, again.PolicyVersion)
	require.ErrorIs(t, UpdateOption(GroupCandyModelsOption, "{}"), ErrQualityConflict)
	require.ErrorIs(t, UpdateOptionsBulk(map[string]string{"GroupRatio": `{"vip":1}`}), ErrQualityConflict)
	require.ErrorIs(t, UpdateOptionsBulk(map[string]string{"group_ratio_setting.group_ratio": `{"vip":1}`}), ErrQualityConflict)
	applyDetection(t, db, p, "suspected", base+600000)
	require.Equal(t, first, p.EventID)
	applyDetection(t, db, p, "passed", base+900000)
	require.Empty(t, p.EventID)
	require.Equal(t, "off", p.Mode)
	applyDetection(t, db, p, "degraded", base+1200000)
	var events []QualityEvent
	require.NoError(t, db.Find(&events).Error)
	require.Len(t, events, 1)
	e := events[0]
	assert.Equal(t, first, e.EventID)
	assert.Equal(t, firstVersion, e.PolicyVersion)
	assert.Equal(t, base+300000, e.StartAtMS)
	assert.Equal(t, base+900000, e.EndAtMS)
	assert.Equal(t, e.EndAtMS, e.ConfirmedUntilMS)
	var history []QualityPolicy
	require.NoError(t, db.Where("group_uid=? AND version_slot>0", p.GroupUID).Order("version_slot").Find(&history).Error)
	require.Len(t, history, 4)
	assert.Equal(t, "covered", history[1].Mode)
	assert.Equal(t, "closing", history[2].Mode)
	assert.Equal(t, "off", history[3].Mode)
	for i, targets := range []string{"{}", `{"default":"gpt-5"}`} {
		require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
			if err := reconcileQualityTx(tx, 0, base+1300000+int64(i), map[string]string{GroupCandyModelsOption: targets}); err != nil {
				return err
			}
			return tx.Model(&Option{}).Where(map[string]any{"key": GroupCandyModelsOption}).Update("value", targets).Error
		}))
	}
	restored, err := lockQualityPolicy(db, 0, p.GroupUID)
	require.NoError(t, err)
	assert.Equal(t, "gpt-5", restored.Model)
	assert.Equal(t, "off", restored.Mode)
	require.ErrorIs(t, EnsureQualityPoliciesTx(db, 1, base), ErrQualityInvalid)
}

func TestQualityDetectionIntervals(t *testing.T) {
	base := time.Date(2026, 12, 27, 23, 50, 0, 0, QualityZone).UnixMilli()
	db, p := qualityDetectionFixture(t, base)
	p = changeDetection(t, db, p, "enable", base+1)
	for i, status := range []string{"degraded", "suspected", "failed", "passed", "degraded"} {
		applyDetection(t, db, p, status, base+int64(i+1)*qualityIntervalMS)
	}
	var e QualityEvent
	require.NoError(t, db.Order("start_at_ms").First(&e).Error)
	assert.Equal(t, base+qualityIntervalMS, e.StartAtMS)
	assert.Equal(t, base+4*qualityIntervalMS, e.EndAtMS)
	var reviews []QualityReview
	require.NoError(t, db.Find(&reviews).Error)
	require.Empty(t, reviews)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return EnsureQualityPoliciesTx(tx, 0, base+7*qualityIntervalMS) }))
	p, err := lockQualityPolicy(db, 0, p.GroupUID)
	require.NoError(t, err)
	assert.Equal(t, "gap", p.EvidenceState)
	applyDetection(t, db, p, "degraded", base+7*qualityIntervalMS)
	applyDetection(t, db, p, "passed", base+8*qualityIntervalMS)
	require.NoError(t, db.Find(&reviews).Error)
	require.Len(t, reviews, 1)
	assert.Equal(t, "open", reviews[0].State)
	assert.Equal(t, base+6*qualityIntervalMS, reviews[0].StartAtMS)
	assert.Equal(t, base+7*qualityIntervalMS, reviews[0].EndAtMS)
	for _, sample := range []struct {
		at     int64
		review bool
	}{{6*qualityIntervalMS - 1, false}, {6 * qualityIntervalMS, true}, {7 * qualityIntervalMS, false}} {
		ev, _, review, _, err := qualityEvidence(db, QualityCharge{ChargeID: "test", GroupUID: p.GroupUID, GroupKey: p.GroupKey, SentAtMS: base + sample.at}, base+9*qualityIntervalMS)
		require.NoError(t, err)
		require.NotNil(t, ev)
		assert.Equal(t, sample.review, review)
	}
}

func TestQualityDetectionLeaseAndDuplicate(t *testing.T) {
	ctx := t.Context()
	now := time.Now().UnixMilli()
	db, p := qualityDetectionFixture(t, now-2000)
	p = changeDetection(t, db, p, "enable", now-1000)
	task := &SystemTask{TaskID: "round", Type: SystemTaskTypeGroupCandy, Status: SystemTaskStatusRunning, LockedBy: "runner"}
	require.NoError(t, db.Create(task).Error)
	lease := SystemTaskLock{Type: task.Type, TaskID: task.TaskID, LockedBy: task.LockedBy, LockedUntil: now/1000 + 60}
	require.NoError(t, db.Create(&lease).Error)
	a, err := BeginQualityProbe(ctx, task, "runner", "default", "gpt-5")
	require.NoError(t, err)
	_, err = BeginQualityProbe(ctx, task, "runner", "default", "gpt-5")
	require.ErrorIs(t, err, ErrQualityConflict)
	require.ErrorIs(t, db.Transaction(func(tx *gorm.DB) error {
		_, err := ChangeQualityPolicyTx(tx, 0, p.GroupUID, "disable", p.PolicyVersion, 7, "test", now)
		return err
	}), ErrQualityConflict)
	b, err := BeginQualityProbe(ctx, task, "runner", "vip", "gpt-5")
	require.NoError(t, err)
	a.Status, a.Answer, a.CheckedAtMS = "degraded", "29", time.Now().UnixMilli()
	require.NoError(t, FinishQualityProbe(ctx, *a))
	require.NoError(t, FinishQualityProbe(ctx, *a))
	replay, err := BeginQualityProbe(ctx, task, "runner", "default", "gpt-5")
	require.NoError(t, err)
	assert.Equal(t, "completed", replay.State)
	assert.NotEmpty(t, replay.EventID)
	require.NoError(t, db.Delete(&lease).Error)
	b.Status, b.Answer, b.CheckedAtMS = "passed", "21", time.Now().UnixMilli()
	require.ErrorIs(t, FinishQualityProbe(ctx, *b), ErrSystemTaskLockLost)
	require.NoError(t, db.Delete(task).Error)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return EnsureQualityPoliciesTx(tx, 0, now+30000) }))
	var lost QualityProbe
	require.NoError(t, db.Where("probe_id=?", b.ProbeID).Take(&lost).Error)
	assert.Equal(t, "lost", lost.State)
	var policies []QualityPolicy
	require.NoError(t, db.Where("version_slot=0").Find(&policies).Error)
	rows, err := QualityProbeHistory(policies, now+30000, 60)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "degraded", rows[0].Status)
	assert.Empty(t, rows[0].Runner)
	a.Status, a.Answer = "passed", "21"
	require.ErrorIs(t, FinishQualityProbe(ctx, *a), ErrQualityConflict)
	var review QualityReview
	require.NoError(t, db.Take(&review).Error)
	require.Equal(t, "probe_conflict", review.Reason)
}

func TestQualityDetectionConflictAndReview(t *testing.T) {
	const base int64 = 1800000000000
	db, p := qualityDetectionFixture(t, base)
	p = changeDetection(t, db, p, "enable", base+1)
	stale := *p
	applyDetection(t, db, p, "degraded", base+qualityIntervalMS)
	require.ErrorIs(t, stale.save(db), ErrQualityConflict)
	for i := 2; i <= 4; i++ {
		applyDetection(t, db, p, "failed", base+qualityIntervalMS*int64(i))
	}
	require.Equal(t, "review", p.EvidenceState)
	require.NotEmpty(t, p.EventID)
	applyDetection(t, db, p, "passed", base+qualityIntervalMS*5)
	require.Equal(t, "ok", p.EvidenceState)
	var r QualityReview
	require.NoError(t, db.Take(&r).Error)
	assert.Equal(t, base+qualityIntervalMS*2, r.StartAtMS)
	assert.Equal(t, base+qualityIntervalMS*5, r.EndAtMS)
	err := db.Transaction(func(tx *gorm.DB) error {
		return p.quarantine(tx, &QualityProbe{CheckedAtMS: base + 3*qualityIntervalMS}, "probe_order")
	})
	require.NoError(t, err)
	var order QualityReview
	require.NoError(t, db.Where("reason=?", "probe_order").Take(&order).Error)
	assert.Equal(t, base+qualityIntervalMS, order.StartAtMS)
	assert.Equal(t, base+qualityIntervalMS*5, order.EndAtMS)
}

func TestQualityDetectionMergedOptionsAndExternalRemoval(t *testing.T) {
	const base int64 = 1800000000000
	db, p := qualityDetectionFixture(t, base)
	p = changeDetection(t, db, p, "enable", base+1)
	for _, targets := range []string{"null", `{"default":"gpt-5","vip":"gpt-4"}`, `{"default":"gpt-5","auto":"gpt-5"}`} {
		require.ErrorIs(t, UpdateOption(GroupCandyModelsOption, targets), ErrQualityInvalid)
	}
	require.NoError(t, db.Create(&Ability{Group: "gold", Model: "gpt-5", ChannelId: 1}).Error)
	changes := map[string]string{"GroupRatio": `{"default":1,"gold":1}`, GroupCandyModelsOption: `{"default":"gpt-5","gold":"gpt-5"}`, "AutoGroupProfiles": ""}
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return reconcileQualityTx(tx, 0, base+2, changes) }))
	var gold QualityPolicy
	require.NoError(t, db.Where("group_key=? AND version_slot=0", "gold").Take(&gold).Error)
	assert.NotEqual(t, p.GroupUID, gold.GroupUID)
	applyDetection(t, db, p, "degraded", base+300000)
	require.NoError(t, db.Model(&Option{}).Where(map[string]any{"key": GroupCandyModelsOption}).Update("value", "{}").Error)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return EnsureQualityPoliciesTx(tx, 0, base+301000) }))
	current, err := lockQualityPolicy(db, 0, p.GroupUID)
	require.NoError(t, err)
	assert.Equal(t, p.EventID, current.EventID)
	assert.Equal(t, "covered", current.Mode)
	assert.Equal(t, "review", current.EvidenceState)
}

func TestQualityDetectionLeaderSweep(t *testing.T) {
	const base int64 = 1800000000000
	db, p := qualityDetectionFixture(t, base)
	require.NoError(t, db.Migrator().CreateTable(&KKAIJobLease{}))
	require.NoError(t, db.Create(&KKAIJobLease{LeaseName: "test", Holder: "owner", Fence: 2, LeaseUntil: time.Now().Unix() + 60}).Error)
	fence := MembershipRecoveryLeaderFence{Name: "test", Holder: "owner", Fence: 1}
	p = changeDetection(t, db, p, "enable", base+1)
	require.ErrorIs(t, RefreshQualityPolicies(t.Context(), fence, base+600000), ErrMembershipRecoveryFenceLost)
	var count int64
	require.NoError(t, db.Model(&QualityReview{}).Count(&count).Error)
	require.Zero(t, count)
	fence.Fence = 2
	for _, offset := range []int64{600000, 615000, 1000000} {
		require.NoError(t, RefreshQualityPolicies(t.Context(), fence, base+offset))
	}
	current, err := lockQualityPolicy(db, 0, p.GroupUID)
	require.NoError(t, err)
	assert.Equal(t, "review", current.EvidenceState)
	assert.Equal(t, base+300001, current.GapStartMS)
	require.NoError(t, db.Model(&QualityReview{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
}
