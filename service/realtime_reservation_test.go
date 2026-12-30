package service

import (
	"errors"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestRealtimeReservationAndSettlement(t *testing.T) {
	t.Setenv("WALLET_REFUND_TRACKING_ENABLED", "false")
	oldTrust, oldUnit := operation_setting.GetQuotaSetting().TrustQuotaUSD, common.QuotaPerUnit
	operation_setting.GetQuotaSetting().TrustQuotaUSD, common.QuotaPerUnit = 1, 100
	t.Cleanup(func() { operation_setting.GetQuotaSetting().TrustQuotaUSD, common.QuotaPerUnit = oldTrust, oldUnit })

	for _, name := range []string{"trusted wallet", "larger initial hold", "subscription ceiling", "token adjustment failed"} {
		t.Run(name, func(t *testing.T) {
			setupSubscriptionSettleTables(t)
			c := newBillingTestContext(t)
			c.Set("token_quota", 1000)
			info := &relaycommon.RelayInfo{
				UserId: 778, TokenId: 778, TokenKey: "realtime-reserve", RequestId: "test-realtime",
				OriginModelName: "test-realtime", ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "test-realtime"},
				UserSetting:     dto.UserSetting{BillingPreference: "wallet_only", QuotaWarningEnabled: common.GetPointer(false)},
				ForcePreConsume: name != "trusted wallet",
				PriceData:       types.PriceData{ModelRatio: 1, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}},
			}
			seedToken(t, info.TokenId, info.UserId, info.TokenKey, 1000)
			initial := 300
			if name == "subscription ceiling" {
				seedUser(t, info.UserId, 0)
				seedSubscriptionPlanAndInstance(t, info.UserId, 150, 0, false, time.Hour)
				info.UserSetting.BillingPreference = "subscription_only"
				initial = 20
			} else {
				seedUser(t, info.UserId, 1000)
			}
			require.Nil(t, PreConsumeBilling(c, initial, info))
			if name == "trusted wallet" {
				assert.EqualValues(t, 1000, getUserQuota(t, info.UserId))
				assert.Equal(t, 1000, getTokenRemainQuota(t, info.TokenId))
			}
			first := &dto.RealtimeUsage{TotalTokens: 100, InputTokens: 100, InputTokenDetails: dto.InputTokenDetails{TextTokens: 100}}
			total := &dto.RealtimeUsage{TotalTokens: 200, InputTokens: 200, InputTokenDetails: dto.InputTokenDetails{TextTokens: 200}}
			cost, err := PreWssConsumeQuota(c, info, first)
			require.NoError(t, err)
			assert.Equal(t, 100, cost)
			held := 300
			if name == "trusted wallet" || name == "subscription ceiling" {
				held = 100
			}
			assert.Equal(t, 1000-held, getTokenRemainQuota(t, info.TokenId))
			_, err = PreWssConsumeQuota(c, info, total)
			if name == "subscription ceiling" {
				require.Error(t, err)
				assert.EqualValues(t, 100, getSubscriptionUsed(t, info.SubscriptionId))
				assert.Equal(t, 900, getTokenRemainQuota(t, info.TokenId))
				// The final usage is known. Existing settlement caps this plan but
				// still accounts for the full observed usage on the API key.
				require.NoError(t, SettleBilling(c, info, 200))
				assert.EqualValues(t, 150, getSubscriptionUsed(t, info.SubscriptionId))
				assert.Zero(t, getUserQuota(t, info.UserId))
				assert.Equal(t, 800, getTokenRemainQuota(t, info.TokenId))
				return
			}
			require.NoError(t, err)
			if name == "token adjustment failed" {
				failure := errors.New("token write failed")
				require.NoError(t, model.DB.Callback().Update().Before("gorm:update").Register("block_realtime_token", func(tx *gorm.DB) {
					if tx.Statement.Table == "tokens" {
						tx.AddError(failure)
					}
				}))
				t.Cleanup(func() { require.NoError(t, model.DB.Callback().Update().Remove("block_realtime_token")) })
				require.ErrorIs(t, SettleBilling(c, info, 200), failure)
				assert.Equal(t, 700, getTokenRemainQuota(t, info.TokenId))
			} else {
				require.NoError(t, SettleBilling(c, info, 200))
				assert.Equal(t, 800, getTokenRemainQuota(t, info.TokenId))
			}
			require.False(t, info.Billing.NeedsRefund())
			info.Billing.Refund(c)
			assert.EqualValues(t, 800, getUserQuota(t, info.UserId))
		})
	}
}

func TestRealtimeTrackedWalletSettlesOneReceipt(t *testing.T) {
	wallet := newRefundTestWallet(t, 0, 0)
	require.NoError(t, wallet.db.AutoMigrate(&model.Token{}))
	seedToken(t, 779, wallet.scope.UserID, "tracked-realtime", 1000)
	c := newBillingTestContext(t)
	info := &relaycommon.RelayInfo{
		UserId: wallet.scope.UserID, TokenId: 779, TokenKey: "tracked-realtime", RequestId: "tracked-realtime",
		OriginModelName: "test-realtime", ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "test-realtime"},
		UserSetting:     dto.UserSetting{BillingPreference: "wallet_only", QuotaWarningEnabled: common.GetPointer(false)},
		ForcePreConsume: true, PriceData: types.PriceData{ModelRatio: 1, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}},
	}
	require.Nil(t, PreConsumeBilling(c, 0, info))
	for _, count := range []int{100, 200} {
		_, err := PreWssConsumeQuota(c, info, &dto.RealtimeUsage{TotalTokens: count, InputTokens: count, InputTokenDetails: dto.InputTokenDetails{TextTokens: count}})
		require.NoError(t, err)
		assert.EqualValues(t, 1000-count, wallet.quota(t))
	}
	require.NoError(t, SettleBilling(c, info, 200))
	info.Billing.Refund(c)
	var receipts []model.WalletRefundUsage
	require.NoError(t, wallet.db.Where("user_id = ?", info.UserId).Find(&receipts).Error)
	require.Len(t, receipts, 1)
	assert.Equal(t, "settle", receipts[0].State)
	assert.EqualValues(t, 200, receipts[0].FinalQuota)
	assert.EqualValues(t, 800, wallet.quota(t))
	assert.EqualValues(t, 800, getTokenRemainQuota(t, info.TokenId))
}
