package model

import (
	"errors"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// CheckQualityChargeEvidence is strictly read-only. In particular it never
// runs a money mutation inside a rollback-only "simulation" transaction.
func CheckQualityChargeEvidence(tx *gorm.DB, c QualityCharge) error {
	if tx == nil || common.BatchUpdateEnabled || c.TenantID != 0 || c.UserID <= 0 || c.GroupUID == "" || !c.GPT || c.State != "settled" || c.SentAtMS <= 0 || c.SettledAtMS <= 0 || c.RequestID == "" || c.ChargedQuota <= 0 || c.OtherRefundedQuota < 0 || c.OtherRefundedQuota > c.ChargedQuota || c.RefundedQuota < 0 || c.RefundedQuota > c.ChargedQuota-c.OtherRefundedQuota || c.KeyUsedQuota < 0 || c.KeyChargedQuota < 0 {
		return ErrQualityReview
	}
	var payer User
	if err := tx.Select("id", "quota").Where("id=? AND tenant_id=?", c.UserID, c.TenantID).Take(&payer).Error; err != nil {
		return qualityEvidenceError(err)
	}
	if c.TokenID <= 0 && (c.KeyUsedQuota != 0 || c.KeyChargedQuota != 0) {
		return ErrQualityReview
	}
	if c.TokenID > 0 {
		var token Token
		err := tx.Unscoped().Select("user_id", "tenant_id").Where("id=?", c.TokenID).Take(&token).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err == nil && (token.UserId != c.UserID || token.TenantID != 0) {
			return ErrQualityReview
		}
	}
	kind, key, ok := strings.Cut(c.BusinessKey, ":")
	if !ok || key == "" {
		return ErrQualityReview
	}
	switch kind {
	case "relay", "realtime":
		if err := checkBillingReceiptTx(tx, &c); err != nil {
			return err
		}
		// The ordinary path writes all of these values inside the balance
		// transaction, including zero-delta completion and trusted requests.
		if c.Attempt < 1 || c.AssessedQuota < c.ChargedQuota || kind == "relay" && key != c.RequestID {
			return ErrQualityReview
		}
		if c.TokenID > 0 && c.KeyReviewReason == "" && (!c.KeyBudgetKnown || c.KeyUsedQuota != c.AssessedQuota || c.KeyChargedQuota != c.AssessedQuota) {
			return ErrQualityReview
		}
		if c.Source == "subscription" && kind == "relay" {
			var r SubscriptionPreConsumeRecord
			if err := tx.Where("request_id=? AND user_id=?", c.RequestID, c.UserID).Take(&r).Error; err != nil {
				return qualityEvidenceError(err)
			}
			if r.Status != "settled" || int64(r.UserSubscriptionId) != c.AccountID || r.PreConsumed <= 0 || r.PreConsumed > c.ReservedQuota {
				return ErrQualityReview
			}
		} else if (c.Source != "wallet" && c.Source != "subscription") || c.AssessedQuota != c.ChargedQuota {
			return ErrQualityReview
		}
	case "membership":
		var r MembershipBillingRecord
		if err := tx.Where("request_id=? AND user_id=?", key, c.UserID).Take(&r).Error; err != nil {
			return qualityEvidenceError(err)
		}
		if r.State != "settled" || r.ChargedQuota != c.ChargedQuota || r.Source != c.Source || r.AccountID != c.AccountID || r.TokenID != c.TokenID || r.GroupKey != c.GroupKey {
			return ErrQualityReview
		}
	case "task":
		id, err := strconv.ParseInt(key, 10, 64)
		if err != nil || id <= 0 {
			return ErrQualityReview
		}
		var r Task
		if err := tx.Where("id=? AND user_id=? AND tenant_id=0", id, c.UserID).Take(&r).Error; err != nil {
			return qualityEvidenceError(err)
		}
		if r.PrivateData.BillingState != TaskBillingStateCompleted || r.Status != TaskStatusSuccess || int64(r.Quota) != c.ChargedQuota-c.OtherRefundedQuota || int64(r.PrivateData.TokenQuota) != c.KeyChargedQuota || r.PrivateData.BillingSource != c.Source || r.PrivateData.TokenId != c.TokenID || int64(r.PrivateData.SubscriptionId) != c.AccountID {
			return ErrQualityReview
		}
	case "image":
		id, err := strconv.ParseInt(key, 10, 64)
		if err != nil || id <= 0 {
			return ErrQualityReview
		}
		var r KKAIImageGeneration
		if err := tx.Where("id=? AND user_id=?", id, c.UserID).Take(&r).Error; err != nil {
			return qualityEvidenceError(err)
		}
		if r.BillingState != ImageGenerationBillingStateSettled || int64(r.FinalQuota) != c.ChargedQuota || r.BillingSource != c.Source || int64(r.SubscriptionID) != c.AccountID {
			return ErrQualityReview
		}
	default:
		return ErrQualityReview
	}
	switch c.Source {
	case "wallet":
		if !c.Tracked {
			if WalletRefundTrackingEnabled() {
				tracked, err := walletRefundAccountTracked(tx, c.UserID)
				if err != nil {
					return err
				}
				if tracked {
					return ErrQualityReview
				}
			}
			return nil
		}
		if !WalletRefundTrackingEnabled() || c.OtherRefundedQuota != 0 {
			return ErrQualityReview
		}
		var u WalletRefundUsage
		if err := tx.Where("request_id=? AND user_id=?", c.WalletUsageID, c.UserID).Take(&u).Error; err != nil {
			return qualityEvidenceError(err)
		}
		if u.State != "settle" || u.FinalQuota != c.ChargedQuota || u.UnfundedQuota < 0 || u.UnfundedQuota > u.FinalQuota || u.UnfundedQuota > 0 && payer.Quota > -u.UnfundedQuota {
			return ErrQualityReview
		}
		var splits []WalletRefundUsageAllocation
		if err := tx.Where("request_id=? AND quota>0", u.RequestID).Find(&splits).Error; err != nil {
			return err
		}
		left := u.FinalQuota - u.UnfundedQuota
		for _, s := range splits {
			var lot WalletRefundFundingLot
			if err := tx.Where("id=? AND user_id=?", s.LotID, c.UserID).Take(&lot).Error; err != nil {
				return qualityEvidenceError(err)
			}
			if !lot.balanced() || s.Quota > left || lot.ConsumedQuota < s.Quota || lot.FrozenQuota > 0 {
				return ErrQualityReview
			}
			left -= s.Quota
		}
		if left != 0 {
			return ErrQualityReview
		}
	case "membership":
		var a MembershipAccount
		if c.AccountID <= 0 {
			return ErrQualityReview
		}
		if err := tx.Where("id=? AND user_id=?", c.AccountID, c.UserID).Take(&a).Error; err != nil {
			return qualityEvidenceError(err)
		}
	case "subscription":
		if c.AccountID <= 0 || c.Epoch < 0 || c.PriorEpochQuota < 0 || c.PriorEpochQuota > c.ChargedQuota {
			return ErrQualityReview
		}
		var sub UserSubscription
		err := tx.Where("id=?", c.AccountID).Take(&sub).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err == nil && sub.UserId != c.UserID {
			return ErrQualityReview
		}
	default:
		return ErrQualityReview
	}
	return nil
}

func qualityEvidenceError(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) || errors.Is(err, ErrWalletRefundFunding) || errors.Is(err, ErrUserQuotaOverflow) {
		return ErrQualityReview
	}
	return err
}
