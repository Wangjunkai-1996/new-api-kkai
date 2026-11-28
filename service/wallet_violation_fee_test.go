package service

import (
	"errors"
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWalletRefundViolationFee(t *testing.T) {
	settings := model_setting.GetGrokSettings()
	oldSettings, oldLog := *settings, common.LogConsumeEnabled
	t.Cleanup(func() { *settings = oldSettings; common.LogConsumeEnabled = oldLog })
	settings.ViolationDeductionEnabled, settings.ViolationDeductionAmount = true, 25/common.QuotaPerUnit
	common.LogConsumeEnabled = false
	for _, free := range []bool{false, true} {
		name := "paid"
		if free {
			name = "free after frozen refund"
		}
		t.Run(name, func(t *testing.T) {
			f := newRefundTestWallet(t, 0, 0)
			require.NoError(t, f.db.AutoMigrate(&model.Token{}, &model.Channel{}))
			token := model.Token{Id: 10, UserId: 2, Key: "fee-token", RemainQuota: 100}
			require.NoError(t, f.db.Create(&token).Error)
			ctx := newKKAIPolicyGuardTestContext(t)
			info := &relaycommon.RelayInfo{UserId: 2, RequestId: "fee-request", TokenId: token.Id, TokenKey: token.Key, ChannelMeta: &relaycommon.ChannelMeta{}}
			info.PriceData.GroupRatioInfo.GroupRatio = 1
			if free {
				id := f.prepare(t)
				f.work(t, id, "", "prepare")
				require.Zero(t, f.quota(t))
				require.Nil(t, ProtectWalletViolationFee(info))
				require.NoError(t, model.CreditWalletGift(2, 40, "test", "after-freeze"))
			} else {
				wallet := &WalletFunding{userId: 2, requestID: info.RequestId}
				require.NoError(t, wallet.PreConsume(50))
				reserved, err := model.TryReserveTokenQuota(token.Id, token.Key, 50, false)
				require.NoError(t, err)
				require.True(t, reserved)
				info.Billing = &BillingSession{funding: wallet, preConsumedQuota: 50, tokenConsumed: 50, relayInfo: info}
			}
			q, err := model.WalletRefundFundingQuoteTx(f.db, 2, false)
			require.NoError(t, err)
			require.Contains(t, q.Blockers, "BILLING_IN_FLIGHT")
			violation := types.NewErrorWithStatusCode(errors.New(CSAMViolationMarker), types.ErrorCodeViolationFeeGrokCSAM, http.StatusForbidden)
			if !free {
				require.NoError(t, f.db.Exec("CREATE TRIGGER fail_fee_token BEFORE UPDATE ON tokens BEGIN SELECT RAISE(ABORT, 'token update failed'); END").Error)
				require.True(t, ChargeViolationFeeIfNeeded(ctx, info, violation))
				assert.EqualValues(t, 950, f.quota(t))
				q, err = model.WalletRefundFundingQuoteTx(f.db, 2, false)
				require.NoError(t, err)
				assert.Contains(t, q.Blockers, "BILLING_IN_FLIGHT")
				require.NoError(t, f.db.Exec("DROP TRIGGER fail_fee_token").Error)
			}
			require.True(t, ChargeViolationFeeIfNeeded(ctx, info, violation))
			require.True(t, ChargeViolationFeeIfNeeded(ctx, info, violation))
			expected := int64(975)
			if free {
				expected = 15
				var frozen model.WalletRefundFundingLot
				require.NoError(t, f.db.Where("top_up_id = ?", 1).Take(&frozen).Error)
				assert.EqualValues(t, 1000, frozen.FrozenQuota)
			}
			assert.Equal(t, expected, f.quota(t))
			require.NoError(t, f.db.First(&token, token.Id).Error)
			assert.EqualValues(t, 75, token.RemainQuota)
			assert.EqualValues(t, 25, token.UsedQuota)
			q, err = model.WalletRefundFundingQuoteTx(f.db, 2, false)
			require.NoError(t, err)
			assert.NotContains(t, q.Blockers, "BILLING_IN_FLIGHT")
		})
	}
}

func TestWalletRefundFreeRequestWithNegativeBalance(t *testing.T) {
	f := newRefundTestWallet(t, 0, 0)
	user := model.User{Id: 3, Username: "free-user", AffCode: "free-user", Quota: -3}
	require.NoError(t, f.db.Create(&user).Error)
	info := &relaycommon.RelayInfo{UserId: user.Id, RequestId: "free-success"}
	require.Nil(t, ProtectWalletViolationFee(info))
	ReleaseWalletViolationFee(info)
	var receipt model.WalletRefundUsage
	require.NoError(t, f.db.Where("user_id = ?", user.Id).Take(&receipt).Error)
	assert.Equal(t, "release", receipt.State)
	quota, err := model.GetUserQuota(user.Id, true)
	require.NoError(t, err)
	assert.EqualValues(t, -3, quota)
}
