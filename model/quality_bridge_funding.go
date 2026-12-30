package model

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// A subscription or Key reserved on v1 can settle on v2, including after
// a process restart. Journal the actual observation, not a reconstruction
// from the balance at settlement. Actor zero cannot be an admin command.
// Revisions are immutable and share the existing operation key index.
const (
	bridgeFundingAction  = "v2_funding"
	bridgeDispatchAction = "v2_dispatch"
)

func bridgeReceiptKey(tenantID int64, key string, revision int64) string {
	return fmt.Sprintf("%x%016x", sha256.Sum256([]byte(fmt.Sprintf("%d/%s", tenantID, key))), revision)
}

func (f *QualityAsyncFunding) journalBridgeTx(tx *gorm.DB) error {
	data, err := common.Marshal(f)
	if err != nil {
		return err
	}
	return tx.Create(&QualityOperation{
		Action: bridgeFundingAction, OperationKey: bridgeReceiptKey(f.TenantID, f.BusinessKey, f.Revision),
		Input: f.BusinessKey, Result: string(data),
	}).Error
}

func readBridgeFunding(tx *gorm.DB, tenantID int64, key string) (*QualityAsyncFunding, error) {
	if tx.Dialector.Name() != "postgres" || !qualityFundingReady(tx) {
		return nil, nil
	}
	var op QualityOperation
	err := tx.Where("tenant_id=0 AND actor_id=0 AND action IN ? AND operation_key BETWEEN ? AND ?",
		[]string{bridgeFundingAction, bridgeFundingAction + "_stored"}, bridgeReceiptKey(tenantID, key, 1), bridgeReceiptKey(tenantID, key, math.MaxInt64)).
		Order("operation_key DESC").Take(&op).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	f, err := decodeBridgeFunding(op)
	if err != nil || f.TenantID != tenantID || f.BusinessKey != key {
		return nil, ErrQualityReview
	}
	if op.Action == bridgeFundingAction+"_stored" {
		// The transfer may have committed between two READ COMMITTED
		// statements. A stored marker alone is never a substitute for the
		// actual row in v2 (for example after a partial restore).
		if err := verifyBridgeFunding(tx, f); err != nil {
			return nil, err
		}
	}
	return f, nil
}

func verifyBridgeFunding(tx *gorm.DB, f *QualityAsyncFunding) error {
	var moved QualityAsyncFunding
	if err := tx.Take(&moved, "tenant_id=? AND business_key=? AND revision=?", f.TenantID, f.BusinessKey, f.Revision).Error; err != nil {
		return qualityEvidenceError(err)
	}
	if moved != *f {
		return ErrQualityReview
	}
	return nil
}

// Both bridge writers store the exact common.Marshal output of a fixed
// struct in a text column. Require that representation before advancing
// the journal, including zero fields. A permissive decode can silently
// drop contradictory keys, case aliases or unknown evidence.
func validBridgePayload(raw string, target any) bool {
	if common.UnmarshalJsonStr(raw, target) != nil {
		return false
	}
	encoded, err := common.Marshal(target)
	return err == nil && raw == string(encoded)
}

func decodeBridgeFunding(op QualityOperation) (*QualityAsyncFunding, error) {
	var f QualityAsyncFunding
	if !validBridgePayload(op.Result, &f) || op.Input != f.BusinessKey || f.BusinessKey == "" || f.Revision <= 0 || f.RecordedAtMS <= 0 ||
		op.OperationKey != bridgeReceiptKey(f.TenantID, f.BusinessKey, f.Revision) {
		return nil, ErrQualityReview
	}
	return &f, nil
}

// The business row serializes every revision. Once a v2 revision exists
// it is authoritative. A missing v2 row can be an in-flight bridge hold.
func qualityFundingSnapshot(tx *gorm.DB, tenantID int64, key string, lock bool) (*QualityAsyncFunding, error) {
	v2, err := qualityV2Tx(tx)
	if err != nil {
		return nil, err
	}
	if v2 {
		q := tx
		if lock {
			q = lockForUpdate(tx)
		}
		var f QualityAsyncFunding
		err := q.Where("tenant_id=? AND business_key=?", tenantID, key).Order("revision DESC").Take(&f).Error
		if err == nil {
			return &f, nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
	}
	return readBridgeFunding(tx, tenantID, key)
}

func pendingBridgeReceipts(db *gorm.DB) *gorm.DB {
	return db.Model(&QualityOperation{}).Where("tenant_id=0 AND actor_id=0 AND action IN ?", []string{bridgeFundingAction, bridgeDispatchAction})
}

func requireBridgeDrained(db *gorm.DB) error {
	if db.Dialector.Name() != "postgres" {
		return nil
	}
	var pending []QualityOperation
	if err := pendingBridgeReceipts(db).Select("id").Limit(1).Find(&pending).Error; err != nil {
		return err
	}
	if len(pending) != 0 {
		return ErrQualityConflict
	}
	return nil
}

// Only the elected worker on a strict v2 binary can copy these app-generated
// receipts. No replay of a user action or a balance mutation occurs here.
// Move newest revisions first so an older snapshot cannot mask a newer one.
func transferBridgeReceipts(ctx context.Context, fence MembershipRecoveryLeaderFence) (bool, error) {
	if DB.Dialector.Name() != "postgres" {
		return false, nil
	}
	var rows []QualityOperation
	if err := pendingBridgeReceipts(DB.WithContext(ctx)).Select("id").Order("action DESC,operation_key DESC").Limit(50).Find(&rows).Error; err != nil {
		return false, err
	}
	for _, row := range rows {
		err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := beginQualityWorkTx(tx, fence); err != nil {
				return err
			}
			var cfg QualitySettings
			if err := lockForUpdate(tx).Take(&cfg, "tenant_id=0").Error; err != nil {
				return err
			}
			if !cfg.Paused {
				return ErrQualityConflict
			}
			var op QualityOperation
			if err := lockForUpdate(pendingBridgeReceipts(tx)).Take(&op, "id=?", row.ID).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return nil
				}
				return err
			}
			switch op.Action {
			case bridgeFundingAction:
				f, err := decodeBridgeFunding(op)
				if err != nil {
					return err
				}
				result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(f)
				if result.Error != nil {
					return result.Error
				}
				if result.RowsAffected == 0 {
					// Only an exact match permits advancing the transfer marker.
					if err := verifyBridgeFunding(tx, f); err != nil {
						return err
					}
				}
			case bridgeDispatchAction:
				var proof QualityDispatchProof
				if !validBridgePayload(op.Result, &proof) || proof.TenantID != 0 || proof.Origin != "transport" ||
					proof.ChargeID == "" || proof.ChargeID != op.Input || proof.Attempt <= 0 || proof.StartedAtMS <= 0 ||
					proof.SentAtMS < proof.StartedAtMS || op.OperationKey != bridgeReceiptKey(0, proof.ChargeID, int64(proof.Attempt)) {
					return ErrQualityReview
				}
				if err := saveQualityProof(tx, proof); err != nil {
					return err
				}
			default:
				return ErrQualityReview
			}
			if err := qualityChanged(tx.Model(&op).Where("action=?", op.Action).Update("action", op.Action+"_stored")); err != nil {
				return err
			}
			return RequireMembershipRecoveryLeaderTx(tx, fence)
		})
		if err != nil {
			return false, err
		}
	}
	return len(rows) != 0, nil
}
