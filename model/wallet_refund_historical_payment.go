package model

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// An administrator supplies identifiers only. The verified historical payment
// and its value stay in the original invoice/payment records.
type WalletRefundHistoricalPayment struct {
	TopUpID       int    `json:"top_up_id"`
	TradeNo       string `json:"trade_no"`
	TransactionID string `json:"transaction_id"`
	EvidenceRef   string `json:"evidence_ref"`
}

const walletRefundOriginalPayment = "historical_payment"

func historicalWalletPaymentLinkKey(receiptKey string) string {
	hash := sha256.Sum256([]byte("refund-original-payment:" + receiptKey))
	return hex.EncodeToString(hash[:])
}

func historicalInvoiceRefundReceipt(tx *gorm.DB, order TopUp, transactionID string, now, matchedNativeID int64) (WalletPaymentReceipt, error) {
	var empty WalletPaymentReceipt
	if !tx.Migrator().HasTable(&InvoicePaymentReceipt{}) {
		return empty, ErrWalletRefundEvidence
	}
	var proof InvoicePaymentReceipt
	err := tx.Where("top_up_id = ? AND user_id = ? AND tenant_id = 0 AND provider = ?", order.Id, order.UserId, order.PaymentProvider).Take(&proof).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return empty, ErrWalletRefundEvidence
	}
	if err != nil {
		return empty, err
	}
	receipt, err := verifiedHistoricalInvoicePayment(order, proof, transactionID, now)
	if err != nil {
		return empty, err
	}
	// A pending, conflicting, or separately assigned native receipt requires
	// payment reconciliation. The invoice must not mask it.
	var conflicts int64
	if err := tx.Model(&WalletPaymentReceipt{}).Where("id <> ? AND (top_up_id = ? OR receipt_key = ?)", matchedNativeID, order.Id, receipt.ReceiptKey).Count(&conflicts).Error; err != nil {
		return empty, err
	}
	if conflicts != 0 {
		return empty, ErrWalletRefundEvidence
	}
	if err := tx.Model(&WalletPaymentEvent{}).Where("top_up_id = ? AND kind = ? AND status = ?", order.Id, "receipt_conflict", "review_required").Count(&conflicts).Error; err != nil {
		return empty, err
	}
	if conflicts != 0 {
		return empty, ErrWalletRefundEvidence
	}
	return receipt, nil
}

// Invoice reconciliation stores a digest of the channel transaction and its
// actual cash amount. Both the read-only review and binding validate those facts.
func verifiedHistoricalInvoicePayment(order TopUp, proof InvoicePaymentReceipt, transactionID string, now int64) (WalletPaymentReceipt, error) {
	var empty WalletPaymentReceipt
	if order.WalletLifecycleVersion != 0 || order.PaymentProvider != PaymentProviderEpay || order.ProviderAccountRef == "" ||
		order.ProviderEnvironment == "" || order.Currency != "" && order.Currency != "CNY" || order.CurrencyExponent != 0 && order.CurrencyExponent != 2 ||
		transactionID == "" || len(transactionID) > 255 {
		return empty, ErrWalletRefundEvidence
	}
	digest := sha256.Sum256([]byte(PaymentProviderEpay + ":" + transactionID))
	if proof.ReceiptKey != hex.EncodeToString(digest[:]) || proof.Status != "verified" || proof.ExceptionReceiptKey != "" ||
		proof.Currency != "CNY" || proof.AmountMinor <= 0 || order.PaidMinor < 0 || order.PaidMinor > 0 && order.PaidMinor != proof.AmountMinor ||
		proof.PaidAt <= 0 || proof.PaidAt < order.CreateTime || proof.PaidAt > now {
		return empty, ErrWalletRefundEvidence
	}
	key := WalletPaymentReceiptKey(order.PaymentProvider, order.ProviderAccountRef, order.ProviderEnvironment, transactionID)
	return WalletPaymentReceipt{TopUpID: &order.Id, ReceiptKey: key, Provider: order.PaymentProvider, ProviderAccountRef: order.ProviderAccountRef,
		ProviderEnvironment: order.ProviderEnvironment, TransactionID: transactionID, AmountMinor: proof.AmountMinor, Currency: proof.Currency,
		CurrencyExponent: 2, PaidAt: proof.PaidAt, EvidenceSource: "verified_invoice", EvidenceRef: proof.ReceiptKey}, nil
}

func BindWalletRefundHistoricalPaymentTx(tx *gorm.DB, userID, actorID int, in WalletRefundHistoricalPayment) error {
	if tx == nil || userID <= 0 || actorID <= 0 || in.TopUpID <= 0 {
		return ErrWalletRefundEvidence
	}
	for _, field := range []string{in.TradeNo, in.TransactionID, in.EvidenceRef} {
		if field == "" || len(field) > 255 || strings.TrimSpace(field) != field || !utf8.ValidString(field) || strings.IndexFunc(field, unicode.IsControl) >= 0 {
			return ErrWalletRefundEvidence
		}
	}
	var order TopUp
	if err := lockForUpdate(WalletTopUpOnlyQuery(tx.Model(&TopUp{}))).Where("top_ups.id = ? AND top_ups.user_id = ? AND top_ups.tenant_id = 0 AND top_ups.trade_no = ? AND top_ups.status = ?", in.TopUpID, userID, in.TradeNo, common.TopUpStatusSuccess).Take(&order).Error; err != nil {
		return err
	}
	now := common.GetTimestamp()
	receipt, err := historicalInvoiceRefundReceipt(tx, order, in.TransactionID, now, 0)
	if err != nil {
		return err
	}
	key := historicalWalletPaymentLinkKey(receipt.ReceiptKey)
	var existing WalletRefundEvidence
	err = lockForUpdate(tx).Where("top_up_id = ? AND kind = ?", in.TopUpID, walletRefundOriginalPayment).Take(&existing).Error
	if err == nil {
		if existing.UserID != userID || existing.EvidenceRef != in.TransactionID || existing.ExternalKey != key {
			return ErrWalletRefundEvidence
		}
		return nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	// Preserve the raw transaction reference against which the original
	// invoice digest is checked again by every refund quote and confirmation.
	return tx.Create(&WalletRefundEvidence{TopUpID: in.TopUpID, UserID: userID, ActorID: actorID, Kind: walletRefundOriginalPayment,
		EventKey: key, ExternalKey: key, EvidenceRef: in.TransactionID, Reason: in.EvidenceRef,
		ObservedAt: receipt.PaidAt, CreatedAt: now}).Error
}

// walletRefundReviewPayments verifies original transactions in batches so a
// wallet with many old receipts does not issue queries for every order.
func walletRefundReviewPayments(tx *gorm.DB, userID int, orders []TopUp) (map[int]WalletPaymentReceipt, error) {
	now := common.GetTimestamp()
	receipts := make(map[int]WalletPaymentReceipt, len(orders))
	for part := range slices.Chunk(orders, 200) {
		ids := make([]int, 0, len(part))
		for _, o := range part {
			ids = append(ids, o.Id)
		}
		scope := tx.Model(&TopUp{}).Where("top_ups.user_id = ? AND top_ups.tenant_id=0 AND top_ups.id IN ?", userID, ids)
		var verified []WalletPaymentReceipt
		if err := walletRefundOriginalPaymentQuery(scope, now).Select("paid.*").Scan(&verified).Error; err != nil {
			return nil, err
		}
		for _, r := range verified {
			if r.TopUpID != nil && (walletConfirmedPayment{Currency: r.Currency}).hasValidCurrency() {
				receipts[*r.TopUpID] = r
			}
		}
	}
	var legacy []TopUp
	for _, o := range orders {
		if o.WalletLifecycleVersion == 0 && o.PaymentProvider == PaymentProviderEpay {
			legacy = append(legacy, o)
		}
	}
	if len(legacy) == 0 {
		return receipts, nil
	}
	hasInvoices := tx.Migrator().HasTable(&InvoicePaymentReceipt{})
	for chunk := range slices.Chunk(legacy, 200) {
		ids := make([]int, 0, len(chunk))
		for _, o := range chunk {
			ids = append(ids, o.Id)
		}
		var links []WalletRefundEvidence
		if err := tx.Select("top_up_id, external_key, evidence_ref").Where("user_id = ? AND top_up_id IN ? AND kind = ?", userID, ids, walletRefundOriginalPayment).Find(&links).Error; err != nil {
			return nil, err
		}
		byID := make(map[int]WalletRefundEvidence, len(links))
		for _, l := range links {
			byID[l.TopUpID] = l
		}

		var invoices []InvoicePaymentReceipt
		if hasInvoices {
			if err := tx.Where("top_up_id IN ? AND user_id = ? AND tenant_id = 0 AND provider = ?", ids, userID, PaymentProviderEpay).Find(&invoices).Error; err != nil {
				return nil, err
			}
		}
		proofs := make(map[int]InvoicePaymentReceipt, len(invoices))
		for _, r := range invoices {
			proofs[int(r.TopUpID)] = r
		}
		candidates := map[int]WalletPaymentReceipt{}
		keys := []string{}
		for _, o := range chunk {
			link, linked := byID[o.Id]
			native, hasNative := receipts[o.Id]
			if hasNative && !linked {
				continue
			}
			delete(receipts, o.Id)
			transaction := o.ProviderOrderID
			if linked {
				transaction = link.EvidenceRef
			}
			r, err := verifiedHistoricalInvoicePayment(o, proofs[o.Id], transaction, now)
			if err != nil || linked && link.ExternalKey != historicalWalletPaymentLinkKey(r.ReceiptKey) {
				continue
			}
			if hasNative && (native.TransactionID != transaction || native.AmountMinor != r.AmountMinor || native.Currency != r.Currency || native.CurrencyExponent != r.CurrencyExponent) {
				continue
			}
			r.ID = native.ID
			candidates[o.Id] = r
			keys = append(keys, r.ReceiptKey)
		}
		if len(candidates) == 0 {
			continue
		}
		var matching []WalletPaymentReceipt
		if err := tx.Select("id, top_up_id, receipt_key").Where("top_up_id IN ? OR receipt_key IN ?", ids, keys).Find(&matching).Error; err != nil {
			return nil, err
		}
		var disputed []int
		if err := tx.Model(&WalletPaymentEvent{}).Where("top_up_id IN ? AND kind = ? AND status = ?", ids, "receipt_conflict", "review_required").Pluck("top_up_id", &disputed).Error; err != nil {
			return nil, err
		}
		for _, id := range disputed {
			delete(candidates, id)
		}
		for id, r := range candidates {
			collision := slices.ContainsFunc(matching, func(other WalletPaymentReceipt) bool {
				return other.ID != r.ID && (other.TopUpID != nil && *other.TopUpID == id || other.ReceiptKey == r.ReceiptKey)
			})
			if !collision {
				receipts[id] = r
			}
		}
	}
	return receipts, nil
}

// WalletRefundQuotePaymentsTx captures the original cash and adjustments for
// a set of funding lots. The read and locked confirmation paths use identical facts.
type WalletRefundQuotePayment struct {
	TradeNo           string
	Receipt           WalletPaymentReceipt
	OccupiedMinor     int64
	SettledFeeMinor   int64
	InFlight          bool
	EvidenceThroughID int64
}

func WalletRefundQuotePaymentsTx(tx *gorm.DB, userID int, ids []int, lock bool) (map[int]WalletRefundQuotePayment, error) {
	out := make(map[int]WalletRefundQuotePayment, len(ids))
	slices.Sort(ids)
	for part := range slices.Chunk(slices.Compact(ids), 200) {
		q := WalletTopUpOnlyQuery(tx.Model(&TopUp{})).Where("top_ups.user_id=? AND top_ups.tenant_id=0 AND top_ups.status=? AND top_ups.id IN ?", userID, common.TopUpStatusSuccess, part)
		if lock {
			q = lockForUpdate(q)
		}
		var orders []TopUp
		if err := q.Select(walletRefundPurchaseColumns).Order("top_ups.id").Find(&orders).Error; err != nil {
			return nil, err
		}
		receipts, err := walletRefundReviewPayments(tx, userID, orders)
		if err != nil {
			return nil, err
		}
		var rows []WalletRefundEvidence
		if err := tx.Where("top_up_id IN ?", part).Order("id").Find(&rows).Error; err != nil {
			return nil, err
		}
		histories := map[int][]WalletRefundEvidence{}
		for _, e := range rows {
			histories[e.TopUpID] = append(histories[e.TopUpID], e)
		}
		settledFees, err := WalletRefundSettledFees(tx, part)
		if err != nil {
			return nil, err
		}
		for _, o := range orders {
			pay := WalletRefundQuotePayment{TradeNo: o.TradeNo, Receipt: receipts[o.Id]}
			if history := histories[o.Id]; len(history) > 0 && pay.Receipt.TopUpID != nil {
				pay.OccupiedMinor, pay.InFlight, err = walletRefundEvidenceOccupancy(history)
				if err != nil {
					return nil, err
				}
				pay.EvidenceThroughID = history[len(history)-1].ID
			}
			if fee := settledFees[o.Id]; fee > 0 && pay.Receipt.TopUpID != nil {
				if fee > pay.Receipt.AmountMinor-pay.OccupiedMinor {
					return nil, ErrWalletRefundEvidence
				}
				pay.SettledFeeMinor = fee
			}
			out[o.Id] = pay
		}
	}
	return out, nil
}
