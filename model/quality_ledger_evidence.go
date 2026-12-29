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
	return page.checkDebit(c)
}

func (p *qualityEvidencePage) check(c QualityCharge) error {
	if !validQualityEvidence(c) {
		return ErrQualityReview
	}
	return p.checkDebit(c)
}

func (p *qualityEvidencePage) checkDebit(c QualityCharge) error {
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
	original := c
	if c.ReviewReason == "dispatch_verified" {
		r := p.verified[c.ChargeID]
		if !p.proofs[c.ChargeID].matches(c, r) {
			return ErrQualityReview
		}
		original.SentAtMS = r.StartAtMS
	}
	kind, key, ok := strings.Cut(c.BusinessKey, ":")
	if !ok || key == "" {
		return ErrQualityReview
	}
	switch kind {
	case "relay", "realtime":
		// V1 numbered turns by arrival order. Its atomic receipt repeats
		// the same ambiguous manual/VAD dispatch timestamp.
		if kind == "realtime" && strings.Contains(key, ":") {
			return ErrQualityReview
		}
		if kind == "relay" {
			// A fixed-price or tiered v1 socket may include automatic turns
			// outside the incident. A deployment alias cannot prove HTTP.
			if proof := p.proofs[c.ChargeID]; proof != nil {
				if !proof.matchesDispatch(c) {
					return ErrQualityReview
				}
			} else if !p.httpRoutes[c.RequestID].matches(c) {
				return ErrQualityReview
			}
		}
		if receipt := p.receipts[c.BusinessKey]; receipt == nil || *receipt != *qualityReceipt(&original) {
			return ErrQualityReview
		}
		// The ordinary path writes all of these values inside the balance
		// transaction, including zero-delta completion and trusted requests.
		if c.Attempt < 1 || c.AssessedQuota < c.ChargedQuota || kind == "relay" && key != c.RequestID {
			return ErrQualityReview
		}
		if c.TokenID > 0 && c.KeyReviewReason == "" && (c.KeyUsedQuota != c.AssessedQuota || c.KeyChargedQuota != c.AssessedQuota) {
			return ErrQualityReview
		}
		if c.Source == "subscription" && kind == "relay" {
			r := p.reservations[c.RequestID]
			if r == nil || r.UserId != c.UserID || r.Status != "settled" || int64(r.UserSubscriptionId) != c.AccountID || r.PreConsumed <= 0 || r.PreConsumed > c.ReservedQuota ||
				c.ReviewReason == "dispatch_verified" && (r.CreatedAt <= 0 || c.SentAtMS/1000 < r.CreatedAt) {
				return ErrQualityReview
			}
			hold := p.async[c.BusinessKey]
			if hold == nil {
				// A historical manual reset need not change last_reset_time.
				// Only a proven later reset or expiry has an unambiguous route.
				epoch := p.epochs[c.AccountID]
				if sub := p.subscriptions[c.AccountID]; sub != nil && sub.Status == "active" && sub.LastResetTime <= c.SettledAtMS/1000 && (epoch == nil || epoch.Epoch <= c.Epoch) {
					return ErrQualityReview
				}
			} else if hold.State != "relay_hold" || hold.Revision != 1 || hold.UserID != c.UserID || hold.ChargeID != c.ChargeID || hold.TokenID != c.TokenID ||
				int64(hold.SubscriptionID) != c.AccountID || hold.Quota != r.PreConsumed || hold.Epoch < 0 || hold.Epoch > c.Epoch {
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
		businessTarget, err := qualityBusinessTarget(c, p.business[c.ChargeID])
		if err != nil {
			return err
		}
		if r == nil || r.UserID != c.UserID || r.BillingState != TaskBillingStateCompleted || r.Status != TaskStatusSuccess ||
			r.Quota != businessTarget || c.KeyReviewReason == "" && c.RefundedQuota == 0 && r.TokenQuota != c.KeyChargedQuota ||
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
		_, err := p.wallet.plan(c, p.business[c.ChargeID], c.ChargedQuota-c.OtherRefundedQuota)
		return err
	case "membership":
		if a := p.accounts[c.AccountID]; c.AccountID <= 0 || a == nil || a.UserID != c.UserID {
			return ErrQualityReview
		}
	case "subscription":
		if c.AccountID <= 0 || c.Epoch < 0 || c.PriorEpochQuota < 0 || c.PriorEpochQuota > c.ChargedQuota {
			return ErrQualityReview
		}
		sub := p.subscriptions[c.AccountID]
		if sub != nil && sub.UserId != c.UserID {
			return ErrQualityReview
		}
		if kind == "task" || kind == "image" {
			f := p.async[c.BusinessKey]
			if f == nil {
				// A missing split must never authorize a credit against current
				// usage. A definitively expired original entitlement has one route.
				if sub == nil || sub.Status != "expired" || sub.EndTime <= 0 || c.OtherRefundedQuota != 0 ||
					c.ReviewReason == "dispatch_verified" && sub.EndTime > p.verified[c.ChargeID].ResolvedAtMS/1000 {
					return ErrQualityReview
				}
			} else if f.ChargeID != c.ChargeID || !f.matchesDebit(c, p.business[c.ChargeID]) {
				return ErrQualityReview
			}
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
