package service

import (
	"fmt"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestWalletRefundRedemptionOfflineSettlement(t *testing.T) {
	f := newRefundTestWallet(t, 1000, 40)
	require.NoError(t, f.db.AutoMigrate(&model.Redemption{}))
	require.NoError(t, f.db.Where("source_kind = ?", "signup").Delete(&model.WalletRefundFundingLot{}).Error)
	c := model.WalletRefundCase{ID: "offline-case", UserID: f.scope.UserID, ActorID: f.scope.ActorID, ActiveUser: &f.scope.UserID, State: "processing", Version: 1}
	require.NoError(t, f.db.Create(&c).Error)
	items := make([]model.WalletRefundItem, 4)
	for n := range items {
		id := n + 51
		source := fmt.Sprintf("redemption:%d", id)
		credit := model.Redemption{Id: id, UsedUserId: c.UserID, Key: fmt.Sprintf("private-%d", id), Status: common.RedemptionCodeStatusUsed, Quota: 11, RedeemedTime: 12345}
		lot := model.WalletRefundFundingLot{UserID: c.UserID, SourceKind: "unknown", SourceKey: source, TotalQuota: 11, ConsumedQuota: 1, AvailableQuota: 10, CompletedAt: credit.RedeemedTime}
		if n == 1 {
			lot.SourceKind = "redemption"
		}
		require.NoError(t, f.db.Create(&credit).Error)
		require.NoError(t, f.db.Create(&lot).Error)
		items[n] = model.WalletRefundItem{ID: fmt.Sprintf("offline-%d", id), CaseID: c.ID, LotID: lot.ID, SourceKind: "redemption", Provider: model.PaymentProviderRedemption, TransactionID: source, Currency: "CNY", Exponent: 2, PaidMinor: 1000, RefundMinor: 931, ConsumedQuota: 1, PriceNumerator: 687, PriceDenominator: 10, ClearQuota: 10, CompletedAt: lot.CompletedAt, State: "pending", Version: 1, RebateKind: "none"}
		require.NoError(t, f.db.Create(&items[n]).Error)
		require.NoError(t, f.db.Transaction(func(tx *gorm.DB) error {
			return model.HoldWalletRefundFundsTx(tx, c.UserID, items[n].ID, lot.ID, 10)
		}))
	}
	require.Zero(t, f.quota(t))
	first, second, third := items[0], items[1], items[2]
	// The held item cannot be claimed under a different redeemed source.
	require.NoError(t, f.db.Model(&first).Update("transaction_id", second.TransactionID).Error)
	_, err := RefundAction(f.db, f.scope, c.ID, first.ID, "claim", "wrong-source", RefundActionInput{ExpectedVersion: 1})
	require.Error(t, err)
	require.NoError(t, f.db.Model(&first).Update("transaction_id", "redemption:51").Error)
	require.NoError(t, f.db.Model(&first).UpdateColumn("refund_minor", 932).Error)
	_, err = RefundAction(f.db, f.scope, c.ID, first.ID, "claim", "overpayment", RefundActionInput{ExpectedVersion: 1})
	require.ErrorIs(t, err, model.ErrWalletRefundEvidence)
	require.NoError(t, f.db.Model(&first).UpdateColumn("refund_minor", 931).Error)
	require.NoError(t, f.db.Model(&model.Redemption{}).Where("id = ?", 51).Update("quota", 99).Error)
	for _, item := range []model.WalletRefundItem{first, second} {
		_, err = RefundAction(f.db, f.scope, c.ID, item.ID, "claim", "claim", RefundActionInput{ExpectedVersion: 1})
		require.NoError(t, err)
	}
	in := RefundActionInput{ExpectedVersion: 2, ObservedState: "succeeded", Currency: "CNY", AmountMinor: "931", TransactionID: first.TransactionID, ProviderRefundID: "transfer-128", EvidenceRef: "offline-statement", ObservedAt: common.GetTimestamp()}
	for range 2 {
		_, err = RefundAction(f.db, f.scope, c.ID, first.ID, "receipt", "paid", in)
		require.NoError(t, err)
	}
	in.TransactionID = second.TransactionID
	_, err = RefundAction(f.db, f.scope, c.ID, second.ID, "receipt", "duplicate-transfer", in)
	require.NoError(t, err)
	require.NoError(t, f.db.First(&second, "id = ?", second.ID).Error)
	assert.Equal(t, "unknown", second.State)
	in.ExpectedVersion, in.ProviderRefundID = second.Version, "transfer-129"
	_, err = RefundAction(f.db, f.scope, c.ID, second.ID, "receipt", "second-transfer", in)
	require.NoError(t, err)
	_, err = RefundAction(f.db, f.scope, c.ID, third.ID, "cancel", "no-transfer", RefundActionInput{ExpectedVersion: 1, Reason: "cancelled before payout", EvidenceRef: "bank-check"})
	require.NoError(t, err)
	_, err = RefundAction(f.db, f.scope, c.ID, items[3].ID, "mark-paid", "registered-transfer", RefundActionInput{ExpectedVersion: 1})
	require.NoError(t, err)
	assert.EqualValues(t, 10, f.quota(t))
	var evidence []model.WalletRefundEvidence
	require.NoError(t, f.db.Order("id").Find(&evidence).Error)
	require.Len(t, evidence, 3)
	for _, e := range evidence {
		assert.Equal(t, "redemption_paid", e.Kind)
		assert.Equal(t, c.UserID, e.UserID)
		assert.EqualValues(t, 931, e.AmountMinor)
		assert.Zero(t, e.TopUpID)
	}
	assert.NotEqual(t, evidence[0].ExternalKey, evidence[1].ExternalKey)
	assert.Equal(t, "transfer-128", evidence[0].ProviderRefundID)
	assert.Equal(t, "transfer-129", evidence[1].ProviderRefundID)
	assert.Empty(t, evidence[2].ProviderRefundID)
	assert.Equal(t, "admin-payout:"+items[3].ID, evidence[2].EvidenceRef)
	require.NoError(t, f.db.First(&c, "id = ?", c.ID).Error)
	assert.Equal(t, "partially_refunded", c.State)
	var paid int64
	require.NoError(t, f.db.Model(&model.WalletRefundActivity{}).Where("kind = ?", "refund_paid").Count(&paid).Error)
	assert.EqualValues(t, 3, paid)
}
