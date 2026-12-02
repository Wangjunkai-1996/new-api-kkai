package service

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWalletRefundInitiatorRegistersPayout(t *testing.T) {
	f := newRefundTestWallet(t, 400, 0)
	id := f.prepare(t)
	f.work(t, id, "", "prepare")
	d, err := WalletRefundDetail(f.db, f.scope.UserID, id)
	require.NoError(t, err)
	require.Len(t, d.Items, 1)
	i := d.Items[0]
	other := f.scope
	other.ActorID = 3
	require.NoError(t, f.db.Create(&model.User{Id: 3, Username: "other", AffCode: "other", Role: common.RoleRootUser, Status: common.UserStatusEnabled}).Error)
	in := RefundActionInput{ExpectedVersion: i.Version}
	for _, action := range []string{"mark-paid", "claim", "cancel"} {
		_, err = RefundAction(f.db, other, id, i.ID, action, "other-admin", in)
		assert.ErrorIs(t, err, ErrRefundForbidden)
	}
	_, err = RefundAction(f.db, f.scope, id, i.ID, "mark-paid", "wrong-amount", RefundActionInput{ExpectedVersion: i.Version, AmountMinor: "50000"})
	require.ErrorIs(t, err, ErrRefundInvalid)
	for range 2 {
		_, err = RefundAction(f.db, f.scope, id, i.ID, "mark-paid", "registered", in)
		require.NoError(t, err)
	}
	_, err = RefundAction(f.db, f.scope, id, i.ID, "mark-paid", "another-attempt", in)
	require.ErrorIs(t, err, model.ErrWalletRefundConflict)
	f.work(t, id, i.ID, "commit")
	d, err = WalletRefundDetail(f.db, f.scope.UserID, id)
	require.NoError(t, err)
	assert.Equal(t, "refunded", d.State)
	assert.Equal(t, d.CashTotals, d.PaidTotals)
	require.Len(t, d.PaidTotals, 1)
	assert.Equal(t, "48500", d.PaidTotals[0].AmountMinor)
	var registration model.WalletRefundEvidence
	require.NoError(t, f.db.Where("kind = ?", "refunded").First(&registration).Error)
	assert.Equal(t, f.scope.ActorID, registration.ActorID)
	assert.Empty(t, registration.ProviderRefundID)
	assert.Equal(t, d.Items[0].EvidenceRef, registration.EvidenceRef)

	// Importing the actual channel statement later cannot double-count the report.
	fact := RefundActionInput{TopUpID: i.TopUpID, Kind: "external_refund", Reason: "渠道退款流水", EvidenceRef: "bank-statement", TransactionID: i.TransactionID, ProviderRefundID: "external-1", Currency: i.Currency, AmountMinor: "48500", ObservedAt: common.GetTimestamp()}
	_, err = RefundAction(f.db, f.scope, "", "", "evidence", "unmatched", fact)
	require.ErrorIs(t, err, model.ErrWalletRefundEvidence)
	fact.EvidenceRef = registration.EvidenceRef
	_, err = RefundAction(f.db, f.scope, "", "", "evidence", "matched", fact)
	require.NoError(t, err)
	fact.EvidenceRef = "bank-statement"
	_, err = RefundAction(f.db, f.scope, "", "", "evidence", "repeat-statement", fact)
	require.NoError(t, err)
	adjustments, err := model.WalletRefundInvoiceAmounts(f.db, []int{i.TopUpID}, false)
	require.NoError(t, err)
	assert.Equal(t, model.WalletRefundInvoiceAmount{Minor: 48500}, adjustments[i.TopUpID])
}

func TestWalletRefundReportedPayoutWithLateEvidence(t *testing.T) {
	f := newRefundTestWallet(t, 400, 0)
	id := f.prepare(t)
	f.work(t, id, "", "prepare")
	d, err := WalletRefundDetail(f.db, f.scope.UserID, id)
	require.NoError(t, err)
	i := d.Items[0]
	fact := RefundActionInput{TopUpID: i.TopUpID, Kind: "external_refund", Reason: "渠道已付款", EvidenceRef: "bank-statement", TransactionID: i.TransactionID, ProviderRefundID: "external-1", Currency: i.Currency, AmountMinor: i.Refund.AmountMinor, ObservedAt: common.GetTimestamp()}
	_, err = RefundAction(f.db, f.scope, "", "", "evidence", "found-payment", fact)
	require.NoError(t, err)
	_, err = RefundAction(f.db, f.scope, id, i.ID, "mark-paid", "reported", RefundActionInput{ExpectedVersion: i.Version})
	require.NoError(t, err)
	d, err = WalletRefundDetail(f.db, f.scope.UserID, id)
	require.NoError(t, err)
	assert.Equal(t, "unknown", d.Items[0].State)
	assert.False(t, d.Items[0].CanRegisterPayout(f.scope.ActorID))
	assert.Empty(t, d.PaidTotals)
	assert.Zero(t, f.quota(t))
	fact.ExpectedVersion, fact.ObservedState = d.Items[0].Version, "succeeded"
	_, err = RefundAction(f.db, f.scope, id, i.ID, "receipt", "resolve", fact)
	require.NoError(t, err)
	d, err = WalletRefundDetail(f.db, f.scope.UserID, id)
	require.NoError(t, err)
	assert.Equal(t, "refunded", d.State)
}
