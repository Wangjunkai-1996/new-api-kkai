package model

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestWalletRefundHistoricalPaymentRequiresIndependentOriginal(t *testing.T) {
	db := setupWalletFundingSummaryDB(t)
	require.NoError(t, db.AutoMigrate(&WalletRefundEvidence{}))
	order := TopUp{Id: 81, TenantID: 0, UserId: 41, PaymentProvider: PaymentProviderEpay, TradeNo: "legacy-success", Status: common.TopUpStatusSuccess,
		ProviderAccountRef: "original-merchant", ProviderEnvironment: "production", CreditedQuota: 500, CreateTime: 10, CompleteTime: 30}
	require.NoError(t, db.Create(&order).Error)
	in := WalletRefundHistoricalPayment{TopUpID: order.Id, TradeNo: order.TradeNo, TransactionID: "channel-txn", EvidenceRef: "archive/page-2"}
	bind := func(input WalletRefundHistoricalPayment) error {
		return db.Transaction(func(tx *gorm.DB) error { return BindWalletRefundHistoricalPaymentTx(tx, 41, 72, input) })
	}
	require.ErrorIs(t, bind(in), ErrWalletRefundEvidence)
	sum := sha256.Sum256([]byte("epay:" + in.TransactionID))
	proof := InvoicePaymentReceipt{UserID: 41, TopUpID: int64(order.Id), Provider: PaymentProviderEpay, ReceiptKey: hex.EncodeToString(sum[:]), AmountMinor: 90000, Currency: "CNY", Status: "verified", PaidAt: 25}
	require.NoError(t, db.Create(&proof).Error)
	wrong := in
	wrong.TransactionID = "different-channel-txn"
	require.ErrorIs(t, bind(wrong), ErrWalletRefundEvidence)
	_, _, err := WalletRefundPayment(db, 41, order.Id, 100, false)
	require.ErrorIs(t, err, ErrWalletRefundEvidence)
	require.NoError(t, bind(in))
	require.NoError(t, bind(in))
	_, payment, err := WalletRefundPayment(db, 41, order.Id, 100, true)
	require.NoError(t, err)
	assert.Equal(t, in.TransactionID, payment.TransactionID)
	assert.EqualValues(t, 90000, payment.AmountMinor)
	assert.Equal(t, "original-merchant", payment.ProviderAccountRef)
	var links []WalletRefundEvidence
	require.NoError(t, db.Find(&links).Error)
	require.Len(t, links, 1)
	assert.Equal(t, 72, links[0].ActorID)
	assert.Equal(t, in.EvidenceRef, links[0].Reason)
	for _, table := range []any{&WalletPaymentReceipt{}, &KKAIOutboxEvent{}} {
		var count int64
		require.NoError(t, db.Model(table).Count(&count).Error)
		assert.Zero(t, count)
	}
	quota, err := GetUserQuota(41, true)
	require.NoError(t, err)
	assert.EqualValues(t, 10, quota)
	require.NoError(t, db.Model(&order).Updates(map[string]any{"currency": "CNY", "currency_exponent": 2}).Error)
	native := walletReceiptFor(&order, "later-conflicting-payment")
	native.ReceiptKey, native.Currency, native.CurrencyExponent, native.AmountMinor = "later-receipt", "CNY", 2, 90000
	native.ProcessingStatus, native.PricingVerified = "credited", true
	require.NoError(t, db.Create(&native).Error)
	rows, err := WalletRefundHistoricalReviewTx(db, 41)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Contains(t, rows[0].Blockers, "UNKNOWN_PAYMENT")
	require.NoError(t, db.Delete(&native).Error)
	require.NoError(t, db.Model(&order).Update("provider_account_ref", "changed-merchant").Error)
	_, _, err = WalletRefundPayment(db, 41, order.Id, 100, true)
	require.ErrorIs(t, err, ErrWalletRefundEvidence)
	require.NoError(t, db.Model(&order).Update("provider_account_ref", "original-merchant").Error)
	require.NoError(t, db.Model(&proof).Update("status", "exception").Error)
	_, _, err = WalletRefundPayment(db, 41, order.Id, 100, true)
	require.ErrorIs(t, err, ErrWalletRefundEvidence)
}

func TestWalletRefundHistoricalPaymentOriginalTransactionOnOrder(t *testing.T) {
	db := setupWalletFundingSummaryDB(t)
	require.NoError(t, db.AutoMigrate(&WalletRefundEvidence{}))
	order := TopUp{Id: 82, UserId: 41, PaymentProvider: PaymentProviderEpay, TradeNo: "original-trade", ProviderOrderID: "original-channel-txn",
		Status: common.TopUpStatusSuccess, ProviderAccountRef: "actual-merchant", ProviderEnvironment: "prod"}
	require.NoError(t, db.Create(&order).Error)
	h := sha256.Sum256([]byte("epay:" + order.ProviderOrderID))
	proof := InvoicePaymentReceipt{UserID: 41, TopUpID: int64(order.Id), Provider: PaymentProviderEpay, ReceiptKey: hex.EncodeToString(h[:]), AmountMinor: 65, Currency: "CNY", Status: "verified", PaidAt: 20}
	require.NoError(t, db.Create(&proof).Error)
	_, payment, err := WalletRefundPayment(db, 41, order.Id, 30, false)
	require.NoError(t, err)
	assert.EqualValues(t, 65, payment.AmountMinor)
	require.NoError(t, db.Model(&order).Update("provider_account_ref", "").Error)
	_, _, err = WalletRefundPayment(db, 41, order.Id, 30, false)
	require.ErrorIs(t, err, ErrWalletRefundEvidence)
}
