package model

import (
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWalletHistoryPaidAmountExcludesSecondPaymentUnderReview(t *testing.T) {
	db := setupWalletPaymentDB(t)
	orderID, otherID := 100, 101
	now := common.GetTimestamp()
	for _, id := range []int{orderID, otherID} {
		require.NoError(t, db.Create(&TopUp{Id: id, UserId: 41, TradeNo: "history-" + strconv.Itoa(id), Status: common.TopUpStatusSuccess, WalletLifecycleVersion: 1, PaymentProvider: PaymentProviderStripe, ProviderAccountRef: "merchant", ProviderEnvironment: "prod", Currency: "USD", CurrencyExponent: 2}).Error)
	}
	for _, receipt := range []WalletPaymentReceipt{
		{ReceiptKey: "settled", TopUpID: &orderID, AmountMinor: 200, Currency: "USD", CurrencyExponent: 2, VerificationStatus: "verified", ProcessingStatus: "credited"},
		{ReceiptKey: "second-payment", TopUpID: &orderID, AmountMinor: 300, Currency: "USD", CurrencyExponent: 2, VerificationStatus: "verified", ProcessingStatus: "review"},
		{ReceiptKey: "other-order", TopUpID: &otherID, AmountMinor: 900, Currency: "USD", CurrencyExponent: 2, VerificationStatus: "verified", ProcessingStatus: "credited"},
	} {
		receipt.Provider, receipt.ProviderAccountRef, receipt.ProviderEnvironment = PaymentProviderStripe, "merchant", "prod"
		receipt.PaidAt, receipt.EvidenceRef, receipt.PricingVerified = now, "verified-provider-evidence", true
		require.NoError(t, db.Create(&receipt).Error)
	}
	result, err := GetWalletCreditedReceipts([]int{orderID})
	require.NoError(t, err)
	require.Len(t, result, 1)
	assert.EqualValues(t, 200, result[orderID].AmountMinor, "the original receipt remains the displayed paid amount; a second payment needs separate review")
	assert.NotContains(t, result, otherID)
}

func TestWalletEpayProgressAndFollowUpRequireMatchingEvidence(t *testing.T) {
	db := setupWalletPaymentDB(t)
	now := common.GetTimestamp()
	tests := []struct {
		name          string
		receiptChange map[string]any
		progress      string
		tenantID      int64
		userID        int
		completed     bool
		oldOrder      bool
		noReceipt     bool
	}{
		{name: "old-notification", oldOrder: true, progress: "notification_received"},
		{name: "confirmed", receiptChange: map[string]any{"paid_at": now - 1}, progress: "confirmed"},
		{name: "fresh", receiptChange: map[string]any{"received_at": now}, progress: "notification_received"},
		{name: "completed", completed: true, receiptChange: map[string]any{"paid_at": now - 1}, progress: "confirmed"},
		{name: "other-tenant", tenantID: 7, progress: "notification_received"},
		{name: "other-user", userID: 42, progress: "notification_received"},
		{name: "unpaid", noReceipt: true},
		{name: "unverified", receiptChange: map[string]any{"verification_status": "unverified"}},
		{name: "price-unverified", receiptChange: map[string]any{"pricing_verified": false}},
		{name: "amount-mismatch", receiptChange: map[string]any{"amount_minor": 99}},
		{name: "currency-mismatch", receiptChange: map[string]any{"currency": "USD"}},
		{name: "account-mismatch", receiptChange: map[string]any{"provider_account_ref": "different-merchant"}},
		{name: "environment-mismatch", receiptChange: map[string]any{"provider_environment": "prod"}},
		{name: "evidence-mismatch", receiptChange: map[string]any{"exception_reason": "PAYMENT_EVIDENCE_MISMATCH"}},
		{name: "paid-before-creation", receiptChange: map[string]any{"paid_at": now - 3600}},
		{name: "paid-in-the-future", receiptChange: map[string]any{"paid_at": now + 3600}},
		{name: "query-without-paid-time", receiptChange: map[string]any{"evidence_source": "merchant_query"}},
	}
	ids := make([]int, 0, len(tests))
	expected := make(map[int]string)
	for _, tc := range tests {
		order := walletTestOrder(tc.name)
		order.UserId, order.TenantID = 41, tc.tenantID
		if tc.userID > 0 {
			order.UserId = tc.userID
		}
		order.CreateTime, order.Status = now-600, common.TopUpStatusPending
		order.WalletLifecycleVersion, order.CreateState, order.ProviderSessionID = 1, "ready", tc.name
		if tc.oldOrder {
			order.CreateTime = now - topUpQueryWindowSeconds - 1
		}
		if tc.completed {
			order.Status = common.TopUpStatusSuccess
		}
		require.NoError(t, db.Create(order).Error, tc.name)
		ids = append(ids, order.Id)
		if tc.noReceipt {
			continue
		}
		receipt := walletReceiptFor(order, tc.name)
		receipt.ReceiptKey, receipt.EvidenceSource = tc.name, "verified_callback"
		receipt.PricingVerified, receipt.PaidAt = true, 0
		receipt.ProcessingStatus, receipt.ReceivedAt = "review", now-PaymentFollowUpDelaySeconds
		require.NoError(t, db.Create(&receipt).Error, tc.name)
		if len(tc.receiptChange) != 0 {
			require.NoError(t, db.Model(&receipt).Updates(tc.receiptChange).Error, tc.name)
		}
		if tc.progress != "" {
			expected[order.Id] = tc.progress
		}
	}
	progress, err := GetWalletEpayPaymentProgress(ids)
	require.NoError(t, err)
	assert.Equal(t, expected, progress)

	input := WalletTopUpHistoryQuery{
		Scope:           WalletTopUpScope{UserID: 41, TenantID: 0},
		AllUsers:        true,
		QueryScope:      "recent",
		PaymentFollowUp: true,
		Limit:           1,
	}
	result, err := QueryWalletTopUps(input)
	require.NoError(t, err)
	require.Len(t, result.Orders, 1)
	assert.Equal(t, "confirmed", result.Orders[0].TradeNo)
	assert.EqualValues(t, 2, result.Counts["all"])
	assert.EqualValues(t, 2, result.Total)

	input.Offset = 1
	result, err = QueryWalletTopUps(input)
	require.NoError(t, err)
	require.Len(t, result.Orders, 1)
	assert.Equal(t, "old-notification", result.Orders[0].TradeNo)
	assert.EqualValues(t, 2, result.Total)

	input.AllUsers = false
	_, err = QueryWalletTopUps(input)
	require.ErrorIs(t, err, ErrResellerFinanceInvalidInput)
}
