package model

import (
	"errors"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// SettleWalletViolationFee replaces the original wallet and token reservation
// with the assessed fee. Its terminal receipt makes a repeated outcome a no-op.
func SettleWalletViolationFee(userID int, requestID string, fee, tokenID, tokenReserved int, tokenKey string) (bool, error) {
	if userID <= 0 || requestID == "" || fee <= 0 || tokenReserved < 0 {
		return false, ErrWalletRefundFunding
	}
	applied := false
	err := DB.Transaction(func(tx *gorm.DB) error {
		var user User
		if err := lockForUpdate(tx).Select("id").Where("id = ? AND tenant_id = 0", userID).Take(&user).Error; err != nil {
			return err
		}
		var receipt WalletRefundUsage
		if err := lockForUpdate(tx).Where("user_id = ? AND request_id = ?", userID, requestID).Take(&receipt).Error; err != nil {
			return err
		}
		if receipt.State == "violation_fee" && receipt.FinalQuota == int64(fee) {
			return nil
		}
		if receipt.State != "reserved" {
			return ErrWalletRefundFunding
		}
		handled, err := setWalletRefundUsageTx(tx, userID, requestID, int64(fee), "settle", walletRefundUsageOptions{synchronousRelay: true, allowDebt: true})
		if err != nil {
			return err
		}
		if !handled {
			return ErrWalletRefundFunding
		}
		if delta := int64(fee) - int64(tokenReserved); tokenID > 0 && delta != 0 {
			// The token may have been deleted since dispatch. Its removal does
			// not cancel a fee already assessed against the user's wallet.
			err := tx.Model(&Token{}).Where("id = ? AND user_id = ?", tokenID, userID).Updates(map[string]any{
				"remain_quota": gorm.Expr("remain_quota - ?", delta), "used_quota": gorm.Expr("used_quota + ?", delta),
				"accessed_time": common.GetTimestamp(),
			}).Error
			if err != nil {
				return err
			}
		}
		if err := walletRefundUpdated(tx.Model(&receipt).Update("state", "violation_fee")); err != nil {
			return err
		}
		applied = true
		return nil
	})
	if err == nil && common.RedisEnabled {
		if cacheErr := errors.Join(invalidateUserCache(userID), invalidateTokenCacheForMutation(tokenKey)); cacheErr != nil {
			common.SysError("wallet violation fee cache invalidation failed: " + cacheErr.Error())
		}
	}
	return applied && err == nil, err
}
