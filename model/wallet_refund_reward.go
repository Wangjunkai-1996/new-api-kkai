package model

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// WalletRefundRewardHold records a single, fixed cap. ClaimOriginalID is
// cleared only on release so another refund can then acquire the same reward.
type WalletRefundRewardHold struct {
	OperationID         string  `gorm:"type:varchar(128);primaryKey"`
	OriginalOperationID string  `gorm:"type:varchar(128);not null;index"`
	ClaimOriginalID     *string `gorm:"type:varchar(128);uniqueIndex"`
	UserID              int     `gorm:"not null;index"`
	SourceQuota         int64   `gorm:"not null"`
	EligibleQuota       int64   `gorm:"not null"`
	HeldQuota           int64   `gorm:"not null"`
	State               string  `gorm:"type:varchar(16);not null"`
	FundingHolds        string  `gorm:"type:text;not null"`
}

// A legacy wallet has no funding lots. Its quota change is proved by the
// reward hold itself and must be included when that wallet is reconciled.
const walletRefundLegacyRewardFunding = "null"

func QuoteWalletRefundRewardTx(tx *gorm.DB, userID int, originalID string, sourceQuota, priorAllocated int64) (*WalletRefundRewardHold, error) {
	quote, _, err := walletRefundRewardSourcesTx(tx, userID, originalID, sourceQuota, priorAllocated, false)
	return quote, err
}

func walletRefundRewardSourcesTx(tx *gorm.DB, userID int, originalID string, sourceQuota, priorAllocated int64, lock bool) (*WalletRefundRewardHold, []WalletRefundFundingLot, error) {
	if userID <= 0 || sourceQuota <= 0 || priorAllocated < 0 || strings.TrimSpace(originalID) == "" {
		return nil, nil, ErrWalletRefundFunding
	}
	enabled, err := WalletRefundEnrollmentEnabled(tx)
	if err != nil {
		return nil, nil, err
	}
	if !enabled {
		return nil, nil, ErrWalletRefundFunding
	}
	funding, err := WalletRefundFundingQuoteTx(tx, userID, lock)
	if err != nil {
		return nil, nil, err
	}
	available := max(int64(0), funding.Quota)
	if priorAllocated > available {
		return nil, nil, ErrWalletRefundFunding
	}
	var fundingHolds string
	if !funding.CanReserveReward() {
		inFlight, err := walletRefundBillingInFlightTx(tx, userID)
		if err != nil {
			return nil, nil, err
		}
		if inFlight {
			return nil, nil, ErrWalletRefundFunding
		}
		fundingHolds = walletRefundLegacyRewardFunding
		// A zero available balance has no funding lots to reserve. The
		// saved hold records the waiver even if the user later recharges.
		if available > priorAllocated {
			if !WalletRefundTrackingEnabled() {
				return nil, nil, ErrWalletRefundFunding
			}
			tracked, err := walletRefundAccountTracked(tx, userID)
			if err != nil {
				return nil, nil, err
			}
			if tracked {
				return nil, nil, ErrWalletRefundFunding
			}
			installed, err := WalletRefundTriggerInstalled(tx)
			if err != nil {
				return nil, nil, err
			}
			if !installed {
				return nil, nil, ErrWalletRefundFunding
			}
		}
	}
	query := tx
	if lock {
		query = lockForUpdate(tx).Session(&gorm.Session{})
	}
	var original KKAIInternalBalanceAdjustment
	if err = query.Where("operation_id = ? AND user_id = ? AND reason = ?", originalID, userID, KKAIBalanceAdjustmentReasonCredit).First(&original).Error; err != nil {
		return nil, nil, err
	}
	if original.Delta != sourceQuota {
		return nil, nil, ErrWalletRefundFunding
	}
	// Use current locking reads when executing, including under MySQL's default
	// repeatable-read isolation, after the original credit has been locked.
	var reversal KKAIInternalBalanceAdjustment
	err = query.Select("id").Where("original_operation_id = ?", originalID).Take(&reversal).Error
	if err == nil {
		return nil, nil, ErrWalletRefundFunding
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, err
	}
	var other WalletRefundRewardHold
	err = query.Select("operation_id").Where("claim_original_id = ?", originalID).Take(&other).Error
	if err == nil {
		return nil, nil, ErrWalletRefundFunding
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, err
	}
	currency, err := common.CurrentCreditEpoch()
	if err != nil {
		return nil, nil, err
	}
	value := original.Delta
	if original.WalletDelta != nil {
		value = *original.WalletDelta
	}
	if currency != nil {
		if _, ok := currency.LegacyMaxIDs["kkai_internal_balance_adjustments"]; !ok {
			return nil, nil, common.ErrCreditEpochInvalid
		}
		if currency.IsLegacy("kkai_internal_balance_adjustments", original.ID) {
			value = common.LegacyCreditToUSD(original.Delta)
		} else if original.WalletDelta == nil || (original.SourceEpoch != common.CreditEpochLegacy && original.SourceEpoch != common.CreditEpochUSD) {
			return nil, nil, common.ErrCreditEpochInvalid
		}
	} else if original.SourceEpoch == common.CreditEpochUSD {
		return nil, nil, common.ErrCreditEpochInvalid
	}
	if value < 0 {
		return nil, nil, ErrWalletRefundFunding
	}
	return &WalletRefundRewardHold{OriginalOperationID: originalID, ClaimOriginalID: &originalID, UserID: userID, SourceQuota: sourceQuota, EligibleQuota: value, HeldQuota: min(value, available-priorAllocated), State: "held", FundingHolds: fundingHolds}, funding.Lots, nil
}

func HoldWalletRefundRewardTx(tx *gorm.DB, operationID string, userID int, originalID string, sourceQuota, expectedHeld int64) (*WalletRefundRewardHold, error) {
	if tx == nil || operationID == "" || len(operationID) > 128 || userID <= 0 || expectedHeld < 0 {
		return nil, ErrWalletRefundFunding
	}
	var user User
	if err := lockForUpdate(tx).Select("id").Where("id = ? AND tenant_id = 0", userID).First(&user).Error; err != nil {
		return nil, err
	}
	var existing WalletRefundRewardHold
	err := lockForUpdate(tx).Where("operation_id = ?", operationID).First(&existing).Error
	if err == nil {
		if existing.UserID != userID || existing.OriginalOperationID != originalID || existing.SourceQuota != sourceQuota || existing.HeldQuota != expectedHeld || existing.State == "released" {
			return nil, ErrWalletRefundFunding
		}
		return &existing, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	hold, lots, err := walletRefundRewardSourcesTx(tx, userID, originalID, sourceQuota, 0, true)
	if err != nil {
		return nil, err
	}
	if hold.HeldQuota != expectedHeld {
		return nil, ErrWalletRefundFunding
	}
	hold.OperationID = operationID
	if hold.FundingHolds == walletRefundLegacyRewardFunding {
		if hold.HeldQuota > 0 {
			debit := tx.Model(&User{}).Where("id = ? AND quota >= ?", userID, hold.HeldQuota).UpdateColumn("quota", gorm.Expr("quota - ?", hold.HeldQuota))
			if err := walletRefundUpdated(debit); err != nil {
				return nil, err
			}
		}
	} else {
		remain := hold.HeldQuota
		ids := make([]string, 0)
		for _, lot := range lots {
			if remain == 0 {
				break
			}
			amount := min(remain, lot.AvailableQuota)
			if amount <= 0 {
				continue
			}
			id := fmt.Sprintf("reward:%x:%d", sha256.Sum256([]byte(operationID)), lot.ID)
			if err = HoldWalletRefundFundsTx(tx, userID, id, lot.ID, amount); err != nil {
				return nil, err
			}
			ids = append(ids, id)
			remain -= amount
		}
		if remain != 0 {
			return nil, ErrWalletRefundFunding
		}
		encoded, err := common.Marshal(ids)
		if err != nil {
			return nil, err
		}
		hold.FundingHolds = string(encoded)
	}
	if err = tx.Create(hold).Error; err != nil {
		return nil, err
	}
	return hold, nil
}

func FinishWalletRefundRewardTx(tx *gorm.DB, operationID string, commit bool) error {
	var user User
	beneficiary := tx.Model(&WalletRefundRewardHold{}).Select("user_id").Where("operation_id = ?", operationID)
	if err := lockForUpdate(tx).Select("id").Where("id = (?) AND tenant_id = 0", beneficiary).First(&user).Error; err != nil {
		return err
	}
	var hold WalletRefundRewardHold
	if err := lockForUpdate(tx).Where("operation_id = ? AND user_id = ?", operationID, user.Id).First(&hold).Error; err != nil {
		return err
	}
	state := "released"
	if commit {
		state = "committed"
	}
	if hold.State == state {
		return nil
	}
	if hold.State != "held" {
		return ErrWalletRefundFunding
	}
	if hold.FundingHolds == walletRefundLegacyRewardFunding {
		if !commit && hold.HeldQuota > 0 {
			tracked, err := walletRefundAccountTracked(tx, hold.UserID)
			if err != nil {
				return err
			}
			if tracked {
				return ErrWalletRefundFunding
			}
			if err := increaseUserQuotaWithDB(tx, hold.UserID, hold.HeldQuota); err != nil {
				return err
			}
		}
	} else {
		var ids []string
		if err := common.UnmarshalJsonStr(hold.FundingHolds, &ids); err != nil {
			return err
		}
		for _, id := range ids {
			if err := FinishWalletRefundRewardFundsTx(tx, hold.UserID, id, commit); err != nil {
				return err
			}
		}
	}
	updates := map[string]any{"state": state}
	if !commit {
		updates["claim_original_id"] = nil
	}
	return walletRefundUpdated(tx.Model(&hold).Where("state = ?", "held").Updates(updates))
}
