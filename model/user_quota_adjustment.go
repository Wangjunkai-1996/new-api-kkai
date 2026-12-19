package model

import (
	"errors"
	"math"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

var (
	ErrInvalidUserQuotaAdjustment = errors.New("invalid user quota adjustment")
	ErrUserQuotaPermission        = errors.New("cannot adjust quota for this user role")
)

// UserQuotaAdjustment is the immutable database snapshot of a committed manual
// adjustment. Pending relay deductions in the quota cache are not part of it.
type UserQuotaAdjustment struct {
	UserID   int
	Username string
	Before   int64
	After    int64
}

func AdjustUserQuota(userID, operatorRole int, mode string, value int64) (*UserQuotaAdjustment, error) {
	if userID <= 0 || (mode != "add" && mode != "subtract" && mode != "override") {
		return nil, ErrInvalidUserQuotaAdjustment
	}
	if mode != "override" && value <= 0 {
		return nil, ErrInvalidUserQuotaAdjustment
	}

	var adjustment UserQuotaAdjustment
	err := DB.Transaction(func(tx *gorm.DB) error {
		var user User
		if err := lockForUpdate(tx).First(&user, userID).Error; err != nil {
			return err
		}
		if operatorRole != common.RoleRootUser && operatorRole <= user.Role {
			return ErrUserQuotaPermission
		}
		quota := decimal.NewFromInt(int64(value))
		switch mode {
		case "add":
			quota = decimal.NewFromInt(int64(user.Quota)).Add(quota)
		case "subtract":
			quota = decimal.NewFromInt(int64(user.Quota)).Sub(quota)
		}
		if quota.GreaterThan(decimal.NewFromInt(math.MaxInt64)) || quota.LessThan(decimal.NewFromInt(math.MinInt64)) {
			return ErrUserQuotaOverflow
		}
		after := quota.IntPart()
		// An unchanged override is a successful operation, including on MySQL
		// configurations that count only changed rows in RowsAffected.
		adjustment = UserQuotaAdjustment{UserID: user.Id, Username: user.Username, Before: user.Quota, After: after}
		if after == user.Quota {
			return nil
		}
		tracked := false
		if WalletRefundTrackingEnabled() && user.TenantID == 0 {
			var err error
			tracked, err = walletRefundAccountTracked(tx, userID)
			if err != nil {
				return err
			}
		}

		// Spend the funded part through the same FIFO as other wallet debits.
		// An override below zero can still record the remaining debt.
		before := user.Quota
		if tracked && before > 0 && after < before {
			debit := before - max(after, 0)
			key := "admin:" + common.GetUUID()
			if _, err := SetWalletRefundUsageTx(tx, userID, key, debit, "reserve"); err != nil {
				return err
			}
			if _, err := SetWalletRefundUsageTx(tx, userID, key, debit, "settle"); err != nil {
				return err
			}
			before -= debit
			if before == after {
				return nil
			}
		}
		if err := walletRefundUpdated(tx.Model(&User{}).Where("id = ?", userID).Update("quota", after)); err != nil {
			return err
		}
		if !tracked {
			return nil
		}
		key := "admin:" + common.GetUUID()
		if after < before {
			if err := classifyWalletRefundChange(tx, userID, before, after, "admin_debt", key); err != nil {
				return err
			}
			return bumpRefundWalletVersion(tx, userID)
		}
		if before < 0 && after > math.MaxInt64+before {
			return ErrUserQuotaOverflow
		}
		// Manual credits have no proof of cash payment. Preserve refund review.
		lot := WalletRefundFundingLot{SourceKind: "unknown", SourceKey: key, CompletedAt: common.GetTimestamp(), TotalQuota: after - before}
		return walletRefundCaptureCreditTx(tx, userID, lot, before)
	})
	if err != nil {
		return nil, err
	}

	// Apply only the committed difference, preserving outstanding reservations.
	// Validate the delta too: both persisted balances may span the BIGINT range.
	deltaDecimal := decimal.NewFromInt(adjustment.After).Sub(decimal.NewFromInt(adjustment.Before))
	if deltaDecimal.GreaterThan(decimal.NewFromInt(math.MaxInt64)) || deltaDecimal.LessThan(decimal.NewFromInt(math.MinInt64)) {
		return &adjustment, invalidateUserCache(userID)
	}
	delta := deltaDecimal.IntPart()
	if delta != 0 {
		if err := cacheIncrUserQuota(userID, delta); err != nil {
			common.SysError(common.LogText("failed to sync manual quota adjustment for user %d: %s", userID, err))
		}
		if delta > 0 {
			rearmWalletQuotaReminderIfRecovered(userID)
		}
	}
	return &adjustment, nil
}
