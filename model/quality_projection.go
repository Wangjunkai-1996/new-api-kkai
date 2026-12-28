package model

import (
	"errors"

	"gorm.io/gorm"
)

// These decisions are shared with the locked posting path. The preview
// reads only committed balances and never reserves a user's entitlements.
func qualityMemberWallet(a MembershipAccount, current, amount, now int64) (int64, error) {
	if a.ExpiresAt <= now || current != a.ID || a.Status == MembershipExpired {
		return amount, nil
	}
	if a.AmountUsed < amount || (a.Status != MembershipActive && a.Status != MembershipExhausted) {
		return 0, ErrQualityReview
	}
	return 0, nil
}

func qualitySubscriptionWallet(c *QualityCharge, sub UserSubscription, epoch, amount, now int64) (int64, error) {
	if epoch < c.Epoch || c.PriorEpochQuota < 0 || c.PriorEpochQuota > c.ChargedQuota {
		return 0, ErrQualityReview
	}
	if sub.Status != "active" || sub.EndTime <= now || epoch != c.Epoch || sub.NextResetTime > 0 && sub.NextResetTime <= now {
		return amount, nil
	}
	if c.PriorEpochQuota > 0 && c.OtherRefundedQuota > 0 || c.PriorEpochQuota > amount || sub.AmountUsed < amount-c.PriorEpochQuota {
		return 0, ErrQualityReview
	}
	return c.PriorEpochQuota, nil
}

func projectedQualityWallet(tx *gorm.DB, c *QualityCharge, amount, at int64) (int64, error) {
	switch c.Source {
	case "wallet":
		return amount, nil
	case "membership":
		var a MembershipAccount
		if err := tx.Take(&a, "id=? AND user_id=?", c.AccountID, c.UserID).Error; err != nil {
			return 0, qualityEvidenceError(err)
		}
		var state MembershipUserState
		if err := tx.Take(&state, "user_id=?", c.UserID).Error; err != nil {
			return 0, qualityEvidenceError(err)
		}
		return qualityMemberWallet(a, state.CurrentAccountID, amount, at)
	case "subscription":
		var sub UserSubscription
		if err := tx.Take(&sub, "id=?", c.AccountID).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, err
		}
		if sub.Id != 0 && sub.UserId != c.UserID {
			return 0, ErrQualityReview
		}
		var e QualitySubscriptionEpoch
		if err := tx.Take(&e, "subscription_id=?", c.AccountID).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, err
		}
		return qualitySubscriptionWallet(c, sub, e.Epoch, amount, at)
	}
	return 0, ErrQualityReview
}
