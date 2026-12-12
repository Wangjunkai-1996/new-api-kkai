package service

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type refundTestWallet struct {
	db    *gorm.DB
	scope RefundScope
}

func newRefundTestWallet(t *testing.T, consumed, gift int64) refundTestWallet {
	t.Helper()
	t.Setenv("WALLET_REFUND_TRACKING_ENABLED", "true")
	t.Setenv("WALLET_REFUND_NEW_ENABLED", "true")
	t.Setenv("WALLET_PAYMENT_SECRET", strings.Repeat("p", 32))
	t.Setenv("WALLET_REFUND_INVITATIONS_SECRET", strings.Repeat("i", 32))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in WalletRefundInvitationRequest
		if r.Header.Get("Authorization") != "Bearer "+strings.Repeat("i", 32) || common.DecodeJson(r.Body, &in) != nil || in.TopUpID <= 0 {
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		path := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		action := path[len(path)-1]
		out := WalletRefundInvitationResult{UserID: in.UserID, TopUpID: in.TopUpID, RewardVersion: "v1", Kind: "none"}
		if len(path) > 1 {
			out.OperationID = path[len(path)-2]
		}
		switch action {
		case "preview":
			out.State = "preview"
		case "prepare":
			out.State = "prepared"
		case "commit", "release":
			if in.EvidenceRef == "" || in.DecisionVersion <= 0 {
				http.Error(w, "missing decision evidence", 400)
				return
			}
			if action == "commit" {
				out.State = "committed"
			} else {
				out.State = "released"
			}
		default:
			http.NotFound(w, r)
			return
		}
		body, err := common.Marshal(out)
		if err != nil {
			http.Error(w, "marshal", 500)
			return
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(server.Close)
	t.Setenv("WALLET_REFUND_INVITATIONS_URL", server.URL)
	db := newOutboxTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Task{}, &model.MembershipBillingRecord{}, &model.KKAIImageGeneration{}, &model.Midjourney{}))
	old := model.DB
	model.DB = db
	t.Cleanup(func() {
		model.DB = old
		sql, e := db.DB()
		if e == nil {
			_ = sql.Close()
		}
	})
	require.NoError(t, db.AutoMigrate(&model.Option{}, &model.User{}, &model.TopUp{}, &model.WalletPaymentReceipt{}, &model.WalletPaymentEvent{}))
	require.NoError(t, db.Create(&model.Option{Key: model.WalletRefundEnrollmentOption, Value: "true"}).Error)
	require.NoError(t, db.Create(&model.Option{Key: model.WalletRefundNewEnabledOption, Value: "true"}).Error)
	require.NoError(t, db.AutoMigrate(model.WalletRefundSchemaModels()...))
	require.NoError(t, model.InstallWalletRefundTrigger(db))
	require.NoError(t, db.Create(&model.User{Id: 1, Username: "admin", AffCode: "admin", Role: common.RoleRootUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.User{Id: 2, Username: "customer", AffCode: "cust", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Quota: 1000 - consumed + gift}).Error)
	require.NoError(t, db.Create(&model.WalletRefundFundingAccount{UserID: 2, Ready: true, Version: 1}).Error)
	id := 1
	order := model.TopUp{Id: id, UserId: 2, TradeNo: "order-1", Status: common.TopUpStatusSuccess, Currency: "CNY", CurrencyExponent: 2, PaymentProvider: "stripe", ProviderAccountRef: "merchant", ProviderEnvironment: "test", WalletLifecycleVersion: 1}
	require.NoError(t, db.Create(&order).Error)
	r := model.WalletPaymentReceipt{TopUpID: &id, Provider: order.PaymentProvider, ProviderAccountRef: "merchant", ProviderEnvironment: "test", TransactionID: "txn-1", PaidAt: common.GetTimestamp() - 60, VerificationStatus: "verified", ProcessingStatus: "credited", PricingVerified: true, EvidenceRef: "original-doc", AmountMinor: 90000, Currency: "CNY", CurrencyExponent: 2}
	r.ReceiptKey = model.WalletPaymentReceiptKey(r.Provider, r.ProviderAccountRef, r.ProviderEnvironment, r.TransactionID)
	require.NoError(t, db.Create(&r).Error)
	require.NoError(t, db.Create(&model.WalletRefundFundingLot{UserID: 2, TopUpID: id, SourceKey: "1", SourceKind: "topup", TotalQuota: 1000, AvailableQuota: 1000 - consumed, ConsumedQuota: consumed, PriceNumerator: 100, PriceDenominator: 1, TermsVersion: model.WalletRefundTermsVersion}).Error)
	if gift > 0 {
		require.NoError(t, db.Create(&model.WalletRefundFundingLot{UserID: 2, SourceKind: "signup", SourceKey: "2", TotalQuota: gift, AvailableQuota: gift}).Error)
	}
	return refundTestWallet{db, RefundScope{2, 1, common.RoleRootUser}}
}

func (f refundTestWallet) work(t *testing.T, id, item, action string) {
	t.Helper()
	var event model.KKAIOutboxEvent
	require.NoError(t, f.db.Where("event_key = ?", fmt.Sprintf("refund:%s:%s:%s", id, item, action)).First(&event).Error)
	require.NoError(t, handleWalletRefundWork(context.Background(), event))
}
func (f refundTestWallet) quota(t *testing.T) int64 {
	t.Helper()
	var u model.User
	require.NoError(t, f.db.Select("quota").First(&u, f.scope.UserID).Error)
	return u.Quota
}
func (f refundTestWallet) prepare(t *testing.T) string {
	t.Helper()
	q, err := WalletAdminRefundQuote(context.Background(), f.scope)
	require.NoError(t, err)
	require.True(t, q.Confirmable, "%v", q.Blockers)
	id, err := AcceptWalletRefund(context.Background(), f.scope, "confirm-1", q.Token, "用户要求退还余额")
	require.NoError(t, err)
	replay, err := ReplayWalletRefundConfirmation(f.db, f.scope, "confirm-1", q.Token, "用户要求退还余额")
	require.NoError(t, err)
	assert.Equal(t, id, replay)
	return id
}

func TestWalletRefundFeeQuoteAndHistory(t *testing.T) {
	f := newRefundTestWallet(t, 1, 0)
	// CNY 900.00 originally received, CNY 4.66 of regular-price usage.
	require.NoError(t, f.db.Model(&model.WalletRefundFundingLot{}).Where("top_up_id = ?", 1).Update("price_numerator", 466).Error)
	q, err := WalletAdminRefundQuote(t.Context(), f.scope)
	require.NoError(t, err)
	require.Len(t, q.Items, 1)
	require.Len(t, q.GrossTotals, 1)
	require.Len(t, q.FeeTotals, 1)
	require.Len(t, q.CashTotals, 1)
	assert.Equal(t, 300, q.FeeRateBPS)
	assert.Equal(t, "89534", q.GrossTotals[0].AmountMinor)
	assert.Equal(t, "2686", q.FeeTotals[0].AmountMinor)
	assert.Equal(t, "86848", q.CashTotals[0].AmountMinor)
	id, err := AcceptWalletRefund(t.Context(), f.scope, "fee-quote", q.Token, "balance payout")
	require.NoError(t, err)
	d, err := WalletRefundDetail(f.db, f.scope.UserID, id)
	require.NoError(t, err)
	require.Len(t, d.Items, 1)
	assert.Equal(t, q.RefundFeeSummary, d.RefundFeeSummary)
	assert.Equal(t, "89534", d.Items[0].GrossRefund.AmountMinor)
	assert.Equal(t, "2686", d.Items[0].Fee.AmountMinor)
	assert.Equal(t, "86848", d.Items[0].Refund.AmountMinor)
	f.work(t, id, "", "prepare")
	item := d.Items[0]
	_, err = RefundAction(f.db, f.scope, id, item.ID, "claim", "claim", RefundActionInput{ExpectedVersion: 1})
	require.NoError(t, err)
	_, err = RefundAction(f.db, f.scope, id, item.ID, "receipt", "gross", RefundActionInput{
		ExpectedVersion: 2, ObservedState: "succeeded", Currency: "CNY", AmountMinor: "89534", TransactionID: item.TransactionID, ProviderRefundID: "wrong-amount", ObservedAt: common.GetTimestamp(), EvidenceRef: "channel-statement",
	})
	require.NoError(t, err)
	d, err = WalletRefundDetail(f.db, f.scope.UserID, id)
	require.NoError(t, err)
	assert.Equal(t, "unknown", d.Items[0].State)
	assert.Empty(t, d.PaidTotals)
}

func TestWalletRefundReleasedHoldCannotRepaySettledFee(t *testing.T) {
	f := newRefundTestWallet(t, 400, 0)
	var lot model.WalletRefundFundingLot
	require.NoError(t, f.db.Where("top_up_id = ?", 1).First(&lot).Error)
	// A separate invitation rebate refund has already held part of this source.
	require.NoError(t, f.db.Transaction(func(tx *gorm.DB) error {
		return model.HoldWalletRefundFundsTx(tx, f.scope.UserID, "other-rebate", lot.ID, 10)
	}))
	id := f.prepare(t)
	f.work(t, id, "", "prepare")
	d, err := WalletRefundDetail(f.db, f.scope.UserID, id)
	require.NoError(t, err)
	require.Len(t, d.Items, 1)
	item := d.Items[0]
	_, err = RefundAction(f.db, f.scope, id, item.ID, "claim", "claim", RefundActionInput{ExpectedVersion: item.Version})
	require.NoError(t, err)
	_, err = RefundAction(f.db, f.scope, id, item.ID, "receipt", "paid", RefundActionInput{
		ExpectedVersion: 2, ObservedState: "succeeded", Currency: "CNY", AmountMinor: "48500", TransactionID: item.TransactionID, ProviderRefundID: "refunded", ObservedAt: common.GetTimestamp(), EvidenceRef: "statement",
	})
	require.NoError(t, err)
	require.NoError(t, f.db.Transaction(func(tx *gorm.DB) error {
		return model.FinishWalletRefundRewardFundsTx(tx, f.scope.UserID, "other-rebate", false)
	}))
	q, err := WalletAdminRefundQuote(t.Context(), f.scope)
	require.NoError(t, err)
	require.Len(t, q.Items, 1)
	assert.EqualValues(t, 10, q.WalletBalanceQuota)
	assert.False(t, q.Confirmable)
	assert.Equal(t, "50000", q.Items[0].Occupied.AmountMinor)
	assert.Equal(t, "0", q.Items[0].Refund.AmountMinor)
	invoice, err := model.WalletRefundInvoiceAmounts(f.db, []int{item.TopUpID}, false)
	require.NoError(t, err)
	assert.EqualValues(t, 48500, invoice[item.TopUpID].Minor)
}

func TestWalletRefundPriorPolicyPreparingCase(t *testing.T) {
	f := newRefundTestWallet(t, 400, 0)
	q, err := WalletAdminRefundQuote(t.Context(), f.scope)
	require.NoError(t, err)
	require.Len(t, q.Items, 1)
	item := q.Items[0].WalletRefundItem
	// A pre-upgrade token was bound to the funding facts and invitation. It
	// cannot confirm a new case after the payout policy changes.
	oldDigest, err := refundDigest([]any{q.localDigest, q.Summary, []any{item.TopUpID, item.BeneficiaryID, item.RewardVersion, item.OriginalOperationID, item.RewardID, item.RewardSourceQuota, item.RebateKind, item.HeldQuota}})
	require.NoError(t, err)
	token, err := SignWalletQuote(walletRefundClaims{"admin-wallet-refund-v1", f.scope.ActorID, f.scope.UserID, oldDigest, q.ExpiresAt})
	require.NoError(t, err)
	_, err = AcceptWalletRefund(t.Context(), f.scope, "expired-policy", token, "balance payout")
	require.ErrorIs(t, err, ErrRefundStale)

	// A case already accepted by that binary must still freeze and settle for
	// the original 500.00. Its payout was snapshotted without a fee.
	c := model.WalletRefundCase{ID: "wr_previously_accepted", UserID: f.scope.UserID, ActiveUser: &f.scope.UserID, ActorID: f.scope.ActorID, State: "preparing", Version: 1, LocalDigest: q.localDigest, QuoteDigest: oldDigest, ClearQuota: 600}
	item.CaseID, item.ID = c.ID, c.ID+"_1"
	item.State, item.Version, item.RefundMinor = "pending", 1, 50000
	require.NoError(t, f.db.Create(&c).Error)
	require.NoError(t, f.db.Create(&item).Error)
	require.NoError(t, enqueueRefund(t.Context(), f.db, c.ID, "", "prepare"))
	f.work(t, c.ID, "", "prepare")
	d, err := WalletRefundDetail(f.db, c.UserID, c.ID)
	require.NoError(t, err)
	require.Equal(t, "processing", d.State)
	assert.Zero(t, d.FeeRateBPS)
	assert.Nil(t, d.Items[0].Fee)
	assert.Equal(t, "50000", d.Items[0].Refund.AmountMinor)
	_, err = RefundAction(f.db, f.scope, c.ID, item.ID, "claim", "claim", RefundActionInput{ExpectedVersion: 1})
	require.NoError(t, err)
	_, err = RefundAction(f.db, f.scope, c.ID, item.ID, "receipt", "paid", RefundActionInput{
		ExpectedVersion: 2, ObservedState: "succeeded", Currency: "CNY", AmountMinor: "50000", TransactionID: item.TransactionID, ProviderRefundID: "prior-refund", ObservedAt: common.GetTimestamp(), EvidenceRef: "statement",
	})
	require.NoError(t, err)
	d, err = WalletRefundDetail(f.db, c.UserID, c.ID)
	require.NoError(t, err)
	assert.Equal(t, "refunded", d.State)
	require.Len(t, d.PaidTotals, 1)
	assert.Equal(t, "50000", d.PaidTotals[0].AmountMinor)
}

func TestWalletRefundRedemptionReference(t *testing.T) {
	sources := []struct{ kind, key string }{
		{"unknown", "redemption:42"}, {"unknown", "redemption:+12"},
		{"unknown", "redemption:0"}, {"unknown", "redemption:003"},
		{"unknown", "redemption:9223372036854775808"}, {"unknown", "redemption:private-code"},
		{"unknown", "other:15"}, {"signup", "redemption:87"},
	}
	f := newRefundTestWallet(t, 1000, int64(len(sources)))
	require.NoError(t, f.db.AutoMigrate(&model.Redemption{}))
	require.NoError(t, f.db.Where("source_kind = ?", "signup").Delete(&model.WalletRefundFundingLot{}).Error)
	for n, source := range sources {
		lot := model.WalletRefundFundingLot{UserID: f.scope.UserID, SourceKind: source.kind, SourceKey: source.key, TotalQuota: 10, AvailableQuota: 1, ConsumedQuota: 9, CompletedAt: int64(n + 1)}
		require.NoError(t, f.db.Create(&lot).Error)
	}
	scope := f.scope
	scope.Role = common.RoleCommonUser
	_, err := WalletAdminRefundQuote(t.Context(), scope)
	require.ErrorIs(t, err, ErrRefundForbidden)
	q, err := WalletAdminRefundQuote(t.Context(), f.scope)
	require.NoError(t, err)
	require.Len(t, q.Items, len(sources))
	assert.Contains(t, q.Blockers, RefundBlocker{Code: "FUNDING_EVIDENCE_MISSING"})
	assert.False(t, q.Confirmable)
	assert.Empty(t, q.Token)
	for n, item := range q.Items {
		payload, err := common.Marshal(item)
		require.NoError(t, err)
		assert.NotContains(t, string(payload), sources[n].key)
		assert.Equal(t, sources[n].kind, item.SourceKind)
		assert.Nil(t, item.Paid)
		assert.Nil(t, item.Refund)
		assert.NotContains(t, string(payload), "redemption_id")
		assert.NotContains(t, string(payload), "credited_quota")
	}
}

func TestWalletRefundConfirmReplayWithRefreshedQuote(t *testing.T) {
	f := newRefundTestWallet(t, 400, 0)
	q, err := WalletAdminRefundQuote(t.Context(), f.scope)
	require.NoError(t, err)
	require.True(t, q.Confirmable)
	const reason = "用户要求退还余额"
	id, err := AcceptWalletRefund(t.Context(), f.scope, "confirm", q.Token, reason)
	require.NoError(t, err)
	refreshed, err := SignWalletQuote(walletRefundClaims{"admin-wallet-refund-v1", f.scope.ActorID, f.scope.UserID, q.Digest, q.ExpiresAt + 30})
	require.NoError(t, err)
	replay, err := ReplayWalletRefundConfirmation(f.db, f.scope, "confirm", refreshed, reason)
	require.NoError(t, err)
	assert.Equal(t, id, replay)
	_, err = ReplayWalletRefundConfirmation(f.db, f.scope, "confirm", refreshed, "不同退款原因")
	require.ErrorIs(t, err, model.ErrWalletRefundConflict)

	require.NoError(t, f.db.Model(&model.WalletRefundCommand{}).Where("case_id = ?", id).Update("request_hash", refundConfirmHash(q.Token, reason)).Error)
	replay, err = ReplayWalletRefundConfirmation(f.db, f.scope, "confirm", q.Token, reason)
	require.NoError(t, err)
	assert.Equal(t, id, replay)
}

func TestWalletRefundHistoricalAccountRequiresFundingHistory(t *testing.T) {
	f := newRefundTestWallet(t, 400, 0)
	require.NoError(t, f.db.Where("user_id = ?", f.scope.UserID).Delete(&model.WalletRefundFundingLot{}).Error)
	require.NoError(t, f.db.Where("user_id = ?", f.scope.UserID).Delete(&model.WalletRefundFundingAccount{}).Error)
	require.NoError(t, f.db.Model(&model.TopUp{}).Where("id = 1").Update("credited_quota", 1000).Error)
	original := model.TopUp{Id: 2, UserId: f.scope.UserID, TradeNo: "historic-order", Status: common.TopUpStatusSuccess, PaymentProvider: model.PaymentProviderEpay}
	require.NoError(t, f.db.Create(&original).Error)

	for range 2 {
		q, err := WalletAdminRefundQuote(t.Context(), f.scope)
		require.NoError(t, err)
		assert.False(t, q.Confirmable)
		assert.Empty(t, q.Token)
		assert.Empty(t, q.CashTotals)
		assert.Zero(t, q.ClearQuota)
		assert.EqualValues(t, 600, q.WalletBalanceQuota)
		require.Len(t, q.HistoricalOrders, 2)
		require.NotNil(t, q.HistoricalOrders[0].Paid)
		assert.Equal(t, "90000", q.HistoricalOrders[0].Paid.AmountMinor)
		require.NotNil(t, q.HistoricalOrders[0].CreditedQuota)
		assert.EqualValues(t, 1000, *q.HistoricalOrders[0].CreditedQuota)
		assert.Nil(t, q.HistoricalOrders[1].Paid)
		assert.Nil(t, q.HistoricalOrders[1].CreditedQuota)
		assert.Contains(t, q.Blockers, RefundBlocker{Code: "FUNDING_HISTORY_UNVERIFIED"})
		assert.Contains(t, q.Blockers, RefundBlocker{Code: "UNKNOWN_PAYMENT", TopUpID: original.Id, TradeNo: original.TradeNo})
	}
	var proposed RefundActionInput
	require.NoError(t, common.UnmarshalJsonStr(`{"kind":"opening","reason":"account review","opening":{"user_id":2,"expected_quota":600,"lots":[{"top_up_id":2,"used_quota":0}]}}`, &proposed))
	_, err := RefundAction(f.db, f.scope, "", "", "evidence", "opening", proposed)
	require.ErrorIs(t, err, ErrRefundInvalid)
	assert.EqualValues(t, 600, f.quota(t))
	for _, table := range []any{&model.WalletRefundFundingAccount{}, &model.WalletRefundFundingLot{}, &model.WalletRefundFundingHold{}, &model.WalletRefundCase{}, &model.WalletRefundCommand{}} {
		var count int64
		require.NoError(t, f.db.Model(table).Count(&count).Error)
		assert.Zero(t, count, "%T", table)
	}
}

func TestWalletRefundHistoricalOverdraftHasNothingToFreeze(t *testing.T) {
	f := newRefundTestWallet(t, 400, 0)
	require.NoError(t, f.db.Where("user_id = ?", f.scope.UserID).Delete(&model.WalletRefundFundingAccount{}).Error)
	require.NoError(t, f.db.Model(&model.User{}).Where("id = ?", f.scope.UserID).Update("quota", -3).Error)
	q, err := WalletAdminRefundQuote(t.Context(), f.scope)
	require.NoError(t, err)
	assert.Zero(t, q.ClearQuota)
	assert.False(t, q.Confirmable)
	assert.EqualValues(t, -3, f.quota(t))
}

func TestWalletRefundHistoricalPaymentRequiresOriginalReceipt(t *testing.T) {
	f := newRefundTestWallet(t, 400, 0)
	require.NoError(t, f.db.AutoMigrate(&model.InvoicePaymentReceipt{}))
	require.NoError(t, f.db.Where("top_up_id = ?", 1).Delete(&model.WalletPaymentReceipt{}).Error)
	require.NoError(t, f.db.Model(&model.TopUp{}).Where("id = 1").Updates(map[string]any{
		"payment_provider": model.PaymentProviderEpay, "wallet_lifecycle_version": 0,
	}).Error)
	ref := model.WalletRefundHistoricalPayment{TopUpID: 1, TradeNo: "order-1", TransactionID: "original-transaction", EvidenceRef: "merchant-statement"}
	in := RefundActionInput{Kind: "historical_payment", TopUpID: ref.TopUpID, Reason: "核对原交易", HistoricalPayment: &ref}
	_, err := RefundAction(f.db, f.scope, "", "", "evidence", "bind", in)
	require.ErrorIs(t, err, model.ErrWalletRefundEvidence)

	digest := sha256.Sum256([]byte(model.PaymentProviderEpay + ":" + ref.TransactionID))
	receipt := model.InvoicePaymentReceipt{UserID: f.scope.UserID, TopUpID: 1, Provider: model.PaymentProviderEpay, ReceiptKey: fmt.Sprintf("%x", digest), AmountMinor: 90000, Currency: "CNY", Status: "verified", PaidAt: common.GetTimestamp() - 60}
	require.NoError(t, f.db.Create(&receipt).Error)
	q, err := WalletAdminRefundQuote(t.Context(), f.scope)
	require.NoError(t, err)
	assert.False(t, q.Confirmable)
	assert.Contains(t, q.Blockers, RefundBlocker{Code: "UNKNOWN_PAYMENT", TopUpID: ref.TopUpID, TradeNo: ref.TradeNo})
	in.AmountMinor = "100000"
	_, err = RefundAction(f.db, f.scope, "", "", "evidence", "bind", in)
	require.ErrorIs(t, err, ErrRefundInvalid)
	in.AmountMinor = ""
	for range 2 {
		_, err = RefundAction(f.db, f.scope, "", "", "evidence", "bind", in)
		require.NoError(t, err)
	}
	var commands []model.WalletRefundCommand
	require.NoError(t, f.db.Find(&commands).Error)
	require.Len(t, commands, 1)
	assert.Equal(t, f.scope.ActorID, commands[0].ActorID)
	assert.Equal(t, in.Reason, commands[0].Reason)
	assert.Contains(t, commands[0].Observation, ref.EvidenceRef)
	assert.EqualValues(t, 600, f.quota(t))
	q, err = WalletAdminRefundQuote(t.Context(), f.scope)
	require.NoError(t, err)
	require.True(t, q.Confirmable, "%v", q.Blockers)
	require.Len(t, q.CashTotals, 1)
	assert.Equal(t, "48500", q.CashTotals[0].AmountMinor)

	// A newly disputed original invalidates the earlier confirmation token.
	require.NoError(t, f.db.Model(&receipt).Update("status", "review_required").Error)
	_, err = AcceptWalletRefund(t.Context(), f.scope, "old-quote", q.Token, "原路退还")
	require.ErrorIs(t, err, ErrRefundStale)
	assert.EqualValues(t, 600, f.quota(t))
	var count int64
	require.NoError(t, f.db.Model(&model.WalletRefundCase{}).Count(&count).Error)
	assert.Zero(t, count)
}

func TestWalletRefundSynchronousRelayBeforeEnrollment(t *testing.T) {
	f := newRefundTestWallet(t, 0, 0)
	require.NoError(t, f.db.Model(&model.Option{}).Where(&model.Option{Key: model.WalletRefundEnrollmentOption}).Update("value", "false").Error)
	user := model.User{Id: 3, Username: "legacy-relay", AffCode: "legacy-relay", Quota: 100}
	require.NoError(t, f.db.Create(&user).Error)
	t.Setenv("WALLET_REFUND_TRACKING_ENABLED", "false")
	oldSettled := &WalletFunding{userId: user.Id, requestID: "old-settle"}
	oldReleased := &WalletFunding{userId: user.Id, requestID: "old-release"}
	require.NoError(t, oldSettled.PreConsume(4))
	require.NoError(t, oldReleased.PreConsume(3))
	t.Setenv("WALLET_REFUND_TRACKING_ENABLED", "true")
	wallet := &WalletFunding{userId: user.Id, requestID: "synchronous-settle"}
	require.NoError(t, wallet.PreConsume(0))
	var receipt model.WalletRefundUsage
	require.NoError(t, f.db.Where("request_id = ?", wallet.requestID).Take(&receipt).Error)
	require.Equal(t, "reserved", receipt.State)
	assert.Zero(t, receipt.Quota)

	session := &BillingSession{funding: wallet, relayInfo: &relaycommon.RelayInfo{UserId: user.Id, IsPlayground: true}}
	require.NoError(t, session.ReserveBeforeSubmit(30))
	require.Error(t, session.ReserveBeforeSubmit(110))
	cancelled := &WalletFunding{userId: user.Id, requestID: "synchronous-release"}
	require.NoError(t, cancelled.PreConsume(10))
	applied, err := model.SetWalletRefundUsageTx(f.db, user.Id, "task:legacy", 10, "reserve")
	require.NoError(t, err)
	assert.False(t, applied)

	// Both live relay requests keep their funding choice across enrollment.
	require.NoError(t, f.db.Model(&model.Option{}).Where(&model.Option{Key: model.WalletRefundEnrollmentOption}).Update("value", "true").Error)
	require.NoError(t, session.Settle(35))
	require.NoError(t, cancelled.Refund())
	require.NoError(t, cancelled.Refund())
	require.NoError(t, oldSettled.Settle(2))
	require.NoError(t, oldReleased.Refund())
	var receipts []model.WalletRefundUsage
	require.NoError(t, f.db.Where("user_id = ?", user.Id).Order("request_id").Find(&receipts).Error)
	require.Len(t, receipts, 2)
	assert.Equal(t, "release", receipts[0].State)
	assert.Zero(t, receipts[0].FinalQuota)
	assert.Equal(t, "settle", receipts[1].State)
	assert.EqualValues(t, 35, receipts[1].FinalQuota)
	balance, err := model.GetUserQuota(user.Id, true)
	require.NoError(t, err)
	assert.EqualValues(t, 59, balance)
	var accounts int64
	require.NoError(t, f.db.Model(&model.WalletRefundFundingAccount{}).Where("user_id = ?", user.Id).Count(&accounts).Error)
	assert.Zero(t, accounts)
}

func TestWalletRefundWaitsForAmbiguousTaskBilling(t *testing.T) {
	for _, tc := range []struct {
		name       string
		status     model.TaskStatus
		finalQuota int64
		cash       string
	}{
		{"late success", model.TaskStatusSuccess, 475, "36375"},
		{"late failure", model.TaskStatusFailure, 600, "48500"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRefundTestWallet(t, 400, 0)
			ctx := t.Context()
			require.NoError(t, f.db.AutoMigrate(&model.Task{}))
			task := model.Task{TaskID: "tracked-task", UserId: f.scope.UserID, Status: model.TaskStatusNotStart, PrivateData: model.TaskPrivateData{BillingState: model.TaskBillingStatePending}}
			require.NoError(t, f.db.Create(&task).Error)
			_, err := model.ReserveTaskBilling(ctx, task.ID, model.TaskBillingReservationRequest{Source: model.TaskBillingSourceWallet, Quota: 100})
			require.NoError(t, err)
			_, claimed, err := model.ClaimTaskSubmission(ctx, task.ID, nil)
			require.NoError(t, err)
			require.True(t, claimed)

			recovery := TaskBillingRecoveryHandler{}
			payload, err := common.Marshal(TaskBillingRecoveryPayload{TaskID: task.ID})
			require.NoError(t, err)
			require.NoError(t, recovery.Handle(ctx, model.KKAIOutboxEvent{Payload: string(payload)}))
			require.NoError(t, f.db.First(&task, task.ID).Error)
			assert.EqualValues(t, model.TaskStatusUnknown, task.Status)
			assert.Equal(t, model.TaskBillingStateCompleted, task.PrivateData.BillingState)
			assert.EqualValues(t, 500, f.quota(t))
			q, err := WalletAdminRefundQuote(ctx, f.scope)
			require.NoError(t, err)
			assert.False(t, q.Confirmable)
			assert.Contains(t, q.Blockers, RefundBlocker{Code: "BILLING_IN_FLIGHT"})

			payload, err = common.Marshal(TaskBillingRecoveryPayload{
				TaskID: task.ID, Acceptance: &TaskBillingRecoveryAcceptanceReceipt{
					UpstreamTaskID: "accepted-task", Status: tc.status, TargetQuota: 125,
				},
			})
			require.NoError(t, err)
			for range 2 {
				require.NoError(t, recovery.Handle(ctx, model.KKAIOutboxEvent{Payload: string(payload)}))
			}
			assert.Equal(t, tc.finalQuota, f.quota(t))
			q, err = WalletAdminRefundQuote(ctx, f.scope)
			require.NoError(t, err)
			require.True(t, q.Confirmable, "%v", q.Blockers)
			require.Len(t, q.CashTotals, 1)
			assert.Equal(t, tc.cash, q.CashTotals[0].AmountMinor)
		})
	}
}

func TestWalletRefundUnsubmittedTaskHasNoReservationToSettle(t *testing.T) {
	f := newRefundTestWallet(t, 400, 0)
	require.NoError(t, f.db.AutoMigrate(&model.Task{}))
	task := model.Task{
		TaskID: "unsubmitted-task", UserId: f.scope.UserID, Status: model.TaskStatusNotStart,
		PrivateData: model.TaskPrivateData{BillingState: model.TaskBillingStatePending, BillingSource: model.TaskBillingSourceWallet},
	}
	require.NoError(t, f.db.Create(&task).Error)
	payload, err := common.Marshal(TaskBillingRecoveryPayload{TaskID: task.ID})
	require.NoError(t, err)
	require.NoError(t, (TaskBillingRecoveryHandler{}).Handle(t.Context(), model.KKAIOutboxEvent{Payload: string(payload)}))
	require.NoError(t, f.db.First(&task, task.ID).Error)
	assert.EqualValues(t, model.TaskStatusFailure, task.Status)
	assert.Equal(t, model.TaskBillingStateCompleted, task.PrivateData.BillingState)
	assert.EqualValues(t, 600, f.quota(t))
	q, err := WalletAdminRefundQuote(t.Context(), f.scope)
	require.NoError(t, err)
	assert.True(t, q.Confirmable, "%v", q.Blockers)
}

func TestTaskBillingRecoveryReleasesUnconfirmedVideoWallet(t *testing.T) {
	cases := []struct {
		name          string
		state         string
		action        string
		studioVersion int
	}{
		{name: "video action", state: model.TaskBillingStateAmbiguous, action: constant.TaskActionImageToVideo},
		{name: "previously completed", state: model.TaskBillingStateCompleted, action: constant.TaskActionImageToVideo},
		{name: "studio with blank action", state: model.TaskBillingStateAmbiguous, studioVersion: 4},
		{name: "previously completed studio with blank action", state: model.TaskBillingStateCompleted, studioVersion: 4},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newRefundTestWallet(t, 400, 0)
			ctx := t.Context()
			require.NoError(t, f.db.AutoMigrate(&model.Token{}))
			token := model.Token{UserId: f.scope.UserID, Key: "video-wallet-token", RemainQuota: 200}
			require.NoError(t, f.db.Create(&token).Error)
			task := model.Task{
				TaskID: "unconfirmed-video", UserId: f.scope.UserID, Action: tc.action,
				Status: model.TaskStatusNotStart,
				PrivateData: model.TaskPrivateData{
					BillingState:               model.TaskBillingStatePending,
					RecoveryAt:                 time.Now().Add(time.Hour).Unix(),
					AssetHostedResult:          tc.studioVersion > 0 || tc.state == model.TaskBillingStateCompleted,
					StudioSpecificationVersion: tc.studioVersion,
				},
			}
			require.NoError(t, f.db.Create(&task).Error)
			_, err := model.ReserveTaskBilling(ctx, task.ID, model.TaskBillingReservationRequest{
				Source: model.TaskBillingSourceWallet, Quota: 100, TokenID: token.Id, TokenKey: token.Key,
			})
			require.NoError(t, err)
			claimed, won, err := model.ClaimTaskSubmission(ctx, task.ID, nil)
			require.NoError(t, err)
			require.True(t, won)
			claimed.Status = model.TaskStatusUnknown
			claimed.PrivateData.BillingState = tc.state
			require.NoError(t, f.db.Save(claimed).Error)
			require.NoError(t, EnqueueTaskBillingRecovery(ctx, f.db, claimed))
			var event model.KKAIOutboxEvent
			require.NoError(t, f.db.Where("event_key = ?", model.TaskBillingRecoveryEventKey(task.ID)).Take(&event).Error)
			handler := TaskBillingRecoveryHandler{}
			require.ErrorIs(t, handler.Handle(ctx, event), model.ErrTaskAccountingNotReady)
			assert.EqualValues(t, 500, f.quota(t))

			claimed.PrivateData.RecoveryAt = time.Now().Add(-time.Minute).Unix()
			require.NoError(t, f.db.Save(claimed).Error)
			for range 2 {
				require.NoError(t, handler.Handle(ctx, event))
			}
			var updated model.Task
			require.NoError(t, f.db.First(&updated, task.ID).Error)
			assert.EqualValues(t, model.TaskStatusFailure, updated.Status)
			require.NotNil(t, updated.FailureForDisplay())
			assert.Equal(t, "submission_failure", updated.FailureForDisplay().Code)
			assert.Equal(t, model.TaskBillingStateRefunded, updated.PrivateData.BillingState)
			assert.Zero(t, updated.Quota)
			assert.EqualValues(t, 600, f.quota(t))
			require.NoError(t, f.db.First(&token, token.Id).Error)
			assert.Equal(t, 200, token.RemainQuota)
			assert.Zero(t, token.UsedQuota)
			var usage model.WalletRefundUsage
			require.NoError(t, f.db.Take(&usage, "request_id = ?", fmt.Sprintf("task:%d", task.ID)).Error)
			assert.Equal(t, "release", usage.State)
			assert.Zero(t, usage.Quota)
			var audits []model.KKAIOutboxEvent
			require.NoError(t, f.db.Where("topic = ? AND aggregate_id = ?", model.KKAIOutboxTopicTaskBillingAudit, task.TaskID).Find(&audits).Error)
			require.Len(t, audits, 1)
			var audit model.TaskBillingAuditPayload
			require.NoError(t, common.UnmarshalJsonStr(audits[0].Payload, &audit))
			assert.Equal(t, model.LogTypeRefund, audit.LogType)
			assert.Equal(t, 100, audit.Quota)
			require.ErrorIs(t, StoreTaskBillingRecoveryAcceptanceReceipt(ctx, task.ID, TaskBillingRecoveryAcceptanceReceipt{
				UpstreamTaskID: "arrived-after-refund", Status: model.TaskStatusSubmitted, TargetQuota: 100,
			}), model.ErrTaskBillingStateConflict)
		})
	}
}

func TestWalletRefundAdmissionPause(t *testing.T) {
	f := newRefundTestWallet(t, 400, 0)
	ctx := t.Context()
	assert.True(t, WalletRefundNewEnabled(ctx))
	q, err := WalletAdminRefundQuote(ctx, f.scope)
	require.NoError(t, err)
	require.True(t, q.Confirmable)

	require.NoError(t, f.db.Delete(&model.Option{Key: model.WalletRefundEnrollmentOption}).Error)
	assert.False(t, WalletRefundNewEnabled(ctx))
	_, err = AcceptWalletRefund(ctx, f.scope, "pre-cutover", q.Token, "用户要求退还余额")
	require.ErrorIs(t, err, ErrRefundUnavailable)
	require.NoError(t, f.db.Create(&model.Option{Key: model.WalletRefundEnrollmentOption, Value: "true"}).Error)

	// Simulate a pause saved by another serving process before options sync.
	require.NoError(t, f.db.Delete(&model.Option{Key: model.WalletRefundNewEnabledOption}).Error)
	assert.False(t, WalletRefundNewEnabled(ctx))
	_, err = AcceptWalletRefund(ctx, f.scope, "paused", q.Token, "用户要求退还余额")
	require.ErrorIs(t, err, ErrRefundUnavailable)
	var count int64
	require.NoError(t, f.db.Model(&model.WalletRefundCase{}).Count(&count).Error)
	assert.Zero(t, count)
	assert.EqualValues(t, 600, f.quota(t))

	require.NoError(t, f.db.Create(&model.Option{Key: model.WalletRefundNewEnabledOption, Value: "true"}).Error)
	assert.True(t, WalletRefundNewEnabled(ctx))
	t.Setenv("WALLET_REFUND_NEW_ENABLED", "false")
	assert.False(t, WalletRefundNewEnabled(ctx))
}

func TestWalletRefundRechecksPauseAfterQuote(t *testing.T) {
	f := newRefundTestWallet(t, 400, 0)
	ctx := t.Context()
	q, err := WalletAdminRefundQuote(ctx, f.scope)
	require.NoError(t, err)
	require.True(t, q.Confirmable)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if err := f.db.Model(&model.Option{Key: model.WalletRefundNewEnabledOption}).Update("value", "false").Error; err != nil {
			t.Error(err)
			http.Error(w, "pause failed", http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(`{"user_id":2,"topup_id":1,"reward_version":"v1","kind":"none","state":"preview","eligible_quota":"0"}`))
	}))
	t.Cleanup(server.Close)
	t.Setenv("WALLET_REFUND_INVITATIONS_URL", server.URL)
	_, err = AcceptWalletRefund(ctx, f.scope, "pause-during-preview", q.Token, "用户要求退还余额")
	require.ErrorIs(t, err, ErrRefundUnavailable)
	var count int64
	require.NoError(t, f.db.Model(&model.WalletRefundCase{}).Count(&count).Error)
	assert.Zero(t, count)
	assert.EqualValues(t, 600, f.quota(t))
}

func TestWalletRefundSettlementPreservesNewDeposits(t *testing.T) {
	f := newRefundTestWallet(t, 400, 10)
	id := f.prepare(t)
	require.NoError(t, f.db.Model(&model.Option{Key: model.WalletRefundNewEnabledOption}).Update("value", "false").Error)
	assert.False(t, WalletRefundNewEnabled(t.Context()))
	assert.EqualValues(t, 610, f.quota(t))
	f.work(t, id, "", "prepare")
	f.work(t, id, "", "prepare")
	assert.EqualValues(t, 0, f.quota(t))
	d, err := WalletRefundDetail(f.db, 2, id)
	require.NoError(t, err)
	require.Equal(t, "processing", d.State)
	require.Len(t, d.CashTotals, 1)
	assert.Equal(t, "48500", d.CashTotals[0].AmountMinor)
	require.Len(t, d.Items, 2)
	var item RefundItemView
	for _, i := range d.Items {
		if i.TopUpID > 0 {
			item = i
		}
	}
	require.NotEmpty(t, item.ID)
	require.NoError(t, model.CreditWalletGift(2, 100, "test", "after-clearance"))
	_, err = RefundAction(f.db, f.scope, id, item.ID, "claim", "claim-1", RefundActionInput{ExpectedVersion: item.Version})
	require.NoError(t, err)
	in := RefundActionInput{ExpectedVersion: item.Version + 1, ObservedState: "succeeded", Currency: "CNY", AmountMinor: "48500", TransactionID: "txn-1", ProviderRefundID: "channel-refund-1", ObservedAt: common.GetTimestamp(), EvidenceRef: "cash-statement-1"}
	_, err = RefundAction(f.db, f.scope, id, item.ID, "receipt", "receipt-1", in)
	require.NoError(t, err)
	_, err = RefundAction(f.db, f.scope, id, item.ID, "receipt", "receipt-1", in)
	require.NoError(t, err)
	f.work(t, id, item.ID, "commit")
	d, err = WalletRefundDetail(f.db, 2, id)
	require.NoError(t, err)
	assert.Equal(t, "refunded", d.State)
	assert.Equal(t, "complete", d.RebateSync)
	require.Len(t, d.PaidTotals, 1)
	assert.Equal(t, "48500", d.PaidTotals[0].AmountMinor)
	assert.EqualValues(t, 100, f.quota(t))
	net, err := model.WalletRefundInvoiceAmounts(f.db, []int{1}, false)
	require.NoError(t, err)
	assert.Equal(t, model.WalletRefundInvoiceAmount{Minor: 48500}, net[1])
}
func TestWalletRefundZeroAndCancellation(t *testing.T) {
	t.Run("zero retains balance", func(t *testing.T) {
		f := newRefundTestWallet(t, 950, 0)
		q, e := WalletAdminRefundQuote(context.Background(), f.scope)
		require.NoError(t, e)
		assert.False(t, q.Confirmable)
		assert.Empty(t, q.Token)
		_, e = AcceptWalletRefund(context.Background(), f.scope, "test", q.Token, "退款")
		require.Error(t, e)
		assert.EqualValues(t, 50, f.quota(t))
	})
	t.Run("cancel before remote preparation restores invoice eligibility", func(t *testing.T) {
		f := newRefundTestWallet(t, 400, 10)
		id := f.prepare(t)
		_, e := RefundAction(f.db, f.scope, id, "", "cancel-prepare", "cancel-one", RefundActionInput{Reason: "撤回", ExpectedVersion: 1})
		require.NoError(t, e)
		f.work(t, id, "", "abort")
		f.work(t, id, "", "prepare")
		d, e := WalletRefundDetail(f.db, 2, id)
		require.NoError(t, e)
		assert.Equal(t, "cancelled", d.State)
		assert.Equal(t, "complete", d.RebateSync)
		for _, item := range d.Items {
			assert.Equal(t, "cancelled", item.State)
		}
		adjs, e := model.WalletRefundInvoiceAmounts(f.db, []int{1}, false)
		require.NoError(t, e)
		assert.False(t, adjs[1].Pending)
		assert.EqualValues(t, 610, f.quota(t))
	})
}
func TestWalletRefundLateChargebackBlocksPayout(t *testing.T) {
	f := newRefundTestWallet(t, 400, 0)
	id := f.prepare(t)
	f.work(t, id, "", "prepare")
	d, e := WalletRefundDetail(f.db, 2, id)
	require.NoError(t, e)
	i := d.Items[0]
	_, e = RefundAction(f.db, f.scope, id, i.ID, "claim", "c", RefundActionInput{ExpectedVersion: 1})
	require.NoError(t, e)
	fact := RefundActionInput{TopUpID: 1, Kind: "chargeback", Reason: "银行通知", EvidenceRef: "bank-return", TransactionID: "txn-1", ProviderRefundID: "return-1", Currency: "CNY", AmountMinor: "100", ObservedAt: common.GetTimestamp()}
	_, e = RefundAction(f.db, f.scope, "", "", "evidence", "fact", fact)
	require.NoError(t, e)
	in := RefundActionInput{ExpectedVersion: 2, ObservedState: "succeeded", Currency: "CNY", AmountMinor: "48500", TransactionID: "txn-1", ProviderRefundID: "refund-2", ObservedAt: common.GetTimestamp(), EvidenceRef: "review"}
	_, e = RefundAction(f.db, f.scope, id, i.ID, "receipt", "receipt", in)
	require.NoError(t, e)
	d, e = WalletRefundDetail(f.db, 2, id)
	require.NoError(t, e)
	assert.Equal(t, "unknown", d.Items[0].State)
	assert.Empty(t, d.PaidTotals)
	assert.EqualValues(t, 0, f.quota(t))
}

func TestWalletRefundUnusedPaymentWithoutBasePrice(t *testing.T) {
	f := newRefundTestWallet(t, 0, 0)
	require.NoError(t, f.db.Model(&model.TopUp{}).Where("id = 1").Update("credited_quota", 1000).Error)
	require.NoError(t, f.db.Model(&model.WalletRefundFundingLot{}).Where("top_up_id = 1").Updates(map[string]any{
		"price_numerator": 0, "price_denominator": 0, "terms_version": "",
	}).Error)
	fact := RefundActionInput{TopUpID: 1, Kind: "external_refund", Reason: "原渠道退款", EvidenceRef: "statement-1", TransactionID: "txn-1", ProviderRefundID: "prior-refund", Currency: "CNY", AmountMinor: "10000", ObservedAt: common.GetTimestamp()}
	_, err := RefundAction(f.db, f.scope, "", "", "evidence", "prior", fact)
	require.NoError(t, err)
	q, err := WalletAdminRefundQuote(t.Context(), f.scope)
	require.NoError(t, err)
	require.True(t, q.Confirmable, "%v", q.Blockers)
	require.Len(t, q.CashTotals, 1)
	assert.Equal(t, "77600", q.CashTotals[0].AmountMinor)
	id, err := AcceptWalletRefund(t.Context(), f.scope, "confirm", q.Token, "余额退款")
	require.NoError(t, err)
	f.work(t, id, "", "prepare")
	d, err := WalletRefundDetail(f.db, f.scope.UserID, id)
	require.NoError(t, err)
	require.Len(t, d.Items, 1)
	i := d.Items[0]
	_, err = RefundAction(f.db, f.scope, id, i.ID, "claim", "claim", RefundActionInput{ExpectedVersion: i.Version})
	require.NoError(t, err)
	fact.Kind, fact.EvidenceRef, fact.ProviderRefundID, fact.AmountMinor = "chargeback", "statement-2", "new-chargeback", "100"
	_, err = RefundAction(f.db, f.scope, "", "", "evidence", "late", fact)
	require.NoError(t, err)
	in := RefundActionInput{ExpectedVersion: i.Version + 1, ObservedState: "succeeded", Currency: "CNY", AmountMinor: "77600", TransactionID: "txn-1", ProviderRefundID: "new-refund", ObservedAt: common.GetTimestamp(), EvidenceRef: "channel-check"}
	_, err = RefundAction(f.db, f.scope, id, i.ID, "receipt", "receipt", in)
	require.NoError(t, err)
	d, err = WalletRefundDetail(f.db, f.scope.UserID, id)
	require.NoError(t, err)
	assert.Equal(t, "unknown", d.Items[0].State)
	assert.Empty(t, d.PaidTotals)
}

func TestWalletRefundRejectsStaleUnpaidEvidence(t *testing.T) {
	f := newRefundTestWallet(t, 400, 0)
	id := f.prepare(t)
	f.work(t, id, "", "prepare")
	d, err := WalletRefundDetail(f.db, 2, id)
	require.NoError(t, err)
	item := d.Items[0]
	_, err = RefundAction(f.db, f.scope, id, item.ID, "claim", "claim", RefundActionInput{ExpectedVersion: 1})
	require.NoError(t, err)
	require.NoError(t, f.db.First(&item.WalletRefundItem, "id = ?", item.ID).Error)
	in := RefundActionInput{ExpectedVersion: 2, ObservedState: "failed", TransactionID: "txn-1", ObservedAt: item.ClaimedAt - 1, EvidenceRef: "old-channel-check", Reason: "渠道确认未付款"}
	_, err = RefundAction(f.db, f.scope, id, item.ID, "cancel", "premature-cancel", in)
	require.ErrorIs(t, err, model.ErrWalletRefundEvidence)
	_, err = RefundAction(f.db, f.scope, id, item.ID, "receipt", "pending-result", RefundActionInput{ExpectedVersion: 2, ObservedState: "unknown", EvidenceRef: "outcome-unknown"})
	require.NoError(t, err)
	require.NoError(t, f.db.First(&item.WalletRefundItem, "id = ?", item.ID).Error)
	in.ExpectedVersion, in.ObservedAt = item.Version, item.LastUncertainAt
	_, err = RefundAction(f.db, f.scope, id, item.ID, "receipt", "stale-failure", in)
	require.ErrorIs(t, err, model.ErrWalletRefundEvidence)
	assert.EqualValues(t, 0, f.quota(t))

	now := common.GetTimestamp()
	require.NoError(t, f.db.Model(&item.WalletRefundItem).Updates(map[string]any{
		"claimed_at": now - 20, "last_uncertain_at": now - 10,
	}).Error)
	in.ObservedAt, in.EvidenceRef = now, "fresh-channel-check"
	_, err = RefundAction(f.db, f.scope, id, item.ID, "receipt", "new-failure", in)
	require.NoError(t, err)
	in.ExpectedVersion++
	_, err = RefundAction(f.db, f.scope, id, item.ID, "cancel", "verified-cancel", in)
	require.NoError(t, err)
	assert.EqualValues(t, 600, f.quota(t))
}

func TestWalletRefundPaymentCheckPreservesOpenAdjustment(t *testing.T) {
	f := newRefundTestWallet(t, 400, 0)
	fact := RefundActionInput{TopUpID: 1, Kind: "in_flight", Reason: "原渠道核查", EvidenceRef: "channel-pending", TransactionID: "txn-1", ProviderRefundID: "channel-adjustment", Currency: "CNY", AmountMinor: "4000", ObservedAt: common.GetTimestamp()}
	_, err := RefundAction(f.db, f.scope, "", "", "evidence", "pending-fact", fact)
	require.NoError(t, err)
	fact.Kind, fact.EvidenceRef = "paid_check", "original-channel-lookup"
	_, err = RefundAction(f.db, f.scope, "", "", "evidence", "payment-check", fact)
	require.NoError(t, err)
	q, err := WalletAdminRefundQuote(context.Background(), f.scope)
	require.NoError(t, err)
	assert.False(t, q.Confirmable)
	assert.Contains(t, q.Blockers, RefundBlocker{Code: "REFUND_IN_FLIGHT", TopUpID: 1})
	net, err := model.WalletRefundInvoiceAmounts(f.db, []int{1}, false)
	require.NoError(t, err)
	assert.Equal(t, model.WalletRefundInvoiceAmount{Minor: 4000, Pending: true}, net[1])

	fact.Kind, fact.EvidenceRef = "failed", "channel-confirmed-failure"
	_, err = RefundAction(f.db, f.scope, "", "", "evidence", "failed-fact", fact)
	require.NoError(t, err)
	q, err = WalletAdminRefundQuote(context.Background(), f.scope)
	require.NoError(t, err)
	require.True(t, q.Confirmable)
	assert.Equal(t, "48500", q.CashTotals[0].AmountMinor)
}

func TestWalletRefundPartialSettlementRestoresOnlyCancelledSources(t *testing.T) {
	f := newRefundTestWallet(t, 400, 10)
	// A second paid order is credited before the refund. Its source and cash
	// are in USD, independent of the CNY order and the signup gift.
	second := model.TopUp{Id: 2, UserId: 2, TradeNo: "order-2", Status: common.TopUpStatusSuccess, Currency: "USD", CurrencyExponent: 2, PaymentProvider: "stripe", ProviderAccountRef: "merchant", ProviderEnvironment: "test", WalletLifecycleVersion: 1}
	require.NoError(t, f.db.Create(&second).Error)
	r := model.WalletPaymentReceipt{TopUpID: &second.Id, Provider: "stripe", ProviderAccountRef: "merchant", ProviderEnvironment: "test", TransactionID: "txn-2", PaidAt: common.GetTimestamp() - 30, VerificationStatus: "verified", ProcessingStatus: "credited", PricingVerified: true, EvidenceRef: "provider-2", AmountMinor: 2000, Currency: "USD", CurrencyExponent: 2}
	r.ReceiptKey = model.WalletPaymentReceiptKey(r.Provider, r.ProviderAccountRef, r.ProviderEnvironment, r.TransactionID)
	require.NoError(t, f.db.Create(&r).Error)
	require.NoError(t, model.CreditWalletGift(2, 200, "test-opening", "order-2"))
	require.NoError(t, f.db.Model(&model.WalletRefundFundingLot{}).Where("source_key = ?", "order-2").Updates(map[string]any{"top_up_id": 2, "source_kind": "topup", "price_numerator": 10, "price_denominator": 1, "terms_version": model.WalletRefundTermsVersion}).Error)
	id := f.prepare(t)
	f.work(t, id, "", "prepare")
	d, err := WalletRefundDetail(f.db, 2, id)
	require.NoError(t, err)
	require.Len(t, d.CashTotals, 2)
	require.Len(t, d.Items, 3)
	paid, cancelled := model.WalletRefundItem{}, model.WalletRefundItem{}
	for _, i := range d.Items {
		switch i.TopUpID {
		case 1:
			paid = i.WalletRefundItem
		case 2:
			cancelled = i.WalletRefundItem
		}
	}
	require.NotEmpty(t, paid.ID)
	require.NotEmpty(t, cancelled.ID)
	require.NoError(t, model.CreditWalletGift(2, 100, "test", "new-deposit"))
	_, err = RefundAction(f.db, f.scope, id, paid.ID, "claim", "claim", RefundActionInput{ExpectedVersion: 1})
	require.NoError(t, err)
	in := RefundActionInput{ExpectedVersion: 2, ObservedState: "succeeded", Currency: "CNY", AmountMinor: "48500", TransactionID: "txn-1", ProviderRefundID: "channel-1", ObservedAt: common.GetTimestamp(), EvidenceRef: "refund-report"}
	// The independent bank statement can arrive ahead of the operator's
	// matching receipt. Both observations refer to a single external payment.
	fact := in
	fact.Kind = "external_refund"
	fact.TopUpID = 1
	fact.Reason = "渠道账单"
	fact.EvidenceRef = "reconciliation"
	_, err = RefundAction(f.db, f.scope, "", "", "evidence", "fact", fact)
	require.NoError(t, err)
	_, err = RefundAction(f.db, f.scope, id, paid.ID, "receipt", "receipt", in)
	require.NoError(t, err)
	d, err = WalletRefundDetail(f.db, 2, id)
	require.NoError(t, err)
	require.Equal(t, "processing", d.State)
	require.Len(t, d.PaidTotals, 1)
	assert.EqualValues(t, 100, f.quota(t))
	_, err = RefundAction(f.db, f.scope, id, cancelled.ID, "cancel", "stop", RefundActionInput{ExpectedVersion: 1, Reason: "渠道确认未付款", EvidenceRef: "provider-no-payout"})
	require.NoError(t, err)
	f.work(t, id, paid.ID, "commit")
	f.work(t, id, cancelled.ID, "release")
	d, err = WalletRefundDetail(f.db, 2, id)
	require.NoError(t, err)
	assert.Equal(t, "partially_refunded", d.State)
	assert.Equal(t, "complete", d.RebateSync)
	assert.EqualValues(t, 310, f.quota(t))
	net, err := model.WalletRefundInvoiceAmounts(f.db, []int{1, 2}, false)
	require.NoError(t, err)
	assert.Equal(t, model.WalletRefundInvoiceAmount{Minor: 48500}, net[1])
	assert.Equal(t, model.WalletRefundInvoiceAmount{}, net[2])
}
