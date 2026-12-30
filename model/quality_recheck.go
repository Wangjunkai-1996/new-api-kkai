package model

import (
	"errors"

	"gorm.io/gorm"
)

// A system recheck is never an operator attestation. Only a confirmed
// transport observation can resolve dispatch without an administrator.
const qualityAutoDispatch = "automatic:transport"
const qualityAutoDebit = "automatic:debit"
const qualityVerifiedReviewerSQL = "(qr.actor_id>0 OR (qr.actor_id=0 AND qr.evidence='" + qualityAutoDispatch + "' AND qr.reason IN ('missing_dispatch','async_reset')))"

func autoRecheckQualityCharge(tx *gorm.DB, c *QualityCharge, item *QualityRefundItem, now int64) error {
	if !c.GPT || c.GroupUID == "" || c.RefundedQuota != 0 || c.ChargedQuota <= 0 || c.SettledAtMS <= 0 ||
		c.SettledAtMS > now || item.hasPosting() || c.KeyRestoredQuota != 0 {
		return nil
	}
	switch c.State {
	case "settled":
		if item.State != "review" || c.SentAtMS <= 0 || item.SentAtMS != c.SentAtMS {
			return nil
		}
	case "review":
		if c.ReviewReason != "missing_dispatch" && c.ReviewReason != "async_reset" {
			return nil
		}
	default:
		return nil
	}
	var reviews []QualityReview
	if err := lockForUpdate(tx).Where("tenant_id=0 AND group_uid=? AND charge_id=? AND state='open'", c.GroupUID, c.ChargeID).
		Limit(2).Find(&reviews).Error; err != nil {
		return err
	}
	if len(reviews) != 1 {
		return nil
	}
	r := reviews[0]
	if r.ActorID != 0 || r.StartAtMS != c.SentAtMS || r.ResolvedAtMS != 0 {
		return nil
	}
	if c.State == "settled" {
		if r.Reason != "funding_conflict" && r.Reason != "debit_settlement_failed" {
			return nil
		}
		// Reopening the same conflict preserves its earlier evidence. A
		// past automatic pass is not proof that it is safe to post now.
		if r.Evidence != "" && r.Evidence != qualityAutoDebit {
			return nil
		}
		r.Evidence = qualityAutoDebit
	} else {
		if r.Evidence != "" {
			return nil
		}
		r.Evidence = qualityAutoDispatch
	}
	r.State, r.ResolvedAtMS = "recheck", now
	r.Version++
	// Invalid or incomplete evidence leaves the original review untouched.
	// Storage errors roll back the worker transaction and follow its backoff.
	candidate := *c
	err := verifyQualityReview(tx, &candidate, &r, item)
	if errors.Is(err, ErrQualityCoverage) || errors.Is(err, ErrQualityReview) || errors.Is(err, ErrQualityWalletFrozen) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := saveQualityRecheck(tx, &candidate, &r, c.State == "review"); err != nil {
		return err
	}
	*c = candidate
	return nil
}

// A review requests a re-read. Amounts, payer, model decision, dispatch
// instant and entitlement split never come from the operator's narrative.
func recheckQualityCharge(tx *gorm.DB, r *QualityReview, in QualityCommand) error {
	if in.SentAtMS != 0 || in.PriorEpochOnly {
		return ErrQualityInvalid
	}
	var c QualityCharge
	if err := lockForUpdate(tx).Take(&c, "tenant_id=0 AND charge_id=?", r.ChargeID).Error; err != nil {
		return err
	}
	wasReview := c.State == "review"
	if err := verifyQualityReview(tx, &c, r, nil); err != nil {
		return err
	}
	return saveQualityRecheck(tx, &c, r, wasReview)
}

func saveQualityRecheck(tx *gorm.DB, c *QualityCharge, r *QualityReview, wasReview bool) error {
	if err := tx.Save(r).Error; err != nil {
		return err
	}
	if wasReview {
		return qualityChanged(tx.Model(c).Where("state='review' AND refunded_quota=0").Select("*").Updates(c))
	}
	if r.ActorID == 0 {
		// The worker schedules the next check in this same transaction.
		return nil
	}
	return tx.Model(c).UpdateColumn("next_check_ms", 0).Error
}

// Verify before writing anything. A failed automatic recheck must be able to
// leave the review open and schedule its next read in this same transaction.
func verifyQualityReview(tx *gorm.DB, c *QualityCharge, r *QualityReview, item *QualityRefundItem) error {
	if c.ChargeID != r.ChargeID || c.GroupUID == "" || c.GroupUID != r.GroupUID || c.RefundedQuota != 0 ||
		c.SettledAtMS <= 0 || c.ChargedQuota <= 0 {
		return ErrQualityCoverage
	}
	if err := checkQualityCreditHistory(tx, c, item); err != nil {
		return err
	}
	if c.State == "settled" {
		if c.SentAtMS <= 0 || !c.GPT {
			return ErrQualityCoverage
		}
		return validateQualityRecheck(tx, *c, r, false)
	}
	if c.State != "review" || c.Attempt <= 0 || c.ReviewReason != r.Reason || c.SentAtMS != r.StartAtMS ||
		(r.Reason != "missing_dispatch" && r.Reason != "model_unresolved" && r.Reason != "async_reset") {
		// In particular, an epoch counter does not prove which portion
		// of a historical debit was taken after a reset. A session total
		// or a rejected/multiple write cannot be assigned one timestamp.
		return ErrQualityCoverage
	}
	var proof QualityDispatchProof
	err := tx.Take(&proof, "charge_id=? AND attempt=?", c.ChargeID, c.Attempt).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrQualityCoverage
	}
	if err != nil {
		return err
	}
	if r.Reason == "model_unresolved" || r.Reason == "async_reset" && !c.GPT && proof.Origin == "archive" {
		c.GPT = proof.GPT
	}
	c.SentAtMS, r.EndAtMS = proof.SentAtMS, proof.SentAtMS
	if !proof.matches(*c, r) {
		return ErrQualityCoverage
	}
	c.ReviewReason, c.State = "dispatch_verified", "settled"
	c.NextCheckMS, c.UpdatedAtMS = 0, r.ResolvedAtMS
	return validateQualityRecheck(tx, *c, r, true)
}

func validateQualityRecheck(tx *gorm.DB, c QualityCharge, r *QualityReview, dispatch bool) error {
	page, err := loadQualityEvidence(tx, []QualityCharge{c}, true)
	if err != nil {
		return qualityEvidenceError(err)
	}
	if dispatch {
		page.verified[c.ChargeID] = r
	}
	if !c.GPT {
		// An archived non-GPT decision also needs a matching real debit.
		// It can never be passed to replay or the payment path.
		return page.checkDebit(c)
	}
	_, _, err = page.replay(c, r.ResolvedAtMS/1000)
	return err
}
