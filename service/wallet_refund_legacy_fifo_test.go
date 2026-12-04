package service

import (
	"fmt"
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newLegacyEpayRefundWallet(t *testing.T, used int64) refundTestWallet {
	t.Helper()
	f := newRefundTestWallet(t, 0, 0)
	oldLogDB := model.LOG_DB
	model.LOG_DB = f.db
	t.Cleanup(func() { model.LOG_DB = oldLogDB })
	require.NoError(t, f.db.AutoMigrate(&model.Log{}, &model.AuditLog{}, &model.Redemption{}, &model.Checkin{}, &model.KKAIInternalBalanceAdjustment{},
		&model.QuotaData{}, &model.Token{}, &model.UserSubscription{}, &model.SubscriptionOrder{}, &model.SubscriptionPreConsumeRecord{}, &model.MembershipAccount{}, &model.MembershipOrder{}))

	// Use a separate historical customer so no modern lot or funding change exists.
	const userID = 3
	const unit int64 = 500000
	require.NoError(t, f.db.Create(&model.User{Id: userID, Username: "legacy_cny", AffCode: "legacy_cny", Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, Quota: 12*unit - used, UsedQuota: used, RequestCount: 1}).Error)
	f.scope.UserID = userID
	const paidAt int64 = 1794927600 // 2026-11-17, before refund terms were recorded.
	for n, units := range []int64{2, 10} {
		paid := []int64{200, 900}[n]
		amount := strconv.FormatInt(units, 10)
		input := dto.WalletQuoteRequest{PaymentProvider: model.PaymentProviderEpay, PaymentMethod: "alipay", Amount: amount}
		display := dto.WalletCreditDisplay{Amount: amount, Unit: "USD"}
		snapshot, err := common.Marshal(map[string]any{
			"user_id": userID, "tenant_id": 0, "input": input, "expected_minor": paid, "credited_quota": units * unit,
			"currency": "CNY", "exponent": 2, "account_ref": "merchant", "environment": "test", "pricing_mode": "fixed",
			"stored_amount": units, "credit_display": display,
		})
		require.NoError(t, err)
		id := n + 2
		completed := paidAt + int64(n)*60
		order := model.TopUp{Id: id, UserId: userID, TradeNo: fmt.Sprintf("fifo-order-%d", id), Amount: units, Money: float64(paid) / 100,
			PaymentMethod: input.PaymentMethod, PaymentProvider: input.PaymentProvider, WalletLifecycleVersion: 1, Status: common.TopUpStatusSuccess,
			PricingMode: "fixed", PricingSnapshot: string(snapshot), Currency: "CNY", CurrencyExponent: 2, PaidMinor: paid, PayableMinor: &paid,
			CreditDisplayUnit: display.Unit, CreditDisplayAmount: amount, CreditedQuota: units * unit, CreateTime: completed - 10, CompleteTime: completed,
			ProviderAccountRef: "merchant", ProviderEnvironment: "test"}
		require.NoError(t, f.db.Create(&order).Error)
		txID := fmt.Sprintf("fifo-transaction-%d", id)
		receipt := model.WalletPaymentReceipt{TopUpID: &id, TransactionID: txID, Provider: order.PaymentProvider, ProviderEnvironment: order.ProviderEnvironment,
			ProviderAccountRef: order.ProviderAccountRef, Currency: order.Currency, CurrencyExponent: 2, AmountMinor: paid, PricingVerified: true,
			VerificationStatus: "verified", ProcessingStatus: "credited", PaidAt: completed, EvidenceRef: "provider:" + txID}
		receipt.ReceiptKey = model.WalletPaymentReceiptKey(receipt.Provider, receipt.ProviderAccountRef, receipt.ProviderEnvironment, receipt.TransactionID)
		require.NoError(t, f.db.Create(&receipt).Error)
	}
	require.NoError(t, f.db.Create(&model.Log{UserId: userID, Type: model.LogTypeConsume, Quota: int(used), CreatedAt: paidAt + 65,
		RequestId: "legacy-request", Other: `{"billing_source":"wallet"}`}).Error)
	return f
}

func requireUnbookedLegacyWallet(t *testing.T, f refundTestWallet) {
	t.Helper()
	for _, table := range []any{&model.WalletRefundFundingAccount{}, &model.WalletRefundFundingLot{}, &model.WalletRefundCase{}, &model.WalletRefundFundingHold{}} {
		var count int64
		require.NoError(t, f.db.Model(table).Where("user_id = ?", f.scope.UserID).Count(&count).Error)
		assert.Zero(t, count, "%T", table)
	}
}

func TestWalletRefundLegacyFIFOBooksOnlyAvailableLots(t *testing.T) {
	const unit int64 = 500000
	f := newLegacyEpayRefundWallet(t, 5*unit)
	q, err := WalletAdminRefundQuote(t.Context(), f.scope)
	require.NoError(t, err)
	require.True(t, q.Confirmable, "%v", q.Blockers)
	require.Len(t, q.Items, 2)
	assert.EqualValues(t, 2*unit, q.Items[0].ConsumedQuota)
	assert.Zero(t, q.Items[0].ClearQuota)
	assert.Zero(t, q.Items[0].RefundMinor)
	assert.EqualValues(t, 3*unit, q.Items[1].ConsumedQuota)
	assert.EqualValues(t, 7*unit, q.Items[1].ClearQuota)
	require.Len(t, q.CashTotals, 1)
	assert.Equal(t, "582", q.CashTotals[0].AmountMinor)
	requireUnbookedLegacyWallet(t, f)

	const reason = "客户请求按原单退款"
	id, err := AcceptWalletRefund(t.Context(), f.scope, "legacy-fifo", q.Token, reason)
	require.NoError(t, err)
	replayed, err := ReplayWalletRefundConfirmation(f.db, f.scope, "legacy-fifo", q.Token, reason)
	require.NoError(t, err)
	assert.Equal(t, id, replayed)
	assert.Equal(t, 7*unit, f.quota(t))
	f.work(t, id, "", "prepare")
	detail, err := WalletRefundDetail(f.db, f.scope.UserID, id)
	require.NoError(t, err)
	require.Equal(t, "processing", detail.State)
	require.Len(t, detail.Items, 1)
	item := detail.Items[0]
	assert.Equal(t, "fifo-order-3", item.TradeNo)
	assert.EqualValues(t, 582, item.RefundMinor)
	require.Positive(t, item.LotID)
	var lot model.WalletRefundFundingLot
	require.NoError(t, f.db.First(&lot, item.LotID).Error)
	assert.Equal(t, item.TopUpID, lot.TopUpID)
	assert.Equal(t, 7*unit, lot.FrozenQuota)
	assert.Zero(t, lot.AvailableQuota)
	var holds []model.WalletRefundFundingHold
	require.NoError(t, f.db.Where("user_id = ?", f.scope.UserID).Find(&holds).Error)
	require.Len(t, holds, 1)
	assert.Equal(t, lot.ID, holds[0].LotID)
	assert.Equal(t, item.ID, holds[0].OperationID)
	assert.Equal(t, 7*unit, holds[0].Quota)
	assert.Zero(t, f.quota(t))
}

func TestWalletRefundLegacyFIFORejectsChangedPayment(t *testing.T) {
	const unit int64 = 500000
	f := newLegacyEpayRefundWallet(t, 5*unit)
	q, err := WalletAdminRefundQuote(t.Context(), f.scope)
	require.NoError(t, err)
	require.True(t, q.Confirmable, "%v", q.Blockers)
	require.NoError(t, f.db.Model(&model.WalletPaymentReceipt{}).Where("top_up_id = ?", 3).Update("verification_status", "review_required").Error)
	_, err = AcceptWalletRefund(t.Context(), f.scope, "disputed", q.Token, "请核对")
	require.ErrorIs(t, err, ErrRefundStale)
	requireUnbookedLegacyWallet(t, f)
	assert.Equal(t, 7*unit, f.quota(t))
}

func TestWalletRefundLegacyFIFOInsufficientCashAfterFullPriceUsage(t *testing.T) {
	const unit int64 = 500000
	f := newLegacyEpayRefundWallet(t, 11*unit)
	q, err := WalletAdminRefundQuote(t.Context(), f.scope)
	require.NoError(t, err)
	require.Empty(t, q.Blockers)
	require.Len(t, q.Items, 2)
	assert.Equal(t, 9*unit, q.Items[1].ConsumedQuota)
	assert.Zero(t, q.Items[1].RefundMinor)
	assert.Equal(t, unit, q.WalletBalanceQuota)
	assert.Zero(t, q.ClearQuota)
	assert.False(t, q.Confirmable)
	assert.Empty(t, q.Token)
	require.Len(t, q.CashTotals, 1)
	assert.Equal(t, "CNY", q.CashTotals[0].Currency)
	assert.Equal(t, "0", q.CashTotals[0].AmountMinor)
	assert.Equal(t, 2, q.CashTotals[0].Exponent)
	requireUnbookedLegacyWallet(t, f)
	assert.Equal(t, unit, f.quota(t))
}

func TestWalletRefundLegacyFIFOReportsOnlyMissingAllocation(t *testing.T) {
	f := newLegacyEpayRefundWallet(t, 5*500000)
	// The totals reconcile, but only two units had arrived when five were spent.
	require.NoError(t, f.db.Model(&model.Log{}).Where("user_id = ?", f.scope.UserID).UpdateColumn("created_at", 1794927601).Error)
	q, err := WalletAdminRefundQuote(t.Context(), f.scope)
	require.NoError(t, err)
	assert.False(t, q.Confirmable)
	assert.Equal(t, []RefundBlocker{{Code: "FUNDING_HISTORY_UNVERIFIED"}}, q.Blockers)
	require.Len(t, q.HistoricalOrders, 2)
	for _, order := range q.HistoricalOrders {
		assert.NotNil(t, order.Paid)
		assert.NotNil(t, order.CreditedQuota)
		assert.Empty(t, order.Blockers)
	}
}

func TestWalletRefundLegacyFIFOTrackedLotUsesConfirmedRegularPrice(t *testing.T) {
	const unit int64 = 500000
	f := newLegacyEpayRefundWallet(t, 5*unit)
	require.NoError(t, f.db.Create(&model.WalletRefundFundingAccount{UserID: f.scope.UserID, Ready: true, Version: 1}).Error)
	require.NoError(t, f.db.Create(&model.WalletRefundFundingLot{UserID: f.scope.UserID, TopUpID: 3, SourceKind: "topup", SourceKey: "3", TotalQuota: 10 * unit, ConsumedQuota: 3 * unit, AvailableQuota: 7 * unit}).Error)
	q, err := WalletAdminRefundQuote(t.Context(), f.scope)
	require.NoError(t, err)
	require.True(t, q.Confirmable, "%v", q.Blockers)
	require.Len(t, q.CashTotals, 1)
	assert.Equal(t, "582", q.CashTotals[0].AmountMinor)
}

const firstLegacyUsageHour int64 = 1794931200 // The first complete hour after both top-ups.

func legacyWalletWithHourlyUsage(t *testing.T) refundTestWallet {
	t.Helper()
	const unit = 500000
	f := newLegacyEpayRefundWallet(t, 5*unit)
	user := f.scope.UserID
	require.NoError(t, f.db.Model(&model.User{}).Where("id = ?", user).Update("request_count", 5).Error)
	token := model.Token{Id: 11, UserId: user, Key: "historical-wallet", UsedQuota: 5 * unit}
	require.NoError(t, f.db.Create(&token).Error)
	require.NoError(t, f.db.Create(&[]model.QuotaData{
		{UserID: user, TokenID: token.Id, CreatedAt: firstLegacyUsageHour, Count: 2, Quota: 2 * unit},
		{UserID: user, TokenID: token.Id, CreatedAt: firstLegacyUsageHour + 3600, Count: 2, Quota: 2 * unit},
		{UserID: user, TokenID: token.Id, CreatedAt: firstLegacyUsageHour + 7200, Count: 1, Quota: unit},
	}).Error)
	// Retention deleted the first two requests and the first request of the next hour.
	require.NoError(t, f.db.Model(&model.Log{}).Where("request_id = ?", "legacy-request").
		Updates(map[string]any{"created_at": firstLegacyUsageHour + 3650, "token_id": token.Id, "quota": unit}).Error)
	require.NoError(t, f.db.Create(&model.Log{UserId: user, TokenId: token.Id, Type: model.LogTypeConsume, Quota: unit,
		CreatedAt: firstLegacyUsageHour + 7250, RequestId: "last-request", Other: `{"billing_source":"wallet"}`}).Error)
	return f
}

func TestWalletRefundLegacyFIFOWithRetainedHourlyUsage(t *testing.T) {
	const unit = 500000
	f := legacyWalletWithHourlyUsage(t)
	q, err := WalletAdminRefundQuote(t.Context(), f.scope)
	require.NoError(t, err)
	require.True(t, q.Confirmable, "%v", q.Blockers)
	require.Len(t, q.Items, 2)
	assert.EqualValues(t, 2*unit, q.Items[0].ConsumedQuota)
	assert.EqualValues(t, 3*unit, q.Items[1].ConsumedQuota)
	require.Len(t, q.CashTotals, 1)
	assert.Equal(t, "582", q.CashTotals[0].AmountMinor)
	requireUnbookedLegacyWallet(t, f)
	id, err := AcceptWalletRefund(t.Context(), f.scope, "hourly-fifo", q.Token, "余额退款")
	require.NoError(t, err)
	f.work(t, id, "", "prepare")
	detail, err := WalletRefundDetail(f.db, f.scope.UserID, id)
	require.NoError(t, err)
	require.Equal(t, "processing", detail.State)
	require.Len(t, detail.Items, 1)
	assert.Equal(t, "fifo-order-3", detail.Items[0].TradeNo)
	assert.EqualValues(t, 7*unit, detail.Items[0].ClearQuota)
	assert.EqualValues(t, 582, detail.Items[0].RefundMinor)
	assert.Zero(t, f.quota(t))
}

func TestWalletRefundLegacyFIFOWithEntireDetailExpired(t *testing.T) {
	f := legacyWalletWithHourlyUsage(t)
	require.NoError(t, f.db.Where("user_id = ?", f.scope.UserID).Delete(&model.Log{}).Error)
	q, err := WalletAdminRefundQuote(t.Context(), f.scope)
	require.NoError(t, err)
	require.True(t, q.Confirmable, "%v", q.Blockers)
	require.Len(t, q.CashTotals, 1)
	assert.Equal(t, "582", q.CashTotals[0].AmountMinor)
	requireUnbookedLegacyWallet(t, f)
}

func TestWalletRefundLegacyFIFORejectsConflictingHourlyEvidence(t *testing.T) {
	for _, conflict := range []string{"later hour shifted", "token charge mismatch", "other billing source"} {
		t.Run(conflict, func(t *testing.T) {
			f := legacyWalletWithHourlyUsage(t)
			q, err := WalletAdminRefundQuote(t.Context(), f.scope)
			require.NoError(t, err)
			require.True(t, q.Confirmable, "%v", q.Blockers)
			switch conflict {
			case "later hour shifted":
				// Lifetime sums still match. The surviving last request contradicts its hourly total.
				require.NoError(t, f.db.Model(&model.QuotaData{}).Where("user_id = ? AND created_at = ?", f.scope.UserID, firstLegacyUsageHour).
					Update("quota", 999999).Error)
				require.NoError(t, f.db.Model(&model.QuotaData{}).Where("user_id = ? AND created_at = ?", f.scope.UserID, firstLegacyUsageHour+7200).
					Update("quota", 500001).Error)
			case "token charge mismatch":
				require.NoError(t, f.db.Model(&model.Token{}).Where("user_id = ?", f.scope.UserID).Update("used_quota", 2499999).Error)
			case "other billing source":
				require.NoError(t, f.db.Create(&model.MembershipBillingRecord{UserID: f.scope.UserID, RequestID: "membership-request",
					Source: model.MembershipSource, State: "settled", ActualQuota: 500000, ChargedQuota: 500000}).Error)
			}
			blocked, err := WalletAdminRefundQuote(t.Context(), f.scope)
			require.NoError(t, err)
			assert.False(t, blocked.Confirmable)
			assert.Empty(t, blocked.Token)
			assert.Contains(t, blocked.Blockers, RefundBlocker{Code: "LEGACY_USAGE_UNVERIFIED"})
			_, err = AcceptWalletRefund(t.Context(), f.scope, "changed-hourly-evidence", q.Token, "余额退款")
			require.ErrorIs(t, err, ErrRefundStale)
			requireUnbookedLegacyWallet(t, f)
			assert.EqualValues(t, 3500000, f.quota(t))
		})
	}
}
