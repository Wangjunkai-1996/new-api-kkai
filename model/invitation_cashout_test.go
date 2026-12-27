package model

import (
	"fmt"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func cashoutReceiptsTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { require.NoError(t, pool.Close()) })
	require.NoError(t, db.AutoMigrate(&TopUp{}, &WalletPaymentReceipt{}))
	return db
}

func cashoutFeedbackTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	mainType := common.MainDatabaseType()
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	t.Cleanup(func() { common.SetMainDatabaseType(mainType) })
	db := requestTicketTestDB(t)
	require.NoError(t, db.AutoMigrate(&CashoutFeedback{}))
	return db
}

func cashoutCNYOrder(id int, actual int64) (TopUp, WalletPaymentReceipt) {
	order := TopUp{
		Id: id, UserId: id + 100, TradeNo: fmt.Sprintf("topup-%d", id),
		TenantID: PlatformTenantID, Status: common.TopUpStatusSuccess,
		CreateTime: 1700000000, CompleteTime: 1700000100, WalletLifecycleVersion: 1,
		Currency: "CNY", CurrencyExponent: 2, PaidMinor: actual, PayableMinor: &actual,
		CreditedQuota: 51_000_000, PaymentProvider: PaymentProviderEpay, ProviderPaymentState: "paid",
		ProviderAccountRef: "merchant-1", ProviderEnvironment: "live", PricingMode: "fixed",
	}
	receipt := WalletPaymentReceipt{
		ID: int64(id + 1000), TopUpID: &id, PaidAt: order.CompleteTime, AmountMinor: actual,
		Provider: order.PaymentProvider, ProviderAccountRef: order.ProviderAccountRef, ProviderEnvironment: order.ProviderEnvironment,
		TransactionID: fmt.Sprintf("incoming-%d", id), Currency: "CNY", CurrencyExponent: 2,
		VerificationStatus: "verified", PricingVerified: true, ProcessingStatus: "credited", EvidenceRef: fmt.Sprintf("evidence-%d", id),
	}
	receipt.ReceiptKey = WalletPaymentReceiptKey(receipt.Provider, receipt.ProviderAccountRef, receipt.ProviderEnvironment, receipt.TransactionID)
	return order, receipt
}

func TestCashoutReceiptsUseVerifiedActualCNYOnly(t *testing.T) {
	db := cashoutReceiptsTestDB(t)
	order, paid := cashoutCNYOrder(1, 10000)
	discount, adjusted := cashoutCNYOrder(2, 9800)
	discount.PricingMode, discount.PaidMinor = "channel_adjusted", 10000
	discount.CreditedQuota = 50_000_000
	tenant, tenantReceipt := cashoutCNYOrder(3, 9000)
	tenant.TenantID = 5
	unverified, unverifiedReceipt := cashoutCNYOrder(4, 8000)
	unverifiedReceipt.PricingVerified = false
	dollars, usdReceipt := cashoutCNYOrder(5, 6000)
	dollars.Currency, usdReceipt.Currency = "USD", "USD"
	missing, _ := cashoutCNYOrder(6, 7000)
	pending, pendingReceipt := cashoutCNYOrder(7, 4000)
	pending.Status = common.TopUpStatusPending
	review, reviewReceipt := cashoutCNYOrder(8, 2000)
	reviewReceipt.ProcessingStatus = "review"
	exception, exceptionReceipt := cashoutCNYOrder(9, 1000)
	exceptionReceipt.ExceptionReason = "CREDIT_REVIEW"
	legacy, legacyReceipt := cashoutCNYOrder(10, 500)
	legacy.WalletLifecycleVersion = 0
	orders := []TopUp{discount, tenant, unverified, dollars, order, missing, pending, review, exception, legacy}
	require.NoError(t, db.Create(&orders).Error)
	receipts := []WalletPaymentReceipt{paid, adjusted, tenantReceipt, unverifiedReceipt, usdReceipt, pendingReceipt, reviewReceipt, exceptionReceipt, legacyReceipt}
	require.NoError(t, db.Create(&receipts).Error)
	sources := []CashoutSource{{TopUpID: 11, UserID: 111}}
	for _, source := range orders {
		sources = append(sources, CashoutSource{TopUpID: source.Id, UserID: source.UserId})
	}
	got, err := CashoutReceipts(t.Context(), db, sources)
	require.NoError(t, err)
	assert.Equal(t, []CashoutReceipt{
		{CashoutSource: CashoutSource{TopUpID: 2, UserID: 102}, AmountMinor: 9800, ReceiptID: "wallet_receipt:1002", PaidAt: adjusted.PaidAt},
		{CashoutSource: CashoutSource{TopUpID: 1, UserID: 101}, AmountMinor: 10000, ReceiptID: "wallet_receipt:1001", PaidAt: paid.PaidAt},
	}, got)
}

func TestCashoutReceiptsContradictoryEvidenceInvalidatesWholeBatch(t *testing.T) {
	db := cashoutReceiptsTestDB(t)
	order, paid := cashoutCNYOrder(1, 10000)
	require.NoError(t, db.Create(&order).Error)
	require.NoError(t, db.Create(&paid).Error)
	first := CashoutSource{TopUpID: 1, UserID: 101}
	for _, tc := range []struct {
		name   string
		mutate func(*WalletPaymentReceipt)
	}{
		{"mismatched value", func(r *WalletPaymentReceipt) { r.AmountMinor++ }},
		{"mismatched currency", func(r *WalletPaymentReceipt) { r.Currency = "USD" }},
		{"mismatched payee account", func(r *WalletPaymentReceipt) {
			r.ProviderAccountRef = "other-merchant"
			r.ReceiptKey = WalletPaymentReceiptKey(r.Provider, r.ProviderAccountRef, r.ProviderEnvironment, r.TransactionID)
		}},
		{"unrelated transaction", func(r *WalletPaymentReceipt) { r.TransactionID = "different-payment" }},
		{"payment before order", func(r *WalletPaymentReceipt) { r.PaidAt = order.CreateTime - 1 }},
		{"payment in future", func(r *WalletPaymentReceipt) { r.PaidAt = 1 << 62 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			batch := db.Begin()
			require.NoError(t, batch.Error)
			t.Cleanup(func() { require.NoError(t, batch.Rollback().Error) })
			second, inconsistent := cashoutCNYOrder(2, 9800)
			second.PricingMode, second.PaidMinor = "channel_adjusted", 10000
			tc.mutate(&inconsistent)
			require.NoError(t, batch.Create(&second).Error)
			require.NoError(t, batch.Create(&inconsistent).Error)
			got, err := CashoutReceipts(t.Context(), batch, []CashoutSource{first, {TopUpID: 2, UserID: 102}})
			assert.ErrorIs(t, err, ErrWalletPaymentEvidence)
			assert.Empty(t, got)
		})
	}
	_, err := CashoutReceipts(t.Context(), db, []CashoutSource{first, first})
	require.ErrorIs(t, err, ErrWalletPaymentEvidence)
	_, err = CashoutReceipts(t.Context(), db, []CashoutSource{{TopUpID: 1, UserID: 102}})
	require.ErrorIs(t, err, ErrWalletPaymentEvidence)
	_, extra := cashoutCNYOrder(2, 10000)
	extra.TopUpID = &order.Id
	require.NoError(t, db.Create(&extra).Error)
	got, err := CashoutReceipts(t.Context(), db, []CashoutSource{first})
	assert.ErrorIs(t, err, ErrWalletPaymentEvidence)
	assert.Empty(t, got)
}

func TestCashoutFeedbackTicketIsUniqueAndOwnerScoped(t *testing.T) {
	db := cashoutFeedbackTestDB(t)
	ctx := t.Context()
	_, err := CashoutFeedbackTicket(ctx, db, "TX01", 71, "dispute-one", false)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	ticket, err := CashoutFeedbackTicket(ctx, db, "TX01", 71, "dispute-one", true)
	require.NoError(t, err)
	assert.Equal(t, 71, ticket.UserID)
	assert.Equal(t, int64(PlatformTenantID), ticket.TenantID)
	assert.Equal(t, RequestTicketPending, ticket.Status)
	assert.Contains(t, ticket.Description, "TX01")
	assert.NotContains(t, ticket.Description, "dispute-one")
	for _, create := range []bool{false, true} {
		repeated, err := CashoutFeedbackTicket(ctx, db, "TX01", 71, "dispute-one", create)
		require.NoError(t, err)
		assert.Equal(t, ticket.ID, repeated.ID)
		_, err = CashoutFeedbackTicket(ctx, db, "TX01", 72, "dispute-one", create)
		assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
		_, err = CashoutFeedbackTicket(ctx, db, "TX01", 71, "other-ref", create)
		assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
		_, err = CashoutFeedbackTicket(ctx, db, "TX02", 71, "dispute-one", create)
		assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
	}
	detail, err := GetRequestTicketDetail(db, PlatformTenantID, 71, ticket.ID)
	require.NoError(t, err)
	require.Len(t, detail.Events, 1)
	assert.True(t, detail.Ticket.IsCashoutFeedback)
	accepted, err := TransitionRequestTicket(db, PlatformTenantID, ticket.ID, 99, ticket.Version, RequestTicketAccepted, "正在核对")
	require.NoError(t, err)
	for _, status := range []string{RequestTicketScheduling, RequestTicketDeveloping} {
		_, err = TransitionRequestTicket(db, PlatformTenantID, ticket.ID, 99, accepted.Version, status, "不应进入排期")
		assert.ErrorIs(t, err, ErrRequestTicketTransition)
	}
	_, err = TransitionRequestTicket(db, PlatformTenantID, ticket.ID, 99, accepted.Version, RequestTicketCompleted, "核对完成")
	require.NoError(t, err)
	notices, _, _, err := ListRequestTicketNotifications(db, PlatformTenantID, 71, 0, 10)
	require.NoError(t, err)
	require.Len(t, notices, 2)
	assert.True(t, notices[0].IsCashoutFeedback)
	var count int64
	require.NoError(t, db.Model(&RequestTicket{}).Count(&count).Error)
	assert.Equal(t, int64(1), count)
	require.NoError(t, db.Model(&RequestTicket{}).Where("id = ?", ticket.ID).Update("tenant_id", 9).Error)
	_, err = CashoutFeedbackTicket(ctx, db, "TX01", 71, "dispute-one", false)
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

func TestCashoutFeedbackTicketWriteFailureDoesNotLeavePartialLink(t *testing.T) {
	db := cashoutFeedbackTestDB(t)
	require.NoError(t, db.Migrator().DropTable(&RequestTicketEvent{}))
	_, err := CashoutFeedbackTicket(t.Context(), db, "TX02", 71, "dispute-two", true)
	require.Error(t, err)
	for _, table := range []any{&CashoutFeedback{}, &RequestTicket{}} {
		var n int64
		require.NoError(t, db.Model(table).Count(&n).Error)
		assert.Zero(t, n)
	}
	require.NoError(t, db.Migrator().CreateTable(&RequestTicketEvent{}))
	created, err := CashoutFeedbackTicket(t.Context(), db, "TX02", 71, "dispute-two", true)
	require.NoError(t, err)
	assert.Positive(t, created.ID)
}
