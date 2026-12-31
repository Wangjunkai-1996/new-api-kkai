package model

import (
	"testing"

	"github.com/QuantumNous/new-api/constant"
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

func TestWalletRefundRequiresMatchingReviewedTaskLedger(t *testing.T) {
	t.Run("release", func(t *testing.T) {
		checkReviewedTaskWalletRefund(t, "release", 0, "released", TaskBillingStateRefunded)
	})
	t.Run("settle", func(t *testing.T) {
		checkReviewedTaskWalletRefund(t, "settle", 35, "settled", TaskBillingStateCompleted)
	})
}

func checkReviewedTaskWalletRefund(t *testing.T, action string, charge int64, ledgerState, billingState string) {
	t.Helper()
	task, _, req := membershipTaskFixture(t, 120, 100)
	require.NoError(t, DB.AutoMigrate(&Option{}, &KKAIImageGeneration{}, &Midjourney{}, &KKAIInternalBalanceAdjustment{}))
	require.NoError(t, DB.AutoMigrate(WalletRefundSchemaModels()...))
	require.NoError(t, InstallWalletRefundTrigger(DB))
	require.NoError(t, DB.Create(&WalletRefundFundingAccount{UserID: task.UserId, Ready: true}).Error)
	require.NoError(t, DB.Create(&WalletRefundFundingLot{UserID: task.UserId, SourceKind: "gift", SourceKey: "local", TotalQuota: 500, AvailableQuota: 500}).Error)
	t.Setenv("WALLET_REFUND_TRACKING_ENABLED", "true")
	require.True(t, WalletRefundTrackingEnabled())
	require.NoError(t, DB.Model(task).Update("action", constant.TaskActionImageToVideo).Error)
	ctx := t.Context()
	hold, err := ReserveTaskBilling(ctx, task.ID, req)
	require.NoError(t, err)
	require.Equal(t, MembershipWalletSource, hold.Membership.Source)
	_, won, err := ClaimTaskSubmission(ctx, task.ID, nil)
	require.NoError(t, err)
	require.True(t, won)
	estimate := 100
	_, won, err = MarkTaskSubmissionAmbiguous(ctx, task.ID, TaskSubmissionAmbiguity{Reason: "unconfirmed", TargetQuota: &estimate})
	require.NoError(t, err)
	require.True(t, won)
	before, err := WalletRefundFundingQuoteTx(DB, task.UserId, true)
	require.NoError(t, err)
	assert.Contains(t, before.Blockers, "BILLING_IN_FLIGHT")
	r, err := ResolveMembershipBillingReview(MembershipBillingResolutionInput{
		RequestID: hold.Membership.RequestID, ActorID: 1, OperationID: "local-" + action,
		Action: action, ActualQuota: charge, Reason: "local simulated review",
	})
	require.NoError(t, err)
	require.Equal(t, ledgerState, r.State)
	var u User
	require.NoError(t, DB.First(&u, task.UserId).Error)
	require.EqualValues(t, 500-charge, u.Quota)
	var usage WalletRefundUsage
	require.NoError(t, DB.Where("user_id = ?", task.UserId).First(&usage).Error)
	require.Equal(t, action, usage.State)
	require.Equal(t, charge, usage.FinalQuota)
	var stored Task
	require.NoError(t, DB.First(&stored, task.ID).Error)
	require.EqualValues(t, TaskStatusUnknown, stored.Status)
	require.Equal(t, billingState, stored.PrivateData.BillingState)
	require.Nil(t, stored.PrivateData.TargetQuota)
	q, err := WalletRefundFundingQuoteTx(DB, task.UserId, true)
	require.NoError(t, err)
	assert.NotContains(t, q.Blockers, "BILLING_IN_FLIGHT")
	// A mismatched amount or missing audit must not exempt an unknown task.
	require.NoError(t, DB.Model(task).Update("quota", charge+1).Error)
	q, err = WalletRefundFundingQuoteTx(DB, task.UserId, true)
	require.NoError(t, err)
	assert.Contains(t, q.Blockers, "BILLING_IN_FLIGHT")
	require.NoError(t, DB.Model(task).Update("quota", charge).Error)
	require.NoError(t, DB.Model(r).Update("review_resolution", "").Error)
	q, err = WalletRefundFundingQuoteTx(DB, task.UserId, true)
	require.NoError(t, err)
	assert.Contains(t, q.Blockers, "BILLING_IN_FLIGHT")
}
