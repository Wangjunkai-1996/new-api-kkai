package model

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"math"
	"math/big"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// Opening rows refer only to balances at the audited cutover. There is no
// requested refund amount. Cash is always reconstructed from the payment.
type WalletRefundOpeningLot struct {
	TopUpID          int    `json:"top_up_id"`
	UsedQuota        int64  `json:"used_quota"`
	ReceiptKey       string `json:"receipt_key"`
	UsageEvidence    string `json:"usage_evidence"`
	TermsEvidence    string `json:"terms_evidence"`
	PriceNumerator   int64  `json:"price_numerator"`
	PriceDenominator int64  `json:"price_denominator"`
	TermsVersion     string `json:"terms_version"`
}
type WalletRefundOpeningGift struct {
	SourceKind    string `json:"source_kind"`
	SourceKey     string `json:"source_key"`
	CompletedAt   int64  `json:"completed_at"`
	CreditedQuota int64  `json:"credited_quota"`
	UsedQuota     int64  `json:"used_quota"`
	Evidence      string `json:"evidence"`
}
type WalletRefundOpening struct {
	LegacyRewardHoldIDs []string                  `json:"legacy_reward_hold_ids,omitempty"`
	Gifts               []WalletRefundOpeningGift `json:"gifts,omitempty"`
	Signature           string                    `json:"signature,omitempty"`
	ExpiresAt           int64                     `json:"expires_at"`
	UserID              int                       `json:"user_id"`
	ExpectedQuota       int64                     `json:"expected_quota"`
	EvidenceRef         string                    `json:"evidence_ref"`
	DrainEvidence       string                    `json:"drain_evidence"`
	Lots                []WalletRefundOpeningLot  `json:"lots"`
}

func walletRefundEvidenceRefValid(s string) bool { return strings.TrimSpace(s) != "" && len(s) <= 512 }

// ReconcileWalletRefundOpeningTx is for a reviewed finance reconciliation
// while old writers/requests are drained. It does not change a user's balance.
// Independent signed evidence may identify separate noncash grants. Unknown
// origins retain the previous account behaviour and a visible history blocker.
func ReconcileWalletRefundOpeningTx(tx *gorm.DB, actorID int, in WalletRefundOpening) error {
	if tx == nil || actorID <= 0 || in.UserID <= 0 || in.ExpectedQuota < 0 || !walletRefundEvidenceRefValid(in.EvidenceRef) || !walletRefundEvidenceRefValid(in.DrainEvidence) || len(in.Lots)+len(in.Gifts) == 0 || len(in.Lots)+len(in.Gifts) > 10000 || len(in.LegacyRewardHoldIDs) > 10000 || !WalletRefundTrackingEnabled() {
		return ErrWalletRefundFunding
	}
	signature, err := base64.StdEncoding.DecodeString(in.Signature)
	key, keyErr := base64.StdEncoding.DecodeString(os.Getenv("WALLET_REFUND_OPENING_PUBLIC_KEY"))
	unsigned := in
	unsigned.Signature = ""
	payload, encodingErr := common.Marshal(unsigned)
	if err != nil || keyErr != nil || encodingErr != nil || len(key) != ed25519.PublicKeySize || !ed25519.Verify(key, append([]byte("wallet-refund-opening-v1\n"), payload...), signature) {
		return ErrWalletRefundFunding
	}
	installed, err := WalletRefundTriggerInstalled(tx)
	if err != nil {
		return err
	}
	if !installed {
		return ErrWalletRefundFunding
	}
	data, err := common.Marshal(in)
	if err != nil {
		return err
	}
	hash := sha256.Sum256(data)
	digest := hex.EncodeToString(hash[:])
	var user User
	if err := lockForUpdate(tx).Select("id", "tenant_id", "quota").Where("id = ? AND tenant_id = 0", in.UserID).First(&user).Error; err != nil {
		return err
	}
	var existing WalletRefundFundingAccount
	err = lockForUpdate(tx).Where("user_id = ?", in.UserID).First(&existing).Error
	if err == nil {
		if existing.OpeningDigest == digest {
			return nil
		}
		return ErrWalletRefundFunding
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	enabled, err := WalletRefundEnrollmentEnabled(tx)
	if err != nil {
		return err
	}
	if !enabled {
		return ErrWalletRefundFunding
	}
	if in.ExpiresAt <= time.Now().Unix() || user.Quota != in.ExpectedQuota {
		return ErrWalletRefundFunding
	}
	inFlight, err := walletRefundBillingInFlightTx(tx, in.UserID)
	if err != nil {
		return err
	}
	if inFlight {
		return ErrWalletRefundFunding
	}
	// Match direct legacy wallet debits before admitting the reconciled lots.
	// A pending hold could otherwise restore previously frozen money outside them.
	var legacyHolds []WalletRefundRewardHold
	if err := lockForUpdate(tx).Select("operation_id", "state").Where("user_id = ? AND funding_holds = ? AND held_quota > 0 AND state IN ?", in.UserID, "null", []string{"held", "committed"}).Limit(10001).Find(&legacyHolds).Error; err != nil {
		return err
	}
	legacyDebits := make([]string, 0, len(legacyHolds))
	for _, hold := range legacyHolds {
		if hold.State == "held" {
			return ErrWalletRefundFunding
		}
		legacyDebits = append(legacyDebits, hold.OperationID)
	}
	slices.Sort(legacyDebits)
	if !slices.Equal(legacyDebits, in.LegacyRewardHoldIDs) {
		return ErrWalletRefundFunding
	}
	var all []int
	if err := WalletTopUpOnlyQuery(tx.Model(&TopUp{})).Where("top_ups.user_id = ? AND top_ups.tenant_id = 0 AND top_ups.status = ?", in.UserID, common.TopUpStatusSuccess).Order("top_ups.id").Pluck("top_ups.id", &all).Error; err != nil {
		return err
	}
	if len(all) != len(in.Lots) {
		return ErrWalletRefundFunding
	}
	remaining := int64(0)
	lots := make([]WalletRefundFundingLot, 0, len(in.Lots))
	for index, entry := range in.Lots {
		if entry.TopUpID != all[index] || entry.UsedQuota < 0 || !walletRefundEvidenceRefValid(entry.UsageEvidence) || !walletRefundEvidenceRefValid(entry.ReceiptKey) {
			return ErrWalletRefundFunding
		}
		unusedWithoutPrice := entry.UsedQuota == 0 && entry.PriceNumerator == 0 && entry.PriceDenominator == 0 && entry.TermsVersion == "" && entry.TermsEvidence == ""
		if !unusedWithoutPrice && (entry.PriceNumerator <= 0 || entry.PriceDenominator <= 0 || entry.TermsVersion != WalletRefundTermsVersion || !walletRefundEvidenceRefValid(entry.TermsEvidence)) {
			return ErrWalletRefundFunding
		}
		order, receipt, err := WalletRefundPayment(tx, in.UserID, entry.TopUpID, common.GetTimestamp(), true)
		if err != nil {
			return err
		}
		if receipt.TransactionID == "" || receipt.ProviderAccountRef == "" || receipt.ProviderEnvironment == "" || receipt.ReceiptKey != entry.ReceiptKey || order.CreditedQuota <= 0 {
			return ErrWalletRefundFunding
		}
		total, savedPrice, version, err := walletRefundOriginalTerms(&order)
		if err != nil {
			return err
		}
		if savedPrice != nil && !unusedWithoutPrice && (version != entry.TermsVersion || savedPrice.Cmp(big.NewRat(entry.PriceNumerator, entry.PriceDenominator)) != 0) {
			return ErrWalletRefundFunding
		}
		_, open, err := WalletRefundOccupancy(tx, entry.TopUpID, "")
		if err != nil {
			return err
		}
		if open {
			return ErrWalletRefundFunding
		}
		if total <= 0 || entry.UsedQuota > total {
			return ErrWalletRefundFunding
		}
		available := total - entry.UsedQuota
		if remaining > math.MaxInt64-available {
			return ErrWalletRefundFunding
		}
		remaining += available
		lots = append(lots, WalletRefundFundingLot{UserID: in.UserID, TopUpID: order.Id, SourceKind: "topup", SourceKey: strconv.Itoa(order.Id), CompletedAt: order.CompleteTime, TotalQuota: total, AvailableQuota: available, ConsumedQuota: entry.UsedQuota, PriceNumerator: entry.PriceNumerator, PriceDenominator: entry.PriceDenominator, TermsVersion: entry.TermsVersion})
	}
	for _, gift := range in.Gifts {
		switch gift.SourceKind {
		case "signup", "signup_invited", "checkin", "invitation", "gift", "gift_redemption":
		default:
			return ErrWalletRefundFunding
		}
		if gift.SourceKey == "" || len(gift.SourceKey) > 128 || gift.CompletedAt <= 0 || gift.CompletedAt > common.GetTimestamp() || !walletRefundEvidenceRefValid(gift.Evidence) || gift.CreditedQuota <= 0 || gift.UsedQuota < 0 || gift.UsedQuota > gift.CreditedQuota {
			return ErrWalletRefundFunding
		}
		available := gift.CreditedQuota - gift.UsedQuota
		if remaining > math.MaxInt64-available {
			return ErrWalletRefundFunding
		}
		remaining += available
		lots = append(lots, WalletRefundFundingLot{UserID: in.UserID, SourceKind: gift.SourceKind, SourceKey: gift.SourceKey, CompletedAt: gift.CompletedAt, TotalQuota: gift.CreditedQuota, AvailableQuota: available, ConsumedQuota: gift.UsedQuota})
	}
	if remaining != user.Quota {
		return ErrWalletRefundFunding
	}
	if err := tx.Create(&WalletRefundFundingAccount{UserID: in.UserID, Ready: true, Version: 1, OpeningActor: actorID, OpeningDigest: digest, OpeningEvidence: in.EvidenceRef, OpenedAt: common.GetTimestamp()}).Error; err != nil {
		return err
	}
	if err := tx.CreateInBatches(&lots, 100).Error; err != nil {
		return err
	}
	return tx.Create(&WalletRefundFundingOpeningProof{UserID: in.UserID, Payload: string(data)}).Error
}

type WalletRefundFundingOpeningProof struct {
	UserID  int    `gorm:"primaryKey;autoIncrement:false"`
	Payload string `gorm:"type:text;not null"`
}

func walletRefundOriginalTerms(order *TopUp) (int64, *big.Rat, string, error) {
	epoch, err := common.CurrentCreditEpoch()
	if err != nil {
		return 0, nil, "", err
	}
	if epoch != nil {
		if _, ok := epoch.LegacyMaxIDs["top_ups"]; !ok {
			return 0, nil, "", common.ErrCreditEpochInvalid
		}
	}
	total := order.CreditedQuota
	n, d, v := walletRefundTopUpTerms(order)
	var price *big.Rat
	if v != "" {
		price = big.NewRat(n, d)
	}
	if epoch.IsLegacy("top_ups", int64(order.Id)) {
		total = common.LegacyCreditToUSD(total)
		if price != nil {
			price.Mul(price, big.NewRat(epoch.Denominator, epoch.Numerator))
		}
	}
	return total, price, v, nil
}

type WalletRefundHistoricalOrder struct {
	TopUpID  int
	TradeNo  string
	Blockers []string
}

const walletRefundPurchaseColumns = "id, user_id, tenant_id, trade_no, wallet_lifecycle_version, payment_provider, payment_method, currency, currency_exponent, paid_minor, credited_quota, pricing_mode, pricing_snapshot, provider_account_ref, provider_environment"

// WalletRefundHistoricalReviewTx reports which original order facts are
// missing. Even a verified receipt cannot attribute an old aggregate balance.
func WalletRefundHistoricalReviewTx(tx *gorm.DB, userID int) ([]WalletRefundHistoricalOrder, error) {
	if tx == nil || userID <= 0 {
		return nil, ErrWalletRefundFunding
	}
	scope := tx.Model(&TopUp{}).Where("top_ups.user_id = ? AND top_ups.tenant_id = 0 AND top_ups.status = ?", userID, common.TopUpStatusSuccess)
	var orders []TopUp
	query := WalletTopUpOnlyQuery(scope.Session(&gorm.Session{})).
		Where("COALESCE(top_ups.payment_provider, '') NOT IN ?", []string{PaymentProviderBalance, PaymentProviderRedemption})
	if err := query.Select(walletRefundPurchaseColumns).Order("id").Find(&orders).Error; err != nil {
		return nil, err
	}
	if len(orders) == 0 {
		return nil, nil
	}
	var verified []walletConfirmedPayment
	if err := walletRefundOriginalPaymentQuery(scope, common.GetTimestamp()).Select("top_ups.id AS top_up_id, paid.currency AS currency").Scan(&verified).Error; err != nil {
		return nil, err
	}
	receipts := make(map[int]bool, len(verified))
	for _, payment := range verified {
		receipts[payment.TopUpID] = payment.hasValidCurrency()
	}
	// Only the small subset with an original Epay identity or a saved link
	// can qualify via the separately verified invoice receipt.
	var legacy []int
	if err := tx.Model(&TopUp{}).Where("top_ups.user_id = ? AND top_ups.tenant_id = 0 AND top_ups.status = ? AND top_ups.payment_provider = ? AND COALESCE(top_ups.wallet_lifecycle_version, 0) = 0", userID, common.TopUpStatusSuccess, PaymentProviderEpay).
		Where("top_ups.provider_account_ref <> '' AND top_ups.provider_environment <> ''").
		Where("COALESCE(top_ups.provider_order_id, '') <> '' OR EXISTS (SELECT 1 FROM wallet_refund_evidences e WHERE e.top_up_id = top_ups.id AND e.user_id = top_ups.user_id AND e.kind = ?)", walletRefundOriginalPayment).
		Pluck("top_ups.id", &legacy).Error; err != nil {
		return nil, err
	}
	for _, id := range legacy {
		_, _, err := WalletRefundPayment(tx, userID, id, common.GetTimestamp(), false)
		if err != nil && !errors.Is(err, ErrWalletRefundEvidence) && !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
		receipts[id] = err == nil
	}
	out := make([]WalletRefundHistoricalOrder, 0, len(orders))
	for _, order := range orders {
		row := WalletRefundHistoricalOrder{TopUpID: order.Id, TradeNo: order.TradeNo}
		if !receipts[order.Id] {
			row.Blockers = append(row.Blockers, "UNKNOWN_PAYMENT")
		}
		if _, _, v := walletRefundTopUpTerms(&order); v == "" {
			row.Blockers = append(row.Blockers, "MISSING_BASE_PRICE")
		}
		out = append(out, row)
	}
	return out, nil
}
