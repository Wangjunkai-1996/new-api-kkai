package model

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestQualityFundingKeyChangedBeforeRelease(t *testing.T) {
	for _, tc := range []struct {
		name            string
		remaining, used int
	}{{"new_limit", 500, 40}, {"new_period", 500, 0}} {
		t.Run(tc.name, func(t *testing.T) {
			db, o := ledgerFixture(t)
			c, _, err := StartQualityReservation(o, "wallet", 40)
			require.NoError(t, err)
			require.NoError(t, db.Model(&Token{}).Where("id=?", o.TokenID).Updates(map[string]any{"remain_quota": tc.remaining, "used_quota": tc.used}).Error)
			result, err := ChangeQualityReservation(c.ChargeID, 0, "release", false)
			require.NoError(t, err)
			require.Equal(t, "limit_changed", result.KeyReviewReason)
			ledgerAmounts(t, db, 100, tc.remaining, tc.used)
		})
	}
}

func TestQualityFundingKeyResetBeforePartialSettlement(t *testing.T) {
	db, o := ledgerFixture(t)
	c, _, err := StartQualityReservation(o, "wallet", 40)
	require.NoError(t, err)
	a, err := BeginQualityAttempt(o, "wallet", 0)
	require.NoError(t, err)
	a.UpdatedAtMS = 1000 - 1
	require.NoError(t, FinishQualityAttempt(a, 1000, false))
	// The replacement period retained the same total budget but no
	// longer includes the entire original 40-unit hold.
	require.NoError(t, db.Model(&Token{}).Where("id=?", o.TokenID).Updates(map[string]any{"remain_quota": 70, "used_quota": 30}).Error)
	c, err = SettleQualityReservation(c.ChargeID, 25, o)
	require.NoError(t, err)
	require.Equal(t, "limit_changed", c.KeyReviewReason)
	ledgerAmounts(t, db, 75, 70, 30)
	ledgerItem(t, db, c)
	for range 2 {
		restored, err := ledgerRefund(t, db, c)
		require.NoError(t, err)
		require.Zero(t, restored)
		ledgerAmounts(t, db, 100, 70, 30)
	}
}

func TestQualityFundingRealtimeClosingDifference(t *testing.T) {
	for _, tc := range []struct {
		name         string
		total, delta int64
	}{{"complete", 27, 0}, {"unposted_tail", 31, 4}} {
		t.Run(tc.name, func(t *testing.T) {
			db, o := ledgerFixture(t)
			o.Realtime = true
			session, _, err := StartQualityReservation(o, "wallet", 10)
			require.NoError(t, err)
			a, err := BeginQualityAttempt(o, "wallet", 0)
			require.NoError(t, err)
			require.NoError(t, ChargeQualityTurn(a, "one", 7000, 12))
			require.NoError(t, ChargeQualityTurn(a, "two", 9000, 15))
			require.NoError(t, FinishQualityAttempt(a, 7000, true))
			for range 2 {
				closing, err := SettleQualityReservation(session.ChargeID, tc.total, o)
				require.NoError(t, err)
				require.Equal(t, tc.delta, closing.ChargedQuota)
				require.ErrorIs(t, ChargeQualityTurn(a, "late", 10000, 5), ErrQualityReview)
				ledgerAmounts(t, db, 100-tc.total, int(100-tc.total), int(tc.total))
			}
		})
	}
}

func TestQualityFundingReceiptInsertFailure(t *testing.T) {
	db, o := ledgerFixture(t)
	c, _, err := StartQualityReservation(o, "wallet", 40)
	require.NoError(t, err)
	a, err := BeginQualityAttempt(o, "wallet", 0)
	require.NoError(t, err)
	a.UpdatedAtMS = 1000 - 1
	require.NoError(t, FinishQualityAttempt(a, 1000, false))
	fail := errors.New("injected receipt write failure")
	const hook = "quality:fail-final-receipt"
	require.NoError(t, db.Callback().Create().Before("gorm:create").Register(hook, func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*QualityBillingReceipt); ok {
			tx.AddError(fail)
		}
	}))
	_, err = SettleQualityReservation(c.ChargeID, 70, o)
	require.ErrorIs(t, err, fail)
	ledgerAmounts(t, db, 60, 60, 40)
	stored, err := FindQualityAttempt(o)
	require.NoError(t, err)
	require.Equal(t, "awaiting_charge", stored.State)
	require.Zero(t, stored.ChargedQuota)
	require.NoError(t, db.Callback().Create().Remove(hook))
	for range 2 {
		_, err = SettleQualityReservation(c.ChargeID, 70, o)
		require.NoError(t, err)
		ledgerAmounts(t, db, 30, 30, 70)
	}
}

func TestQualityFundingAmbiguityCannotBeOverwritten(t *testing.T) {
	db, o := ledgerFixture(t)
	c, _, err := StartQualityReservation(o, "wallet", 10)
	require.NoError(t, err)
	a, err := BeginQualityAttempt(o, "wallet", 0)
	require.NoError(t, err)
	require.NoError(t, FinishQualityAttempt(a, 1000, true))
	require.NoError(t, FinishQualityAttempt(a, 1000, true))
	require.ErrorIs(t, FinishQualityAttempt(a, 2000, false), ErrQualityReview)
	settled, err := SettleQualityReservation(c.ChargeID, 10, o)
	require.NoError(t, err)
	require.Equal(t, "review", settled.State)
	ledgerAmounts(t, db, 90, 90, 10)
}

func TestQualityFundingDisabledBypassesStorage(t *testing.T) {
	db, o := ledgerFixture(t)
	t.Setenv("KKAI_QUALITY_ENABLED", "0")
	require.NoError(t, InitQuality(db))
	require.NoError(t, db.Migrator().DropTable(&QualityCharge{}, &QualityPolicy{}))
	c, _, err := StartQualityReservation(o, "wallet", 40)
	require.NoError(t, err)
	require.Nil(t, c)
	a, err := BeginQualityAttempt(o, "wallet", 0)
	require.NoError(t, err)
	require.Nil(t, a)
	ledgerAmounts(t, db, 100, 100, 0)
}

// A successful upstream response can outlive a rolled-back debit. Operators
// need one durable review even when no group has been activated yet.
func TestQualityLedgerFailedSettlementReview(t *testing.T) {
	for _, group := range []string{"g1", "unconfigured"} {
		t.Run(group, func(t *testing.T) {
			db, o := ledgerFixture(t)
			o.CrossGroup = true
			o.GroupKey = group
			c, _, err := StartQualityReservation(o, "wallet", 0)
			require.NoError(t, err)
			a, err := BeginQualityAttempt(o, "wallet", 0)
			require.NoError(t, err)
			a.UpdatedAtMS = 1000 - 1
			require.NoError(t, FinishQualityAttempt(a, 1000, false))
			other := o
			other.UserID++
			_, err = SettleQualityReservation(c.ChargeID, 5, other)
			require.ErrorIs(t, err, ErrQualityReview)
			var count int64
			require.NoError(t, db.Model(&QualityReview{}).Count(&count).Error)
			require.Zero(t, count)

			fail := errors.New("injected debit failure")
			const hook = "quality:fail-wallet-receipt"
			require.NoError(t, db.Callback().Create().Before("gorm:create").Register(hook, func(tx *gorm.DB) {
				if _, ok := tx.Statement.Dest.(*QualityBillingReceipt); ok {
					tx.AddError(fail)
				}
			}))
			for range 2 {
				_, err = SettleQualityReservation(c.ChargeID, 5, o)
				require.ErrorIs(t, err, fail)
			}
			ledgerAmounts(t, db, 100, 100, 0)
			var reviews []QualityReview
			require.NoError(t, db.Find(&reviews).Error)
			require.Len(t, reviews, 1)
			r := reviews[0]
			require.Equal(t, c.ChargeID, r.ChargeID)
			require.Equal(t, a.GroupUID, r.GroupUID)
			require.EqualValues(t, 1000, r.StartAtMS)
			require.Equal(t, "open", r.State)
			require.Equal(t, "debit_settlement_failed", r.Reason)
			require.NoError(t, db.Callback().Create().Remove(hook))
			_, err = SettleQualityReservation(c.ChargeID, 5, o)
			require.NoError(t, err)
			ledgerAmounts(t, db, 95, 95, 5)
			// A rejected replay after a real settlement is not an unpaid debit.
			require.NoError(t, db.Model(&QualityReview{}).Where("id=?", r.ID).UpdateColumn("state", "recheck").Error)
			_, err = SettleQualityReservation(c.ChargeID, 6, o)
			require.ErrorIs(t, err, ErrQualityReview)
			require.NoError(t, db.Model(&QualityReview{}).Where("state=?", "open").Count(&count).Error)
			require.Zero(t, count)
			ledgerAmounts(t, db, 95, 95, 5)
		})
	}
}
