package model

import (
	"errors"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

var ErrWalletRefundFunding = errors.New("wallet refund funding requires reconciliation")

// Ready is set after the account's opening lots and historical movements have
// been reconciled. Unknown opening balances are never classified as gifts.
type WalletRefundFundingAccount struct {
	OpeningEvidence string `gorm:"type:varchar(512);not null"`
	OpeningDigest   string `gorm:"type:varchar(64);not null"`
	OpeningActor    int    `gorm:"not null"`
	OpenedAt        int64  `gorm:"not null"`
	UserID          int    `gorm:"primaryKey;autoIncrement:false"`
	Ready           bool   `gorm:"not null"`
	Version         int64  `gorm:"not null"`
}

type WalletRefundFundingLot struct {
	ID               int64  `gorm:"primaryKey"`
	UserID           int    `gorm:"index;not null"`
	TopUpID          int    `gorm:"index;not null"`
	SourceKind       string `gorm:"type:varchar(24);not null;uniqueIndex:idx_refund_lot_source,priority:1"`
	SourceKey        string `gorm:"type:varchar(128);not null;uniqueIndex:idx_refund_lot_source,priority:2"`
	CompletedAt      int64  `gorm:"not null"`
	TotalQuota       int64  `gorm:"not null"`
	AvailableQuota   int64  `gorm:"not null"`
	ReservedQuota    int64  `gorm:"not null"`
	ConsumedQuota    int64  `gorm:"not null"`
	FrozenQuota      int64  `gorm:"not null"`
	ClearedQuota     int64  `gorm:"not null"`
	PriceNumerator   int64  `gorm:"not null"`
	PriceDenominator int64  `gorm:"not null"`
	TermsVersion     string `gorm:"type:varchar(64);not null"`
}

type WalletRefundFundingHold struct {
	OperationID string `gorm:"type:varchar(128);primaryKey"`
	UserID      int    `gorm:"not null;index"`
	LotID       int64  `gorm:"not null;index"`
	Quota       int64  `gorm:"not null"`
	State       string `gorm:"type:varchar(24);not null"`
}

type WalletRefundFundingQuote struct {
	Quota         int64
	Version       int64
	Lots          []WalletRefundFundingLot
	RedemptionIDs map[int64]int
	Blockers      []string
}

// WalletRefundCashMinor floors the refundable cash once after cumulative
// consumption is priced in the currency's minor unit.
func WalletRefundCashMinor(paidMinor, consumedQuota, priceNumerator, priceDenominator, occupiedMinor int64) (int64, error) {
	if paidMinor < 0 || consumedQuota < 0 || occupiedMinor < 0 || occupiedMinor > paidMinor {
		return 0, ErrWalletRefundFunding
	}
	if consumedQuota == 0 && priceNumerator == 0 && priceDenominator == 0 {
		return paidMinor - occupiedMinor, nil
	}
	if priceNumerator <= 0 || priceDenominator <= 0 {
		return 0, ErrWalletRefundFunding
	}
	remaining := new(big.Int).Mul(big.NewInt(paidMinor-occupiedMinor), big.NewInt(priceDenominator))
	used := new(big.Int).Mul(big.NewInt(consumedQuota), big.NewInt(priceNumerator))
	remaining.Sub(remaining, used)
	if remaining.Sign() <= 0 {
		return 0, nil
	}
	return remaining.Quo(remaining, big.NewInt(priceDenominator)).Int64(), nil
}

const WalletRefundTermsVersion = "wallet-refund-v1"

// Funding blockers about purchase terms prevent cash valuation. A reward
// reservation only needs fully classified and reconciled quota sources.
func (q *WalletRefundFundingQuote) CanReserveReward() bool {
	for _, code := range q.Blockers {
		if code != "FUNDING_TERMS_MISSING" {
			return false
		}
	}
	return true
}
func (lot WalletRefundFundingLot) balanced() bool {
	left := lot.TotalQuota
	for _, v := range []int64{lot.AvailableQuota, lot.ReservedQuota, lot.ConsumedQuota, lot.FrozenQuota, lot.ClearedQuota} {
		if v < 0 || v > left {
			return false
		}
		left -= v
	}
	return left == 0 && lot.TotalQuota > 0
}

// VerifiedWalletRefundRedemptionsTx matches the original credit to the recorded redeemer, face and time.
func VerifiedWalletRefundRedemptionsTx(tx *gorm.DB, userID int, lots []WalletRefundFundingLot) (map[int64]int, error) {
	owned := make([]WalletRefundFundingLot, 0)
	for _, lot := range lots {
		if lot.UserID == userID && (lot.SourceKind == "unknown" || lot.SourceKind == "redemption") {
			owned = append(owned, lot)
		}
	}
	return verifiedWalletRedemptionLotsTx(tx, owned)
}

// A settlement page can span many payers. Match each voucher to the
// owner of its unique lot without a separate redemption query per payer.
func verifiedWalletRedemptionLotsTx(tx *gorm.DB, lots []WalletRefundFundingLot) (map[int64]int, error) {
	ids := make([]int, 0)
	byVoucher := make(map[int]WalletRefundFundingLot)
	for _, lot := range lots {
		if lot.UserID <= 0 || lot.ID <= 0 || (lot.SourceKind != "unknown" && lot.SourceKind != "redemption") || lot.TopUpID != 0 || lot.CompletedAt <= 0 {
			continue
		}
		suffix, ok := strings.CutPrefix(lot.SourceKey, "redemption:")
		id, err := strconv.Atoi(suffix)
		if !ok || err != nil || id <= 0 || strconv.Itoa(id) != suffix {
			continue
		}
		if _, repeated := byVoucher[id]; repeated {
			// Multiple lots claiming the same redemption cannot establish ownership.
			byVoucher[id] = WalletRefundFundingLot{}
			continue
		}
		byVoucher[id] = lot
		ids = append(ids, id)
	}
	verifiedIDs := make(map[int64]int)
	for chunk := range slices.Chunk(ids, 200) {
		var records []Redemption
		// An administrator may have archived the used code. Its immutable
		// redemption can still match the credited lot, without reading the key.
		if err := tx.Unscoped().Select("id", "used_user_id", "quota", "redeemed_time").Where("status = ? AND id IN ?", common.RedemptionCodeStatusUsed, chunk).Find(&records).Error; err != nil {
			return nil, err
		}
		for _, rec := range records {
			lot := byVoucher[rec.Id]
			if lot.ID == 0 || lot.UserID != rec.UsedUserId || lot.TotalQuota != int64(rec.Quota) || lot.CompletedAt != rec.RedeemedTime {
				continue
			}
			verifiedIDs[lot.ID] = rec.Id
		}
	}
	return verifiedIDs, nil
}

// WalletRefundFundingQuoteTx is called from a primary database transaction.
// A locked quote and all mutations it authorizes belong to the same transaction.
func WalletRefundFundingQuoteTx(tx *gorm.DB, userID int, lock bool) (*WalletRefundFundingQuote, error) {
	if tx == nil || userID <= 0 {
		return nil, ErrWalletRefundFunding
	}
	q := tx
	if lock {
		q = lockForUpdate(tx).Session(&gorm.Session{})
	}
	var user User
	if err := q.Select("id", "quota", "tenant_id").Where("id = ? AND tenant_id = 0", userID).First(&user).Error; err != nil {
		return nil, err
	}
	out := &WalletRefundFundingQuote{Quota: user.Quota}
	var account WalletRefundFundingAccount
	err := q.Where("user_id = ?", userID).First(&account).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		out.Blockers = append(out.Blockers, "FUNDING_HISTORY_UNVERIFIED")
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	out.Version = account.Version
	if !account.Ready {
		out.Blockers = append(out.Blockers, "FUNDING_HISTORY_UNVERIFIED")
	}
	if !WalletRefundTrackingEnabled() && !common.BatchUpdateEnabled {
		out.Blockers = append(out.Blockers, "FUNDING_CAPTURE_DISABLED")
	}
	if common.BatchUpdateEnabled {
		out.Blockers = append(out.Blockers, "PENDING_BATCH_WRITES")
	}
	installed, err := WalletRefundTriggerInstalled(tx)
	if err != nil {
		return nil, err
	}
	if !installed {
		out.Blockers = append(out.Blockers, "FUNDING_CAPTURE_MISSING")
	}
	var unclassified WalletRefundFundingChange
	err = q.Select("id").Where("user_id = ? AND kind = ?", userID, "").Take(&unclassified).Error
	if err == nil {
		out.Blockers = append(out.Blockers, "FUNDING_CHANGE_UNCLASSIFIED")
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	inFlight, err := walletRefundBillingInFlightTx(tx, userID)
	if err != nil {
		return nil, err
	}
	if inFlight {
		out.Blockers = append(out.Blockers, "BILLING_IN_FLIGHT")
	}
	if err := q.Where("user_id = ?", userID).Order("CASE WHEN top_up_id > 0 THEN 0 ELSE 1 END, completed_at, top_up_id, id").Find(&out.Lots).Error; err != nil {
		return nil, err
	}
	out.RedemptionIDs, err = VerifiedWalletRefundRedemptionsTx(tx, userID, out.Lots)
	if err != nil {
		return nil, err
	}
	// Load original sale terms once for batches captured before pricing was tracked.
	missingTerms := make([]int, 0)
	for _, lot := range out.Lots {
		if lot.AvailableQuota > 0 && lot.SourceKind == "topup" && lot.TopUpID > 0 && lot.PriceNumerator == 0 && lot.PriceDenominator == 0 && lot.TermsVersion == "" {
			missingTerms = append(missingTerms, lot.TopUpID)
		}
	}
	var orders []TopUp
	for part := range slices.Chunk(missingTerms, 200) {
		var batch []TopUp
		if err := WalletTopUpOnlyQuery(tx.Model(&TopUp{})).Select(walletRefundPurchaseColumns).Where("top_ups.id IN ? AND top_ups.user_id = ? AND top_ups.tenant_id = 0 AND top_ups.status = ?", part, userID, common.TopUpStatusSuccess).Find(&batch).Error; err != nil {
			return nil, err
		}
		orders = append(orders, batch...)
	}
	orderByID := make(map[int]TopUp, len(orders))
	var epay []TopUp
	for _, order := range orders {
		orderByID[order.Id] = order
		if order.PaymentProvider == PaymentProviderEpay && order.WalletLifecycleVersion == 1 {
			epay = append(epay, order)
		}
	}
	receipts, err := walletRefundReviewPayments(tx, userID, epay)
	if err != nil {
		return nil, err
	}
	sum := int64(0)
	for index := range out.Lots {
		lot := &out.Lots[index]
		if !lot.balanced() || sum > math.MaxInt64-lot.AvailableQuota {
			out.Blockers = append(out.Blockers, "FUNDING_SOURCES_MISMATCH")
			return out, nil
		}
		sum += lot.AvailableQuota
		if lot.ReservedQuota > 0 {
			out.Blockers = append(out.Blockers, "BILLING_IN_FLIGHT")
		}
		if (lot.SourceKind == "unknown" || lot.SourceKind == "redemption") && out.RedemptionIDs[lot.ID] == 0 {
			out.Blockers = append(out.Blockers, "FUNDING_EVIDENCE_MISSING")
		}
		// Some batches were captured before refund terms were stored on the
		// lot. Recover only a price proved by its own immutable purchase.
		if lot.AvailableQuota > 0 && lot.SourceKind == "topup" && lot.TopUpID > 0 && lot.PriceNumerator == 0 && lot.PriceDenominator == 0 && lot.TermsVersion == "" {
			if order, ok := orderByID[lot.TopUpID]; ok {
				total, price, version, err := walletRefundOriginalTerms(&order, receipts[order.Id])
				if err != nil {
					return nil, err
				}
				if price == nil && lot.AvailableQuota == total && lot.TotalQuota == total {
					// The entire original credit remains in its reconciled lot.
					continue
				}
				if price != nil && lot.TotalQuota == total && price.Num().IsInt64() && price.Denom().IsInt64() {
					lot.PriceNumerator, lot.PriceDenominator, lot.TermsVersion = price.Num().Int64(), price.Denom().Int64(), version
				}
			}
		}
		if lot.AvailableQuota > 0 && lot.TopUpID > 0 && (lot.PriceNumerator <= 0 || lot.PriceDenominator <= 0 || lot.TermsVersion != WalletRefundTermsVersion) {
			out.Blockers = append(out.Blockers, "FUNDING_TERMS_MISSING")
		}
	}
	if sum != user.Quota {
		out.Blockers = append(out.Blockers, "FUNDING_SOURCES_MISMATCH")
	}
	return out, nil
}

func HoldWalletRefundFundsTx(tx *gorm.DB, userID int, operationID string, lotID, quota int64) error {
	if tx == nil || userID <= 0 || strings.TrimSpace(operationID) == "" || len(operationID) > 128 || lotID <= 0 || quota <= 0 {
		return ErrWalletRefundFunding
	}
	var user User
	if err := lockForUpdate(tx).Select("id", "quota").Where("id = ? AND tenant_id = 0", userID).First(&user).Error; err != nil {
		return err
	}
	var saved WalletRefundFundingHold
	err := tx.Where("operation_id = ?", operationID).First(&saved).Error
	if err == nil {
		if saved.UserID != userID || saved.LotID != lotID || saved.Quota != quota || saved.State == "released" {
			return ErrWalletRefundFunding
		}
		return nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if user.Quota < quota {
		return ErrWalletRefundFunding
	}
	lot := tx.Model(&WalletRefundFundingLot{}).Where("id = ? AND user_id = ? AND available_quota >= ? AND frozen_quota <= ?", lotID, userID, quota, math.MaxInt64-quota).Updates(map[string]any{"available_quota": gorm.Expr("available_quota - ?", quota), "frozen_quota": gorm.Expr("frozen_quota + ?", quota)})
	if err := walletRefundUpdated(lot); err != nil {
		return err
	}
	if err := walletRefundUpdated(tx.Model(&User{}).Where("id = ? AND quota >= ?", userID, quota).UpdateColumn("quota", gorm.Expr("quota - ?", quota))); err != nil {
		return err
	}
	if err := classifyWalletRefundChange(tx, userID, user.Quota, user.Quota-quota, "refund_hold", operationID); err != nil {
		return err
	}
	if err := tx.Create(&WalletRefundFundingHold{OperationID: operationID, UserID: userID, LotID: lotID, Quota: quota, State: "held"}).Error; err != nil {
		return err
	}
	return bumpRefundWalletVersion(tx, userID)
}

func FinishWalletRefundFundsTx(tx *gorm.DB, userID int, operationID string, commit bool) error {
	state := "released"
	if commit {
		state = "cleared"
	}
	return finishWalletRefundHoldTx(tx, userID, operationID, state)
}

func FinishWalletRefundRewardFundsTx(tx *gorm.DB, userID int, operationID string, commit bool) error {
	state := "released"
	if commit {
		state = "consumed"
	}
	return finishWalletRefundHoldTx(tx, userID, operationID, state)
}

func finishWalletRefundHoldTx(tx *gorm.DB, userID int, operationID, state string) error {
	if tx == nil || userID <= 0 || operationID == "" {
		return ErrWalletRefundFunding
	}
	var user User
	if err := lockForUpdate(tx).Select("id", "quota").Where("id = ? AND tenant_id = 0", userID).First(&user).Error; err != nil {
		return err
	}
	var hold WalletRefundFundingHold
	if err := lockForUpdate(tx).Where("operation_id = ? AND user_id = ?", operationID, userID).First(&hold).Error; err != nil {
		return err
	}
	if hold.State == state {
		return nil
	}
	if hold.State != "held" || hold.Quota <= 0 {
		return ErrWalletRefundFunding
	}
	field := "available_quota"
	switch state {
	case "cleared":
		field = "cleared_quota"
	case "consumed":
		field = "consumed_quota"
	case "released":
		if err := increaseUserQuotaWithDB(tx, userID, hold.Quota); err != nil {
			return err
		}
		if err := classifyWalletRefundChange(tx, userID, user.Quota, user.Quota+hold.Quota, "refund_release", operationID); err != nil {
			return err
		}
	default:
		return ErrWalletRefundFunding
	}
	lot := tx.Model(&WalletRefundFundingLot{}).Where("id = ? AND user_id = ? AND frozen_quota >= ?", hold.LotID, userID, hold.Quota).Where(field+" <= ?", math.MaxInt64-hold.Quota).Updates(map[string]any{"frozen_quota": gorm.Expr("frozen_quota - ?", hold.Quota), field: gorm.Expr(field+" + ?", hold.Quota)})
	if err := walletRefundUpdated(lot); err != nil {
		return err
	}
	if err := walletRefundUpdated(tx.Model(&hold).Where("state = ?", "held").Update("state", state)); err != nil {
		return err
	}
	return bumpRefundWalletVersion(tx, userID)
}

func bumpRefundWalletVersion(tx *gorm.DB, userID int) error {
	return walletRefundUpdated(tx.Model(&WalletRefundFundingAccount{}).Where("user_id = ? AND version < ?", userID, int64(math.MaxInt64)).UpdateColumn("version", gorm.Expr("version + 1")))
}

func walletRefundUpdated(result *gorm.DB) error {
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrWalletRefundFunding
	}
	return nil
}
