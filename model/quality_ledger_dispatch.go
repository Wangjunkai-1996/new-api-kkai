package model

import (
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
)

// BeginQualityAttempt replaces the previous attempt BEFORE every physical
// dispatch. A late callback may never attach to a newer retry.
func BeginQualityAttempt(o QualityOrigin, source string, accountID int64) (*QualityCharge, error) {
	if !QualityReady() || o.TenantID != 0 || o.BusinessKey == "" {
		return nil, nil
	}
	var out *QualityCharge
	err := DB.Transaction(func(tx *gorm.DB) error {
		o.CrossGroup = false
		next, err := o.charge(tx)
		if err != nil {
			return err
		}
		var c QualityCharge
		err = lockForUpdate(tx).Where("tenant_id = ? AND business_key = ?", o.TenantID, o.BusinessKey).Take(&c).Error
		newAttempt := errors.Is(err, gorm.ErrRecordNotFound)
		if newAttempt {
			if next == nil {
				return nil
			}
			c = *next
			c.Source = source
			c.AccountID = accountID
			if source == "subscription" && accountID > 0 {
				c.Epoch, err = qualityEpochTx(tx, int(accountID), false)
				if err != nil {
					return err
				}
			}
			if c.TokenID > 0 {
				var token Token
				err := tx.Where("id = ? AND user_id = ? AND tenant_id = ?", o.TokenID, o.UserID, o.TenantID).Take(&token).Error
				if err == nil {
					c.recordToken(&token)
				} else if !errors.Is(err, gorm.ErrRecordNotFound) {
					return err
				}
			}
			if err := tx.Create(&c).Error; err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		previous := c.State
		if previous == "excluded" && (c.GPT || c.TokenID != o.TokenID || c.BusinessKey != "relay:"+o.RequestID ||
			c.SettledAtMS != 0 || c.ReservedQuota != 0 || c.ChargedQuota != 0 || c.WalletUsageID != "") {
			return ErrQualityReview
		}
		if (previous != "awaiting_charge" && previous != "excluded") || c.UserID != o.UserID || c.BusinessKey != o.BusinessKey || c.RequestID != o.RequestID {
			return ErrQualityReview
		}
		// An ordinary non-GPT relay has no quality reservation or settlement
		// callback. Keep its exclusion visible without inventing a debit.
		// Never close an existing reservation, even if the route changes.
		if (newAttempt || previous == "excluded") && c.BusinessKey == "relay:"+o.RequestID {
			c.State = "excluded"
			if next != nil && next.GPT {
				c.State = "awaiting_charge"
			}
		}
		c.Attempt++
		c.RetryIndex = o.RetryIndex
		c.NextCheckMS = 0
		c.Model, c.GroupKey, c.GroupUID, c.GPT = o.Model, o.GroupKey, "", false
		if next != nil {
			c.GroupUID, c.GPT = next.GroupUID, next.GPT
		}
		c.SentAtMS = 0
		c.ReviewReason = ""
		c.UpdatedAtMS = time.Now().UnixMilli()
		out = &c
		return qualityChanged(tx.Model(&c).Where("attempt = ? AND state = ?", c.Attempt-1, previous).Select("*").Updates(&c))
	})
	return out, err
}

func FinishQualityAttempt(c *QualityCharge, sentAtMS int64, ambiguous bool) error {
	if c == nil {
		return nil
	}
	reason := ""
	if ambiguous {
		reason = "ambiguous_dispatch"
	} else if sentAtMS <= 0 {
		reason = "missing_dispatch"
	}
	attempt := func() *gorm.DB {
		return DB.Model(&QualityCharge{}).Where("charge_id = ? AND tenant_id = ? AND user_id = ? AND attempt = ?", c.ChargeID, c.TenantID, c.UserID, c.Attempt)
	}
	result := attempt().Where("state IN ? AND sent_at_ms = 0 AND review_reason = ''", []string{"awaiting_charge", "excluded"}).
		Updates(map[string]any{"next_check_ms": 0, "sent_at_ms": sentAtMS, "review_reason": reason, "updated_at_ms": time.Now().UnixMilli()})
	if result.Error != nil || result.RowsAffected > 0 {
		return result.Error
	}
	// Accept an identical callback after a lost commit response, but never
	// replace earlier ambiguity or attach a late callback to another retry.
	var matches int64
	if err := attempt().Where("sent_at_ms = ? AND review_reason = ?", sentAtMS, reason).Count(&matches).Error; err != nil {
		return err
	}
	if matches != 1 {
		return ErrQualityReview
	}
	return nil
}

// Durable billing is authoritative even when settlement is performed by a
// recovery worker days after the HTTP handler has returned.
func captureQualityDurableTx(tx *gorm.DB, businessKey string, userID int, source, usage string, accountID, actual int64, tokenID int, keyDebit, keyUsed int64, release bool) error {
	if !QualityReady() {
		return nil
	}
	var c QualityCharge
	err := lockForUpdate(tx).Where("tenant_id = ? AND business_key = ?", 0, businessKey).Take(&c).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if c.UserID != userID || c.BusinessKey != businessKey {
		return ErrQualityReview
	}
	if c.State != "awaiting_charge" {
		if c.ChargedQuota == actual && c.Source == source {
			return nil
		}
		return ErrQualityReview
	}
	c.Source, c.AccountID, c.AssessedQuota = source, accountID, actual
	c.TokenID, c.KeyChargedQuota, c.KeyUsedQuota = tokenID, keyDebit, keyUsed
	if source == "wallet" {
		c.WalletUsageID = usage
		if WalletRefundTrackingEnabled() {
			c.Tracked, err = walletRefundAccountTracked(tx, c.UserID)
			if err != nil {
				return err
			}
		}
	} else if source == "subscription" {
		epoch, err := qualityEpochTx(tx, int(accountID), false)
		if err != nil {
			return err
		}
		if epoch != c.Epoch {
			c.ReviewReason = "async_reset"
		}
	}
	return closeQualityChargeTx(tx, &c, actual, release)
}

func captureQualityMembershipTx(tx *gorm.DB, r *MembershipBillingRecord) error {
	if !QualityReady() {
		return nil
	}
	source, usage := "membership", ""
	if r.Source == MembershipWalletSource {
		source, usage = "wallet", walletRefundUsageKey("membership", r.RequestID)
	}
	var debit, used int64
	if r.TokenReserved > 0 {
		used = r.ChargedQuota + r.TokenUsedRefundUnapplied
		if r.TokenQuotaDebited {
			debit = r.ChargedQuota + r.TokenRefundUnapplied
		}
	}
	return captureQualityDurableTx(tx, "membership:"+r.RequestID, r.UserID, source, usage, r.AccountID, r.ChargedQuota, r.TokenID, debit, used, r.State == "released")
}

func captureQualityTaskTx(tx *gorm.DB, task *Task, release bool) error {
	if task.PrivateData.MembershipBillingRequestID != "" || task.TenantID != 0 {
		return nil
	}
	pd := task.PrivateData
	return captureQualityDurableTx(tx, fmt.Sprintf("task:%d", task.ID), task.UserId, pd.BillingSource, fmt.Sprintf("task:%d", task.ID), int64(pd.SubscriptionId), int64(task.Quota), pd.TokenId, int64(pd.TokenQuota), int64(pd.TokenQuota), release)
}

func captureQualityImageTx(tx *gorm.DB, g *KKAIImageGeneration, release bool) error {
	if g.BillingSource == MembershipSource || g.BillingSource == ImageMembershipWalletSource {
		return nil
	}
	key := fmt.Sprintf("image:%d", g.ID)
	return captureQualityDurableTx(tx, key, g.UserID, g.BillingSource, key, int64(g.SubscriptionID), int64(g.FinalQuota), 0, 0, 0, release)
}

func FindQualityAttempt(o QualityOrigin) (*QualityCharge, error) {
	var c QualityCharge
	err := DB.Where("tenant_id = ? AND user_id = ? AND business_key = ?", o.TenantID, o.UserID, o.BusinessKey).Take(&c).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &c, err
}

// A terminal task adjustment is an independent refund. The task is already
// locked by AdjustTaskBillingWithAudit; persist the new net target in that
// same transaction. Late increases need a new receipt and cannot silently
// mutate a charge which was already included in settlement.
func qualityTaskAdjustmentTx(tx *gorm.DB, task *Task, fundingDelta, tokenDelta int) error {
	if !QualityReady() || task.TenantID != 0 || task.PrivateData.BillingState != TaskBillingStateCompleted {
		return nil
	}
	var c QualityCharge
	err := lockForUpdate(tx).Where("tenant_id=0 AND business_key=?", fmt.Sprintf("task:%d", task.ID)).Take(&c).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if !c.GPT || c.GroupUID == "" {
		return nil
	}
	if c.UserID != task.UserId || c.State != "settled" || c.RefundedQuota != 0 || fundingDelta > 0 || tokenDelta > 0 || c.Tracked || c.ChargedQuota-c.OtherRefundedQuota != int64(task.Quota) || c.KeyChargedQuota != int64(task.PrivateData.TokenQuota) || int64(tokenDelta) < -c.KeyChargedQuota || int64(tokenDelta) < -c.KeyUsedQuota {
		return ErrQualityReview
	}
	if c.Source == "subscription" {
		var sub UserSubscription
		if err := lockForUpdate(tx).Where("id=? AND user_id=?", c.AccountID, c.UserID).Take(&sub).Error; err != nil {
			return err
		}
		epoch, err := qualityEpochTx(tx, sub.Id, false)
		if err != nil {
			return err
		}
		if epoch != c.Epoch || sub.AmountUsed < -int64(fundingDelta) {
			return ErrQualityReview
		}
	}
	return qualityChanged(tx.Model(&c).Where("refunded_quota=0 AND other_refunded_quota=?", c.OtherRefundedQuota).Updates(map[string]any{
		"next_check_ms":        0,
		"other_refunded_quota": c.OtherRefundedQuota - int64(fundingDelta),
		"key_charged_quota":    c.KeyChargedQuota + int64(tokenDelta),
		"key_used_quota":       c.KeyUsedQuota + int64(tokenDelta),
		"updated_at_ms":        time.Now().UnixMilli(),
	}))
}
