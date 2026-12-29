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
	if tx == nil || !validQualityEvidence(c) {
		return ErrQualityReview
	}
	page, err := loadQualityEvidence(tx, []QualityCharge{c}, false)
	if err != nil {
		return qualityEvidenceError(err)
	}
	return page.check(c)
}

func (p *qualityEvidencePage) check(c QualityCharge) error {
	if !validQualityEvidence(c) {
		return ErrQualityReview
	}
	payer := p.users[c.UserID]
	if payer == nil {
		return ErrQualityReview
	}
	if c.TokenID <= 0 && (c.KeyUsedQuota != 0 || c.KeyChargedQuota != 0) {
		return ErrQualityReview
	}
	if token := p.tokens[c.TokenID]; token != nil && (token.UserId != c.UserID || token.TenantID != 0) {
		return ErrQualityReview
	}
	kind, key, ok := strings.Cut(c.BusinessKey, ":")
	if !ok || key == "" {
		return ErrQualityReview
	}
	switch kind {
	case "relay", "realtime":
		if receipt := p.receipts[c.BusinessKey]; receipt == nil || *receipt != *qualityReceipt(&c) {
			return ErrQualityReview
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
			r := p.reservations[c.RequestID]
			if r == nil || r.UserId != c.UserID || r.Status != "settled" || int64(r.UserSubscriptionId) != c.AccountID || r.PreConsumed <= 0 || r.PreConsumed > c.ReservedQuota {
				return ErrQualityReview
			}
		} else if (c.Source != "wallet" && c.Source != "subscription") || c.AssessedQuota != c.ChargedQuota {
			return ErrQualityReview
		}
	case "membership":
		r := p.members[key]
		if r == nil || r.UserID != c.UserID || r.State != "settled" || r.ChargedQuota != c.ChargedQuota || r.Source != c.Source || r.AccountID != c.AccountID || r.TokenID != c.TokenID || r.GroupKey != c.GroupKey {
			return ErrQualityReview
		}
	case "task":
		id, err := strconv.ParseInt(key, 10, 64)
		if err != nil || id <= 0 {
			return ErrQualityReview
		}
		r := p.tasks[id]
		if r == nil || r.UserID != c.UserID || r.BillingState != TaskBillingStateCompleted || r.Status != TaskStatusSuccess ||
			r.Quota != c.ChargedQuota-c.OtherRefundedQuota || r.TokenQuota != c.KeyChargedQuota ||
			r.BillingSource != c.Source || r.TokenID != c.TokenID || r.SubscriptionID != c.AccountID {
			return ErrQualityReview
		}
	case "image":
		id, err := strconv.ParseInt(key, 10, 64)
		r := p.images[id]
		if err != nil || id <= 0 || r == nil || r.UserID != c.UserID || r.BillingState != ImageGenerationBillingStateSettled ||
			int64(r.FinalQuota) != c.ChargedQuota || r.BillingSource != c.Source || int64(r.SubscriptionID) != c.AccountID {
			return ErrQualityReview
		}
	default:
		return ErrQualityReview
	}
	switch c.Source {
	case "wallet":
		if !c.Tracked {
			if p.funding[c.UserID] != nil {
				return ErrQualityReview
			}
			return nil
		}
		if !WalletRefundTrackingEnabled() || c.OtherRefundedQuota != 0 {
			return ErrQualityReview
		}
		u := p.usages[c.WalletUsageID]
		if u == nil || u.UserID != c.UserID || u.State != "settle" || u.FinalQuota != c.ChargedQuota || u.UnfundedQuota < 0 || u.UnfundedQuota > u.FinalQuota || u.UnfundedQuota > 0 && payer.Quota > -u.UnfundedQuota {
			return ErrQualityReview
		}
		left := u.FinalQuota - u.UnfundedQuota
		for _, s := range p.splits[u.RequestID] {
			lot := p.lots[s.LotID]
			if lot == nil || lot.UserID != c.UserID || !lot.balanced() || s.Quota > left || lot.ConsumedQuota < s.Quota || lot.FrozenQuota > 0 {
				return ErrQualityReview
			}
			left -= s.Quota
		}
		if left != 0 {
			return ErrQualityReview
		}
	case "membership":
		if a := p.accounts[c.AccountID]; c.AccountID <= 0 || a == nil || a.UserID != c.UserID {
			return ErrQualityReview
		}
	case "subscription":
		if c.AccountID <= 0 || c.Epoch < 0 || c.PriorEpochQuota < 0 || c.PriorEpochQuota > c.ChargedQuota {
			return ErrQualityReview
		}
		if sub := p.subscriptions[c.AccountID]; sub != nil && sub.UserId != c.UserID {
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

func validQualityEvidence(c QualityCharge) bool {
	return !common.BatchUpdateEnabled && c.TenantID == 0 && c.UserID > 0 && c.GroupUID != "" && c.GPT &&
		c.State == "settled" && c.SentAtMS > 0 && c.SettledAtMS > 0 && c.RequestID != "" && c.ChargedQuota > 0 &&
		c.OtherRefundedQuota >= 0 && c.OtherRefundedQuota <= c.ChargedQuota &&
		c.RefundedQuota >= 0 && c.RefundedQuota <= c.ChargedQuota-c.OtherRefundedQuota &&
		c.KeyUsedQuota >= 0 && c.KeyChargedQuota >= 0
}
