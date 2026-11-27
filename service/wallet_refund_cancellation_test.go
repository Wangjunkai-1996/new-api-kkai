package service

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWalletRefundCancellationAfterChannelAdjustment(t *testing.T) {
	for _, tc := range []struct {
		name          string
		kind          string
		claimFirst    bool
		resolveFailed bool
		wantBlocked   bool
		wantQuote     string
	}{
		{name: "unclaimed after chargeback", kind: "chargeback", wantQuote: "49900"},
		{name: "claimed after chargeback", kind: "chargeback", claimFirst: true, wantQuote: "49900"},
		{name: "unresolved adjustment", kind: "in_flight", claimFirst: true, wantBlocked: true},
		{name: "resolved failed adjustment", kind: "in_flight", claimFirst: true, resolveFailed: true, wantQuote: "50000"},
		{name: "possible payout already paid", kind: "external_refund", claimFirst: true, wantBlocked: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRefundTestWallet(t, 400, 0)
			id := f.prepare(t)
			f.work(t, id, "", "prepare")
			detail, err := WalletRefundDetail(f.db, f.scope.UserID, id)
			require.NoError(t, err)
			require.Len(t, detail.Items, 1)
			item := detail.Items[0]
			cancel := RefundActionInput{ExpectedVersion: item.Version, Reason: "渠道确认未付款", EvidenceRef: "no-payout"}
			if tc.claimFirst {
				_, err = RefundAction(f.db, f.scope, id, item.ID, "claim", "claim", RefundActionInput{ExpectedVersion: item.Version})
				require.NoError(t, err)
				cancel.ExpectedVersion++
				cancel.ObservedState = "failed"
				cancel.TransactionID = item.TransactionID
				cancel.ObservedAt = common.GetTimestamp()
			}
			fact := RefundActionInput{TopUpID: item.TopUpID, Kind: tc.kind, Reason: "渠道对账", EvidenceRef: "channel-adjustment", TransactionID: item.TransactionID, ProviderRefundID: "adjustment-1", Currency: item.Currency, AmountMinor: "100", ObservedAt: common.GetTimestamp()}
			_, err = RefundAction(f.db, f.scope, "", "", "evidence", "adjustment", fact)
			require.NoError(t, err)
			if tc.resolveFailed {
				fact.Kind = "failed"
				_, err = RefundAction(f.db, f.scope, "", "", "evidence", "adjustment-failed", fact)
				require.NoError(t, err)
			}
			if !tc.claimFirst {
				_, err = RefundAction(f.db, f.scope, id, item.ID, "claim", "claim", RefundActionInput{ExpectedVersion: item.Version})
				require.ErrorIs(t, err, model.ErrWalletRefundEvidence)
			}
			_, err = RefundAction(f.db, f.scope, id, item.ID, "cancel", "cancel", cancel)
			if tc.wantBlocked {
				require.ErrorIs(t, err, model.ErrWalletRefundEvidence)
				assert.Zero(t, f.quota(t))
				return
			}
			require.NoError(t, err)
			assert.EqualValues(t, 600, f.quota(t))
			detail, err = WalletRefundDetail(f.db, f.scope.UserID, id)
			require.NoError(t, err)
			assert.Equal(t, "cancelled", detail.State)
			quote, err := WalletAdminRefundQuote(t.Context(), f.scope)
			require.NoError(t, err)
			require.True(t, quote.Confirmable)
			require.Len(t, quote.CashTotals, 1)
			assert.Equal(t, tc.wantQuote, quote.CashTotals[0].AmountMinor)
		})
	}
}
