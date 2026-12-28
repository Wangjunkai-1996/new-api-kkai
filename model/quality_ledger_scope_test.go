package model

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestQualityFundingPromotionScope(t *testing.T) {
	base := time.Now().UnixMilli() - 60_000
	db, p := qualityDetectionFixture(t, base)
	require.NoError(t, db.Model(&QualitySettings{}).Where("tenant_id=0").UpdateColumn("promotion_enabled", true).Error)
	require.NoError(t, db.Create(&Ability{Group: p.GroupKey, ChannelId: 2, Model: "non-gpt-realtime", Enabled: true}).Error)
	p = changeDetection(t, db, p, "enable", base+1)
	applyDetection(t, db, p, "passed", base+2)
	allowed := func(t *testing.T, good bool) {
		t.Helper()
		require.Equal(t, good, QualityPromotion(db))
		groups, err := QualityGroups(context.Background())
		require.NoError(t, err)
		require.Equal(t, p.GroupKey, groups[0].GroupKey)
		require.Equal(t, good, groups[0].BlockedReason == "")
		require.Equal(t, []string{"gpt-5"}, groups[0].CoveredModels)
	}
	t.Run("unrelated_realtime", func(t *testing.T) { allowed(t, true) })
	require.NoError(t, db.Create(&Ability{Group: p.GroupKey, ChannelId: 3, Model: "gpt-realtime", Enabled: true}).Error)
	t.Run("new_uncovered_gpt", func(t *testing.T) { allowed(t, false) })
	t.Run("explicit_non_gpt_alias", func(t *testing.T) {
		t.Setenv("KKAI_QUALITY_MODEL_ALIASES", `{"gpt-realtime":false}`)
		allowed(t, true)
	})
	p = changeDetection(t, db, p, "disable", base+3)
	require.ErrorIs(t, db.Transaction(func(tx *gorm.DB) error {
		_, err := ChangeQualityPolicyTx(tx, 0, p.GroupUID, "enable", p.PolicyVersion, 7, "fixture", base+4)
		return err
	}), ErrQualityCoverage)
}
