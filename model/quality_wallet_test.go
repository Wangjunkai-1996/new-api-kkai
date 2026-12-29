package model

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestQualityWalletTwoDebtsWithInterveningCredit(t *testing.T) {
	for _, tc := range []struct {
		name       string
		topUp      bool
		bFirst     bool
		afterFirst int64
		principal  int64
	}{
		{"gift_a_first", false, false, 90, 100},
		{"gift_b_first", false, true, 10, 0},
		{"topup_b_first", true, true, 10, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			start := time.Now().Add(-time.Hour).UnixMilli()
			db, _, _ := qualityRecoveryFixture(t, start, true)
			require.NoError(t, db.Model(&WalletRefundFundingLot{}).Where("source_key='fund'").UpdateColumn("top_up_id", 101).Error)
			a := qualityRecoveryDebit(t, "a", start+1, 110)
			require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
				if tc.topUp {
					if err := increaseUserQuotaWithDB(tx, 17, 20); err != nil {
						return err
					}
					return walletRefundCaptureCreditTx(tx, 17, WalletRefundFundingLot{TopUpID: 102, SourceKind: "topup", SourceKey: "later", TotalQuota: 20}, -10)
				}
				return creditWalletGiftTx(tx, 17, 20, "gift", "later")
			}))
			b := qualityRecoveryDebit(t, "b", start+2, 30)
			if tc.bFirst {
				a, b = b, a
			}
			var user User
			require.NoError(t, db.First(&user, 17).Error)
			require.EqualValues(t, -20, user.Quota)
			for i, c := range []*QualityCharge{a, b} {
				ledgerItem(t, db, c)
				for range 2 {
					_, err := ledgerRefund(t, db, c)
					require.NoError(t, err)
				}
				assert.Equal(t, c.ChargedQuota, c.RefundedQuota)
				require.NoError(t, db.First(&user, 17).Error)
				var fund WalletRefundFundingLot
				require.NoError(t, db.Where("source_key='fund'").Take(&fund).Error)
				pending, err := walletRefundBillingInFlightTx(db, 17)
				require.NoError(t, err)
				if i == 0 {
					assert.Equal(t, tc.afterFirst, user.Quota)
					assert.Equal(t, tc.principal, fund.AvailableQuota)
					assert.True(t, pending)
				} else {
					assert.EqualValues(t, 120, user.Quota)
					assert.EqualValues(t, 100, fund.AvailableQuota)
					assert.False(t, pending)
				}
			}
			var later WalletRefundFundingLot
			require.NoError(t, db.Where("source_key='later'").Take(&later).Error)
			assert.EqualValues(t, 20, later.AvailableQuota)
			assert.Equal(t, tc.topUp, later.TopUpID > 0)
			var credits []QualityCredit
			require.NoError(t, db.Find(&credits).Error)
			require.Len(t, credits, 4)
			var debt int64
			for _, cr := range credits {
				if cr.AllocationKey == "debt" {
					debt += cr.Quota
				}
			}
			assert.EqualValues(t, 30, debt)
			if tc.topUp {
				// A maintenance node still reads the applied funding receipts.
				t.Setenv("KKAI_QUALITY_ENABLED", "0")
				require.NoError(t, InitQuality(db))
				require.False(t, QualityReady())
				pending, err := walletRefundBillingInFlightTx(db, 17)
				require.NoError(t, err)
				assert.False(t, pending)
			}
		})
	}
}

func TestQualityWalletCumulativeOverrunAndReleasedReservation(t *testing.T) {
	start := time.Now().Add(-time.Hour).UnixMilli()
	db, _, _ := qualityRecoveryFixture(t, start, true)
	_, err := SetWalletRefundUsage(17, "other", 20, "reserve")
	require.NoError(t, err)
	o := QualityOrigin{UserID: 17, GroupKey: "default", Model: "gpt-5", BusinessKey: "relay:grow", RequestID: "grow"}
	c, _, err := StartQualityReservation(o, "wallet", 0)
	require.NoError(t, err)
	a, err := BeginQualityAttempt(o, "wallet", 0)
	require.NoError(t, err)
	a.UpdatedAtMS = start
	require.NoError(t, FinishQualityAttempt(a, start+1, false))
	for _, target := range []int64{95, 120} {
		_, err = ChangeQualityReservation(c.ChargeID, target, "reserve", true)
		require.NoError(t, err)
	}
	c, err = SettleQualityReservation(c.ChargeID, 105, o)
	require.NoError(t, err)
	_, err = SetWalletRefundUsage(17, "other", 0, "release")
	require.NoError(t, err)
	ledgerItem(t, db, c)
	_, err = ledgerRefund(t, db, c)
	require.NoError(t, err)
	var debt QualityCredit
	require.NoError(t, db.Where("charge_id=? AND allocation_key='debt'", c.ChargeID).Take(&debt).Error)
	assert.EqualValues(t, 25, debt.Quota)
	var user User
	require.NoError(t, db.First(&user, 17).Error)
	assert.EqualValues(t, 100, user.Quota)
}

func TestQualityWalletUnverifiedDebtStaysInReview(t *testing.T) {
	for _, tc := range []string{"unknown_net_zero", "missing_overrun", "unready_account", "mismatched_funding"} {
		t.Run(tc, func(t *testing.T) {
			start := time.Now().Add(-time.Hour).UnixMilli()
			db, _, _ := qualityRecoveryFixture(t, start, true)
			c := qualityRecoveryDebit(t, "a", start+1, 110)
			switch tc {
			case "unknown_net_zero":
				for _, n := range []int64{-5, -10} {
					require.NoError(t, db.Model(&User{}).Where("id=17").UpdateColumn("quota", n).Error)
				}
			case "missing_overrun":
				require.NoError(t, db.Where("reference=?", c.WalletUsageID).Delete(&WalletRefundFundingChange{}).Error)
			case "unready_account":
				require.NoError(t, db.Model(&WalletRefundFundingAccount{}).Where("user_id=17").UpdateColumn("ready", false).Error)
			case "mismatched_funding":
				require.NoError(t, db.Create(&WalletRefundFundingLot{UserID: 17, SourceKey: "orphan", SourceKind: "gift", TotalQuota: 10, AvailableQuota: 10}).Error)
			}
			ledgerItem(t, db, c)
			_, err := ledgerRefund(t, db, c)
			require.ErrorIs(t, err, ErrQualityReview)
			var user User
			require.NoError(t, db.First(&user, 17).Error)
			assert.EqualValues(t, -10, user.Quota)
			var n int64
			require.NoError(t, db.Model(&QualityCredit{}).Count(&n).Error)
			assert.Zero(t, n)
		})
	}
}

func TestQualityWalletWaitsForFundingHold(t *testing.T) {
	for _, state := range []string{"released", "cleared", "reward", "external"} {
		t.Run(state, func(t *testing.T) {
			start := time.Now().Add(-time.Hour).UnixMilli()
			db, _, _ := qualityRecoveryFixture(t, start, true)
			require.NoError(t, db.Model(&WalletRefundFundingLot{}).Where("source_key='fund'").UpdateColumn("top_up_id", 101).Error)
			c := qualityRecoveryDebit(t, "a", start+1, 30)
			ledgerItem(t, db, c)
			var lot WalletRefundFundingLot
			require.NoError(t, db.Take(&lot).Error)
			if state == "external" {
				require.NoError(t, db.Create(&WalletRefundEvidence{UserID: 17, TopUpID: 101, ExternalKey: "refund", EventKey: "pending", Kind: "in_flight", AmountMinor: 70}).Error)
			} else {
				require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
					return HoldWalletRefundFundsTx(tx, 17, "case", lot.ID, 70)
				}))
			}
			_, err := ledgerRefund(t, db, c)
			require.ErrorIs(t, err, ErrQualityWalletFrozen)
			require.NotErrorIs(t, err, ErrQualityReview)
			require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
				switch state {
				case "external":
					return tx.Create(&WalletRefundEvidence{UserID: 17, TopUpID: 101, ExternalKey: "refund", EventKey: "failed", Kind: "failed"}).Error
				case "reward":
					return FinishWalletRefundRewardFundsTx(tx, 17, "case", true)
				default:
					return FinishWalletRefundFundsTx(tx, 17, "case", state == "cleared")
				}
			}))
			_, err = ledgerRefund(t, db, c)
			require.NoError(t, err)
			require.NoError(t, db.Take(&lot).Error)
			var user User
			require.NoError(t, db.First(&user, 17).Error)
			assert.Equal(t, lot.AvailableQuota, user.Quota)
			assert.Zero(t, lot.FrozenQuota)
			switch state {
			case "reward":
				assert.EqualValues(t, 70, lot.ConsumedQuota)
				assert.EqualValues(t, 30, user.Quota)
			case "cleared":
				assert.EqualValues(t, 70, lot.ClearedQuota)
				assert.EqualValues(t, 30, user.Quota)
			default:
				assert.EqualValues(t, 100, user.Quota)
			}
		})
	}
}

func TestQualityWalletRejectsSwappedUsage(t *testing.T) {
	start := time.Now().Add(-time.Hour).UnixMilli()
	db, _, _ := qualityRecoveryFixture(t, start, true)
	a := qualityRecoveryDebit(t, "a", start+1, 40)
	b := qualityRecoveryDebit(t, "b", start+2, 40)
	require.NoError(t, db.Model(a).UpdateColumn("wallet_usage_id", b.WalletUsageID).Error)
	ledgerItem(t, db, a)
	_, err := ledgerRefund(t, db, a)
	require.ErrorIs(t, err, ErrQualityReview)
	var user User
	require.NoError(t, db.First(&user, 17).Error)
	assert.EqualValues(t, 20, user.Quota)
}

func TestQualityWalletBusinessCorrectionsAndGuarantee(t *testing.T) {
	for _, tc := range []string{"partial_debt", "partial_lot", "wrong_allocation", "review_business_only"} {
		t.Run(tc, func(t *testing.T) {
			start := time.Now().Add(-time.Hour).UnixMilli()
			db, _, _ := qualityRecoveryFixture(t, start, true)
			require.NoError(t, db.AutoMigrate(&KKAIOutboxEvent{}))
			task := Task{ID: 221, TaskID: "billing", UserId: 17, Group: "default", Quota: 110, Status: TaskStatusSuccess, PrivateData: TaskPrivateData{BillingSource: "wallet", BillingState: TaskBillingStateCompleted}}
			require.NoError(t, db.Create(&task).Error)
			o := QualityOrigin{UserID: 17, RequestID: "task-request", BusinessKey: "task:221", GroupKey: "default", Model: "gpt-5"}
			a, err := BeginQualityAttempt(o, "wallet", 0)
			require.NoError(t, err)
			if tc != "review_business_only" {
				require.NoError(t, FinishQualityAttempt(a, start+1, false))
			}
			require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
				if _, err := SetWalletRefundUsageTx(tx, 17, o.BusinessKey, 0, "reserve"); err != nil {
					return err
				}
				if _, err := setWalletRefundUsageTx(tx, 17, o.BusinessKey, 110, "settle", walletRefundUsageOptions{allowDebt: true}); err != nil {
					return err
				}
				return captureQualityTaskTx(tx, &task, false)
			}))
			for range 2 {
				_, err = AdjustTaskBilling(t.Context(), task.ID, 106)
				require.NoError(t, err)
			}
			var user User
			require.NoError(t, db.First(&user, 17).Error)
			assert.EqualValues(t, -6, user.Quota)
			pending, err := walletRefundBillingInFlightTx(db, 17)
			require.NoError(t, err)
			assert.True(t, pending)
			target := 106
			if tc != "partial_debt" {
				target = 85
				_, err = AdjustTaskBilling(t.Context(), task.ID, target)
				require.NoError(t, err)
				require.NoError(t, db.First(&user, 17).Error)
				assert.EqualValues(t, 15, user.Quota)
				pending, err = walletRefundBillingInFlightTx(db, 17)
				require.NoError(t, err)
				assert.False(t, pending)
			}
			c, err := FindQualityAttempt(o)
			require.NoError(t, err)
			require.NotNil(t, c)
			assert.EqualValues(t, 110-target, c.OtherRefundedQuota)
			if tc == "review_business_only" {
				assert.Equal(t, "review", c.State)
				return
			}
			ledgerItem(t, db, c)
			if tc == "wrong_allocation" {
				require.NoError(t, db.Model(&QualityBusinessRefund{}).Where("charge_id=? AND allocation_key LIKE 'lot:%'", c.ChargeID).UpdateColumn("allocation_key", "lot:999").Error)
				_, err = ledgerRefund(t, db, c)
				require.ErrorIs(t, err, ErrQualityReview)
				require.NoError(t, db.First(&user, 17).Error)
				assert.EqualValues(t, 15, user.Quota)
				return
			}
			for range 2 {
				_, err = ledgerRefund(t, db, c)
				require.NoError(t, err)
			}
			assert.EqualValues(t, target, c.RefundedQuota)
			require.NoError(t, db.First(&user, 17).Error)
			assert.EqualValues(t, 100, user.Quota)
			pending, err = walletRefundBillingInFlightTx(db, 17)
			require.NoError(t, err)
			assert.False(t, pending)
			var lot WalletRefundFundingLot
			require.NoError(t, db.Take(&lot).Error)
			assert.EqualValues(t, 100, lot.AvailableQuota)
			assert.Zero(t, lot.ConsumedQuota)
		})
	}
}

func TestQualityWalletSettlementRetriesAfterHold(t *testing.T) {
	start := time.Now().Add(-time.Hour).UnixMilli()
	db, p, f := qualityRecoveryFixture(t, start, true)
	c := qualityRecoveryDebit(t, "held", start+1, 30)
	applyDetection(t, db, p, "passed", start+300000)
	var lot WalletRefundFundingLot
	require.NoError(t, db.Take(&lot).Error)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return HoldWalletRefundFundsTx(tx, 17, "cash", lot.ID, 70) }))
	due := qualityRecoveryDue(t, c.SettledAtMS)
	require.ErrorIs(t, RunQualitySettlement(t.Context(), f, due), ErrQualityWalletFrozen)
	require.NoError(t, db.Where("charge_id=?", c.ChargeID).Take(c).Error)
	require.Greater(t, c.NextCheckMS, due)
	var reviews int64
	require.NoError(t, db.Model(&QualityReview{}).Where("charge_id=?", c.ChargeID).Count(&reviews).Error)
	assert.Zero(t, reviews)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return FinishWalletRefundFundsTx(tx, 17, "cash", false) }))
	require.NoError(t, RunQualitySettlement(t.Context(), f, c.NextCheckMS))
	require.NoError(t, RunQualitySettlement(t.Context(), f, due+86400000))
	var user User
	require.NoError(t, db.First(&user, 17).Error)
	assert.EqualValues(t, 100, user.Quota)
	var credits []QualityCredit
	require.NoError(t, db.Where("charge_id=?", c.ChargeID).Find(&credits).Error)
	require.Len(t, credits, 1)
	assert.EqualValues(t, 30, credits[0].Quota)
}

func TestQualityWalletDebtAfterRedemption(t *testing.T) {
	for _, tc := range []string{"verified", "archived", "manual", "missing", "wrong_owner", "wrong_face", "wrong_time", "wrong_delta", "duplicate"} {
		t.Run(tc, func(t *testing.T) {
			start := time.Now().Add(-time.Hour).UnixMilli()
			db, _, _ := qualityRecoveryFixture(t, start, true)
			c := qualityRecoveryDebit(t, "debt", start+1, 110)
			at := time.Now().Unix()
			lot := WalletRefundFundingLot{SourceKind: "unknown", SourceKey: "redemption:42", TotalQuota: 20, CompletedAt: at}
			if tc == "manual" {
				lot.SourceKey = "admin:42"
			} else {
				require.NoError(t, db.AutoMigrate(&Redemption{}))
				rec := Redemption{Id: 42, Status: common.RedemptionCodeStatusUsed, UsedUserId: 17, Quota: 20, RedeemedTime: at}
				switch tc {
				case "wrong_owner":
					rec.UsedUserId++
				case "wrong_face":
					rec.Quota++
				case "wrong_time":
					rec.RedeemedTime--
				}
				if tc != "missing" {
					require.NoError(t, db.Create(&rec).Error)
					if tc == "archived" {
						require.NoError(t, db.Delete(&rec).Error)
					}
				}
			}
			require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
				if err := increaseUserQuotaWithDB(tx, 17, 20); err != nil {
					return err
				}
				return walletRefundCaptureCreditTx(tx, 17, lot, -10)
			}))
			switch tc {
			case "wrong_delta":
				require.NoError(t, db.Model(&WalletRefundFundingChange{}).Where("reference=?", lot.SourceKey).UpdateColumn("before_quota", -9).Error)
			case "duplicate":
				require.NoError(t, db.Create(&WalletRefundFundingLot{UserID: 17, SourceKind: "redemption", SourceKey: lot.SourceKey, CompletedAt: at, TotalQuota: 20, ConsumedQuota: 20}).Error)
			}
			ledgerItem(t, db, c)
			_, err := ledgerRefund(t, db, c)
			want := int64(10)
			if tc == "verified" || tc == "archived" {
				require.NoError(t, err)
				_, err = ledgerRefund(t, db, c)
				require.NoError(t, err)
				want = 120
			} else {
				require.ErrorIs(t, err, ErrQualityReview)
			}
			var user User
			require.NoError(t, db.First(&user, 17).Error)
			assert.Equal(t, want, user.Quota)
			var original WalletRefundFundingLot
			require.NoError(t, db.Where("source_kind='unknown' AND source_key=?", lot.SourceKey).Take(&original).Error)
			assert.EqualValues(t, 20, original.AvailableQuota)
			assert.Zero(t, original.TopUpID)
		})
	}
}
