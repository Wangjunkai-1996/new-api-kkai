package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestWalletRefundAccountDeletionWaitsForSettlement(t *testing.T) {
	previousRedis := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = previousRedis })
	db := setupTopUpFinalizeTestDB(t)
	require.NoError(t, db.AutoMigrate(&WalletRefundCase{}, &WalletRefundRewardHold{}, &UserAccessToken{}, &UserSession{}, &ExternalIdentityClaim{}, &TwoFABackupCode{}, &TwoFA{}, &AuthFlow{}, &PasskeyCredential{}, &UserOAuthBinding{}, &Token{}))

	customer := User{Id: 401, Username: "refund-customer", AffCode: "refund-customer", Quota: 300}
	inviter := User{Id: 402, Username: "refund-inviter", AffCode: "refund-inviter"}
	require.NoError(t, db.Create(&customer).Error)
	require.NoError(t, db.Create(&inviter).Error)
	refund := WalletRefundCase{ID: "refund-deletion", UserID: customer.Id, ActiveUser: &customer.Id, State: "preparing"}
	require.NoError(t, db.Create(&refund).Error)
	_, err := customer.Delete()
	require.ErrorIs(t, err, ErrTenantAccountSettlementPending)

	require.NoError(t, db.Model(&refund).Update("state", "processing").Error)
	hold := WalletRefundRewardHold{OperationID: "refund-deletion-reward", UserID: inviter.Id, State: "held"}
	require.NoError(t, db.Create(&hold).Error)
	_, err = customer.HardDelete()
	require.ErrorIs(t, err, ErrTenantAccountSettlementPending)
	_, err = inviter.HardDelete()
	require.ErrorIs(t, err, ErrTenantAccountSettlementPending, "even a zero-amount hold needs the inviter for settlement")
	var stored User
	require.NoError(t, db.First(&stored, customer.Id).Error)
	assert.Equal(t, customer.AuthVersion, stored.AuthVersion)
	assert.Equal(t, customer.Quota, stored.Quota)

	require.NoError(t, db.Model(&refund).Updates(map[string]any{"state": "refunded", "active_user": nil}).Error)
	require.NoError(t, db.Model(&hold).Update("state", "committed").Error)
	_, err = customer.Delete()
	require.NoError(t, err)
	_, err = customer.HardDelete()
	require.NoError(t, err)
	_, err = inviter.HardDelete()
	require.NoError(t, err)
	require.ErrorIs(t, db.Unscoped().First(&User{}, customer.Id).Error, gorm.ErrRecordNotFound)
	require.NoError(t, db.First(&refund).Error)
	assert.Equal(t, "refunded", refund.State)
}
