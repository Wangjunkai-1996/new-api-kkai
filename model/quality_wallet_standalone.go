package model

import (
	"errors"
	"fmt"

	"gorm.io/gorm"
)

// A completed wallet task outside the guarantee still owns its original
// settlement. The caller holds both task and payer locks and reconciles past
// corrections against task.Quota before releasing any funds.
func standaloneQualityWalletTx(tx *gorm.DB, task *Task) (*QualityCharge, error) {
	key := fmt.Sprintf("task:%d", task.ID)
	id := "async:" + key
	enabled := WalletRefundTrackingEnabled()
	installed, err := qualityWalletLedgerInstalled(tx)
	if err != nil {
		return nil, err
	}
	var usage WalletRefundUsage
	var tracked bool
	if installed {
		var err error
		tracked, err = walletRefundAccountTracked(tx, task.UserId)
		if err != nil {
			return nil, err
		}
		if tracked && !enabled {
			return nil, ErrQualityReview
		}
		err = lockForUpdate(tx).Where("request_id=?", key).Take(&usage).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
		if !tracked {
			var orphan WalletRefundUsageAllocation
			result := tx.Select("id").Where("request_id=? AND quota<>0", key).Limit(1).Find(&orphan)
			if result.Error != nil {
				return nil, result.Error
			}
			if result.RowsAffected != 0 {
				return nil, ErrQualityReview
			}
		}
	}
	if usage.RequestID == "" {
		if tracked {
			return nil, ErrQualityReview
		}
		// A pre-tracking wallet debit has no usage row. The locked task
		// supplies the first target. Every later operation must reconcile
		// against the first correction, even with tracking switched off.
		var prior QualityBusinessRefund
		result := tx.Where("charge_id=?", id).Order("id").Limit(1).Find(&prior)
		if result.Error != nil {
			return nil, result.Error
		}
		gross := int64(task.Quota)
		if result.RowsAffected != 0 {
			if prior.AllocationKey != "legacy_balance" {
				return nil, ErrQualityReview
			}
			gross = prior.PreviousQuota
		}
		c := QualityCharge{ChargeID: id, BusinessKey: key, UserID: task.UserId, Source: TaskBillingSourceWallet, State: "settled", ChargedQuota: gross, TokenID: task.PrivateData.TokenId}
		return standaloneWalletKey(tx, task, &c)
	}
	// Only synchronous relays can overdraw. A task with unfunded quota or
	// without a final settlement cannot prove its original debit.
	if usage.UserID != task.UserId || usage.State != "settle" || usage.UnfundedQuota != 0 || usage.Quota != usage.FinalQuota {
		return nil, ErrQualityReview
	}
	pd := task.PrivateData
	c := QualityCharge{ChargeID: id, BusinessKey: key, UserID: task.UserId, Source: TaskBillingSourceWallet,
		State: "settled", WalletUsageID: key, Tracked: tracked, ChargedQuota: usage.FinalQuota, TokenID: pd.TokenId}
	return standaloneWalletKey(tx, task, &c)
}

func standaloneWalletKey(tx *gorm.DB, task *Task, c *QualityCharge) (*QualityCharge, error) {
	pd := task.PrivateData
	if !pd.TokenBilling && pd.TokenQuota == 0 {
		return c, nil
	}
	if !pd.TokenBilling || pd.TokenId <= 0 || pd.TokenQuota != task.Quota {
		c.KeyReviewReason = "missing_key_budget"
		return c, nil
	}
	c.KeyChargedQuota, c.KeyUsedQuota = c.ChargedQuota, c.ChargedQuota
	return c, c.verifyKeyHold(tx)
}
