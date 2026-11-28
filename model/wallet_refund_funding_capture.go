package model

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math"
	"math/big"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"gorm.io/gorm"
)

// WalletRefundFundingChange is written by a database trigger for every change
// to a tracked user's quota, including other processes and older write paths.
// A supported business operation classifies its exact change in the same tx.
type WalletRefundFundingChange struct {
	ID          int64  `gorm:"primaryKey"`
	UserID      int    `gorm:"not null;index:idx_refund_change_review,priority:1"`
	BeforeQuota int64  `gorm:"not null"`
	AfterQuota  int64  `gorm:"not null"`
	Kind        string `gorm:"type:varchar(32);not null;index:idx_refund_change_review,priority:2"`
	Reference   string `gorm:"type:varchar(128);not null"`
}
type WalletRefundUsage struct {
	UnfundedQuota int64  `gorm:"not null"`
	RequestID     string `gorm:"type:varchar(128);primaryKey"`
	UserID        int    `gorm:"not null;index"`
	State         string `gorm:"type:varchar(24);not null;index"`
	Quota         int64  `gorm:"not null"`
	FinalQuota    int64  `gorm:"not null"`
}
type WalletRefundUsageAllocation struct {
	ID        int64  `gorm:"primaryKey"`
	RequestID string `gorm:"type:varchar(128);not null;uniqueIndex:idx_refund_usage_lot,priority:1"`
	LotID     int64  `gorm:"not null;uniqueIndex:idx_refund_usage_lot,priority:2"`
	Quota     int64  `gorm:"not null"`
}

// Enable in all writers after installing the capture trigger and draining
// pre-cutover requests. Batch-mode Redis reservations do not have a receipt.
func WalletRefundTrackingEnabled() bool {
	return common.GetEnvOrDefaultBool("WALLET_REFUND_TRACKING_ENABLED", false) && !common.BatchUpdateEnabled
}

// Read the cutover decision from the primary in the caller's transaction.
// The missing option on a new installation means enrollment is closed.
func WalletRefundEnrollmentEnabled(tx *gorm.DB) (bool, error) {
	var option Option
	err := tx.Where(&Option{Key: WalletRefundEnrollmentOption}).Limit(1).Find(&option).Error
	return option.Value == "true", err
}

func WalletRefundSchemaModels() []any {
	models := WalletRefundCaseSchemaModels()
	return append(models, &WalletRefundRewardHold{}, &WalletRefundFundingAccount{}, &WalletRefundFundingLot{}, &WalletRefundFundingHold{}, &WalletRefundFundingOpeningProof{}, &WalletRefundFundingChange{}, &WalletRefundUsage{}, &WalletRefundUsageAllocation{})
}

func walletRefundAccountTracked(tx *gorm.DB, userID int) (bool, error) {
	var account WalletRefundFundingAccount
	err := tx.Select("user_id").Where("user_id = ?", userID).Take(&account).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	return err == nil, err
}

func classifyWalletRefundChange(tx *gorm.DB, userID int, before, after int64, kind, reference string) error {
	if before == after {
		return nil
	}
	var change WalletRefundFundingChange
	// The caller still holds the users row from the conditional quota UPDATE.
	err := lockForUpdate(tx).Where("user_id = ?", userID).Order("id DESC").Take(&change).Error
	if err != nil {
		return err
	}
	if change.BeforeQuota != before || change.AfterQuota != after || change.Kind != "" {
		return ErrWalletRefundFunding
	}
	return walletRefundUpdated(tx.Model(&change).Where("kind = ?", "").Updates(map[string]any{"kind": kind, "reference": reference}))
}

func openRefundWalletForNewUser(tx *gorm.DB, user *User) error {
	if !WalletRefundTrackingEnabled() || user.TenantID != 0 {
		return nil
	}
	enabled, err := WalletRefundEnrollmentEnabled(tx)
	if err != nil || !enabled {
		return err
	}
	if err := tx.Create(&WalletRefundFundingAccount{UserID: user.Id, Ready: true, Version: 1}).Error; err != nil {
		return err
	}
	if user.Quota <= 0 {
		return nil
	}
	return tx.Create(&WalletRefundFundingLot{UserID: user.Id, SourceKind: "signup", SourceKey: strconv.Itoa(user.Id), TotalQuota: user.Quota, AvailableQuota: user.Quota, CompletedAt: user.CreatedAt}).Error
}

// An existing user can start a new ledger at a witnessed zero balance. The
// verified payment transaction must call this before its first nonlocking
// read so pending reservations committed before the user lock are visible on
// MySQL as well. The following quota UPDATE is captured by the usual trigger.
func openRefundWalletAtZeroTx(tx *gorm.DB, userID int, receiptKey string) error {
	var user User
	if err := lockForUpdate(tx).Select("id", "quota", "tenant_id").First(&user, userID).Error; err != nil {
		return err
	}
	if user.Quota != 0 || user.TenantID != 0 {
		return nil
	}
	tracked, err := walletRefundAccountTracked(tx, userID)
	if err != nil || tracked {
		return err
	}
	enabled, err := WalletRefundEnrollmentEnabled(tx)
	if err != nil || !enabled {
		return err
	}
	installed, err := WalletRefundTriggerInstalled(tx)
	if errors.Is(err, ErrWalletRefundFunding) {
		return nil // No verified capture trigger for this new account.
	}
	if err != nil || !installed {
		return err
	}
	pending, err := walletRefundBillingInFlightTx(tx, userID)
	if err != nil || pending {
		return err
	}
	for _, query := range []*gorm.DB{
		tx.Model(&WalletRefundRewardHold{}).Where("user_id = ? AND state = ?", userID, "held"),
		tx.Model(&WalletRefundFundingHold{}).Where("user_id = ? AND state = ?", userID, "held"),
		tx.Model(&WalletRefundCase{}).Where("active_user = ?", userID),
	} {
		var exists int
		if err := query.Select("1").Limit(1).Scan(&exists).Error; err != nil || exists != 0 {
			return err
		}
	}
	return tx.Create(&WalletRefundFundingAccount{UserID: userID, Ready: true, Version: 1, OpenedAt: common.GetTimestamp(), OpeningEvidence: "zero_before_receipt:" + receiptKey}).Error
}

func walletRefundCaptureCreditTx(tx *gorm.DB, userID int, lot WalletRefundFundingLot, before int64) error {
	if !WalletRefundTrackingEnabled() {
		return nil
	}
	tracked, err := walletRefundAccountTracked(tx, userID)
	if err != nil || !tracked {
		return err
	}
	if lot.TotalQuota <= 0 || before > math.MaxInt64-lot.TotalQuota {
		return ErrWalletRefundFunding
	}
	lot.UserID, lot.AvailableQuota = userID, lot.TotalQuota
	if err := tx.Create(&lot).Error; err != nil {
		return err
	}
	if err := classifyWalletRefundChange(tx, userID, before, before+lot.TotalQuota, lot.SourceKind, lot.SourceKey); err != nil {
		return err
	}
	return bumpRefundWalletVersion(tx, userID)
}

func walletRefundRecordTopUpTx(tx *gorm.DB, order *TopUp, credited, before int64) error {
	if order.TenantID != 0 || !WalletRefundTrackingEnabled() {
		return nil
	}
	lot := WalletRefundFundingLot{TopUpID: order.Id, SourceKind: "topup", SourceKey: strconv.Itoa(order.Id), CompletedAt: order.CompleteTime, TotalQuota: credited}
	lot.PriceNumerator, lot.PriceDenominator, lot.TermsVersion = walletRefundTopUpTerms(order)
	return walletRefundCaptureCreditTx(tx, order.UserId, lot, before)
}
func walletRefundTopUpTerms(order *TopUp) (int64, int64, string) {
	var snapshot struct {
		RefundTerms   *dto.WalletRefundTerms `json:"refund_terms"`
		UserID        int                    `json:"user_id"`
		TenantID      *int64                 `json:"tenant_id"`
		Input         dto.WalletQuoteRequest `json:"input"`
		ExpectedMinor int64                  `json:"expected_minor"`
		CreditedQuota int64                  `json:"credited_quota"`
		Currency      string                 `json:"currency"`
		Exponent      *int                   `json:"exponent"`
		PricingMode   string                 `json:"pricing_mode"`
		AccountRef    string                 `json:"account_ref"`
		Environment   string                 `json:"environment"`
	}
	if order.PricingSnapshot == "" || common.UnmarshalJsonStr(order.PricingSnapshot, &snapshot) != nil {
		return 0, 0, ""
	}
	if snapshot.RefundTerms != nil {
		t := snapshot.RefundTerms
		n, e1 := strconv.ParseInt(t.PriceNumerator, 10, 64)
		d, e2 := strconv.ParseInt(t.PriceDenominator, 10, 64)
		if e1 == nil && e2 == nil && n > 0 && d > 0 && t.Version == WalletRefundTermsVersion && t.Currency == order.Currency && t.CurrencyExponent == order.CurrencyExponent {
			return n, d, t.Version
		}
		return 0, 0, ""
	}
	// Stripe's historical purchase quote records the original catalog charge
	// before checkout promotions. Other providers' amount may already include
	// the volume discount and cannot reconstruct the regular price.
	if order.WalletLifecycleVersion == 1 && order.PaymentProvider == PaymentProviderStripe && order.PaymentMethod == PaymentMethodStripe &&
		snapshot.UserID > 0 && snapshot.UserID == order.UserId && snapshot.TenantID != nil && *snapshot.TenantID == 0 && order.TenantID == 0 &&
		snapshot.Input.PaymentProvider == order.PaymentProvider && snapshot.Input.PaymentMethod == order.PaymentMethod &&
		snapshot.ExpectedMinor > 0 && snapshot.ExpectedMinor == order.PaidMinor && snapshot.CreditedQuota > 0 && snapshot.CreditedQuota == order.CreditedQuota &&
		snapshot.Currency != "" && snapshot.Currency == order.Currency && snapshot.Exponent != nil && *snapshot.Exponent == order.CurrencyExponent &&
		(snapshot.PricingMode == "fixed" || snapshot.PricingMode == "channel_adjusted") && snapshot.PricingMode == order.PricingMode &&
		snapshot.AccountRef != "" && snapshot.AccountRef == order.ProviderAccountRef && snapshot.Environment != "" && snapshot.Environment == order.ProviderEnvironment {
		price := big.NewRat(snapshot.ExpectedMinor, snapshot.CreditedQuota)
		return price.Num().Int64(), price.Denom().Int64(), WalletRefundTermsVersion
	}
	return 0, 0, ""
}

// CreditWalletGift allows known standalone rewards to retain their origin;
// legacy or untracked users use the existing account credit behaviour.
func CreditWalletGift(userID int, quota int64, kind, sourceKey string) error {
	if !WalletRefundTrackingEnabled() {
		return IncreaseUserQuota(userID, quota, true)
	}
	err := DB.Transaction(func(tx *gorm.DB) error { return creditWalletGiftTx(tx, userID, quota, kind, sourceKey) })
	if err == nil {
		updateUserQuotaCacheByDelta(userID, quota)
	}
	return err
}
func creditWalletGiftTx(tx *gorm.DB, userID int, quota int64, kind, sourceKey string) error {
	if quota < 0 {
		return ErrWalletRefundFunding
	}
	var user User
	if quota == 0 {
		return tx.Select("id").First(&user, userID).Error
	}
	if !WalletRefundTrackingEnabled() {
		return increaseUserQuotaWithDB(tx, userID, quota)
	}
	if err := lockForUpdate(tx).Select("id", "quota").First(&user, userID).Error; err != nil {
		return err
	}
	if err := increaseUserQuotaWithDB(tx, userID, quota); err != nil {
		return err
	}
	return walletRefundCaptureCreditTx(tx, userID, WalletRefundFundingLot{SourceKind: kind, SourceKey: sourceKey, CompletedAt: common.GetTimestamp(), TotalQuota: quota}, user.Quota)
}

func walletRefundUsageKey(kind, value string) string {
	hash := sha256.Sum256([]byte(value))
	return kind + ":" + hex.EncodeToString(hash[:])
}
