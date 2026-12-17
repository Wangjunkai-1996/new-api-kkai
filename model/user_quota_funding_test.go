package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupUserQuotaFunding(t *testing.T, opening int64) (*gorm.DB, int) {
	t.Helper()
	t.Setenv("WALLET_REFUND_TRACKING_ENABLED", "true")
	batch, redis := common.BatchUpdateEnabled, common.RedisEnabled
	common.BatchUpdateEnabled, common.RedisEnabled = false, false
	t.Cleanup(func() { common.BatchUpdateEnabled, common.RedisEnabled = batch, redis })
	db := setupTopUpFinalizeTestDB(t)
	require.NoError(t, db.AutoMigrate(&Task{}, &MembershipBillingRecord{}, &KKAIImageGeneration{}, &Midjourney{}))
	require.NoError(t, db.AutoMigrate(WalletRefundSchemaModels()...))
	require.NoError(t, InstallWalletRefundTrigger(db))
	user := User{Username: "adjusted", Quota: opening}
	require.NoError(t, db.Create(&user).Error)
	require.NoError(t, db.Create(&WalletRefundFundingAccount{UserID: user.Id, Ready: true, Version: 1}).Error)
	return db, user.Id
}

func TestUserQuotaFundingManualAdjustments(t *testing.T) {
	db, userID := setupUserQuotaFunding(t, 0)
	for _, step := range []struct {
		mode           string
		value, balance int64
	}{
		{"add", 3_000_000_000, 3_000_000_000},
		{"override", 3_000_001_000, 3_000_001_000},
		{"subtract", 250, 3_000_000_625},
	} {
		result, err := AdjustUserQuota(userID, common.RoleRootUser, step.mode, step.value)
		require.NoError(t, err)
		assert.Equal(t, step.balance, result.After)
		quote, err := WalletRefundFundingQuoteTx(db, userID, false)
		require.NoError(t, err)
		assert.Equal(t, step.balance, quote.Quota)
		require.NotEmpty(t, quote.Lots)
		assert.NotContains(t, quote.Blockers, "FUNDING_SOURCES_MISMATCH")

		applied, err := SetWalletRefundRelayUsage(userID, step.mode, 0, "reserve", false)
		require.NoError(t, err)
		require.True(t, applied)
		for range 2 {
			applied, err = SetWalletRefundRelayUsage(userID, step.mode, 125, "settle", true)
			require.NoError(t, err)
			require.True(t, applied)
			quote, err = WalletRefundFundingQuoteTx(db, userID, false)
			require.NoError(t, err)
			assert.Equal(t, step.balance-125, quote.Quota)
			assert.NotContains(t, quote.Blockers, "FUNDING_SOURCES_MISMATCH")
			assert.NotContains(t, quote.Blockers, "BILLING_IN_FLIGHT")
		}
	}
}

func TestUserQuotaFundingLegacyCreditPreservesPendingUsage(t *testing.T) {
	db, userID := setupUserQuotaFunding(t, 0)
	// Historical manual credits changed the balance without creating a lot.
	require.NoError(t, db.Model(&User{}).Where("id = ?", userID).UpdateColumn("quota", int64(3_000_000_000)).Error)
	require.NoError(t, db.Create(&WalletRefundUsage{UserID: userID, RequestID: "previous", State: "reserved"}).Error)
	applied, err := SetWalletRefundRelayUsage(userID, "current", 0, "reserve", false)
	require.NoError(t, err)
	require.True(t, applied)
	applied, err = SetWalletRefundRelayUsage(userID, "current", 125, "settle", true)
	require.NoError(t, err)
	require.True(t, applied)

	quote, err := WalletRefundFundingQuoteTx(db, userID, false)
	require.NoError(t, err)
	assert.EqualValues(t, 2_999_999_875, quote.Quota)
	assert.NotContains(t, quote.Blockers, "FUNDING_SOURCES_MISMATCH")
	assert.Contains(t, quote.Blockers, "FUNDING_CHANGE_UNCLASSIFIED")
	var prior WalletRefundUsage
	require.NoError(t, db.Where("request_id = ?", "previous").Take(&prior).Error)
	assert.Equal(t, "reserved", prior.State)
	assert.Zero(t, prior.Quota)
	assert.Zero(t, prior.FinalQuota)
}

func TestUserQuotaFundingRejectsUnexplainedBalanceBeforeDispatch(t *testing.T) {
	db, userID := setupUserQuotaFunding(t, 3_000_000_000)
	_, err := SetWalletRefundRelayUsage(userID, "unbacked", 0, "reserve", false)
	require.ErrorIs(t, err, ErrWalletRefundFunding)
	quota, err := GetUserQuota(userID, true)
	require.NoError(t, err)
	assert.EqualValues(t, 3_000_000_000, quota)
	var count int64
	require.NoError(t, db.Model(&WalletRefundUsage{}).Where("user_id = ?", userID).Count(&count).Error)
	assert.Zero(t, count)
	require.NoError(t, db.Model(&WalletRefundFundingLot{}).Where("user_id = ?", userID).Count(&count).Error)
	assert.Zero(t, count)
}

func TestUserQuotaFundingLegacyCreditAlongsidePaidBalance(t *testing.T) {
	db, userID := setupUserQuotaFunding(t, 3_320_048)
	paid := WalletRefundFundingLot{UserID: userID, TopUpID: 1, SourceKind: "topup", SourceKey: "1", TotalQuota: 3_320_048, AvailableQuota: 3_320_048}
	require.NoError(t, db.Create(&paid).Error)
	require.NoError(t, db.Model(&User{}).Where("id = ?", userID).UpdateColumn("quota", 4_820_048).Error)
	_, err := SetWalletRefundRelayUsage(userID, "mixed", 4_000_000, "reserve", false)
	require.NoError(t, err)
	_, err = SetWalletRefundRelayUsage(userID, "mixed", 3_500_000, "settle", true)
	require.NoError(t, err)
	require.NoError(t, db.First(&paid, paid.ID).Error)
	assert.EqualValues(t, 3_320_048, paid.ConsumedQuota)
	balance, err := GetUserQuota(userID, true)
	require.NoError(t, err)
	assert.EqualValues(t, 1_320_048, balance)
	var extra WalletRefundFundingLot
	require.NoError(t, db.Where("user_id = ? AND top_up_id = 0", userID).Take(&extra).Error)
	assert.Equal(t, balance, extra.AvailableQuota)
	assert.EqualValues(t, 179_952, extra.ConsumedQuota)
}

func TestUserQuotaFundingMissingCaptureRollsBackCredit(t *testing.T) {
	db, userID := setupUserQuotaFunding(t, 0)
	require.NoError(t, db.Exec("DROP TRIGGER "+refundChangeTrigger).Error)
	_, err := AdjustUserQuota(userID, common.RoleRootUser, "add", 500_000)
	require.Error(t, err)
	balance, err := GetUserQuota(userID, true)
	require.NoError(t, err)
	assert.Zero(t, balance)
	var count int64
	require.NoError(t, db.Model(&WalletRefundFundingLot{}).Where("user_id = ?", userID).Count(&count).Error)
	assert.Zero(t, count)
}
