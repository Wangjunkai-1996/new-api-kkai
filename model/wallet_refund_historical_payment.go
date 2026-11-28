package model

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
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
	if order.WalletLifecycleVersion != 0 || order.PaymentProvider != PaymentProviderEpay || order.ProviderAccountRef == "" ||
		order.ProviderEnvironment == "" || order.Currency != "" && order.Currency != "CNY" || order.CurrencyExponent != 0 && order.CurrencyExponent != 2 ||
		transactionID == "" || len(transactionID) > 255 || !tx.Migrator().HasTable(&InvoicePaymentReceipt{}) {
		return empty, ErrWalletRefundEvidence
	}
	digest := sha256.Sum256([]byte(PaymentProviderEpay + ":" + transactionID))
	var proof InvoicePaymentReceipt
	err := tx.Where("top_up_id = ? AND user_id = ? AND tenant_id = 0 AND provider = ?", order.Id, order.UserId, order.PaymentProvider).Take(&proof).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return empty, ErrWalletRefundEvidence
	}
	if err != nil {
		return empty, err
	}
	if proof.ReceiptKey != hex.EncodeToString(digest[:]) || proof.Status != "verified" || proof.ExceptionReceiptKey != "" ||
		proof.Currency != "CNY" || proof.AmountMinor <= 0 || order.PaidMinor < 0 || order.PaidMinor > 0 && order.PaidMinor != proof.AmountMinor ||
		proof.PaidAt <= 0 || proof.PaidAt < order.CreateTime || proof.PaidAt > now {
		return empty, ErrWalletRefundEvidence
	}
	key := WalletPaymentReceiptKey(order.PaymentProvider, order.ProviderAccountRef, order.ProviderEnvironment, transactionID)
	// A pending, conflicting, or separately assigned native receipt requires
	// payment reconciliation. The invoice must not mask it.
	var conflicts int64
	if err := tx.Model(&WalletPaymentReceipt{}).Where("id <> ? AND (top_up_id = ? OR receipt_key = ?)", matchedNativeID, order.Id, key).Count(&conflicts).Error; err != nil {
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
