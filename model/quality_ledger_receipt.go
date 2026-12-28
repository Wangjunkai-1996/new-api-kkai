package model

import (
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// QualityBillingReceipt is an append-only funding receipt for ordinary relay
// debits. It has no foreign key to quality_charges, no event or policy fields,
// and survives independent recalculation of the guarantee. Legacy writers may
// report a gap, but their non-atomic observations cannot authorize a payment.
type QualityBillingReceipt struct {
	TenantID        int    `gorm:"primaryKey;autoIncrement:false;index:idx_qbr_group"`
	BusinessKey     string `gorm:"primaryKey;size:160"`
	UserID          int
	RequestID       string `gorm:"size:128;index"`
	GroupKey        string `gorm:"size:180;index:idx_qbr_group"`
	ObservedAtMS    int64  `gorm:"column:observed_at_ms;index:idx_qbr_group"`
	Model           string `gorm:"size:255"`
	Source          string `gorm:"size:24"`
	AccountID       int64
	TokenID         int
	ChargedQuota    int64
	KeyChargedQuota int64
	KeyUsedQuota    int64
	SentAtMS        int64 `gorm:"column:sent_at_ms"`
	SettledAtMS     int64 `gorm:"column:settled_at_ms"`
	Atomic          bool
}

func qualityReceipt(c *QualityCharge) *QualityBillingReceipt {
	observed := c.SentAtMS
	if observed <= 0 {
		observed = c.SettledAtMS
	}
	return &QualityBillingReceipt{
		TenantID: c.TenantID, BusinessKey: c.BusinessKey, UserID: c.UserID, RequestID: c.RequestID,
		GroupKey: c.GroupKey, Model: c.Model, Source: c.Source, AccountID: c.AccountID, TokenID: c.TokenID,
		ChargedQuota: c.ChargedQuota, KeyChargedQuota: c.KeyChargedQuota, KeyUsedQuota: c.KeyUsedQuota,
		ObservedAtMS: observed, SentAtMS: c.SentAtMS, SettledAtMS: c.SettledAtMS, Atomic: true,
	}
}

// RecordQualityCoverageGap is called from the old successful funding path,
// independently of whether an upstream transport implemented dispatch tracing.
// It deliberately cannot create a refundable charge or change legacy billing.
func RecordQualityCoverageGap(o QualityOrigin, source string, accountID, charged int64) {
	if !QualityReady() || o.TenantID != 0 || o.UserID <= 0 || o.BusinessKey == "" || o.GroupKey == "" || charged <= 0 {
		return
	}
	if gpt, err := QualityModelClass(o.Model); err == nil && !gpt {
		return
	}
	now := time.Now().UnixMilli()
	receipt := QualityBillingReceipt{BusinessKey: o.BusinessKey, UserID: o.UserID, RequestID: o.RequestID, GroupKey: o.GroupKey, Model: o.Model, Source: source, AccountID: accountID, TokenID: o.TokenID, ChargedQuota: charged, SettledAtMS: now, ObservedAtMS: now}
	if err := DB.Create(&receipt).Error; err != nil {
		common.SysError("quality coverage gap receipt failed")
	}
}

func checkBillingReceiptTx(tx *gorm.DB, c *QualityCharge) error {
	if !strings.HasPrefix(c.BusinessKey, "relay:") && !strings.HasPrefix(c.BusinessKey, "realtime:") {
		return nil
	}
	var r QualityBillingReceipt
	err := tx.Where("tenant_id=? AND business_key=?", c.TenantID, c.BusinessKey).Take(&r).Error
	if err != nil {
		return qualityEvidenceError(err)
	}
	if r != *qualityReceipt(c) {
		return ErrQualityReview
	}
	return nil
}
