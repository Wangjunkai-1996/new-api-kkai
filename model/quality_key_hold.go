package model

import (
	"strings"

	"gorm.io/gorm"
)

// An asynchronous wallet or membership authorization can precede dispatch.
// Freeze the Key's budget in the same transaction as the original hold.
// The money itself remains in the wallet or membership ledger.
func recordQualityKeyHold(tx *gorm.DB, key string, token *Token, amount int64) error {
	if !qualityFundingReady(tx) || token.TenantID != 0 || amount <= 0 {
		return nil
	}
	budget, known := qualityTokenBudget(token)
	hold := QualityAsyncFunding{BusinessKey: key, UserID: token.UserId, TokenID: token.Id, State: "key_hold",
		KeyUnlimited: token.UnlimitedQuota, KeyBudgetKnown: known, KeyBudget: budget, Quota: amount, KeyUsedQuota: amount}
	if !token.UnlimitedQuota || strings.HasPrefix(key, "task:") {
		hold.KeyChargedQuota = amount
	}
	return hold.appendTx(tx, 0, 0, hold.KeyChargedQuota)
}

// A dispatch snapshot cannot authorize restoring a pre-dispatch hold.
// Postpaid membership is the exception: its debit is made at settlement.
func (c *QualityCharge) verifyKeyHold(tx *gorm.DB) error {
	if c.TokenID <= 0 || c.KeyChargedQuota == 0 && c.KeyUsedQuota == 0 || c.KeyReviewReason != "" {
		return nil
	}
	kind, key, _ := strings.Cut(c.BusinessKey, ":")
	if kind == "membership" {
		var record MembershipBillingRecord
		if err := tx.Select("user_id", "token_id", "token_reserved", "token_quota_debited", "charged_quota", "token_used_refund_unapplied").Take(&record, "request_id=?", key).Error; err != nil {
			return err
		}
		if record.UserID != c.UserID || record.TokenID != c.TokenID {
			return ErrQualityReview
		}
		if record.TokenReserved == 0 {
			return nil
		}
		// An unlimited membership authorization only incremented usage.
		// A v1 record independently proves that counter, never more quota.
		if !record.TokenQuotaDebited && c.KeyChargedQuota == 0 && c.KeyUnlimited &&
			record.TokenUsedRefundUnapplied >= 0 && record.TokenUsedRefundUnapplied <= record.TokenReserved &&
			c.KeyUsedQuota <= record.TokenReserved && c.KeyUsedQuota-record.TokenUsedRefundUnapplied == record.ChargedQuota {
			return nil
		}
	} else if kind != "task" || c.Source != "wallet" {
		return nil
	}
	hold, err := qualityFundingSnapshot(tx, int64(c.TenantID), c.BusinessKey, false)
	if err != nil {
		return err
	}
	if hold == nil && qualityBridgeActive() {
		// No budget was frozen by a pre-bridge v1 membership reservation.
		// Keep the existing release path until those reservations drain.
		return nil
	}
	if hold == nil || hold.State != "key_hold" || !hold.KeyBudgetKnown || hold.UserID != c.UserID || hold.TokenID != c.TokenID {
		c.KeyReviewReason = "missing_key_budget"
		return nil
	}
	if hold.KeyReviewReason != "" {
		c.KeyReviewReason = hold.KeyReviewReason
		return nil
	}
	// For tasks the first actual debit can follow a zero estimate.
	// Only the hold records the governing budget, not the dispatch.
	if kind != "task" && c.KeyBudgetKnown && (c.KeyUnlimited != hold.KeyUnlimited || !hold.KeyUnlimited && c.KeyBudget != hold.KeyBudget) {
		c.KeyReviewReason = "limit_changed"
		return nil
	}
	c.KeyBudgetKnown, c.KeyBudget, c.KeyUnlimited = true, hold.KeyBudget, hold.KeyUnlimited
	return nil
}
