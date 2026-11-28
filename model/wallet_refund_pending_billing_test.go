package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWalletRefundPendingBillingWithoutUsageReceipts(t *testing.T) {
	db := setupTopUpFinalizeTestDB(t)
	require.NoError(t, db.AutoMigrate(&Option{}, &Task{}, &MembershipBillingRecord{}, &KKAIImageGeneration{}, &Midjourney{}, &KKAIInternalBalanceAdjustment{}))
	require.NoError(t, db.AutoMigrate(WalletRefundSchemaModels()...))
	require.NoError(t, InstallWalletRefundTrigger(db))
	require.NoError(t, db.Create(&Option{Key: WalletRefundEnrollmentOption, Value: "true"}).Error)
	t.Setenv("WALLET_REFUND_TRACKING_ENABLED", "true")

	// The recovery worker can mark an unknown legacy task's accounting complete
	// before a late success/failure comes back. No capture receipt was created.
	legacyTask := Task{UserId: 201, Status: TaskStatusUnknown, PrivateData: TaskPrivateData{BillingState: TaskBillingStateCompleted}}
	require.NoError(t, db.Create(&legacyTask).Error)
	require.NoError(t, db.Create(&User{Id: 201, Username: "legacy", AffCode: "legacy", Quota: 50}).Error)
	require.NoError(t, db.Create(&KKAIInternalBalanceAdjustment{OperationID: "orig", UserID: 201, Delta: 50, Reason: KKAIBalanceAdjustmentReasonCredit}).Error)
	_, err := QuoteWalletRefundRewardTx(db, 201, "orig", 50, 0)
	require.ErrorIs(t, err, ErrWalletRefundFunding)
	_, err = HoldWalletRefundRewardTx(db, "refund", 201, "orig", 50, 50)
	require.ErrorIs(t, err, ErrWalletRefundFunding)
	quota, err := GetUserQuota(201, true)
	require.NoError(t, err)
	assert.EqualValues(t, 50, quota)
	require.NoError(t, db.Create(&WalletRefundFundingAccount{UserID: 201, Ready: true}).Error)
	quote, err := WalletRefundFundingQuoteTx(db, 201, true)
	require.NoError(t, err)
	assert.Contains(t, quote.Blockers, "BILLING_IN_FLIGHT")
	require.NoError(t, db.Model(&legacyTask).Update("status", TaskStatusSuccess).Error)
	quote, err = WalletRefundFundingQuoteTx(db, 201, true)
	require.NoError(t, err)
	assert.NotContains(t, quote.Blockers, "BILLING_IN_FLIGHT")

	tasks := []Task{
		{UserId: 202, Status: TaskStatusQueued, PrivateData: TaskPrivateData{BillingSource: TaskBillingSourceSubscription}},
		{UserId: 203, Status: TaskStatusSuccess, PrivateData: TaskPrivateData{BillingState: TaskBillingStateAccepted}},
	}
	require.NoError(t, db.Create(&tasks).Error)
	require.NoError(t, db.Create(&KKAIImageGeneration{UserID: 204, RequestID: "pending", BillingState: ImageGenerationBillingStateReserved}).Error)
	require.NoError(t, db.Create(&KKAIImageGeneration{UserID: 205, RequestID: "done", BillingState: ImageGenerationBillingStateRefunded}).Error)
	require.NoError(t, db.Create(&MembershipBillingRecord{UserID: 206, RequestID: "wallet", Source: MembershipWalletSource, State: "reserved"}).Error)
	require.NoError(t, db.Create(&MembershipBillingRecord{UserID: 207, RequestID: "member", Source: MembershipSource, State: "reserved"}).Error)
	require.NoError(t, db.Create(&Midjourney{UserId: 208, Quota: 15, Progress: "50%"}).Error)
	memberTask := Midjourney{UserId: 209, Quota: 15, Progress: "50%"}
	require.NoError(t, db.Create(&memberTask).Error)
	require.NoError(t, db.Create(&MembershipBillingRecord{UserID: 209, RequestID: MidjourneyMembershipRequestID(memberTask.Id), Scope: MembershipBillingScopeMidjourney, Source: MembershipSource, State: "reserved"}).Error)
	for _, tc := range []struct {
		userID  int
		pending bool
	}{
		{202, false}, {203, true}, {204, true}, {205, false}, {206, true}, {207, false}, {208, true}, {209, false}, {210, false},
	} {
		pending, err := walletRefundBillingInFlightTx(db, tc.userID)
		require.NoError(t, err)
		assert.Equal(t, tc.pending, pending, "user %d", tc.userID)
	}
}

func TestWalletRefundInvoiceIncludesPendingClaimsAndExternalRefunds(t *testing.T) {
	db := setupTopUpFinalizeTestDB(t)
	require.NoError(t, db.AutoMigrate(&WalletRefundEvidence{}, &WalletRefundItem{}))
	require.NoError(t, db.Create(&WalletRefundEvidence{TopUpID: 42, Kind: "external_refund", ExternalKey: "outside", AmountMinor: 9}).Error)
	require.NoError(t, db.Create(&WalletRefundItem{ID: "pending-item", TopUpID: 42, State: "pending", RefundMinor: 5}).Error)
	amounts, err := WalletRefundInvoiceAmounts(db, []int{42}, true)
	require.NoError(t, err)
	assert.Equal(t, WalletRefundInvoiceAmount{Minor: 9, Pending: true}, amounts[42])
}
