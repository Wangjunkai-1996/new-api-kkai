package model

import (
	"math"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestQualityLedgerLargeTokenCounters(t *testing.T) {
	if strconv.IntSize < 64 {
		t.Skip("BIGINT token counters require 64-bit Go")
	}
	large := int64(math.MaxInt32) + 500
	for _, unlimited := range []bool{true, false} {
		t.Run("unlimited="+strconv.FormatBool(unlimited), func(t *testing.T) {
			db, o := ledgerFixture(t)
			t.Setenv("WALLET_REFUND_TRACKING_ENABLED", "true")
			require.NoError(t, db.AutoMigrate(WalletRefundSchemaModels()...))
			remain := large
			if unlimited {
				remain = -large
			}
			require.NoError(t, db.Model(&Token{}).Where("id = ?", 5).Updates(map[string]any{"used_quota": large, "remain_quota": remain, "unlimited_quota": unlimited}).Error)
			c, _, err := StartQualityReservation(o, "wallet", 0)
			require.NoError(t, err)
			a, err := BeginQualityAttempt(o, "wallet", 0)
			require.NoError(t, err)
			a.UpdatedAtMS = 1000 - 1
			require.NoError(t, FinishQualityAttempt(a, 1000, false))
			for range 2 {
				c, err = SettleQualityReservation(c.ChargeID, 30, o)
				require.NoError(t, err)
				require.Equal(t, "settled", c.State)
				ledgerAmounts(t, db, 70, int(remain-30), int(large+30))
			}
			ledgerItem(t, db, c)
			for range 2 {
				_, err = ledgerRefund(t, db, c)
				require.NoError(t, err)
				ledgerAmounts(t, db, 100, int(remain), int(large))
			}
		})
	}
}

func TestQualityLedgerTokenCounterOverflowRollsBack(t *testing.T) {
	for _, counters := range []struct{ remain, used int }{{0, math.MaxInt}, {math.MinInt, 0}} {
		db, o := ledgerFixture(t)
		require.NoError(t, db.Model(&Token{}).Where("id = ?", 5).Updates(map[string]any{"remain_quota": counters.remain, "used_quota": counters.used, "unlimited_quota": true}).Error)
		_, _, err := StartQualityReservation(o, "wallet", 1)
		require.ErrorIs(t, err, ErrQualityReview)
		ledgerAmounts(t, db, 100, counters.remain, counters.used)
	}
}

func TestQualityLedgerLargeReservationRelease(t *testing.T) {
	if strconv.IntSize < 64 {
		t.Skip("BIGINT token counters require 64-bit Go")
	}
	db, o := ledgerFixture(t)
	large := int64(math.MaxInt32) + 1000
	require.NoError(t, db.Model(&Token{}).Where("id = ?", 5).Updates(map[string]any{"used_quota": large, "remain_quota": large}).Error)
	_, _, err := StartQualityReservation(o, "wallet", int64(math.MaxInt32)+1)
	require.ErrorIs(t, err, ErrQualityReview)
	c, _, err := StartQualityReservation(o, "wallet", 40)
	require.NoError(t, err)
	ledgerAmounts(t, db, 60, int(large-40), int(large+40))
	c, err = ChangeQualityReservation(c.ChargeID, 0, "release", false)
	require.NoError(t, err)
	require.Empty(t, c.KeyReviewReason)
	ledgerAmounts(t, db, 100, int(large), int(large))
	_, ok := qualityTokenBudget(&Token{UsedQuota: math.MaxInt, RemainQuota: 1})
	require.False(t, ok)
}
