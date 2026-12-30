package model

import (
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"gorm.io/gorm"
)

// Separate from the session lock used to serialize schema migrations. The
// application and the migrator must use the same transaction-scoped key.
const qualityCutoverKey int64 = 0x4b4b514c545932

var qualityBridgeDB atomic.Pointer[gorm.DB]
var qualityMaintenanceDB atomic.Pointer[gorm.DB]

// Expansion does not grant permission to resume settlement or administration.
// Probes and ordinary billing continue while the bridge is running.
func qualityMaintenance() bool {
	return DB != nil && qualityMaintenanceDB.Load() == DB
}

func qualityBridgeActive() bool {
	return DB != nil && qualityBridgeDB.Load() == DB
}

// QualityRuntimeMode attests initialized billing and detection on this process.
// A bridge remains in maintenance even after it observes the v2 tables.
func QualityRuntimeMode() string {
	if !QualityReady() || qualityFundingDB.Load() != DB {
		return "unready"
	}
	if qualityMaintenance() {
		return "bridge"
	}
	return "v2"
}

// Only a complete, paused v1 installation may opt into live expansion.
// A process restarted on the expanded database must pass normal v2 checks.
func qualityBridgeLayout(tx *gorm.DB) (bool, error) {
	var layout struct {
		Isolation string
		Count     int
	}
	err := tx.Raw(`SELECT current_setting('transaction_isolation') AS isolation,
		count(*) AS count FROM pg_catalog.pg_class c
		JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
		WHERE n.nspname=current_schema() AND c.relname IN
		('quality_async_fundings','quality_business_refunds','quality_dispatch_proofs')`).Scan(&layout).Error
	if err != nil {
		return false, err
	}
	if layout.Isolation != "read committed" || layout.Count != 0 && layout.Count != 3 {
		return false, ErrQualityCoverage
	}
	return layout.Count == 3, nil
}

// The second statement must take a new snapshot AFTER obtaining the shared
// lock. Never retain a negative result between transactions or read a replica.
// The lock is held only around database writes, never an upstream request.
func qualityV2Tx(tx *gorm.DB) (bool, error) {
	if !qualityBridgeActive() {
		return true, nil
	}
	if _, ok := tx.Statement.ConnPool.(gorm.TxCommitter); !ok || !qualityFundingReady(tx) {
		return false, ErrQualityCoverage
	}
	if err := tx.Exec("SELECT pg_advisory_xact_lock_shared(?)", qualityCutoverKey).Error; err != nil {
		return false, err
	}
	ready, err := qualityBridgeLayout(tx)
	if err != nil || !ready {
		return false, err
	}
	// The new tables were checked in the DDL transaction. Validate their
	// columns, indexes and privileges with the application role too.
	if err := checkQualityTables(tx, qualityV2LedgerModels()); err != nil {
		return false, err
	}
	qualityBridgeDB.CompareAndSwap(DB, nil)
	return true, nil
}

// TryQualityCutover is the final operation of the PostgreSQL DDL transaction.
// Busy writers win. The caller must roll back the entire expansion on error.
func TryQualityCutover(tx *gorm.DB) error {
	if tx == nil || tx.Dialector.Name() != "postgres" {
		return ErrQualityCoverage
	}
	if _, ok := tx.Statement.ConnPool.(gorm.TxCommitter); !ok {
		return ErrQualityCoverage
	}
	var acquired bool
	if err := tx.Raw("SELECT pg_try_advisory_xact_lock(?)", qualityCutoverKey).Scan(&acquired).Error; err != nil {
		return err
	}
	if !acquired {
		return errors.New("quality expansion deferred: billing transaction in progress")
	}
	return nil
}

// A terminal task adjustment is an independent refund. The task is already
// locked by AdjustTaskBillingWithAudit; persist the new net target in that
// same transaction. Late increases need a new receipt and cannot silently
// mutate a charge which was already included in settlement.
func qualityLegacyTaskAdjustmentTx(tx *gorm.DB, task *Task, fundingDelta, tokenDelta int) error {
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
	if c.ChargedQuota < 0 || c.OtherRefundedQuota < 0 || c.OtherRefundedQuota > c.ChargedQuota || c.KeyChargedQuota < 0 || c.KeyUsedQuota < 0 {
		return ErrQualityReview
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
