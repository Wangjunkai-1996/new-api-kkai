package model

import (
	"errors"
	"fmt"
	"strings"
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
			if next.TracksQualityBilling() {
				c.State = "awaiting_charge"
			}
		}
		c.Attempt++
		c.RetryIndex = o.RetryIndex
		c.NextCheckMS = 0
		c.Model, c.GroupKey, c.GroupUID, c.GPT = o.Model, o.GroupKey, "", false
		c.SentAtMS = 0
		c.ReviewReason = ""
		if next != nil {
			c.GroupUID, c.GPT, c.ReviewReason = next.GroupUID, next.GPT, next.ReviewReason
		}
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
	// Keep the transport observation even if updating the charge later
	// fails or races a recovery worker. Only a single confirmed write
	// is eligible for this independent proof.
	if !ambiguous && sentAtMS > 0 {
		if err := recordQualityDispatchProof(c, sentAtMS); err != nil {
			return err
		}
	}
	reason := ""
	if c.ReviewReason == "model_unresolved" {
		// Never let a model recheck accept the first of multiple possible sends.
		reason = c.ReviewReason
		if ambiguous || sentAtMS <= 0 {
			// Mark this callback complete even when it has no usable time.
			reason = "model_unresolved_dispatch"
			sentAtMS = 0
		}
	} else if ambiguous {
		reason = "ambiguous_dispatch"
	} else if sentAtMS <= 0 {
		reason = "missing_dispatch"
	}
	attempt := func() *gorm.DB {
		return DB.Model(&QualityCharge{}).Where("charge_id = ? AND tenant_id = ? AND user_id = ? AND attempt = ?", c.ChargeID, c.TenantID, c.UserID, c.Attempt)
	}
	result := attempt().Where("state IN ? AND sent_at_ms = 0 AND review_reason IN ?", []string{"awaiting_charge", "excluded"}, []string{"", "model_unresolved"}).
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
	if !qualityFundingReady(tx) {
		return nil
	}
	var funding *QualityAsyncFunding
	var err error
	if source == "subscription" {
		funding, err = qualityAsyncSettlementTx(tx, 0, businessKey, userID, int(accountID), actual)
		if err != nil {
			return err
		}
	}
	var c QualityCharge
	err = lockForUpdate(tx).Where("tenant_id = ? AND business_key = ?", 0, businessKey).Take(&c).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		if funding != nil {
			return funding.closeTx(tx, "", release)
		}
		return nil
	}
	if err != nil {
		return err
	}
	if c.UserID != userID || c.BusinessKey != businessKey {
		return ErrQualityReview
	}
	if funding != nil {
		if c.Source != source || c.AccountID != accountID || funding.TokenID != tokenID || c.TokenID != tokenID && funding.KeyBudgetKnown {
			return ErrQualityReview
		}
		if err := funding.closeTx(tx, c.ChargeID, release); err != nil {
			return err
		}
	}
	if c.State != "awaiting_charge" {
		if c.ChargedQuota == actual && c.Source == source && c.AccountID == accountID && c.TokenID == tokenID && (c.State == "released") == (release || actual == 0) {
			return nil
		}
		return ErrQualityReview
	}
	c.Source, c.AccountID, c.AssessedQuota = source, accountID, actual
	c.TokenID, c.KeyChargedQuota, c.KeyUsedQuota = tokenID, keyDebit, keyUsed
	if source == MembershipSource && usage == "" && tokenID > 0 && (keyDebit > 0 || keyUsed > 0) {
		var record MembershipBillingRecord
		if err := tx.Select("token_reserved").Take(&record, "request_id=?", strings.TrimPrefix(businessKey, "membership:")).Error; err != nil {
			return err
		}
		if record.TokenReserved == 0 {
			// Postpaid Key debit and usage can differ. Capture the total
			// budget immediately after the actual mutation under its lock.
			var token Token
			if err := tx.Select("id", "remain_quota", "used_quota", "unlimited_quota").Take(&token, "id=? AND user_id=? AND tenant_id=0", tokenID, userID).Error; err != nil {
				return err
			}
			c.KeyUnlimited = token.UnlimitedQuota
			c.KeyBudget, c.KeyBudgetKnown = qualityTokenBudget(&token)
		}
	}
	if source == "wallet" {
		c.WalletUsageID = usage
		if WalletRefundTrackingEnabled() {
			c.Tracked, err = walletRefundAccountTracked(tx, c.UserID)
			if err != nil {
				return err
			}
		}
	} else if funding != nil {
		c.Epoch, c.PriorEpochQuota = funding.Epoch, funding.PriorEpochQuota
		c.KeyChargedQuota, c.KeyUsedQuota = funding.KeyChargedQuota, funding.KeyUsedQuota
		c.KeyBudgetKnown, c.KeyUnlimited, c.KeyBudget = funding.KeyBudgetKnown, funding.KeyUnlimited, funding.KeyBudget
		if funding.KeyReviewReason != "" {
			c.KeyReviewReason = funding.KeyReviewReason
		}
	} else if source == "subscription" && c.TracksQualityBilling() {
		// A dispatch timestamp or the epoch observed at dispatch does not
		// prove which period funded a legacy reservation.
		// Preserve missing dispatch, alias and ambiguity information.
		// checkDebit separately requires funding evidence for rechecks.
		if c.ReviewReason == "" && c.SentAtMS > 0 {
			c.ReviewReason = "async_reset"
		}
	}
	return closeQualityChargeTx(tx, &c, actual, release)
}

func captureQualityMembershipTx(tx *gorm.DB, r *MembershipBillingRecord) error {
	if !qualityFundingReady(tx) {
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
	if task.PrivateData.MembershipBillingRequestID != "" {
		return nil
	}
	pd := task.PrivateData
	key := fmt.Sprintf("task:%d", task.ID)
	if task.TenantID != 0 {
		if pd.BillingSource != TaskBillingSourceSubscription || !qualityFundingReady(tx) {
			return nil
		}
		f, err := qualityAsyncSettlementTx(tx, task.TenantID, key, task.UserId, pd.SubscriptionId, int64(task.Quota))
		if err != nil || f == nil {
			return err
		}
		return f.closeTx(tx, "", release)
	}
	return captureQualityDurableTx(tx, key, task.UserId, pd.BillingSource, key, int64(pd.SubscriptionId), int64(task.Quota), pd.TokenId, int64(pd.TokenQuota), int64(pd.TokenQuota), release)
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
