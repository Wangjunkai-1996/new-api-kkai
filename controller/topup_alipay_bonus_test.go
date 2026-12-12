package controller

import (
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestWalletTopUpBonusSettlesExistingDiscountOrder(t *testing.T) {
	db := setupAlipayTopUpBonus(t)
	previousRedis := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = previousRedis })
	const requestKey = "alipay-prior-discount"
	const quoteRequest = `{"payment_provider":"epay","payment_method":"alipay","amount":"100","promotion_capability":1}`
	quote := requireAlipayBonusQuote(t, alipayBonusRequest(t, 7, 0, "", http.MethodPost, quoteRequest, QuoteWalletTopUp))
	require.NotNil(t, quote.PayablePayment)
	require.Equal(t, "9800", quote.PayablePayment.AmountMinor)
	require.Equal(t, "50000000", quote.CreditedQuota)
	require.Nil(t, quote.Promotion)
	body, err := common.Marshal(gin.H{"quote_token": quote.QuoteToken, "expected_flow_revision": "0"})
	require.NoError(t, err)
	created := alipayBonusRequest(t, 7, 0, requestKey, http.MethodPost, string(body), CreateWalletTopUpOrder)
	require.Equal(t, http.StatusCreated, created.Code, created.Body.String())
	order, err := model.FindWalletTopUpByRequestKey(model.WalletTopUpScope{UserID: 7}, walletHash(requestKey))
	require.NoError(t, err)
	require.EqualValues(t, 9800, order.PaidMinor)

	require.NoError(t, db.Create(&model.Option{
		Key: operation_setting.AlipayTopUpBonusOptionKey, Value: `{"enabled":true,"tiers_bps":{"100":200}}`,
	}).Error)
	active := requireAlipayBonusQuote(t, alipayBonusRequest(t, 7, 0, "", http.MethodPost, quoteRequest, QuoteWalletTopUp))
	require.NotNil(t, active.PayablePayment)
	require.Equal(t, "10000", active.PayablePayment.AmountMinor)
	require.Equal(t, "51000000", active.CreditedQuota)

	previous := http.DefaultClient
	t.Cleanup(func() { http.DefaultClient = previous })
	http.DefaultClient = &http.Client{Transport: walletCallbackTransport(func(request *http.Request) (*http.Response, error) {
		assert.Equal(t, order.TradeNo, request.URL.Query().Get("out_trade_no"))
		reply, err := common.Marshal(gin.H{
			"code": 1, "status": 1, "pid": operation_setting.EpayId, "out_trade_no": order.TradeNo,
			"trade_no": "alipay-prior-discount-payment", "money": "98.00", "currency": "CNY",
			"endtime": time.Unix(order.CreateTime, 0).In(time.FixedZone("Asia/Shanghai", 8*60*60)).Format("2006-01-02 15:04:05"),
		})
		require.NoError(t, err)
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(string(reply))), Header: make(http.Header)}, nil
	})}
	result, err := service.ReconcileWalletTopUp(t.Context(), order.TradeNo)
	require.NoError(t, err)
	require.Equal(t, "credited", result)
	var buyer model.User
	require.NoError(t, db.First(&buyer, order.UserId).Error)
	assert.EqualValues(t, 50000000, buyer.Quota)
	stored, err := model.FindTopUpByTradeNo(order.TradeNo)
	require.NoError(t, err)
	projected := WalletTopUpOrderDTO(stored, false)
	require.NoError(t, walletAttachPaymentEvidence(&projected, stored))
	assert.Equal(t, "success", projected.DisplayStatus)
	assert.Equal(t, &dto.WalletMoney{AmountMinor: "9800", Currency: "CNY", Exponent: 2}, projected.ReceivedPayment)
	assert.Equal(t, &dto.WalletCreditDisplay{Amount: "100", Unit: "USD"}, projected.CreditDisplay)
	assert.Nil(t, projected.Promotion)
}

func setupAlipayTopUpBonus(t *testing.T) *gorm.DB {
	t.Helper()
	db := walletCallbackDB(t)
	enableWalletLegacyPayments(t)
	t.Setenv("WALLET_PAYMENT_SECRET", strings.Repeat("c", 32))
	t.Setenv("WALLET_PAYMENT_PREVIOUS_SECRETS", "")
	t.Setenv("WALLET_REFUND_NEW_ENABLED", "false")
	t.Setenv("WALLET_REFUND_TRACKING_ENABLED", "false")
	oldPrice, oldMinimum, oldQuota := operation_setting.Price, operation_setting.MinTopUp, common.QuotaPerUnit
	general := operation_setting.GetGeneralSetting()
	payment := operation_setting.GetPaymentSetting()
	oldDisplay, oldDiscount := general.QuotaDisplayType, payment.AmountDiscount
	oldAddress, oldCallback := system_setting.ServerAddress, operation_setting.CustomCallbackAddress
	oldRatios := common.TopupGroupRatio2JSONString()
	t.Cleanup(func() {
		operation_setting.Price, operation_setting.MinTopUp, common.QuotaPerUnit = oldPrice, oldMinimum, oldQuota
		general.QuotaDisplayType, payment.AmountDiscount = oldDisplay, oldDiscount
		system_setting.ServerAddress, operation_setting.CustomCallbackAddress = oldAddress, oldCallback
		assert.NoError(t, common.UpdateTopupGroupRatioByJSONString(oldRatios))
	})
	operation_setting.Price, operation_setting.MinTopUp, common.QuotaPerUnit = 1, 1, 500000
	general.QuotaDisplayType = operation_setting.QuotaDisplayTypeUSD
	payment.AmountDiscount = map[int]float64{100: .98, 101: .8}
	operation_setting.PayMethods = append(operation_setting.PayMethods, map[string]string{"name": "WeChat", "type": "wxpay"})
	system_setting.ServerAddress, operation_setting.CustomCallbackAddress = "https://wallet.example.test", ""
	require.NoError(t, common.UpdateTopupGroupRatioByJSONString(`{"default":1,"vip":1.5}`))
	for _, user := range []model.User{
		{Id: 7, Username: "bonus-main", AffCode: "bonus-main", Group: "default"},
		{Id: 8, Username: "bonus-vip", AffCode: "bonus-vip", Group: "vip"},
		{Id: 9, Username: "bonus-tenant", AffCode: "bonus-tenant", TenantID: 4, Group: "vip"},
	} {
		require.NoError(t, db.Create(&user).Error)
	}
	return db
}

func alipayBonusRequest(t *testing.T, user int, tenant int64, key string, method, body string, handler gin.HandlerFunc) *httptest.ResponseRecorder {
	t.Helper()
	response := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(response)
	c.Set("id", user)
	if tenant != 0 {
		common.SetContextKey(c, constant.ContextKeyTenantContext, model.TenantContext{TenantID: tenant, Hostname: "tenant.example.test"})
	}
	c.Request = httptest.NewRequest(method, "/api/user/topup", strings.NewReader(body))
	c.Request.Header.Set("Idempotency-Key", key)
	c.Request.Header.Set("Accept-Language", "zh-CN")
	handler(c)
	return response
}

func requireAlipayBonusQuote(t *testing.T, response *httptest.ResponseRecorder) dto.WalletQuote {
	t.Helper()
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var result struct {
		Data dto.WalletQuote
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.NotEmpty(t, result.Data.QuoteToken)
	return result.Data
}

func TestWalletTopUpBonusPricingAndIsolation(t *testing.T) {
	db := setupAlipayTopUpBonus(t)
	require.NoError(t, db.Create(&model.Option{
		Key:   operation_setting.AlipayTopUpBonusOptionKey,
		Value: `{"enabled":true,"tiers_bps":{"100":200,"200":400,"500":600,"800":800,"1000":1000,"750000":200}}`,
	}).Error)
	for _, tc := range []struct {
		name, method                      string
		amount, minor, base, bonus, total int
		user, bps                         int
		tenant                            int64
	}{
		{"100 gives 2", "alipay", 100, 10000, 100, 2, 102, 7, 200, 0},
		{"200 gives 8", "alipay", 200, 20000, 200, 8, 208, 7, 400, 0},
		{"500 gives 30", "alipay", 500, 50000, 500, 30, 530, 7, 600, 0},
		{"800 gives 64", "alipay", 800, 80000, 800, 64, 864, 7, 800, 0},
		{"1000 gives 100", "alipay", 1000, 100000, 1000, 100, 1100, 7, 1000, 0},
		{"10 uses regular price", "alipay", 10, 1000, 10, 0, 10, 7, 0, 0},
		{"50 uses regular price", "alipay", 50, 5000, 50, 0, 50, 7, 0, 0},
		{"unmatched ignores the old discount", "alipay", 101, 10100, 101, 0, 101, 7, 0, 0},
		{"group pricing", "alipay", 100, 15000, 100, 2, 102, 8, 200, 0},
		{"wechat keeps discount", "wxpay", 100, 9800, 0, 0, 100, 7, 0, 0},
		{"tenant bypasses activity", "alipay", 100, 10000, 0, 0, 100, 9, 0, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req, err := common.Marshal(gin.H{"payment_provider": "epay", "payment_method": tc.method, "amount": strconv.Itoa(tc.amount), "promotion_capability": 1})
			require.NoError(t, err)
			quote := requireAlipayBonusQuote(t, alipayBonusRequest(t, tc.user, tc.tenant, "", http.MethodPost, string(req), QuoteWalletTopUp))
			require.NotNil(t, quote.PayablePayment)
			assert.Equal(t, dto.WalletMoney{AmountMinor: strconv.Itoa(tc.minor), Currency: "CNY", Exponent: 2}, *quote.PayablePayment)
			assert.Equal(t, strconv.FormatInt(int64(tc.total)*500000, 10), quote.CreditedQuota)
			assert.Equal(t, dto.WalletCreditDisplay{Amount: strconv.Itoa(tc.total), Unit: "USD"}, quote.CreditDisplay)
			if tc.base == 0 {
				assert.Nil(t, quote.Promotion)
				return
			}
			require.NotNil(t, quote.Promotion)
			assert.Equal(t, tc.bps, quote.Promotion.BonusBPS)
			assert.Equal(t, strconv.FormatInt(int64(tc.base)*500000, 10), quote.Promotion.BaseQuota)
			assert.Equal(t, strconv.FormatInt(int64(tc.bonus)*500000, 10), quote.Promotion.BonusQuota)
			assert.Equal(t, dto.WalletCreditDisplay{Amount: strconv.Itoa(tc.base), Unit: "USD"}, quote.Promotion.BaseCreditDisplay)
			assert.Equal(t, dto.WalletCreditDisplay{Amount: strconv.Itoa(tc.bonus), Unit: "USD"}, quote.Promotion.BonusCreditDisplay)
			assert.Equal(t, "fixed", quote.PricingMode)
			require.NotNil(t, quote.RefundTerms)
			assert.Equal(t, "CNY", quote.RefundTerms.Currency)
		})
	}

	general := operation_setting.GetGeneralSetting()
	general.QuotaDisplayType = operation_setting.QuotaDisplayTypeTokens
	quote := requireAlipayBonusQuote(t, alipayBonusRequest(t, 7, 0, "", http.MethodPost, `{"payment_provider":"epay","payment_method":"alipay","amount":"750000","promotion_capability":1}`, QuoteWalletTopUp))
	assert.Equal(t, "150", quote.PayablePayment.AmountMinor)
	assert.Equal(t, "510000", quote.CreditedQuota)
	require.NotNil(t, quote.Promotion)
	assert.Equal(t, dto.WalletCreditDisplay{Amount: "500000", Unit: "TOKENS"}, quote.Promotion.BaseCreditDisplay)
	assert.Equal(t, dto.WalletCreditDisplay{Amount: "10000", Unit: "TOKENS"}, quote.Promotion.BonusCreditDisplay)
	require.NotNil(t, quote.RefundTerms)
	assert.Equal(t, "1", quote.RefundTerms.PriceNumerator)
	assert.Equal(t, "5000", quote.RefundTerms.PriceDenominator)

	general.QuotaDisplayType = operation_setting.QuotaDisplayTypeUSD
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", 7).Update("quota", math.MaxInt64-50000000).Error)
	capacity := alipayBonusRequest(t, 7, 0, "", http.MethodPost, `{"payment_provider":"epay","payment_method":"alipay","amount":"100","promotion_capability":1}`, QuoteWalletTopUp)
	assert.Equal(t, http.StatusConflict, capacity.Code)
	assert.Contains(t, capacity.Body.String(), "QUOTA_CAPACITY_EXCEEDED")

	require.NoError(t, db.Save(&model.Option{Key: operation_setting.AlipayTopUpBonusOptionKey, Value: `{"enabled":true,"tiers_bps":{"1":200,"80":10000}}`}).Error)
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", 7).Update("quota", 0).Error)
	common.QuotaPerUnit = 25
	rounded := requireAlipayBonusQuote(t, alipayBonusRequest(t, 7, 0, "", http.MethodPost, `{"payment_provider":"epay","payment_method":"alipay","amount":"1","promotion_capability":1}`, QuoteWalletTopUp))
	assert.Equal(t, "26", rounded.CreditedQuota)
	require.NotNil(t, rounded.Promotion)
	assert.Equal(t, "1", rounded.Promotion.BonusQuota)

	common.QuotaPerUnit = 100000000000000000
	overflow := alipayBonusRequest(t, 7, 0, "", http.MethodPost, `{"payment_provider":"epay","payment_method":"alipay","amount":"80","promotion_capability":1}`, QuoteWalletTopUp)
	assert.Equal(t, http.StatusBadRequest, overflow.Code)
	assert.Contains(t, overflow.Body.String(), "VALIDATION_FAILED")
}

func TestWalletTopUpBonusCatalogAndOptionsUseCommittedConfiguration(t *testing.T) {
	db := setupAlipayTopUpBonus(t)
	key := operation_setting.AlipayTopUpBonusOptionKey
	catalog := func(t *testing.T, tenant int64) string {
		response := alipayBonusRequest(t, 7, tenant, "", http.MethodGet, "", GetTopUpInfo)
		require.Equal(t, http.StatusOK, response.Code)
		return response.Body.String()
	}
	options := func(t *testing.T, expectedValue *string, invalid bool) {
		response := alipayBonusRequest(t, 7, 0, "", http.MethodGet, "", GetOptions)
		require.Equal(t, http.StatusOK, response.Code)
		var result struct {
			Supported bool `json:"alipay_topup_bonus_supported"`
			Invalid   bool `json:"alipay_topup_bonus_invalid"`
			Data      []model.Option
		}
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
		assert.True(t, result.Supported)
		assert.Equal(t, invalid, result.Invalid)
		var matching []model.Option
		for _, option := range result.Data {
			if option.Key == key {
				matching = append(matching, option)
			}
		}
		if expectedValue == nil {
			assert.Empty(t, matching)
		} else {
			assert.Equal(t, []model.Option{{Key: key, Value: *expectedValue}}, matching)
		}
	}
	disabled := operation_setting.DefaultAlipayTopUpBonus
	options(t, &disabled, false)
	assert.NotContains(t, catalog(t, 0), "alipay_topup_bonus")

	active := `{"enabled":true,"tiers_bps":{"100":200}}`
	require.NoError(t, db.Create(&model.Option{Key: key, Value: active}).Error)
	options(t, &active, false)
	var result struct {
		Data struct {
			AlipayTopUpBonus struct {
				Status        string         `json:"status"`
				TiersBPS      map[string]int `json:"tiers_bps"`
				TierSelection string         `json:"tier_selection"`
			} `json:"alipay_topup_bonus"`
		} `json:"data"`
	}
	require.NoError(t, common.UnmarshalJsonStr(catalog(t, 0), &result))
	assert.Equal(t, "active", result.Data.AlipayTopUpBonus.Status)
	assert.Equal(t, map[string]int{"100": 200}, result.Data.AlipayTopUpBonus.TiersBPS)
	assert.Equal(t, "threshold", result.Data.AlipayTopUpBonus.TierSelection)
	assert.NotContains(t, catalog(t, 4), "alipay_topup_bonus")

	invalid := `{"enabled":true,"tiers_bps":{"100":200,"100":400}}`
	require.NoError(t, db.Save(&model.Option{Key: key, Value: invalid}).Error)
	options(t, &invalid, true)
	assert.Contains(t, catalog(t, 0), `"alipay_topup_bonus":{"status":"unavailable"}`)
	broken := alipayBonusRequest(t, 7, 0, "", http.MethodPost, `{"payment_provider":"epay","payment_method":"alipay","amount":"100","promotion_capability":1}`, QuoteWalletTopUp)
	assert.Equal(t, http.StatusServiceUnavailable, broken.Code)
	assert.Contains(t, broken.Body.String(), "WALLET_STATE_UNAVAILABLE")
	wechat := alipayBonusRequest(t, 7, 0, "", http.MethodPost, `{"payment_provider":"epay","payment_method":"wxpay","amount":"100"}`, QuoteWalletTopUp)
	assert.Equal(t, "9800", requireAlipayBonusQuote(t, wechat).PayablePayment.AmountMinor)
	require.NoError(t, db.Migrator().DropTable(&model.Option{}))
	options(t, nil, false)
}

func TestWalletTopUpBonusThresholdQuotes(t *testing.T) {
	db := setupAlipayTopUpBonus(t)
	option := model.Option{
		Key:   operation_setting.AlipayTopUpBonusOptionKey,
		Value: `{"enabled":true,"tiers_bps":{"100":200,"200":400,"500":600,"800":800,"1000":1000}}`,
	}
	require.NoError(t, db.Create(&option).Error)
	requestQuote := func(method, amount, tierSelection string, tenant int64) *httptest.ResponseRecorder {
		body, err := common.Marshal(gin.H{
			"payment_provider": "epay", "payment_method": method, "amount": amount,
			"promotion_capability": 1, "tier_selection": tierSelection,
		})
		require.NoError(t, err)
		user := 7
		if tenant > 0 {
			user = 9
		}
		return alipayBonusRequest(t, user, tenant, "", http.MethodPost, string(body), QuoteWalletTopUp)
	}
	for _, tc := range []struct {
		amount, bonus, credit, totalQuota, paidMinor string
		bps                                          int
	}{
		{"99", "0", "99", "49500000", "9900", 0},
		{"100", "2", "102", "51000000", "10000", 200},
		{"199", "3.98", "202.98", "101490000", "19900", 200},
		{"200", "8", "208", "104000000", "20000", 400},
		{"900", "72", "972", "486000000", "90000", 800},
		{"2000", "200", "2200", "1100000000", "200000", 1000},
	} {
		t.Run(tc.amount, func(t *testing.T) {
			quote := requireAlipayBonusQuote(t, requestQuote("alipay", tc.amount, "threshold", 0))
			assert.Equal(t, &dto.WalletMoney{AmountMinor: tc.paidMinor, Currency: "CNY", Exponent: 2}, quote.PayablePayment)
			assert.Equal(t, tc.totalQuota, quote.CreditedQuota)
			assert.Equal(t, dto.WalletCreditDisplay{Amount: tc.credit, Unit: "USD"}, quote.CreditDisplay)
			require.NotNil(t, quote.Promotion)
			assert.Equal(t, tc.bps, quote.Promotion.BonusBPS)
			assert.Equal(t, dto.WalletCreditDisplay{Amount: tc.amount, Unit: "USD"}, quote.Promotion.BaseCreditDisplay)
			assert.Equal(t, dto.WalletCreditDisplay{Amount: tc.bonus, Unit: "USD"}, quote.Promotion.BonusCreditDisplay)
			require.NotNil(t, quote.RefundTerms)
			assert.Equal(t, "1", quote.RefundTerms.PriceNumerator)
			assert.Equal(t, "5000", quote.RefundTerms.PriceDenominator)
		})
	}
	exact := requireAlipayBonusQuote(t, requestQuote("alipay", "900", "", 0))
	require.NotNil(t, exact.Promotion)
	assert.Zero(t, exact.Promotion.BonusBPS)
	assert.Equal(t, "900", exact.CreditDisplay.Amount)
	badRule := requestQuote("alipay", "900", "other", 0)
	assert.Equal(t, http.StatusBadRequest, badRule.Code)
	assert.Contains(t, badRule.Body.String(), "VALIDATION_FAILED")
	wechat := requireAlipayBonusQuote(t, requestQuote("wxpay", "100", "threshold", 0))
	assert.Nil(t, wechat.Promotion)
	assert.Equal(t, "9800", wechat.PayablePayment.AmountMinor)
	tenant := requireAlipayBonusQuote(t, requestQuote("alipay", "100", "threshold", 4))
	assert.Nil(t, tenant.Promotion)
	assert.Equal(t, "100", tenant.CreditDisplay.Amount)

	option.Value = `{"enabled":true,"tiers_bps":{"800":1000,"1000":800}}`
	require.NoError(t, db.Save(&option).Error)
	nonmonotonic := requireAlipayBonusQuote(t, requestQuote("alipay", "2000", "threshold", 0))
	require.NotNil(t, nonmonotonic.Promotion)
	assert.Equal(t, 800, nonmonotonic.Promotion.BonusBPS)
	assert.Equal(t, "160", nonmonotonic.Promotion.BonusCreditDisplay.Amount)
	assert.Equal(t, "2160", nonmonotonic.CreditDisplay.Amount)

	operation_setting.GetGeneralSetting().QuotaDisplayType = operation_setting.QuotaDisplayTypeTokens
	option.Value = `{"enabled":true,"tiers_bps":{"700000":600}}`
	require.NoError(t, db.Save(&option).Error)
	tokens := requireAlipayBonusQuote(t, requestQuote("alipay", "750000", "threshold", 0))
	assert.Equal(t, "150", tokens.PayablePayment.AmountMinor)
	assert.Equal(t, dto.WalletCreditDisplay{Amount: "530000", Unit: "TOKENS"}, tokens.CreditDisplay)
	require.NotNil(t, tokens.Promotion)
	assert.Equal(t, dto.WalletCreditDisplay{Amount: "500000", Unit: "TOKENS"}, tokens.Promotion.BaseCreditDisplay)
	assert.Equal(t, dto.WalletCreditDisplay{Amount: "30000", Unit: "TOKENS"}, tokens.Promotion.BonusCreditDisplay)
}

func TestWalletTopUpBonusRetainsConfirmedOrderAcrossActivityChanges(t *testing.T) {
	db := setupAlipayTopUpBonus(t)
	require.NoError(t, i18n.Init())
	const requestKey = "alipay-topup-bonus-test"
	const legacyQuote = `{"payment_provider":"epay","payment_method":"alipay","amount":"10"}`
	const supportedQuote = `{"payment_provider":"epay","payment_method":"alipay","amount":"100","promotion_capability":1}`
	requestQuote := func(body string) *httptest.ResponseRecorder {
		return alipayBonusRequest(t, 7, 0, "", http.MethodPost, body, QuoteWalletTopUp)
	}
	create := func(user int, key, token string) *httptest.ResponseRecorder {
		body, err := common.Marshal(gin.H{"quote_token": token, "expected_flow_revision": "0"})
		require.NoError(t, err)
		return alipayBonusRequest(t, user, 0, key, http.MethodPost, string(body), CreateWalletTopUpOrder)
	}
	setOption := func(value string) {
		require.NoError(t, db.Save(&model.Option{Key: operation_setting.AlipayTopUpBonusOptionKey, Value: value}).Error)
	}
	original := requireAlipayBonusQuote(t, requestQuote(legacyQuote))
	assert.Nil(t, original.Promotion)

	setOption(`{"enabled":true,"tiers_bps":{"100":200}}`)
	stale := create(7, requestKey, original.QuoteToken)
	assert.Equal(t, http.StatusConflict, stale.Code)
	assert.Contains(t, stale.Body.String(), "QUOTE_STALE", "promotion mode changed while payable and quota stayed equal")
	legacy := requestQuote(legacyQuote)
	assert.Equal(t, http.StatusConflict, legacy.Code)
	assert.Contains(t, legacy.Body.String(), "CLIENT_UPGRADE_REQUIRED")
	const legacyPurchase = `{"amount":100,"payment_method":"alipay"}`
	legacy = alipayBonusRequest(t, 7, 0, requestKey, http.MethodPost, legacyPurchase, RequestEpay)
	assert.Equal(t, http.StatusConflict, legacy.Code)
	assert.Contains(t, legacy.Body.String(), "CLIENT_UPGRADE_REQUIRED")
	assert.Contains(t, legacy.Body.String(), "请刷新页面，使用最新版钱包继续充值。")

	twoPercent := requireAlipayBonusQuote(t, requestQuote(supportedQuote))
	setOption(`{"enabled":true,"tiers_bps":{"100":400}}`)
	stale = create(7, requestKey, twoPercent.QuoteToken)
	assert.Equal(t, http.StatusConflict, stale.Code)
	assert.Contains(t, stale.Body.String(), "QUOTE_STALE")
	fourPercent := requireAlipayBonusQuote(t, requestQuote(supportedQuote))
	assert.Equal(t, http.StatusBadRequest, create(8, requestKey, fourPercent.QuoteToken).Code)
	assert.Equal(t, http.StatusBadRequest, create(7, requestKey, fourPercent.QuoteToken+"x").Code)
	createBody, err := common.Marshal(gin.H{"quote_token": fourPercent.QuoteToken, "expected_flow_revision": "0"})
	require.NoError(t, err)
	crossTenant := alipayBonusRequest(t, 7, 4, requestKey, http.MethodPost, string(createBody), CreateWalletTopUpOrder)
	assert.Equal(t, http.StatusBadRequest, crossTenant.Code)
	created := create(7, requestKey, fourPercent.QuoteToken)
	require.Equal(t, http.StatusCreated, created.Code, created.Body.String())
	order, err := model.FindWalletTopUpByRequestKey(model.WalletTopUpScope{UserID: 7}, walletHash(requestKey))
	require.NoError(t, err)
	assert.EqualValues(t, 10000, order.PaidMinor)
	assert.EqualValues(t, 52000000, order.CreditedQuota)
	assert.Equal(t, fourPercent.Promotion, WalletTopUpOrderDTO(order, true).Promotion)
	corrupt := *order
	corrupt.PricingSnapshot = `{"promotion":{"mode":"bonus","base_quota":"12","bonus_quota":"34"}}`
	assert.Nil(t, WalletTopUpOrderDTO(&corrupt, true).Promotion)

	setOption(operation_setting.DefaultAlipayTopUpBonus)
	stale = create(7, "different-new-order-key", fourPercent.QuoteToken)
	assert.Equal(t, http.StatusConflict, stale.Code)
	assert.Contains(t, stale.Body.String(), "QUOTE_STALE")
	closed := requireAlipayBonusQuote(t, requestQuote(supportedQuote))
	assert.Equal(t, "9800", closed.PayablePayment.AmountMinor)
	assert.Nil(t, closed.Promotion)
	var expired walletQuoteClaims
	require.NoError(t, service.VerifyWalletQuote(fourPercent.QuoteToken, &expired))
	expired.ExpiresAt = 1
	token, err := service.SignWalletQuote(expired)
	require.NoError(t, err)
	replay := create(7, requestKey, token)
	require.Equal(t, http.StatusOK, replay.Code, replay.Body.String())
	assert.Contains(t, replay.Body.String(), order.TradeNo)
	replay = alipayBonusRequest(t, 7, 0, requestKey, http.MethodPost, legacyPurchase, RequestEpay)
	require.Equal(t, http.StatusOK, replay.Code, replay.Body.String())
	assert.Contains(t, replay.Body.String(), order.TradeNo)
}
