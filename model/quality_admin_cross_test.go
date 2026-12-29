package model

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func qualitySimulationFixture(t *testing.T, base, sent int64) (*gorm.DB, *QualityPolicy, QualitySimulation) {
	t.Helper()
	db, p := qualityDetectionFixture(t, base-60000)
	t.Setenv("WALLET_REFUND_TRACKING_ENABLED", "false")
	require.NoError(t, db.Migrator().CreateTable(&User{}, &MembershipBillingRecord{}))
	require.NoError(t, db.Create(&User{Id: 17, Username: "q", Quota: 1000}).Error)
	applyDetection(t, db, p, "degraded", base)
	o := QualityOrigin{UserID: 17, GroupKey: "default", Model: "gpt-5", BusinessKey: "relay:test", RequestID: "test"}
	c, _, err := StartQualityReservation(o, "wallet", 40)
	require.NoError(t, err)
	require.NotNil(t, c)
	attempt, err := BeginQualityAttempt(o, "wallet", 0)
	require.NoError(t, err)
	attempt.UpdatedAtMS = sent - 1
	require.NoError(t, FinishQualityAttempt(attempt, sent, false))
	_, err = ChangeQualityReservation(c.ChargeID, 30, "settle", true)
	require.NoError(t, err)
	return db, p, QualitySimulation{Day: QualityDay(sent), PolicyVersion: p.PolicyVersion, GroupUID: p.GroupUID, ProjectedAtMS: sent + 86400000}
}

func TestQualityCrossSimulationGaps(t *testing.T) {
	for _, tt := range []struct {
		name           string
		hour, minute   int
		sent, recovery int64
		failures       []int64
		gap            string
		review         bool
	}{
		{"retrospective", 10, 5, 330, 600, nil, "420", true},
		{"configured", 10, 5, 310, 350, nil, "320", true},
		{"cross_day", 23, 54, 310, 600, nil, "420", true},
		{"repeated_failures", 10, 5, 330, 900, []int64{300, 600}, "420", true},
		{"one_failure", 10, 5, 460, 600, []int64{300}, "420", false},
		{"before_gap", 10, 5, 299, 600, nil, "420", false},
		{"at_gap", 10, 5, 300, 600, nil, "420", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			base := time.Date(2025, 12, 26, tt.hour, tt.minute, 0, 0, QualityZone).UnixMilli()
			db, p, sim := qualitySimulationFixture(t, base, base+tt.sent*1000)
			t.Setenv("KKAI_QUALITY_PROBE_GAP_SECONDS", tt.gap)
			for _, seconds := range tt.failures {
				applyDetection(t, db, p, "failed", base+seconds*1000)
			}
			applyDetection(t, db, p, "passed", base+tt.recovery*1000)
			require.NoError(t, simulateQuality(db, &sim, *p))
			if tt.review {
				require.Positive(t, sim.ReviewCount)
				require.Zero(t, sim.PendingQuota)
			} else {
				require.Zero(t, sim.ReviewCount)
				require.EqualValues(t, 30, sim.PendingQuota)
			}
		})
	}
}

func TestQualityCrossSimulationReverify(t *testing.T) {
	base := time.Date(2025, 12, 26, 10, 5, 0, 0, QualityZone).UnixMilli()
	db, p, sim := qualitySimulationFixture(t, base, base+10000)
	applyDetection(t, db, p, "passed", base+300000)
	require.NoError(t, simulateQuality(db, &sim, *p))
	require.NoError(t, qualityVerifyTx(db, &sim, *p))
	t.Run("threshold", func(t *testing.T) {
		t.Setenv("KKAI_QUALITY_PROBE_GAP_SECONDS", "350")
		old := sim
		require.ErrorIs(t, qualityVerifyTx(db, &old, *p), ErrQualityConflict)
	})
	t.Run("failure_threshold", func(t *testing.T) {
		t.Setenv("KKAI_QUALITY_PROBE_REVIEW_SECONDS", "1200")
		old := sim
		require.ErrorIs(t, qualityVerifyTx(db, &old, *p), ErrQualityConflict)
	})
	t.Run("clock", func(t *testing.T) {
		require.NoError(t, db.Model(&QualitySettings{}).Where("tenant_id=0").UpdateColumn("settlement_time", "02:30").Error)
		old := sim
		require.ErrorIs(t, qualityVerifyTx(db, &old, *p), ErrQualityConflict)
	})
}

func TestQualityCrossPromotionAndModel(t *testing.T) {
	base := time.Now().UnixMilli() - 60000
	db, p := qualityDetectionFixture(t, base)
	require.NoError(t, db.Model(&QualitySettings{}).Where("tenant_id=0").UpdateColumn("promotion_enabled", true).Error)
	t.Run("uncovered_probe", func(t *testing.T) {
		t.Setenv("KKAI_QUALITY_MODEL_ALIASES", `{"gpt-5":false}`)
		err := db.Transaction(func(tx *gorm.DB) error {
			_, err := ChangeQualityPolicyTx(tx, 0, p.GroupUID, "enable", p.PolicyVersion, 7, "test", base+1)
			require.ErrorIs(t, err, ErrQualityCoverage)
			return err
		})
		require.ErrorIs(t, err, ErrQualityCoverage)
	})
	p = changeDetection(t, db, p, "enable", base+1)
	applyDetection(t, db, p, "failed", base+1000)
	require.False(t, QualityPromotion(db))
	applyDetection(t, db, p, "passed", base+2000)
	require.True(t, QualityPromotion(db))
	groups, err := QualityGroups(context.Background())
	require.NoError(t, err)
	require.NotEmpty(t, groups)
	require.Equal(t, p.GroupUID, groups[0].GroupUID)
	require.Empty(t, groups[0].BlockedReason)
	t.Run("alias_removed", func(t *testing.T) {
		t.Setenv("KKAI_QUALITY_MODEL_ALIASES", `{"gpt-5":false}`)
		require.False(t, QualityPromotion(db))
	})
	require.NoError(t, db.Model(&Ability{}).Where("channel_id=1").UpdateColumn("enabled", false).Error)
	t.Run("no_channel", func(t *testing.T) { require.False(t, QualityPromotion(db)) })
	t.Run("admin_blocked", func(t *testing.T) {
		groups, err := QualityGroups(context.Background())
		require.NoError(t, err)
		require.Len(t, groups, 2)
		require.Equal(t, p.GroupUID, groups[0].GroupUID)
		require.Equal(t, "MISSING_CHARGE_COVERAGE", groups[0].BlockedReason)
	})
}

func TestQualityOpenEventPaysBeforeFirstMissingRound(t *testing.T) {
	base := time.Date(2026, 12, 26, 23, 50, 0, 0, QualityZone).UnixMilli()
	db, p := qualityDetectionFixture(t, base-60000)
	p = changeDetection(t, db, p, "enable", base-1)
	applyDetection(t, db, p, "degraded", base)
	now := base + 4200000
	check := func() {
		policy, err := lockQualityPolicy(db, 0, p.GroupUID)
		require.NoError(t, err)
		for _, offset := range []int64{0, qualityIntervalMS - 1, qualityIntervalMS, qualityIntervalMS + 1} {
			c := QualityCharge{ChargeID: "q", GroupKey: p.GroupKey, GroupUID: p.GroupUID, SentAtMS: base + offset}
			event, _, review, _, err := policy.qualityEvidence(db, c, now)
			require.NoError(t, err)
			require.NotNil(t, event)
			require.Equal(t, offset >= qualityIntervalMS, review, "offset %d", offset)
		}
	}
	check()
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return EnsureQualityPoliciesTx(tx, 0, now) }))
	check()
}
