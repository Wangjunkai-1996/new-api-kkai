package model

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// QualityDispatchProof is independent of the debit and its mutable projection.
// A confirmed transport write is append-only. An archived attempt, including
// its historical model decision, may be imported by an audited reconciliation
// outside the review API. No user message, credential or raw transport log is
// stored here. An archive reference must identify one final billable write.
type QualityDispatchProof struct {
	ChargeID     string `gorm:"type:varchar(64);primaryKey"`
	Attempt      int    `gorm:"primaryKey;autoIncrement:false"`
	TenantID     int
	UserID       int
	RequestID    string `gorm:"type:varchar(128)"`
	BusinessKey  string `gorm:"type:varchar(160)"`
	RetryIndex   int
	GroupUID     string `gorm:"column:group_uid;type:varchar(64)"`
	GroupKey     string `gorm:"type:varchar(180)"`
	Model        string `gorm:"type:varchar(255)"`
	GPT          bool   `gorm:"column:gpt"`
	StartedAtMS  int64  `gorm:"column:started_at_ms"`
	SentAtMS     int64  `gorm:"column:sent_at_ms"`
	Origin       string `gorm:"type:varchar(24)"`
	Reference    string `gorm:"type:varchar(191)"`
	ModelVersion string `gorm:"type:varchar(128)"`
}

func (QualityDispatchProof) TableName() string { return "quality_dispatch_proofs" }

func transportQualityProof(c *QualityCharge, sentAtMS int64) QualityDispatchProof {
	return QualityDispatchProof{
		ChargeID: c.ChargeID, Attempt: c.Attempt, TenantID: c.TenantID, UserID: c.UserID,
		RequestID: c.RequestID, BusinessKey: c.BusinessKey, RetryIndex: c.RetryIndex,
		GroupUID: c.GroupUID, GroupKey: c.GroupKey, Model: c.Model, GPT: c.GPT,
		StartedAtMS: c.UpdatedAtMS, SentAtMS: sentAtMS, Origin: "transport",
	}
}

func recordQualityDispatchProof(c *QualityCharge, sentAtMS int64) error {
	// The caller still owns the snapshot returned by BeginQualityAttempt.
	// Never reconstruct the lower bound from an updated or settled charge.
	if !c.GPT || c.GroupUID == "" || c.Attempt <= 0 || c.UpdatedAtMS <= 0 || sentAtMS < c.UpdatedAtMS || c.ReviewReason != "" {
		return nil
	}
	proof := transportQualityProof(c, sentAtMS)
	if qualityBridgeActive() {
		return DB.Transaction(func(tx *gorm.DB) error {
			v2, err := qualityV2Tx(tx)
			if err != nil {
				return err
			}
			if v2 {
				return saveQualityProof(tx, proof)
			}
			data, err := common.Marshal(proof)
			if err != nil {
				return err
			}
			op := QualityOperation{Action: bridgeDispatchAction, OperationKey: bridgeReceiptKey(0, c.ChargeID, int64(c.Attempt)), Input: c.ChargeID, Result: string(data)}
			result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&op)
			if result.Error != nil || result.RowsAffected == 1 {
				return result.Error
			}
			var prev QualityOperation
			if err := tx.Where("tenant_id=0 AND actor_id=0 AND action=? AND operation_key=?", op.Action, op.OperationKey).Take(&prev).Error; err != nil {
				return err
			}
			if prev.Input != op.Input || prev.Result != op.Result {
				return ErrQualityReview
			}
			return nil
		})
	}
	return saveQualityProof(DB, proof)
}

func saveQualityProof(db *gorm.DB, proof QualityDispatchProof) error {
	result := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&proof)
	if result.Error != nil || result.RowsAffected == 1 {
		return result.Error
	}
	var existing QualityDispatchProof
	if err := db.Take(&existing, "charge_id=? AND attempt=?", proof.ChargeID, proof.Attempt).Error; err != nil {
		return err
	}
	if existing != proof {
		return ErrQualityReview
	}
	return nil
}

func (p *QualityDispatchProof) matchesDispatch(c QualityCharge) bool {
	if p == nil || c.Attempt <= 0 || c.ChargeID != p.ChargeID || c.Attempt != p.Attempt ||
		c.TenantID != p.TenantID || c.UserID != p.UserID || c.RequestID != p.RequestID ||
		c.BusinessKey != p.BusinessKey || c.RetryIndex != p.RetryIndex || c.GroupUID != p.GroupUID ||
		c.GroupKey != p.GroupKey || c.Model != p.Model || c.GPT != p.GPT ||
		c.SentAtMS != p.SentAtMS || p.StartedAtMS <= 0 || p.SentAtMS < p.StartedAtMS ||
		p.SentAtMS > c.SettledAtMS {
		return false
	}
	return p.Origin == "transport" || p.Origin == "archive" && strings.TrimSpace(p.Reference) != "" && strings.TrimSpace(p.ModelVersion) != ""
}

func (p *QualityDispatchProof) matches(c QualityCharge, r *QualityReview) bool {
	if r == nil || !p.matchesDispatch(c) || p.SentAtMS > r.ResolvedAtMS ||
		r.ChargeID != c.ChargeID || r.GroupUID != c.GroupUID || r.EndAtMS != c.SentAtMS ||
		r.StartAtMS != 0 && r.StartAtMS != c.SentAtMS {
		return false
	}
	if r.ActorID == 0 && (r.Evidence != qualityAutoDispatch || p.Origin != "transport" ||
		(r.Reason != "missing_dispatch" && r.Reason != "async_reset")) {
		return false
	}
	switch r.Reason {
	case "missing_dispatch":
		return p.GPT && r.StartAtMS == 0
	case "async_reset":
		// Recheck may confirm an existing dispatch, never infer a reset
		// split from its timestamp. The funding check is still mandatory.
		return r.StartAtMS > 0 && c.GPT && c.Source == "subscription" &&
			(strings.HasPrefix(c.BusinessKey, "task:") || strings.HasPrefix(c.BusinessKey, "image:"))
	case "model_unresolved":
		return p.Origin == "archive"
	default:
		return false
	}
}
