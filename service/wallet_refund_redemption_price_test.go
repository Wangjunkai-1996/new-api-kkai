package service

import (
	"math"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWalletRefundRedemptionNoInviter(t *testing.T) {
	db := newOutboxTestDB(t)
	lot := model.WalletRefundFundingLot{UserID: 7, SourceKind: "unknown", SourceKey: "redemption:3", TotalQuota: 5000000, CompletedAt: 100}
	event, err := model.NewRedemptionCompletedEvent(model.TopUpCompletedEventInput{
		SourceOrderID: 3, InviteeID: 7, CreditedQuota: lot.TotalQuota, CompletedAt: lot.CompletedAt,
	})
	require.NoError(t, err)
	payload, err := common.Marshal(event)
	require.NoError(t, err)
	for _, tc := range []struct {
		name, payload, status string
		currentInviter        int
		want                  bool
	}{
		{"verified", string(payload), model.KKAIOutboxStatusDelivered, 0, true},
		{"current attribution", string(payload), model.KKAIOutboxStatusDelivered, 9, false},
		{"original attribution", strings.Replace(string(payload), `"inviter_id":null`, `"inviter_id":9`, 1), model.KKAIOutboxStatusDelivered, 0, false},
		{"missing attribution", strings.Replace(string(payload), `"inviter_id":null,`, "", 1), model.KKAIOutboxStatusDelivered, 0, false},
		{"different credited amount", strings.Replace(string(payload), "5000000", "10000", 1), model.KKAIOutboxStatusDelivered, 0, false},
		{"delivery pending", string(payload), model.KKAIOutboxStatusPending, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := model.KKAIOutboxEvent{EventKey: event.EventKey, Topic: model.KKAIOutboxTopicTopUpCompleted,
				AggregateID: "3", CreatedAt: lot.CompletedAt, DeliveredAt: 101, Status: tc.status, Payload: tc.payload}
			require.NoError(t, db.Create(&row).Error)
			proven, err := walletRefundRedemptionNoInviterTx(db, lot.UserID, tc.currentInviter, lot, 3)
			require.NoError(t, err)
			assert.Equal(t, tc.want, proven)
			require.NoError(t, db.Delete(&row).Error)
		})
	}
}

func TestWalletRefundRedemptionOnlinePrice(t *testing.T) {
	oldRatio := common.TopupGroupRatio2JSONString()
	oldUnit, oldPrice := common.QuotaPerUnit, operation_setting.Price
	oldDiscount := operation_setting.GetPaymentSetting().AmountDiscount
	oldDisplay := operation_setting.GetGeneralSetting().QuotaDisplayType
	t.Cleanup(func() {
		common.QuotaPerUnit, operation_setting.Price = oldUnit, oldPrice
		operation_setting.GetPaymentSetting().AmountDiscount = oldDiscount
		operation_setting.GetGeneralSetting().QuotaDisplayType = oldDisplay
		require.NoError(t, common.UpdateTopupGroupRatioByJSONString(oldRatio))
	})
	common.QuotaPerUnit, operation_setting.Price = 500000, 1
	require.NoError(t, common.UpdateTopupGroupRatioByJSONString(`{"default":1,"vip":0.8}`))
	operation_setting.GetGeneralSetting().QuotaDisplayType = operation_setting.QuotaDisplayTypeUSD
	operation_setting.GetPaymentSetting().AmountDiscount = map[int]float64{200: 0.96}
	for _, tc := range []struct {
		name, group           string
		quota, used, occupied int64
		online, usage, refund string
	}{
		{"ten credit wallet", "default", 5000000, 342811, 0, "1000", "69", "931"},
		{"tier and group apply to original face only", "vip", 100000000, 15000001, 60, "15360", "2401", "12899"},
		{"usage absorbs discounted purchase", "default", 100000000, 99000000, 0, "19200", "19800", "0"},
		{"adjacent untiered denomination", "default", 100500000, 0, 0, "20100", "0", "20100"},
		{"fully spent wallet", "default", 5000000, 5000000, 0, "1000", "1000", "0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := walletRefundRedemptionPrice(tc.group, model.WalletRefundFundingLot{TotalQuota: tc.quota, ConsumedQuota: tc.used, AvailableQuota: tc.quota - tc.used}, tc.occupied)
			require.NotNil(t, p)
			assert.Equal(t, tc.online, p.OnlinePrice.AmountMinor)
			assert.Equal(t, tc.usage, p.RegularUsage.AmountMinor)
			assert.Equal(t, tc.refund, p.Refund.AmountMinor)
			cash, err := model.WalletRefundCashMinor(p.OnlineMinor, tc.used, p.PriceNumerator, p.PriceDenominator, tc.occupied)
			require.NoError(t, err)
			assert.Equal(t, cash, p.RefundMinor)
			assert.Equal(t, "CNY", p.Refund.Currency)
			assert.Equal(t, 2, p.Refund.Exponent)
		})
	}
	lot := model.WalletRefundFundingLot{ID: 5, UserID: 2, SourceKind: "unknown", SourceKey: "redemption:42", CompletedAt: 12345, TotalQuota: 5000000, AvailableQuota: 4657189, ConsumedQuota: 342811}
	db := newOutboxTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Redemption{}))
	record := model.Redemption{Id: 42, UsedUserId: 2, Status: common.RedemptionCodeStatusUsed, RedeemedTime: 12345, Quota: 5000000, Key: "unused-secret-in-fixture"}
	require.NoError(t, db.Create(&record).Error)
	require.NoError(t, db.Delete(&record).Error)
	for _, tc := range []struct {
		name    string
		change  func(*model.WalletRefundFundingLot)
		matches bool
	}{
		{"archived exact redemption", func(l *model.WalletRefundFundingLot) {}, true},
		{"missing voucher", func(l *model.WalletRefundFundingLot) { l.SourceKey = "redemption:41" }, false},
		{"different wallet", func(l *model.WalletRefundFundingLot) { l.UserID++ }, false},
		{"amount mismatch", func(l *model.WalletRefundFundingLot) { l.TotalQuota++ }, false},
		{"timestamp mismatch", func(l *model.WalletRefundFundingLot) { l.CompletedAt++ }, false},
		{"known gift", func(l *model.WalletRefundFundingLot) { l.SourceKind = "gift_redemption" }, false},
		{"consumption in flight", func(l *model.WalletRefundFundingLot) { l.AvailableQuota--; l.ReservedQuota = 1 }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := lot
			tc.change(&in)
			lots := []model.WalletRefundFundingLot{in}
			verifiedIDs, err := model.VerifiedWalletRefundRedemptionsTx(db, 2, lots)
			prices := walletRefundRedemptionPrices("default", lots, verifiedIDs)
			require.NoError(t, err)
			if tc.matches {
				require.NotNil(t, prices[in.ID])
				require.Equal(t, 42, verifiedIDs[in.ID])
				assert.Equal(t, "931", prices[in.ID].Refund.AmountMinor)
			} else {
				assert.Empty(t, prices)
			}
		})
	}
	lot.AvailableQuota, lot.ClearedQuota = 0, lot.AvailableQuota
	lots := []model.WalletRefundFundingLot{lot}
	verifiedIDs, err := model.VerifiedWalletRefundRedemptionsTx(db, 2, lots)
	prices := walletRefundRedemptionPrices("default", lots, verifiedIDs)
	require.NoError(t, err)
	assert.Empty(t, prices)
	assert.Equal(t, 42, verifiedIDs[lot.ID])
	lot.AvailableQuota, lot.ClearedQuota = lot.ClearedQuota, 0
	operation_setting.GetGeneralSetting().QuotaDisplayType = operation_setting.QuotaDisplayTypeTokens
	operation_setting.GetPaymentSetting().AmountDiscount = map[int]float64{10: 0.5, 5000000: 0.9}
	p := walletRefundRedemptionPrice("default", lot, 0)
	require.NotNil(t, p)
	assert.Equal(t, "900", p.OnlinePrice.AmountMinor)
	assert.Equal(t, "831", p.Refund.AmountMinor)
	// Two purchase credits at 2.75 quota/credit post 6 raw units after
	// rounding. The same underlying posted quota can still be priced in the
	// two online display modes using their own request amounts and tier keys.
	common.QuotaPerUnit = 2.75
	rounded := model.WalletRefundFundingLot{TotalQuota: 6, AvailableQuota: 6}
	operation_setting.GetPaymentSetting().AmountDiscount = map[int]float64{6: 0.9, 2: 0.8}
	p = walletRefundRedemptionPrice("default", rounded, 0)
	require.NotNil(t, p)
	assert.Equal(t, "196", p.OnlinePrice.AmountMinor)
	operation_setting.GetGeneralSetting().QuotaDisplayType = operation_setting.QuotaDisplayTypeCNY
	p = walletRefundRedemptionPrice("default", rounded, 0)
	require.NotNil(t, p)
	assert.Equal(t, "160", p.OnlinePrice.AmountMinor)
	rounded.TotalQuota, rounded.AvailableQuota = 7, 7
	assert.Nil(t, walletRefundRedemptionPrice("default", rounded, 0))
	operation_setting.Price = math.Inf(1)
	assert.Nil(t, walletRefundRedemptionPrice("default", lot, 0))
}

func TestWalletRefundRedeemedBalanceConfirmation(t *testing.T) {
	f := newRefundTestWallet(t, 1000, 0)
	t.Setenv("WALLET_REFUND_INVITATIONS_URL", "")
	// Credit this wallet through the same redemption transaction as the user.
	require.NoError(t, f.db.AutoMigrate(&model.Redemption{}))
	logDB := model.LOG_DB
	model.LOG_DB = f.db
	t.Cleanup(func() { model.LOG_DB = logDB })
	require.NoError(t, f.db.AutoMigrate(&model.Log{}))
	record := model.Redemption{Id: 42, Key: "refund-test-voucher", Status: common.RedemptionCodeStatusEnabled, Quota: 5000000}
	require.NoError(t, f.db.Create(&record).Error)
	oldUnit, oldPrice, oldDisplay := common.QuotaPerUnit, operation_setting.Price, operation_setting.GetGeneralSetting().QuotaDisplayType
	oldDiscount := operation_setting.GetPaymentSetting().AmountDiscount
	t.Cleanup(func() {
		common.QuotaPerUnit, operation_setting.Price, operation_setting.GetGeneralSetting().QuotaDisplayType = oldUnit, oldPrice, oldDisplay
		operation_setting.GetPaymentSetting().AmountDiscount = oldDiscount
	})
	common.QuotaPerUnit, operation_setting.Price = 500000, 1
	operation_setting.GetPaymentSetting().AmountDiscount = nil
	operation_setting.GetGeneralSetting().QuotaDisplayType = operation_setting.QuotaDisplayTypeUSD
	_, err := model.Redeem(record.Key, f.scope.UserID)
	require.NoError(t, err)
	for _, action := range []string{"reserve", "settle"} {
		applied, err := model.SetWalletRefundUsage(f.scope.UserID, "redeemed-wallet-usage", 342811, action)
		require.NoError(t, err)
		require.True(t, applied)
	}
	// Simulate successful delivery of the original no-inviter event.
	require.NoError(t, f.db.Model(&model.KKAIOutboxEvent{}).Where("event_key = ?", "newapi:redemption:42").Updates(map[string]any{"status": "delivered", "delivered_at": common.GetTimestamp()}).Error)
	ctx := t.Context()
	q, err := WalletAdminRefundQuote(ctx, f.scope)
	require.NoError(t, err)
	require.True(t, q.Confirmable, "%v", q.Blockers)
	require.Len(t, q.CashTotals, 1)
	require.Equal(t, "903", q.CashTotals[0].AmountMinor)
	require.Equal(t, "903", q.RedemptionEstimateTotals[0].AmountMinor)
	require.Equal(t, "931", q.Items[0].GrossRefund.AmountMinor)
	require.Equal(t, "28", q.Items[0].Fee.AmountMinor)
	require.Equal(t, 42, q.Items[0].RedemptionID)
	require.Nil(t, q.Items[0].Paid)
	require.True(t, q.Items[0].RewardSynced)
	require.EqualValues(t, 4657189, f.quota(t))
	operation_setting.GetPaymentSetting().AmountDiscount = map[int]float64{10: 0.95}
	_, err = AcceptWalletRefund(ctx, f.scope, "old-price", q.Token, "申请余额退款")
	require.ErrorIs(t, err, ErrRefundStale)
	operation_setting.GetPaymentSetting().AmountDiscount = nil
	id, err := AcceptWalletRefund(ctx, f.scope, "confirmed", q.Token, "申请余额退款")
	require.NoError(t, err)
	f.work(t, id, "", "prepare")
	require.Zero(t, f.quota(t))
	d, err := WalletRefundDetail(f.db, f.scope.UserID, id)
	require.NoError(t, err)
	require.Equal(t, "processing", d.State)
	require.Len(t, d.Items, 1)
	item := d.Items[0]
	require.Equal(t, "69", item.RedemptionEstimate.RegularUsage.AmountMinor)
	require.Equal(t, "complete", d.RebateSync)
	_, err = RefundAction(f.db, f.scope, id, item.ID, "claim", "offline", RefundActionInput{ExpectedVersion: 1})
	require.NoError(t, err)
	_, err = RefundAction(f.db, f.scope, id, item.ID, "receipt", "transfer", RefundActionInput{ExpectedVersion: 2, ObservedState: "succeeded", Currency: "CNY", AmountMinor: "903", TransactionID: item.TransactionID, ProviderRefundID: "bank-transfer-903", EvidenceRef: "bank-voucher-1", ObservedAt: common.GetTimestamp()})
	require.NoError(t, err)
	d, err = WalletRefundDetail(f.db, f.scope.UserID, id)
	require.NoError(t, err)
	require.Equal(t, "refunded", d.State)
	require.Len(t, d.PaidTotals, 1)
	require.Equal(t, "903", d.PaidTotals[0].AmountMinor)
	q, err = WalletAdminRefundQuote(ctx, f.scope)
	require.NoError(t, err)
	require.False(t, q.Confirmable)
	require.Empty(t, q.Token)
}
