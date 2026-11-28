package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestWalletRefundRewardFixesRecoveryAtOriginalAvailableFunds(t *testing.T) {
	db := setupTopUpFinalizeTestDB(t)
	require.NoError(t, db.AutoMigrate(&Task{}, &MembershipBillingRecord{}, &KKAIImageGeneration{}, &Midjourney{}))
	t.Setenv("WALLET_REFUND_TRACKING_ENABLED", "true")
	require.NoError(t, db.AutoMigrate(&Option{}))
	require.NoError(t, db.Create(&Option{Key: WalletRefundEnrollmentOption, Value: "true"}).Error)
	require.NoError(t, db.AutoMigrate(&KKAIInternalBalanceAdjustment{}, &WalletRefundRewardHold{}, &WalletRefundFundingAccount{}, &WalletRefundFundingLot{}, &WalletRefundFundingHold{}, &WalletRefundFundingChange{}, &WalletRefundUsage{}, &WalletRefundUsageAllocation{}))
	require.NoError(t, InstallWalletRefundTrigger(db))
	require.NoError(t, db.Create(&User{Id: 201, Username: "invite-refund", AffCode: "invite-refund", Quota: 20}).Error)
	require.NoError(t, db.Create(&WalletRefundFundingAccount{UserID: 201, Ready: true}).Error)
	require.NoError(t, db.Create(&WalletRefundFundingLot{UserID: 201, TopUpID: 3, SourceKind: "topup", SourceKey: "3", CompletedAt: 1, TotalQuota: 20, AvailableQuota: 20, PriceNumerator: 1, PriceDenominator: 1, TermsVersion: WalletRefundTermsVersion}).Error)
	amount := int64(50)
	require.NoError(t, db.Create(&KKAIInternalBalanceAdjustment{OperationID: "original", UserID: 201, Delta: 50, Reason: KKAIBalanceAdjustmentReasonCredit, WalletDelta: &amount, SourceEpoch: common.CreditEpochLegacy}).Error)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		hold, err := HoldWalletRefundRewardTx(tx, "refund", 201, "original", 50, 20)
		require.NoError(t, err)
		assert.EqualValues(t, 50, hold.EligibleQuota)
		return nil
	}))
	require.NoError(t, db.Model(&User{}).Where("id = ?", 201).Update("quota", 100).Error)
	for i := 0; i < 2; i++ {
		require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return FinishWalletRefundRewardTx(tx, "refund", true) }))
	}
	var quota int64
	require.NoError(t, db.Model(&User{}).Where("id=?", 201).Select("quota").Scan(&quota).Error)
	assert.EqualValues(t, 100, quota)
	var lot WalletRefundFundingLot
	require.NoError(t, db.Where("user_id=?", 201).First(&lot).Error)
	assert.EqualValues(t, 20, lot.ConsumedQuota)
	original := "original"
	err := db.Transaction(func(tx *gorm.DB) error {
		_, _, err := resolveKKAIBalanceWalletDelta(tx, KKAIBalanceAdjustmentInput{UserID: 201, OriginalOperationID: &original, Delta: -50})
		return err
	})
	require.ErrorIs(t, err, ErrKKAIBalanceAdjustmentReversalConflict)
}

func TestWalletRefundRewardLegacyWallet(t *testing.T) {
	for _, tc := range []struct {
		name     string
		quota    int64
		held     int64
		commit   bool
		inFlight bool
	}{
		{name: "partial recovery", quota: 20, held: 20, commit: true},
		{name: "release", quota: 80, held: 50},
		{name: "no balance", commit: true},
		{name: "untracked billing in flight", quota: 20, inFlight: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := setupTopUpFinalizeTestDB(t)
			require.NoError(t, db.AutoMigrate(&Task{}, &MembershipBillingRecord{}, &KKAIImageGeneration{}, &Midjourney{}))
			t.Setenv("WALLET_REFUND_TRACKING_ENABLED", "true")
			require.NoError(t, db.AutoMigrate(&Option{}))
			require.NoError(t, db.AutoMigrate(append(WalletRefundSchemaModels(), &KKAIInternalBalanceAdjustment{})...))
			require.NoError(t, InstallWalletRefundTrigger(db))
			const userID = 201
			require.NoError(t, db.Create(&User{Id: userID, Username: "legacy-inviter", AffCode: "legacy-inviter", Quota: tc.quota}).Error)
			require.NoError(t, db.Create(&KKAIInternalBalanceAdjustment{OperationID: "original", UserID: userID, Delta: 50, Reason: KKAIBalanceAdjustmentReasonCredit}).Error)
			_, err := HoldWalletRefundRewardTx(db, "pre-cutover", userID, "original", 50, tc.held)
			require.ErrorIs(t, err, ErrWalletRefundFunding)
			require.NoError(t, db.Create(&Option{Key: WalletRefundEnrollmentOption, Value: "true"}).Error)
			if tc.inFlight {
				applied, err := SetWalletRefundUsage(userID, "relay:legacy", 0, "reserve")
				require.NoError(t, err)
				require.True(t, applied)
			}
			err = db.Transaction(func(tx *gorm.DB) error {
				quote, err := QuoteWalletRefundRewardTx(tx, userID, "original", 50, 0)
				if tc.inFlight {
					require.ErrorIs(t, err, ErrWalletRefundFunding)
					_, err = HoldWalletRefundRewardTx(tx, "refund", userID, "original", 50, tc.held)
					return err
				}
				require.NoError(t, err)
				assert.EqualValues(t, 50, quote.EligibleQuota)
				assert.Equal(t, tc.held, quote.HeldQuota)
				hold, err := HoldWalletRefundRewardTx(tx, "refund", userID, "original", 50, tc.held)
				require.NoError(t, err)
				assert.Equal(t, walletRefundLegacyRewardFunding, hold.FundingHolds)
				assert.Equal(t, tc.held, hold.HeldQuota)
				return nil
			})
			if tc.inFlight {
				require.ErrorIs(t, err, ErrWalletRefundFunding)
				return
			}
			require.NoError(t, err)
			// An unrelated recharge must be fully available after replay.
			require.NoError(t, db.Model(&User{}).Where("id = ?", userID).UpdateColumn("quota", gorm.Expr("quota + 100")).Error)
			for i := 0; i < 2; i++ {
				require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return FinishWalletRefundRewardTx(tx, "refund", tc.commit) }))
			}
			var quota int64
			require.NoError(t, db.Model(&User{}).Where("id = ?", userID).Select("quota").Scan(&quota).Error)
			expected := tc.quota + 100
			if tc.commit {
				expected -= tc.held
			}
			assert.Equal(t, expected, quota)
			if tc.commit {
				_, err := QuoteWalletRefundRewardTx(db, userID, "original", 50, 0)
				require.ErrorIs(t, err, ErrWalletRefundFunding)
			}
		})
	}
}

func TestWalletRefundRewardWaivesWhenEmptyWalletNeedsReconciliation(t *testing.T) {
	db := setupTopUpFinalizeTestDB(t)
	require.NoError(t, db.AutoMigrate(&Task{}, &MembershipBillingRecord{}, &KKAIImageGeneration{}, &Midjourney{}))
	t.Setenv("WALLET_REFUND_TRACKING_ENABLED", "true")
	require.NoError(t, db.AutoMigrate(&Option{}))
	require.NoError(t, db.Create(&Option{Key: WalletRefundEnrollmentOption, Value: "true"}).Error)
	require.NoError(t, db.AutoMigrate(append(WalletRefundSchemaModels(), &KKAIInternalBalanceAdjustment{})...))
	require.NoError(t, InstallWalletRefundTrigger(db))
	const userID = 201
	require.NoError(t, db.Create(&User{Id: userID, Username: "empty-inviter", AffCode: "empty-inviter"}).Error)
	require.NoError(t, db.Create(&WalletRefundFundingAccount{UserID: userID, Ready: true}).Error)
	require.NoError(t, db.Create(&WalletRefundFundingChange{UserID: userID, BeforeQuota: 10, AfterQuota: 0}).Error)
	require.NoError(t, db.Create(&KKAIInternalBalanceAdjustment{OperationID: "original", UserID: userID, Delta: 50, Reason: KKAIBalanceAdjustmentReasonCredit}).Error)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		quote, err := QuoteWalletRefundRewardTx(tx, userID, "original", 50, 0)
		require.NoError(t, err)
		assert.EqualValues(t, 50, quote.EligibleQuota)
		assert.Zero(t, quote.HeldQuota)
		_, err = HoldWalletRefundRewardTx(tx, "refund", userID, "original", 50, quote.HeldQuota)
		return err
	}))
	require.NoError(t, CreditWalletGift(userID, 100, "gift", "later"))
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return FinishWalletRefundRewardTx(tx, "refund", true) }))
	quota, err := GetUserQuota(userID, true)
	require.NoError(t, err)
	assert.EqualValues(t, 100, quota)
}
