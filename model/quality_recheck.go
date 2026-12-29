package model

import (
	"errors"

	"gorm.io/gorm"
)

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
	if c.ChargeID != r.ChargeID || c.GroupUID == "" || c.GroupUID != r.GroupUID || c.RefundedQuota != 0 ||
		c.SettledAtMS <= 0 || c.ChargedQuota <= 0 {
		return ErrQualityCoverage
	}
	if c.State == "settled" {
		// Closing a funding conflict without checking the debit merely
		// reopens the same review on every scheduled run.
		if c.SentAtMS <= 0 || !c.GPT {
			return ErrQualityCoverage
		}
		if err := checkQualityCreditHistory(tx, &c, nil); err != nil {
			return err
		}
		if err := validateQualityRecheck(tx, c, r.ResolvedAtMS); err != nil {
			return err
		}
		if err := tx.Save(r).Error; err != nil {
			return err
		}
		return tx.Model(&c).UpdateColumn("next_check_ms", 0).Error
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
	if !proof.matches(c, r) {
		return ErrQualityCoverage
	}
	c.ReviewReason, c.State = "dispatch_verified", "settled"
	c.NextCheckMS, c.UpdatedAtMS = 0, r.ResolvedAtMS
	if err := tx.Save(r).Error; err != nil {
		return err
	}
	if err := validateQualityRecheck(tx, c, r.ResolvedAtMS); err != nil {
		return err
	}
	return qualityChanged(tx.Model(&c).Where("state='review' AND refunded_quota=0").Select("*").Updates(&c))
}

func validateQualityRecheck(tx *gorm.DB, c QualityCharge, nowMS int64) error {
	page, err := loadQualityEvidence(tx, []QualityCharge{c}, true)
	if err != nil {
		return qualityEvidenceError(err)
	}
	if !c.GPT {
		// An archived non-GPT decision also needs a matching real debit.
		// It can never be passed to replay or the payment path.
		return page.checkDebit(c)
	}
	_, _, err = page.replay(c, nowMS/1000)
	return err
}
