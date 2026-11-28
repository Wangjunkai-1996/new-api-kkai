package model

import (
	"errors"
	"math"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// SetWalletRefundUsageTx applies a cumulative wallet charge to a single
// request. Reservation growth and release preserve the original FIFO allocation.
func SetWalletRefundUsageTx(tx *gorm.DB, userID int, requestID string, target int64, decision string) (bool, error) {
	return setWalletRefundUsageTx(tx, userID, requestID, target, decision, false)
}
func setWalletRefundUsageTx(tx *gorm.DB, userID int, requestID string, target int64, decision string, allowDebt bool) (bool, error) {
	if !WalletRefundTrackingEnabled() {
		return false, nil
	}
	if userID <= 0 || target < 0 || requestID == "" || len(requestID) > 128 {
		return false, ErrWalletRefundFunding
	}
	switch decision {
	case "reserve", "adjust", "settle", "release":
	default:
		return false, ErrWalletRefundFunding
	}
	var user User
	if err := lockForUpdate(tx).Select("id", "tenant_id", "quota").First(&user, userID).Error; err != nil {
		return false, err
	}
	if user.TenantID != 0 {
		return false, nil
	}
	tracked, err := walletRefundAccountTracked(tx, userID)
	if err != nil {
		return false, err
	}
	var usage WalletRefundUsage
	err = lockForUpdate(tx).Where("request_id = ?", requestID).Take(&usage).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		if decision != "reserve" {
			if !tracked {
				// An operation reserved before the capture cutover still
				// settles through its original billing path.
				return false, nil
			}
			return true, ErrWalletRefundFunding
		}
		if !tracked {
			enabled, err := WalletRefundEnrollmentEnabled(tx)
			if err != nil || !enabled {
				return false, err
			}
		}
		usage = WalletRefundUsage{RequestID: requestID, UserID: userID, State: "reserved"}
		if err = tx.Create(&usage).Error; err != nil {
			return true, err
		}
	} else if err != nil {
		return true, err
	}
	if decision == "adjust" {
		decision = "reserve"
	}
	if usage.UserID != userID {
		return true, ErrWalletRefundFunding
	}
	if usage.State != "reserved" {
		if usage.State == decision && usage.FinalQuota == target {
			return true, nil
		}
		return true, ErrWalletRefundFunding
	}
	if decision == "release" && target != 0 {
		return true, ErrWalletRefundFunding
	}
	delta := target - usage.Quota
	if !allowDebt && delta > user.Quota && delta > 0 {
		return true, ErrTaskBillingInsufficientWallet
	}
	funded := delta
	oldDebt := usage.UnfundedQuota
	if tracked && delta > 0 {
		if allowDebt {
			funded = min(delta, max(int64(0), user.Quota))
		}
		left := funded
		var lots []WalletRefundFundingLot
		if err := lockForUpdate(tx).Where("user_id = ? AND available_quota > 0", userID).Order("CASE WHEN top_up_id > 0 THEN 0 ELSE 1 END, completed_at, top_up_id, id").Find(&lots).Error; err != nil {
			return true, err
		}
		for _, lot := range lots {
			if left == 0 {
				break
			}
			if !lot.balanced() {
				return true, ErrWalletRefundFunding
			}
			take := min(left, lot.AvailableQuota)
			if err := walletRefundUpdated(tx.Model(&lot).Where("available_quota >= ?", take).Updates(map[string]any{"available_quota": gorm.Expr("available_quota - ?", take), "reserved_quota": gorm.Expr("reserved_quota + ?", take)})); err != nil {
				return true, err
			}
			allocation := WalletRefundUsageAllocation{RequestID: requestID, LotID: lot.ID, Quota: take}
			if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "request_id"}, {Name: "lot_id"}}, DoUpdates: clause.Assignments(map[string]any{"quota": gorm.Expr("wallet_refund_usage_allocations.quota + ?", take)})}).Create(&allocation).Error; err != nil {
				return true, err
			}
			left -= take
			if left == 0 {
				break
			}
		}
		if left != 0 {
			return true, ErrWalletRefundFunding
		}
		usage.UnfundedQuota += delta - funded
	} else if tracked && delta < 0 {
		debtBack := min(usage.UnfundedQuota, -delta)
		usage.UnfundedQuota -= debtBack
		funded += debtBack
	}
	if tracked && (delta < 0 || decision == "settle") {
		var splits []WalletRefundUsageAllocation
		if err := lockForUpdate(tx).Where("request_id = ? AND quota > 0", requestID).Order("id DESC").Find(&splits).Error; err != nil {
			return true, err
		}
		back := max(int64(0), -funded)
		for _, split := range splits {
			give := min(back, split.Quota)
			charge := int64(0)
			if decision == "settle" {
				charge = split.Quota - give
			}
			if give+charge == 0 {
				continue
			}
			updated := tx.Model(&WalletRefundFundingLot{}).Where("id = ? AND user_id = ? AND reserved_quota >= ?", split.LotID, userID, give+charge).Updates(map[string]any{"reserved_quota": gorm.Expr("reserved_quota - ?", give+charge), "available_quota": gorm.Expr("available_quota + ?", give), "consumed_quota": gorm.Expr("consumed_quota + ?", charge)})
			if err := walletRefundUpdated(updated); err != nil {
				return true, err
			}
			if give > 0 {
				if err := walletRefundUpdated(tx.Model(&split).UpdateColumn("quota", split.Quota-give)); err != nil {
					return true, err
				}
			}
			back -= give
		}
		if back != 0 {
			return true, ErrWalletRefundFunding
		}
	}
	if delta != 0 {
		if delta > 0 {
			minimum := delta
			if allowDebt {
				minimum = int64(math.MinInt64) + delta
			}
			if err := walletRefundUpdated(tx.Model(&User{}).Where("id = ? AND quota >= ?", userID, minimum).UpdateColumn("quota", gorm.Expr("quota - ?", delta))); err != nil {
				return true, err
			}
		} else if err := increaseUserQuotaWithDB(tx, userID, -delta); err != nil {
			return true, err
		}
		if tracked {
			kind := "usage_" + decision
			if usage.UnfundedQuota != oldDebt {
				kind = "usage_overrun"
			}
			if err := classifyWalletRefundChange(tx, userID, user.Quota, user.Quota-delta, kind, requestID); err != nil {
				return true, err
			}
		}
	}
	usage.Quota = target
	if decision != "reserve" {
		usage.State = decision
		usage.FinalQuota = target
	}
	if err := tx.Save(&usage).Error; err != nil {
		return true, err
	}
	if !tracked {
		return true, nil
	}
	return true, bumpRefundWalletVersion(tx, userID)
}

// Call under the users row lock so opening or reward reversal and a new
// reservation cannot race. Zero-quota reservations also count.
func walletRefundUntrackedUsageInFlightTx(tx *gorm.DB, userID int, lock bool) (bool, error) {
	if lock {
		tx = lockForUpdate(tx)
	}
	var usage WalletRefundUsage
	err := tx.Select("request_id").Where("user_id = ? AND state = ?", userID, "reserved").Take(&usage).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	return err == nil, err
}

func SetWalletRefundUsage(userID int, requestID string, target int64, decision string) (bool, error) {
	return SetWalletRefundRelayUsage(userID, requestID, target, decision, false)
}

// Relay may incur additional usage after dispatch. Track the amount beyond
// funded lots separately so the existing debt behaviour remains auditable.
func SetWalletRefundRelayUsage(userID int, requestID string, target int64, decision string, allowDebt bool) (bool, error) {
	if !WalletRefundTrackingEnabled() {
		return false, nil
	}
	var applied bool
	err := DB.Transaction(func(tx *gorm.DB) error {
		var err error
		applied, err = setWalletRefundUsageTx(tx, userID, requestID, target, decision, allowDebt)
		return err
	})
	if applied && err == nil && common.RedisEnabled {
		if err := invalidateUserCache(userID); err != nil {
			common.SysError("wallet funding cache refresh failed: " + strconv.Itoa(userID))
		}
	}
	return applied, err
}
