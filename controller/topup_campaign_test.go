package controller

import (
	"math"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func saveWalletCampaign(t *testing.T, db *gorm.DB) operation_setting.TopUpCampaign {
	t.Helper()
	cfg, err := operation_setting.ParseTopUpCampaign(operation_setting.DefaultTopUpCampaign)
	require.NoError(t, err)
	cfg.Enabled = true
	cfg.StartsAt = time.Now().Unix() - 60
	cfg.EndsAt = cfg.StartsAt + 180
	data, err := common.Marshal(cfg)
	require.NoError(t, err)
	require.NoError(t, db.Save(&model.Option{Key: operation_setting.TopUpCampaignOptionKey, Value: string(data)}).Error)
	return cfg
}

func campaignRequest(t *testing.T, cfg operation_setting.TopUpCampaign, minor, method string) string {
	t.Helper()
	body, err := common.Marshal(gin.H{"payment_provider": "epay", "payment_method": method, "paid_minor": minor, "campaign_version": cfg.Version()})
	require.NoError(t, err)
	return string(body)
}

func TestWalletCampaignQuote(t *testing.T) {
	db := setupAlipayTopUpBonus(t)
	require.NoError(t, db.Create(&model.Option{Key: operation_setting.AlipayTopUpBonusOptionKey, Value: `{"enabled":true,"tiers_bps":{"100":1000}}`}).Error)
	const standard = `{"payment_provider":"epay","payment_method":"alipay","amount":"100","promotion_capability":1,"tier_selection":"threshold"}`
	before := requireAlipayBonusQuote(t, alipayBonusRequest(t, 7, 0, "", http.MethodPost, standard, QuoteWalletTopUp))
	require.NotNil(t, before.Promotion)
	require.Equal(t, "110", before.CreditDisplay.Amount)
	cfg := saveWalletCampaign(t, db)
	operation_setting.MinTopUp = 50
	info := alipayBonusRequest(t, 7, 0, "", http.MethodGet, "", GetTopUpInfo)
	require.Contains(t, info.Body.String(), cfg.Version())
	assert.Contains(t, info.Body.String(), "1.17647")
	assert.NotContains(t, info.Body.String(), "alipay_topup_bonus")
	assert.NotContains(t, alipayBonusRequest(t, 9, 4, "", http.MethodGet, "", GetTopUpInfo).Body.String(), "topup_campaign")
	for _, tc := range []struct {
		user                       int
		minor, quota, credit, save string
	}{
		{7, "100", "588235", "1.17647", "18"},
		{7, "101", "594117", "1.188234", "18"},
		{7, "8500", "50000000", "100", "1500"},
		{7, "10000", "58823529", "117.647058", "1765"},
		{8, "8500", "33333333", "66.666666", "1500"},
	} {
		q := requireAlipayBonusQuote(t, alipayBonusRequest(t, tc.user, 0, "", http.MethodPost, campaignRequest(t, cfg, tc.minor, "alipay"), QuoteWalletTopUp))
		require.NotNil(t, q.Campaign)
		require.NotNil(t, q.PayablePayment)
		assert.Equal(t, tc.minor, q.PayablePayment.AmountMinor)
		assert.Equal(t, tc.credit, q.CreditDisplay.Amount)
		assert.Equal(t, tc.save, q.Campaign.SavedMinor)
		assert.Equal(t, tc.quota, q.CreditedQuota)
		assert.Equal(t, cfg.EndsAt, q.ExpiresAt)
		assert.Nil(t, q.Promotion)
		require.NotNil(t, q.RefundTerms)
		assert.Equal(t, 300, q.RefundTerms.FeeRateBPS)
	}
	wechat := requireAlipayBonusQuote(t, alipayBonusRequest(t, 7, 0, "", http.MethodPost, `{"payment_provider":"epay","payment_method":"wxpay","amount":"100"}`, QuoteWalletTopUp))
	assert.Equal(t, "9800", wechat.PayablePayment.AmountMinor)
	assert.Nil(t, wechat.Campaign)
	assert.Contains(t, alipayBonusRequest(t, 7, 0, "", http.MethodPost, standard, QuoteWalletTopUp).Body.String(), "CLIENT_UPGRADE_REQUIRED")
	for _, minor := range []string{"0", "99", "0100", "100.1", "100000000", "-100", "18446744073709551615"} {
		response := alipayBonusRequest(t, 7, 0, "", http.MethodPost, campaignRequest(t, cfg, minor, "alipay"), QuoteWalletTopUp)
		assert.Equal(t, 400, response.Code, minor)
	}
	request := campaignRequest(t, cfg, "100", "alipay")
	assert.Equal(t, 400, alipayBonusRequest(t, 7, 0, "", http.MethodPost, strings.Replace(request, "{", `{"amount":"100",`, 1), QuoteWalletTopUp).Code)
	assert.Equal(t, 400, alipayBonusRequest(t, 9, 4, "", http.MethodPost, request, QuoteWalletTopUp).Code)
	assert.Equal(t, 400, alipayBonusRequest(t, 7, 0, "", http.MethodPost, strings.Replace(request, "{", `{"promotion_capability":1,`, 1), QuoteWalletTopUp).Code)
	assert.Contains(t, alipayBonusRequest(t, 7, 0, "", http.MethodPost, `{"payment_provider":"epay","payment_method":"alipay","amount":"1"}`, QuoteWalletTopUp).Body.String(), "CLIENT_UPGRADE_REQUIRED")
	assert.Equal(t, 409, alipayBonusRequest(t, 7, 0, "", http.MethodPost, campaignRequest(t, cfg, "100", "wxpay"), QuoteWalletTopUp).Code)
	q := requireAlipayBonusQuote(t, alipayBonusRequest(t, 7, 0, "", http.MethodPost, request, QuoteWalletTopUp))
	stale := func(token string) {
		payload, err := common.Marshal(gin.H{"quote_token": token, "expected_flow_revision": "0"})
		require.NoError(t, err)
		reply := alipayBonusRequest(t, 7, 0, "test-stale-campaign", http.MethodPost, string(payload), CreateWalletTopUpOrder)
		assert.Equal(t, 409, reply.Code)
		assert.Contains(t, reply.Body.String(), "QUOTE_STALE")
	}
	stale(before.QuoteToken)
	require.NoError(t, db.Save(&model.Option{Key: operation_setting.TopUpCampaignOptionKey, Value: operation_setting.DefaultTopUpCampaign}).Error)
	stale(q.QuoteToken)
	after := requireAlipayBonusQuote(t, alipayBonusRequest(t, 7, 0, "", http.MethodPost, standard, QuoteWalletTopUp))
	assert.Equal(t, before.Promotion, after.Promotion)
	assert.Equal(t, before.CreditDisplay, after.CreditDisplay)
}

func TestWalletCampaignOptionRoundTrip(t *testing.T) {
	db := setupAlipayTopUpBonus(t)
	cfg := saveWalletCampaign(t, db)
	cfg.Methods = []string{"alipay", "wxpay"}
	key := operation_setting.TopUpCampaignOptionKey
	old := common.OptionMap
	common.OptionMap = map[string]string{}
	t.Cleanup(func() { common.OptionMap = old })
	raw, err := common.Marshal(cfg)
	require.NoError(t, err)
	body, err := common.Marshal(model.Option{Key: key, Value: string(raw)})
	require.NoError(t, err)
	reply := alipayBonusRequest(t, 7, 0, "", http.MethodPut, string(body), UpdateOption)
	require.Contains(t, reply.Body.String(), `"success":true`)
	result := alipayBonusRequest(t, 7, 0, "", http.MethodGet, "", GetOptions)
	var options struct {
		Supported  bool  `json:"topup_campaign_supported"`
		ServerTime int64 `json:"topup_campaign_server_time"`
		Data       []model.Option
	}
	require.NoError(t, common.Unmarshal(result.Body.Bytes(), &options))
	require.True(t, options.Supported)
	assert.GreaterOrEqual(t, options.ServerTime, cfg.StartsAt)
	assert.Less(t, options.ServerTime, cfg.EndsAt)
	assert.Contains(t, options.Data, model.Option{Key: key, Value: string(raw)})
	q := requireAlipayBonusQuote(t, alipayBonusRequest(t, 7, 0, "", http.MethodPost, campaignRequest(t, cfg, "8500", "wxpay"), QuoteWalletTopUp))
	require.NotNil(t, q.Campaign)
	assert.Equal(t, "100", q.CreditDisplay.Amount)
	require.NoError(t, db.Save(&model.Option{Key: key, Value: `{"enabled":true}`}).Error)
	assert.Contains(t, alipayBonusRequest(t, 7, 0, "", http.MethodGet, "", GetTopUpInfo).Body.String(), `"topup_campaign":{"status":"unavailable"}`)
	assert.Equal(t, 503, alipayBonusRequest(t, 7, 0, "", http.MethodPost, campaignRequest(t, cfg, "8500", "alipay"), QuoteWalletTopUp).Code)
}

func TestWalletCampaignScheduleAndLimits(t *testing.T) {
	db := setupAlipayTopUpBonus(t)
	cfg := saveWalletCampaign(t, db)
	assert.True(t, cfg.Active("alipay", cfg.StartsAt))
	assert.False(t, cfg.Active("alipay", cfg.EndsAt))
	preview := alipayBonusRequest(t, 7, 0, "", http.MethodPost, `{"rate_bps":8500,"amounts":[100,8500,10000]}`, PreviewTopUpCampaign)
	require.Equal(t, 200, preview.Code)
	assert.Contains(t, preview.Body.String(), "66.666666")
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", 7).Update("quota", int64(math.MaxInt64)-1).Error)
	request := campaignRequest(t, cfg, "100", "alipay")
	assert.Contains(t, alipayBonusRequest(t, 7, 0, "", http.MethodPost, request, QuoteWalletTopUp).Body.String(), "QUOTA_CAPACITY_EXCEEDED")
	cfg.StartsAt = time.Now().Unix() + 90
	cfg.EndsAt = cfg.StartsAt + 3600
	data, err := common.Marshal(cfg)
	require.NoError(t, err)
	require.NoError(t, db.Save(&model.Option{Key: operation_setting.TopUpCampaignOptionKey, Value: string(data)}).Error)
	assert.Contains(t, alipayBonusRequest(t, 8, 0, "", http.MethodGet, "", GetTopUpInfo).Body.String(), "scheduled")
	q := requireAlipayBonusQuote(t, alipayBonusRequest(t, 8, 0, "", http.MethodPost, `{"payment_provider":"epay","payment_method":"alipay","amount":"100"}`, QuoteWalletTopUp))
	assert.Equal(t, cfg.StartsAt, q.ExpiresAt)
	assert.Nil(t, q.Campaign)
	for _, v := range []string{`{"enabled":true}`, strings.Replace(string(data), "8500", "0", 1), strings.Replace(string(data), "[100,1000", "[100,100", 1), strings.Replace(string(data), "alipay", "stripe", 1)} {
		assert.Error(t, model.UpdateOption(operation_setting.TopUpCampaignOptionKey, v))
	}
}
