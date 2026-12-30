package model

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// QualityBusinessRefund records only post-settlement corrections. A covered
// row advances the business target without crediting funds or the Key again.
type QualityBusinessRefund struct {
	ID              int64  `gorm:"primaryKey"`
	ChargeID        string `gorm:"size:64;not null;uniqueIndex:uq_quality_correction"`
	OperationID     string `gorm:"size:64;not null;uniqueIndex:uq_quality_correction"`
	AllocationKey   string `gorm:"size:64;not null;uniqueIndex:uq_quality_correction"`
	TenantID        int
	UserID          int
	Destination     string `gorm:"size:32;not null"`
	Quota           int64
	CoveredQuota    int64
	PreviousQuota   int64
	TargetQuota     int64
	TokenID         int
	KeyQuota        int64
	KeyUsedQuota    int64
	KeyReviewReason string `gorm:"size:64"`
	CreatedAtMS     int64  `gorm:"column:created_at_ms"`
}

// Validate both the gross debit and the remaining business target. Only a
// fully paid guarantee can cover a subsequent correction without new money.
func qualityBusinessTarget(c QualityCharge, rows []QualityBusinessRefund) (int64, error) {
	if c.ChargedQuota <= 0 || c.ChargedQuota > math.MaxInt32 || c.OtherRefundedQuota < 0 || c.OtherRefundedQuota > c.ChargedQuota ||
		c.RefundedQuota < 0 || c.RefundedQuota > 0 && c.RefundedQuota != c.ChargedQuota-c.OtherRefundedQuota {
		return 0, ErrQualityReview
	}
	remaining := c.ChargedQuota
	other := int64(0)
	for i := 0; i < len(rows); {
		op := rows[i]
		if op.PreviousQuota != remaining || op.TargetQuota >= remaining || op.TargetQuota < 0 || op.OperationID != fmt.Sprintf("target:%d", op.TargetQuota) {
			return 0, ErrQualityReview
		}
		left := remaining - op.TargetQuota
		// Compute the split once at the operation boundary. The wallet
		// compensation line may precede the subscription line.
		current := max(int64(0), c.ChargedQuota-c.PriorEpochQuota-other)
		var restored int64
		for ; i < len(rows) && rows[i].OperationID == op.OperationID; i++ {
			r := rows[i]
			if r.ChargeID != c.ChargeID || r.UserID != c.UserID || r.TenantID != c.TenantID || r.TokenID != c.TokenID ||
				r.PreviousQuota != remaining || r.TargetQuota != op.TargetQuota || r.AllocationKey == "" || r.Quota < 0 || r.Quota > left {
				return 0, ErrQualityReview
			}
			if r.CoveredQuota != 0 {
				if c.RefundedQuota == 0 || r.Quota != 0 || r.CoveredQuota != left || r.AllocationKey != "covered" || r.Destination != "covered" || r.KeyQuota != 0 || r.KeyUsedQuota != 0 || other != c.OtherRefundedQuota {
					return 0, ErrQualityReview
				}
				left = 0
				continue
			}
			if r.Quota == 0 || r.Quota > c.OtherRefundedQuota-other {
				return 0, ErrQualityReview
			}
			if c.Source == "subscription" {
				switch r.Destination {
				case "subscription":
					if r.AllocationKey != fmt.Sprintf("subscription:%d", c.AccountID) || r.Quota > current-restored {
						return 0, ErrQualityReview
					}
					restored += r.Quota
				case "wallet":
					if r.AllocationKey != "expired" {
						return 0, ErrQualityReview
					}
				default:
					return 0, ErrQualityReview
				}
			} else if r.Destination != "wallet" || !c.Tracked && r.AllocationKey != "balance" && !(c.WalletUsageID == "" && strings.HasPrefix(c.ChargeID, "async:task:") && r.AllocationKey == "legacy_balance") {
				return 0, ErrQualityReview
			}
			other += r.Quota
			left -= r.Quota
		}
		if left != 0 || restored > 0 && restored != min(current, remaining-op.TargetQuota) {
			return 0, ErrQualityReview
		}
		remaining = op.TargetQuota
	}
	if other != c.OtherRefundedQuota {
		return 0, ErrQualityReview
	}
	return remaining, nil
}

// A settled receipt freezes the gross Key debit. Business corrections are
// the only operations allowed to reduce its outstanding amount.
func (f *QualityAsyncFunding) matchesDebit(c QualityCharge, rows []QualityBusinessRefund) bool {
	if f.TenantID != int64(c.TenantID) || f.State != "settled" || f.Revision <= 0 || f.BusinessKey != c.BusinessKey ||
		f.UserID != c.UserID || int64(f.SubscriptionID) != c.AccountID || f.TokenID != c.TokenID ||
		f.Epoch != c.Epoch || f.Quota != c.ChargedQuota || f.PriorEpochQuota != c.PriorEpochQuota ||
		f.KeyBudgetKnown != c.KeyBudgetKnown || f.KeyBudget != c.KeyBudget || f.KeyUnlimited != c.KeyUnlimited ||
		f.KeyChargedQuota < 0 || f.KeyChargedQuota > math.MaxInt32 || f.KeyUsedQuota != f.KeyChargedQuota ||
		f.KeyReviewReason != "" && c.KeyReviewReason == "" {
		return false
	}
	remaining := f.KeyChargedQuota
	for _, r := range rows {
		if r.KeyQuota < 0 || r.KeyQuota > remaining || r.KeyUsedQuota != r.KeyQuota ||
			r.KeyQuota > r.PreviousQuota-r.TargetQuota || r.KeyReviewReason != "" && c.KeyReviewReason == "" {
			return false
		}
		remaining -= r.KeyQuota
	}
	return c.KeyChargedQuota == remaining && c.KeyUsedQuota == remaining
}

type taskAdjustmentResult uint8

const (
	taskAdjustNormally taskAdjustmentResult = iota + 1
	taskDifferenceRefunded
	taskRefundCovered
	taskAdjustmentReplayed
)

// The task row is the common mutex with settlement. A completed task can
// only move down. Each absolute target names one stable operation.
func qualityTaskAdjustmentTx(tx *gorm.DB, task *Task, target, tokenTarget int) (taskAdjustmentResult, error) {
	pd := task.PrivateData
	if pd.BillingState != TaskBillingStateCompleted || !qualityFundingReady(tx) || task.TenantID != 0 {
		return taskAdjustNormally, nil
	}
	v2, err := qualityV2Tx(tx)
	if err != nil {
		return 0, err
	}
	if !v2 {
		return taskAdjustNormally, qualityLegacyTaskAdjustmentTx(tx, task, target-task.Quota, tokenTarget-pd.TokenQuota)
	}
	key := fmt.Sprintf("task:%d", task.ID)
	var c QualityCharge
	// Serialize the payer before the debit, just like the settlement worker.
	var owner User
	if err := lockForUpdate(tx).Select("id", "quota").Where("id=? AND tenant_id=0", task.UserId).Take(&owner).Error; err != nil {
		return 0, err
	}
	var f *QualityAsyncFunding
	if pd.BillingSource == TaskBillingSourceSubscription {
		f, err = latestQualityAsyncFundingTx(tx, task.TenantID, key)
		if err != nil {
			return 0, err
		}
		if f == nil || f.State != "settled" || f.UserID != task.UserId || f.SubscriptionID != pd.SubscriptionId || f.TokenID != pd.TokenId {
			return 0, ErrQualityReview
		}
	}
	err = lockForUpdate(tx).Where("tenant_id=0 AND business_key=?", key).Take(&c).Error
	standalone := errors.Is(err, gorm.ErrRecordNotFound)
	if standalone && pd.BillingSource == TaskBillingSourceWallet {
		wallet, err := standaloneQualityWalletTx(tx, task)
		if err != nil {
			return 0, err
		}
		c = *wallet
	} else if standalone {
		if f == nil {
			return taskAdjustNormally, nil
		}
		if f.ChargeID != "" {
			return 0, ErrQualityReview
		}
		// A subscription can be charged before a protected group exists.
		c = QualityCharge{ChargeID: "async:" + key, BusinessKey: key, UserID: task.UserId, Source: "subscription", State: "settled",
			AccountID: int64(f.SubscriptionID), Epoch: f.Epoch, PriorEpochQuota: f.PriorEpochQuota, ChargedQuota: f.Quota,
			TokenID: f.TokenID, KeyUnlimited: f.KeyUnlimited, KeyBudget: f.KeyBudget, KeyBudgetKnown: f.KeyBudgetKnown,
			KeyChargedQuota: f.KeyChargedQuota, KeyUsedQuota: f.KeyUsedQuota, KeyReviewReason: f.KeyReviewReason}
	} else if err != nil {
		return 0, err
	}
	if c.UserID != task.UserId || (c.State != "settled" && c.State != "review") || c.Source != pd.BillingSource ||
		c.AccountID != int64(pd.SubscriptionId) || c.TokenID != pd.TokenId || task.Status != TaskStatusSuccess || common.BatchUpdateEnabled ||
		f != nil && !standalone && f.ChargeID != c.ChargeID {
		return 0, ErrQualityReview
	}
	var rows []QualityBusinessRefund
	if err = tx.Where("charge_id=?", c.ChargeID).Order("id").Find(&rows).Error; err != nil {
		return 0, err
	}
	if standalone {
		if len(rows) == 0 && c.Source == "wallet" && c.WalletUsageID == "" && target > task.Quota {
			// A legacy task without a finalized usage may still need its
			// first upward settlement. Replays after a refund stay fenced.
			return taskAdjustNormally, nil
		}
		for _, r := range rows {
			if r.Quota < 0 || r.Quota > c.ChargedQuota-c.OtherRefundedQuota || r.KeyQuota < 0 || r.KeyQuota > c.KeyChargedQuota || r.KeyUsedQuota < 0 || r.KeyUsedQuota > c.KeyUsedQuota {
				return 0, ErrQualityReview
			}
			c.OtherRefundedQuota += r.Quota
			c.KeyChargedQuota -= r.KeyQuota
			c.KeyUsedQuota -= r.KeyUsedQuota
			if r.KeyReviewReason != "" {
				c.KeyReviewReason = r.KeyReviewReason
			}
		}
	}
	previous, err := qualityBusinessTarget(c, rows)
	if err != nil || previous != int64(task.Quota) || f != nil && !f.matchesDebit(c, rows) {
		return 0, ErrQualityReview
	}
	if int64(target) > previous {
		for _, r := range rows {
			if r.TargetQuota == int64(target) {
				return taskAdjustmentReplayed, nil
			}
		}
	}
	if target < 0 || int64(target) >= previous || tokenTarget < 0 || tokenTarget > pd.TokenQuota ||
		c.KeyReviewReason == "" && c.RefundedQuota == 0 && int64(pd.TokenQuota) != c.KeyChargedQuota {
		return 0, ErrQualityReview
	}
	amount := previous - int64(target)
	op := fmt.Sprintf("target:%d", target)
	now := time.Now().UnixMilli()
	receipt := QualityBusinessRefund{TenantID: c.TenantID, UserID: c.UserID, ChargeID: c.ChargeID, OperationID: op, PreviousQuota: previous, TargetQuota: int64(target), TokenID: c.TokenID, CreatedAtMS: now}
	if !standalone {
		if err := checkQualityCreditHistory(tx, &c, nil); err != nil {
			return 0, err
		}
	}
	if c.RefundedQuota > 0 {
		receipt.AllocationKey, receipt.Destination, receipt.CoveredQuota = "covered", "covered", amount
		return taskRefundCovered, tx.Create(&receipt).Error
	}
	keyDelta := int64(pd.TokenQuota - tokenTarget)
	return taskDifferenceRefunded, c.refundTaskDifferenceTx(tx, &owner, receipt, keyDelta, standalone)
}

// The task and payer are locked. Only an uncovered correction moves money.
func (c *QualityCharge) refundTaskDifferenceTx(tx *gorm.DB, owner *User, receipt QualityBusinessRefund, keyDelta int64, standalone bool) error {
	amount := receipt.PreviousQuota - receipt.TargetQuota
	var err error
	var parts []qualityAllocation
	switch c.Source {
	case "subscription":
		parts, err = qualityReturnSubscriptionTx(tx, c, amount, receipt.CreatedAtMS/1000, c.ChargeID+":"+receipt.OperationID)
	case "wallet":
		parts, err = postQualityWalletRefundTx(tx, c, owner, amount, "business_refund")
	default:
		return ErrQualityReview
	}
	if err != nil {
		return err
	}
	if keyDelta > 0 && c.KeyReviewReason == "" {
		if keyDelta > c.KeyChargedQuota || keyDelta > c.KeyUsedQuota || keyDelta > amount {
			return ErrQualityReview
		}
		partial := *c
		partial.KeyChargedQuota, partial.KeyUsedQuota = keyDelta, keyDelta
		if err = qualityRestoreTokenTx(tx, &partial); err != nil {
			return err
		}
		c.KeyReviewReason = partial.KeyReviewReason
		if partial.KeyReviewReason == "" {
			c.KeyChargedQuota -= keyDelta
			c.KeyUsedQuota -= keyDelta
			receipt.KeyQuota, receipt.KeyUsedQuota = keyDelta, keyDelta
		}
	}
	receipt.KeyReviewReason = c.KeyReviewReason
	left := amount
	for _, part := range parts {
		if part.quota <= 0 || part.quota > left {
			return ErrQualityReview
		}
		row := receipt
		row.AllocationKey, row.Destination, row.Quota = part.key, part.destination, part.quota
		if standalone && c.Source == "wallet" && c.WalletUsageID == "" {
			row.AllocationKey = "legacy_balance"
		}
		if err = tx.Create(&row).Error; err != nil {
			return err
		}
		left -= part.quota
		// The Key belongs to the operation, recorded once on its first line.
		receipt.KeyQuota, receipt.KeyUsedQuota = 0, 0
	}
	if left != 0 {
		return ErrQualityReview
	}
	if standalone {
		return nil
	}
	return qualityChanged(tx.Model(c).Where("refunded_quota=0 AND other_refunded_quota=?", c.OtherRefundedQuota).Updates(map[string]any{
		"other_refunded_quota": c.OtherRefundedQuota + amount, "key_charged_quota": c.KeyChargedQuota, "key_used_quota": c.KeyUsedQuota,
		"key_review_reason": c.KeyReviewReason, "updated_at_ms": receipt.CreatedAtMS, "next_check_ms": 0,
	}))
}
