package model

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestWalletRefundFeeMinor(t *testing.T) {
	for _, tc := range []struct{ gross, fee int64 }{
		{0, 0}, {1, 0}, {16, 0}, {17, 1}, {50, 2}, {89534, 2686},
		{math.MaxInt64, 276701161105643274},
	} {
		assert.Equal(t, tc.fee, WalletRefundFeeMinor(tc.gross), "gross %d", tc.gross)
	}
}

func TestWalletRefundCashMinor(t *testing.T) {
	for _, tc := range []struct{ paid, used, n, d, occupied, want int64 }{{900, 400, 1, 1, 0, 500}, {900, 950, 1, 1, 0, 0}, {100, 25, 1, 2, 0, 87}, {100, 0, 1, 1, 40, 60}, {math.MaxInt64, math.MaxInt64 - 1, math.MaxInt64, math.MaxInt64, 0, 1}} {
		got, err := WalletRefundCashMinor(tc.paid, tc.used, tc.n, tc.d, tc.occupied)
		require.NoError(t, err)
		assert.Equal(t, tc.want, got)
	}
	_, err := WalletRefundCashMinor(10, 0, 1, 0, 0)
	require.ErrorIs(t, err, ErrWalletRefundFunding)
	got, err := WalletRefundCashMinor(90, 0, 0, 0, 20)
	require.NoError(t, err)
	assert.EqualValues(t, 70, got)
	_, err = WalletRefundCashMinor(90, 1, 0, 0, 20)
	require.ErrorIs(t, err, ErrWalletRefundFunding)
	_, err = WalletRefundCashMinor(90, 0, 0, 0, 91)
	require.ErrorIs(t, err, ErrWalletRefundFunding)
}

func TestWalletRefundHistoricalZeroBalanceStartsAtVerifiedPayment(t *testing.T) {
	t.Setenv("WALLET_REFUND_TRACKING_ENABLED", "true")
	for _, scenario := range []string{"eligible", "prior_balance", "pending_usage", "pending_task", "reward_hold", "closed_enrollment"} {
		t.Run(scenario, func(t *testing.T) {
			db := setupWalletFundingSummaryDB(t)
			require.NoError(t, db.AutoMigrate(&Option{}, &Task{}, &MembershipBillingRecord{}, &KKAIImageGeneration{}, &Midjourney{}))
			require.NoError(t, db.AutoMigrate(WalletRefundSchemaModels()...))
			require.NoError(t, InstallWalletRefundTrigger(db))
			if scenario != "closed_enrollment" {
				require.NoError(t, db.Create(&Option{Key: WalletRefundEnrollmentOption, Value: "true"}).Error)
			}
			if scenario != "prior_balance" {
				require.NoError(t, db.Model(&User{}).Where("id = ?", 41).UpdateColumn("quota", 0).Error)
			}
			switch scenario {
			case "pending_usage":
				applied, err := SetWalletRefundUsage(41, "before-recharge", 0, "reserve")
				require.NoError(t, err)
				require.True(t, applied)
			case "pending_task":
				require.NoError(t, db.Create(&Task{UserId: 41, Status: TaskStatusInProgress}).Error)
			case "reward_hold":
				require.NoError(t, db.Create(&WalletRefundRewardHold{UserID: 41, OperationID: "old-reward", State: "held", HeldQuota: 10, FundingHolds: "null"}).Error)
			}
			draft := walletTestOrder("verified-from-legacy-account")
			draft.PaymentProvider, draft.PaymentMethod, draft.PricingMode = PaymentProviderStripe, PaymentMethodStripe, "channel_adjusted"
			draft.PricingSnapshot = `{"user_id":41,"tenant_id":0,"input":{"payment_provider":"stripe","payment_method":"stripe","amount":"1"},"expected_minor":100,"credited_quota":500,"currency":"CNY","exponent":2,"pricing_mode":"channel_adjusted","account_ref":"merchant-one","environment":"test"}`
			order, _, _, err := CreateWalletTopUp(WalletTopUpScope{UserID: 41}, strings.Repeat("a", 64), strings.Repeat("b", 64), 0, draft)
			require.NoError(t, err)
			input := FinalizeVerifiedWalletTopUpInput{PricingVerified: true, TradeNo: order.TradeNo, Receipt: walletReceiptFor(order, "paid-at-checkout")}
			input.Receipt.AmountMinor = 90
			result, err := FinalizeVerifiedWalletTopUp(input)
			require.NoError(t, err)
			require.False(t, result.AlreadyCompleted)
			result, err = FinalizeVerifiedWalletTopUp(input)
			require.NoError(t, err)
			require.True(t, result.AlreadyCompleted)
			quote, err := WalletRefundFundingQuoteTx(db, 41, false)
			require.NoError(t, err)
			if scenario != "eligible" {
				assert.Contains(t, quote.Blockers, "FUNDING_HISTORY_UNVERIFIED")
				assert.Empty(t, quote.Lots)
				want := int64(500)
				if scenario == "prior_balance" {
					want += 10
				}
				assert.Equal(t, want, quote.Quota)
				return
			}
			assert.Empty(t, quote.Blockers)
			require.Len(t, quote.Lots, 1)
			var change WalletRefundFundingChange
			require.NoError(t, db.Where("user_id = ?", 41).Take(&change).Error)
			assert.EqualValues(t, 0, change.BeforeQuota)
			assert.EqualValues(t, 500, change.AfterQuota)
			assert.Equal(t, "topup", change.Kind)
			applied, err := SetWalletRefundUsage(41, "first-charge", 100, "reserve")
			require.NoError(t, err)
			require.True(t, applied)
			_, err = SetWalletRefundUsage(41, "first-charge", 100, "settle")
			require.NoError(t, err)
			// Lots captured by older code can have an empty price even with a
			// complete Stripe purchase snapshot.
			require.NoError(t, db.Model(&quote.Lots[0]).Updates(map[string]any{"price_numerator": 0, "price_denominator": 0, "terms_version": ""}).Error)
			quote, err = WalletRefundFundingQuoteTx(db, 41, false)
			require.NoError(t, err)
			require.Empty(t, quote.Blockers)
			lot := quote.Lots[0]
			assert.EqualValues(t, 400, lot.AvailableQuota)
			_, receipt, err := WalletRefundPayment(db, 41, order.Id, common.GetTimestamp(), false)
			require.NoError(t, err)
			cash, err := WalletRefundCashMinor(receipt.AmountMinor, lot.ConsumedQuota, lot.PriceNumerator, lot.PriceDenominator, 0)
			require.NoError(t, err)
			assert.EqualValues(t, 70, cash)
			require.NoError(t, db.Model(order).Update("pricing_snapshot", strings.Replace(draft.PricingSnapshot, "merchant-one", "another-merchant", 1)).Error)
			quote, err = WalletRefundFundingQuoteTx(db, 41, false)
			require.NoError(t, err)
			assert.Contains(t, quote.Blockers, "FUNDING_TERMS_MISSING")
		})
	}
}

func TestWalletRefundHistoricalOrdersSeparateProofFromBalance(t *testing.T) {
	t.Setenv("WALLET_REFUND_TRACKING_ENABLED", "true")
	db := setupWalletFundingSummaryDB(t)
	require.NoError(t, db.AutoMigrate(WalletRefundSchemaModels()...))
	order := walletTestOrder("epay-bulk")
	order.PricingSnapshot = `{"expected_minor":100,"credited_quota":500}`
	order.UserId, order.WalletLifecycleVersion, order.Status = 41, 1, common.TopUpStatusSuccess
	require.NoError(t, db.Create(order).Error)
	receipt := walletReceiptFor(order, "epay-cash")
	receipt.ReceiptKey, receipt.PricingVerified, receipt.ProcessingStatus = "verified-payment", true, "credited"
	require.NoError(t, db.Create(&receipt).Error)
	// Historical admin adjustments could offset each other, even when the
	// final wallet is exactly equal to the original credit.
	for _, balance := range []int64{500, 380, 500} {
		require.NoError(t, db.Model(&User{}).Where("id = ?", 41).UpdateColumn("quota", balance).Error)
	}
	rows, err := WalletRefundHistoricalReviewTx(db, 41)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, []string{"MISSING_BASE_PRICE"}, rows[0].Blockers)
	q, err := WalletRefundFundingQuoteTx(db, 41, false)
	require.NoError(t, err)
	assert.Contains(t, q.Blockers, "FUNDING_HISTORY_UNVERIFIED")
	assert.Empty(t, q.Lots)
	require.NoError(t, db.Create(&WalletPaymentEvent{TopUpID: order.Id, Kind: "receipt_conflict", Status: "review_required"}).Error)
	rows, err = WalletRefundHistoricalReviewTx(db, 41)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.ElementsMatch(t, []string{"UNKNOWN_PAYMENT", "MISSING_BASE_PRICE"}, rows[0].Blockers)
}

func TestWalletRefundEnrollmentStartsWithNewRegistrations(t *testing.T) {
	t.Setenv("WALLET_REFUND_TRACKING_ENABLED", "true")
	previousSignupQuota := common.QuotaForNewUser
	common.QuotaForNewUser = 100
	t.Cleanup(func() { common.QuotaForNewUser = previousSignupQuota })
	db := setupTopUpFinalizeTestDB(t)
	require.NoError(t, db.AutoMigrate(&Option{}))
	require.NoError(t, db.AutoMigrate(WalletRefundSchemaModels()...))
	require.NoError(t, InstallWalletRefundTrigger(db))
	old := User{Username: "before-cutover"}
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return old.InsertWithTx(tx, 0) }))
	applied, err := SetWalletRefundUsage(old.Id, "pre-cutover-request", 10, "reserve")
	require.NoError(t, err)
	assert.False(t, applied)
	reserved, err := TryReserveUserQuota(old.Id, 10)
	require.NoError(t, err)
	require.True(t, reserved)
	var receipts int64
	require.NoError(t, db.Model(&WalletRefundUsage{}).Count(&receipts).Error)
	assert.Zero(t, receipts)

	require.NoError(t, db.Create(&Option{Key: WalletRefundEnrollmentOption, Value: "true"}).Error)
	newUser := User{Username: "after-cutover"}
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return newUser.InsertWithTx(tx, 0) }))
	require.NotEqual(t, old.Id, newUser.Id)
	applied, err = SetWalletRefundUsage(old.Id, "pre-cutover-request", 15, "settle")
	require.NoError(t, err)
	assert.False(t, applied)
	require.NoError(t, DecreaseUserQuota(old.Id, 5, true))
	oldQuota, err := GetUserQuota(old.Id, true)
	require.NoError(t, err)
	assert.EqualValues(t, 85, oldQuota)
	newQuota, err := GetUserQuota(newUser.Id, true)
	require.NoError(t, err)
	assert.EqualValues(t, 100, newQuota)
	var accounts []WalletRefundFundingAccount
	require.NoError(t, db.Find(&accounts).Error)
	require.Len(t, accounts, 1)
	assert.Equal(t, newUser.Id, accounts[0].UserID)
	assert.True(t, accounts[0].Ready)
	applied, err = SetWalletRefundUsage(newUser.Id, "post-cutover-request", 0, "reserve")
	require.NoError(t, err)
	assert.True(t, applied)
	var usage WalletRefundUsage
	require.NoError(t, db.Take(&usage).Error)
	assert.Equal(t, newUser.Id, usage.UserID)
	assert.Equal(t, "post-cutover-request", usage.RequestID)
}
func TestWalletRefundFundingTracksReservationsAndUnclassifiedOffsets(t *testing.T) {
	t.Setenv("WALLET_REFUND_TRACKING_ENABLED", "true")
	db := setupTopUpFinalizeTestDB(t)
	require.NoError(t, db.AutoMigrate(&Task{}, &MembershipBillingRecord{}, &KKAIImageGeneration{}, &Midjourney{}))
	require.NoError(t, db.AutoMigrate(WalletRefundSchemaModels()...))
	require.NoError(t, InstallWalletRefundTrigger(db))
	user := User{Id: 901, Username: "funding", AffCode: "funding", Quota: 100}
	require.NoError(t, db.Create(&user).Error)
	require.NoError(t, db.Create(&WalletRefundFundingAccount{UserID: user.Id, Ready: true}).Error)
	a := WalletRefundFundingLot{UserID: user.Id, SourceKind: "topup", SourceKey: "11", TopUpID: 11, CompletedAt: 5, TotalQuota: 30, AvailableQuota: 30, PriceNumerator: 1, PriceDenominator: 1, TermsVersion: WalletRefundTermsVersion}
	b := a
	b.SourceKey = "12"
	b.TopUpID = 12
	b.CompletedAt = 6
	b.TotalQuota, b.AvailableQuota = 70, 70
	require.NoError(t, db.Create(&a).Error)
	require.NoError(t, db.Create(&b).Error)
	for _, input := range []struct {
		amt int64
		op  string
	}{{0, "reserve"}, {45, "reserve"}, {50, "adjust"}, {35, "settle"}, {35, "settle"}} {
		require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
			tracked, err := SetWalletRefundUsageTx(tx, user.Id, "req:1", input.amt, input.op)
			require.True(t, tracked)
			return err
		}))
		q, err := WalletRefundFundingQuoteTx(db, user.Id, false)
		require.NoError(t, err)
		if input.op == "reserve" || input.op == "adjust" {
			assert.Contains(t, q.Blockers, "BILLING_IN_FLIGHT")
		} else {
			assert.Empty(t, q.Blockers)
			assert.EqualValues(t, 65, q.Quota)
			assert.EqualValues(t, 30, q.Lots[0].ConsumedQuota)
			assert.EqualValues(t, 5, q.Lots[1].ConsumedQuota)
		}
	}
	simulated := errors.New("simulated confirmation abort")
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := HoldWalletRefundFundsTx(tx, user.Id, "case:1", b.ID, 65); err != nil {
			return err
		}
		return simulated
	})
	require.ErrorIs(t, err, simulated)
	for i := 0; i < 2; i++ {
		require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return HoldWalletRefundFundsTx(tx, user.Id, "case:1", b.ID, 65) }))
	}
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return FinishWalletRefundFundsTx(tx, user.Id, "case:1", false) }))
	q, err := WalletRefundFundingQuoteTx(db, user.Id, false)
	require.NoError(t, err)
	assert.Empty(t, q.Blockers)
	assert.EqualValues(t, 65, q.Quota)
	// Simulates a historical/admin writer bypassing the ordinary wallet adapter.
	for _, v := range []int64{63, 65} {
		require.NoError(t, db.Model(&User{}).Where("id = ?", user.Id).UpdateColumn("quota", v).Error)
	}
	q, err = WalletRefundFundingQuoteTx(db, user.Id, false)
	require.NoError(t, err)
	assert.Contains(t, q.Blockers, "FUNDING_CHANGE_UNCLASSIFIED")
}
func TestWalletRefundOpeningRejectsTamperedPrice(t *testing.T) {
	t.Setenv("WALLET_REFUND_TRACKING_ENABLED", "true")
	db := setupWalletFundingSummaryDB(t)
	require.NoError(t, db.AutoMigrate(&Task{}, &MembershipBillingRecord{}, &KKAIImageGeneration{}, &Midjourney{}))
	require.NoError(t, db.AutoMigrate(WalletRefundSchemaModels()...))
	require.NoError(t, InstallWalletRefundTrigger(db))
	key, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	t.Setenv("WALLET_REFUND_OPENING_PUBLIC_KEY", base64.StdEncoding.EncodeToString(key))
	order := walletTestOrder("opening-order")
	order.UserId = 41
	order.CompleteTime = 10
	order.CreateTime = 5
	order.Status = "success"
	order.WalletLifecycleVersion = 1
	order.PricingSnapshot = `{"refund_terms":{"price_numerator":"1","price_denominator":"5","currency":"CNY","currency_exponent":2,"version":"wallet-refund-v1"}}`
	require.NoError(t, db.Create(order).Error)
	id := order.Id
	r := WalletPaymentReceipt{ReceiptKey: "receipt1", Provider: order.PaymentProvider, ProviderAccountRef: order.ProviderAccountRef, ProviderEnvironment: order.ProviderEnvironment, TransactionID: "tx-001", TopUpID: &id, AmountMinor: order.PaidMinor, Currency: "CNY", CurrencyExponent: 2, PricingVerified: true, PaidAt: 10, EvidenceRef: "verified", VerificationStatus: "verified", ProcessingStatus: "credited"}
	require.NoError(t, db.Create(&r).Error)
	setTestCreditEpoch(t, map[string]int64{"top_ups": int64(id)})
	in := WalletRefundOpening{ExpiresAt: time.Now().Add(time.Hour).Unix(), UserID: 41, ExpectedQuota: 10, EvidenceRef: "audit-1", DrainEvidence: "drain-1", Lots: []WalletRefundOpeningLot{{TopUpID: order.Id, UsedQuota: 28, ReceiptKey: r.ReceiptKey, UsageEvidence: "ledger-1", TermsEvidence: "sale-1", PriceNumerator: 8, PriceDenominator: 3, TermsVersion: WalletRefundTermsVersion}}}
	sign := func() {
		in.Signature = ""
		payload, err := common.Marshal(in)
		require.NoError(t, err)
		in.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(priv, append([]byte("wallet-refund-opening-v1\n"), payload...)))
	}
	reconcile := func() error {
		return db.Transaction(func(tx *gorm.DB) error { return ReconcileWalletRefundOpeningTx(tx, 42, in) })
	}
	require.NoError(t, db.AutoMigrate(&Option{}))
	sign()
	require.ErrorIs(t, reconcile(), ErrWalletRefundFunding, "a valid signature cannot open an account before cutover")
	require.NoError(t, db.Create(&Option{Key: WalletRefundEnrollmentOption, Value: "true"}).Error)
	t.Run("signed unused opening without a purchase price", func(t *testing.T) {
		unused := in
		unused.Lots = []WalletRefundOpeningLot{{TopUpID: order.Id, ReceiptKey: r.ReceiptKey, UsageEvidence: "ledger-no-usage"}}
		unused.Signature = ""
		unsigned, err := common.Marshal(unused)
		require.NoError(t, err)
		unused.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(priv, append([]byte("wallet-refund-opening-v1\n"), unsigned...)))
		rollback := errors.New("discard unused opening fixture")
		err = db.Transaction(func(tx *gorm.DB) error {
			// 133 pre-cutover quota converts to 10 today, exactly the audited opening balance.
			require.NoError(t, tx.Model(order).Updates(map[string]any{"pricing_snapshot": "", "credited_quota": 133}).Error)
			require.NoError(t, ReconcileWalletRefundOpeningTx(tx, 42, unused))
			report, err := WalletRefundFundingQuoteTx(tx, 41, false)
			require.NoError(t, err)
			require.Empty(t, report.Blockers)
			require.Len(t, report.Lots, 1)
			assert.Zero(t, report.Lots[0].PriceNumerator)
			assert.EqualValues(t, 10, report.Lots[0].AvailableQuota)
			return rollback
		})
		require.ErrorIs(t, err, rollback)
	})
	in.Signature = ""
	require.ErrorIs(t, reconcile(), ErrWalletRefundFunding, "an administrator's unverified allocation cannot open a historical wallet")
	sign()
	in.Lots[0].PriceDenominator = 10
	require.ErrorIs(t, reconcile(), ErrWalletRefundFunding)
	sign()
	require.ErrorIs(t, reconcile(), ErrWalletRefundFunding, "even a signed price must match the converted order terms")
	in.Lots[0].PriceDenominator = 3
	sign()
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		captured, err := SetWalletRefundUsageTx(tx, in.UserID, "opening-inflight", 0, "reserve")
		require.True(t, captured)
		return err
	}))
	require.ErrorIs(t, reconcile(), ErrWalletRefundFunding, "an untracked request can still settle after a zero precharge")
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, err := SetWalletRefundUsageTx(tx, in.UserID, "opening-inflight", 0, "release")
		return err
	}))
	hold := WalletRefundRewardHold{OperationID: "legacy-prior-reward", OriginalOperationID: "reward", UserID: in.UserID, HeldQuota: 5, State: "held", FundingHolds: "null"}
	require.NoError(t, db.Create(&hold).Error)
	in.LegacyRewardHoldIDs = []string{hold.OperationID}
	sign()
	require.ErrorIs(t, reconcile(), ErrWalletRefundFunding, "a legacy debit could still be returned")
	require.NoError(t, db.Model(&hold).Update("state", "committed").Error)
	in.LegacyRewardHoldIDs = nil
	sign()
	require.ErrorIs(t, reconcile(), ErrWalletRefundFunding, "finance has to account for the exact committed direct debit")
	in.LegacyRewardHoldIDs = []string{hold.OperationID}
	sign()
	for i := 0; i < 2; i++ {
		require.NoError(t, reconcile())
	}
	q, err := WalletRefundFundingQuoteTx(db, 41, false)
	require.NoError(t, err)
	assert.Empty(t, q.Blockers)
	assert.EqualValues(t, 38, q.Lots[0].TotalQuota)
	assert.EqualValues(t, 28, q.Lots[0].ConsumedQuota)
}
