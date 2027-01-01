package controller

import (
	"gorm.io/gorm"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Calcium-Ion/go-epay/epay"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupWalletPromotionAccounting(t *testing.T) (*gorm.DB, model.User, model.Option) {
	t.Helper()
	db := walletCallbackDB(t)
	enableWalletLegacyPayments(t)
	t.Setenv("WALLET_PAYMENT_SECRET", strings.Repeat("e", 32))
	t.Setenv("WALLET_PAYMENT_PREVIOUS_SECRETS", "")
	t.Setenv("TOPUP_REBATE_ACTIVE_FROM_ID", "1")
	t.Setenv("WALLET_REFUND_TRACKING_ENABLED", "true")
	oldRedis, oldBatch := common.RedisEnabled, common.BatchUpdateEnabled
	oldAddress, oldCallback := system_setting.ServerAddress, operation_setting.CustomCallbackAddress
	oldMinimum, oldPrice, oldUnit := operation_setting.MinTopUp, operation_setting.Price, common.QuotaPerUnit
	oldDisplay, oldDiscount := operation_setting.GetGeneralSetting().QuotaDisplayType, operation_setting.GetPaymentSetting().AmountDiscount
	oldGroupRatio := common.TopupGroupRatio2JSONString()
	t.Cleanup(func() {
		common.RedisEnabled, common.BatchUpdateEnabled = oldRedis, oldBatch
		system_setting.ServerAddress, operation_setting.CustomCallbackAddress = oldAddress, oldCallback
		operation_setting.MinTopUp, operation_setting.Price, common.QuotaPerUnit = oldMinimum, oldPrice, oldUnit
		operation_setting.GetGeneralSetting().QuotaDisplayType, operation_setting.GetPaymentSetting().AmountDiscount = oldDisplay, oldDiscount
		require.NoError(t, common.UpdateTopupGroupRatioByJSONString(oldGroupRatio))
	})
	common.RedisEnabled, common.BatchUpdateEnabled = false, false
	system_setting.ServerAddress, operation_setting.CustomCallbackAddress = "https://wallet.example.test", ""
	operation_setting.MinTopUp, operation_setting.Price, common.QuotaPerUnit = 1, 1, 500000
	operation_setting.GetGeneralSetting().QuotaDisplayType = operation_setting.QuotaDisplayTypeUSD
	operation_setting.GetPaymentSetting().AmountDiscount = map[int]float64{900: 0.98}
	require.NoError(t, common.UpdateTopupGroupRatioByJSONString(`{"default":1}`))
	require.NoError(t, db.AutoMigrate(&model.SystemTask{}, &model.Task{}, &model.Midjourney{}, &model.SubscriptionOrder{}))
	require.NoError(t, db.AutoMigrate(model.WalletRefundSchemaModels()...))
	require.NoError(t, model.InstallWalletRefundTrigger(db))
	bonusOption := model.Option{Key: operation_setting.AlipayTopUpBonusOptionKey, Value: `{"enabled":true,"tiers_bps":{"800":800,"1000":1000}}`}
	require.NoError(t, db.Create(&bonusOption).Error)
	require.NoError(t, db.Create(&model.Option{Key: model.WalletRefundEnrollmentOption, Value: "true"}).Error)
	user := model.User{Id: 7, Username: "bonus-accounting", AffCode: "bonus-accounting", Group: "default", Role: common.RoleCommonUser}
	require.NoError(t, db.Create(&user).Error)

	return db, user, bonusOption
}

func TestWalletTopUpBonusAlipayAccounting(t *testing.T) {
	db, user, bonusOption := setupWalletPromotionAccounting(t)
	quoteResponse := invokeWalletCompatibility(t, QuoteWalletTopUp, `{"payment_provider":"epay","payment_method":"alipay","amount":"900","promotion_capability":1,"tier_selection":"threshold"}`)
	require.Equal(t, http.StatusOK, quoteResponse.Code, quoteResponse.Body.String())
	var quote struct {
		Data dto.WalletQuote `json:"data"`
	}
	require.NoError(t, common.Unmarshal(quoteResponse.Body.Bytes(), &quote))
	require.NotEmpty(t, quote.Data.QuoteToken)
	cash := dto.WalletMoney{AmountMinor: "90000", Currency: "CNY", Exponent: 2}
	assert.Equal(t, &cash, quote.Data.ExpectedPayment)
	assert.Equal(t, dto.WalletCreditDisplay{Amount: "972", Unit: "USD"}, quote.Data.CreditDisplay)
	require.NotNil(t, quote.Data.Promotion)
	assert.Equal(t, "36000000", quote.Data.Promotion.BonusQuota)

	createOrder := func(token string) *httptest.ResponseRecorder {
		payload, err := common.Marshal(map[string]string{"quote_token": token, "expected_flow_revision": "0"})
		require.NoError(t, err)
		return invokeWalletCompatibility(t, func(c *gin.Context) {
			c.Request.Header.Set("Idempotency-Key", "bonus-accounting-order")
			CreateWalletTopUpOrder(c)
		}, string(payload))
	}
	// A pre-threshold create handler ignores the optional rule in signed claims.
	// Re-sign that view to exercise exact repricing with the same signed amounts.
	var legacyClaims walletQuoteClaims
	require.NoError(t, service.VerifyWalletQuote(quote.Data.QuoteToken, &legacyClaims))
	legacyClaims.TierSelection = ""
	legacyView, err := service.SignWalletQuote(legacyClaims)
	require.NoError(t, err)
	stale := createOrder(legacyView)
	assert.Equal(t, http.StatusConflict, stale.Code)
	assert.Contains(t, stale.Body.String(), "QUOTE_STALE")

	created := createOrder(quote.Data.QuoteToken)
	require.Equal(t, http.StatusCreated, created.Code, created.Body.String())
	var order model.TopUp
	require.NoError(t, db.Where("user_id = ?", user.Id).Take(&order).Error)
	var gateway service.WalletGatewaySnapshot
	require.NoError(t, service.OpenWalletPayment(order.CheckoutPayload, service.WalletPaymentScope(&order), &gateway))
	require.NotNil(t, gateway.Checkout)
	assert.Equal(t, "900.00", gateway.Checkout.Fields["money"])
	assert.Equal(t, order.TradeNo, gateway.Checkout.Fields["out_trade_no"])

	bonusOption.Value = `{"enabled":false,"tiers_bps":{"800":800,"1000":1000}}`
	require.NoError(t, db.Save(&bonusOption).Error)
	replay := createOrder(legacyView)
	require.Equal(t, http.StatusOK, replay.Code, replay.Body.String())
	var replayResult struct {
		Data struct {
			Order dto.WalletOrder `json:"order"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(replay.Body.Bytes(), &replayResult))
	assert.Equal(t, order.TradeNo, replayResult.Data.Order.TradeNo)
	assert.Equal(t, &cash, replayResult.Data.Order.PayablePayment)
	assert.Equal(t, &quote.Data.CreditDisplay, replayResult.Data.Order.CreditDisplay)
	assert.Equal(t, quote.Data.Promotion, replayResult.Data.Order.Promotion)

	checkWalletPromotionSettlement(t, db, user, order, gateway, cash, 486_000_000, 10_000_000, "88000", "2640", "85360")
}

func TestWalletCampaignAccounting(t *testing.T) {
	db, user, _ := setupWalletPromotionAccounting(t)
	cfg := saveWalletCampaign(t, db)
	q := requireAlipayBonusQuote(t, alipayBonusRequest(t, 7, 0, "", http.MethodPost, campaignRequest(t, cfg, "8500", "alipay"), QuoteWalletTopUp))
	require.NotNil(t, q.Campaign)
	body, err := common.Marshal(gin.H{"quote_token": q.QuoteToken, "expected_flow_revision": "0"})
	require.NoError(t, err)
	create := func() *httptest.ResponseRecorder {
		return alipayBonusRequest(t, 7, 0, "campaign-accounting-order", http.MethodPost, string(body), CreateWalletTopUpOrder)
	}
	created := create()
	require.Equal(t, 201, created.Code, created.Body.String())
	var order model.TopUp
	require.NoError(t, db.Where("user_id = ?", user.Id).Take(&order).Error)
	var gateway service.WalletGatewaySnapshot
	require.NoError(t, service.OpenWalletPayment(order.CheckoutPayload, service.WalletPaymentScope(&order), &gateway))
	require.NotNil(t, gateway.Checkout)
	assert.Equal(t, "85.00", gateway.Checkout.Fields["money"])
	require.NoError(t, db.Save(&model.Option{Key: operation_setting.TopUpCampaignOptionKey, Value: operation_setting.DefaultTopUpCampaign}).Error)
	replay := create()
	require.Equal(t, 200, replay.Code, replay.Body.String())
	assert.Contains(t, replay.Body.String(), q.Campaign.Version)
	assert.Equal(t, q.Campaign, WalletTopUpOrderDTO(&order, false).Campaign)
	checkWalletPromotionSettlement(t, db, user, order, gateway, dto.WalletMoney{AmountMinor: "8500", Currency: "CNY", Exponent: 2}, 50_000_000, 10_000_000, "6500", "195", "6305")
}

func TestWalletCampaignFractionalSettlement(t *testing.T) {
	db, user, _ := setupWalletPromotionAccounting(t)
	require.NoError(t, common.UpdateTopupGroupRatioByJSONString(`{"default":1,"vip":1.5}`))
	require.NoError(t, db.Model(&user).Update("group", "vip").Error)
	cfg := saveWalletCampaign(t, db)
	quote := requireAlipayBonusQuote(t, alipayBonusRequest(t, 7, 0, "", http.MethodPost, campaignRequest(t, cfg, "100", "alipay"), QuoteWalletTopUp))
	require.Equal(t, "0.784312", quote.CreditDisplay.Amount)
	payload, err := common.Marshal(gin.H{"quote_token": quote.QuoteToken, "expected_flow_revision": "0"})
	require.NoError(t, err)
	reply := alipayBonusRequest(t, 7, 0, "campaign-sub-unit-order", http.MethodPost, string(payload), CreateWalletTopUpOrder)
	require.Equal(t, 201, reply.Code, reply.Body.String())
	var order model.TopUp
	require.NoError(t, db.Where("user_id = ?", user.Id).Take(&order).Error)
	assert.Zero(t, order.Amount)
	assert.Equal(t, &quote.CreditDisplay, WalletTopUpOrderDTO(&order, false).CreditDisplay)
	var gateway service.WalletGatewaySnapshot
	require.NoError(t, service.OpenWalletPayment(order.CheckoutPayload, service.WalletPaymentScope(&order), &gateway))
	require.NotNil(t, gateway.Checkout)
	assert.Equal(t, "1.00", gateway.Checkout.Fields["money"])
	checkWalletPromotionSettlement(t, db, user, order, gateway, dto.WalletMoney{AmountMinor: "100", Currency: "CNY", Exponent: 2}, 392156, 100000, "70", "2", "68")
}

func checkWalletPromotionSettlement(t *testing.T, db *gorm.DB, user model.User, order model.TopUp, gateway service.WalletGatewaySnapshot, cash dto.WalletMoney, quota, consumed int64, gross, fee, refundAmount string) {
	t.Helper()
	minor, err := strconv.ParseInt(cash.AmountMinor, 10, 64)
	require.NoError(t, err)
	payment := gateway.Checkout.Fields["money"]
	const providerTrade = "alipay-bonus-payment"
	form := url.Values{}
	for key, value := range epay.GenerateParams(map[string]string{
		"pid": gateway.MerchantID, "type": "alipay", "money": payment, "name": "Wallet recharge",
		"out_trade_no": order.TradeNo, "trade_no": providerTrade, "trade_status": epay.StatusTradeSuccess,
	}, gateway.APIKey) {
		form.Set(key, value)
	}
	notify := func() {
		response := invokeWalletCompatibility(t, func(c *gin.Context) {
			c.Request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			EpayNotify(c)
		}, form.Encode())
		require.Equal(t, "success", response.Body.String())
	}
	notify()
	var receipt model.WalletPaymentReceipt
	require.NoError(t, db.Where("top_up_id = ?", order.Id).Take(&receipt).Error)
	assert.Equal(t, "PAYMENT_PROOF_INCOMPLETE", receipt.ExceptionReason)
	require.NoError(t, db.First(&user, user.Id).Error)
	assert.Zero(t, user.Quota)

	oldClient := http.DefaultClient
	t.Cleanup(func() { http.DefaultClient = oldClient })
	http.DefaultClient = &http.Client{Transport: walletCallbackTransport(func(request *http.Request) (*http.Response, error) {
		assert.Equal(t, gateway.MerchantID, request.URL.Query().Get("pid"))
		assert.Equal(t, order.TradeNo, request.URL.Query().Get("out_trade_no"))
		body, err := common.Marshal(map[string]any{
			"code": 1, "status": 1, "pid": gateway.MerchantID, "out_trade_no": order.TradeNo,
			"trade_no": providerTrade, "money": payment, "currency": "CNY",
			"endtime": time.Unix(order.CreateTime, 0).In(time.FixedZone("Asia/Shanghai", 8*60*60)).Format("2006-01-02 15:04:05"),
		})
		require.NoError(t, err)
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(string(body))), Header: make(http.Header)}, nil
	})}
	status, err := service.ReconcileWalletTopUp(t.Context(), order.TradeNo)
	require.NoError(t, err)
	assert.Equal(t, "credited", status)
	notify()
	status, err = service.ReconcileWalletTopUp(t.Context(), order.TradeNo)
	require.NoError(t, err)
	assert.Equal(t, "credited", status)
	require.NoError(t, db.First(&user, user.Id).Error)
	assert.EqualValues(t, quota, user.Quota)
	var receipts []model.WalletPaymentReceipt
	require.NoError(t, db.Where("top_up_id = ?", order.Id).Find(&receipts).Error)
	require.Len(t, receipts, 1)
	assert.Equal(t, receipt.ID, receipts[0].ID)
	assert.Equal(t, "credited", receipts[0].ProcessingStatus)
	assert.EqualValues(t, minor, receipts[0].AmountMinor)

	var invoices []model.InvoicePaymentReceipt
	require.NoError(t, db.Where("top_up_id = ?", order.Id).Find(&invoices).Error)
	require.Len(t, invoices, 1)
	assert.Equal(t, "verified", invoices[0].Status)
	assert.Equal(t, "CNY", invoices[0].Currency)
	assert.EqualValues(t, minor, invoices[0].AmountMinor)
	invoiceService := service.InvoiceService{DB: db}
	invoiceQuote, err := invoiceService.Quote(t.Context(), service.InvoiceScope{UserID: user.Id}, service.InvoiceQuoteInput{
		Items: []service.InvoiceOrderRef{{SourceType: "topup", OrderID: order.TradeNo}},
	})
	require.NoError(t, err)
	require.Len(t, invoiceQuote.Items, 1)
	candidate := invoiceQuote.Items[0]
	require.NotNil(t, candidate.AmountMinor)
	assert.Equal(t, cash.AmountMinor, *candidate.AmountMinor)
	assert.Equal(t, cash.Currency, candidate.Currency)
	funding, err := model.GetWalletFundingSummary(t.Context(), model.WalletTopUpScope{UserID: user.Id})
	require.NoError(t, err)
	assert.Equal(t, []dto.WalletMoney{cash}, funding.CashPayments)
	assert.EqualValues(t, 1, funding.ConfirmedPaymentCount)
	var events []model.KKAIOutboxEvent
	require.NoError(t, db.Where("topic = ?", model.KKAIOutboxTopicTopUpCompleted).Find(&events).Error)
	require.Len(t, events, 1)
	var rebate model.TopUpCompletedEvent
	require.NoError(t, common.UnmarshalJsonStr(events[0].Payload, &rebate))
	assert.EqualValues(t, order.Id, rebate.SourceOrderID)
	assert.EqualValues(t, quota, rebate.CreditedQuota)

	refundInvitations := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input service.WalletRefundInvitationRequest
		if common.DecodeJson(r.Body, &input) != nil || input.TopUpID != order.Id || input.UserID != user.Id {
			http.Error(w, "unexpected refund source", http.StatusBadRequest)
			return
		}
		body, err := common.Marshal(service.WalletRefundInvitationResult{
			UserID: input.UserID, TopUpID: input.TopUpID, RewardVersion: "v1", Kind: "none", State: "preview",
		})
		if err != nil {
			http.Error(w, "marshal refund result", http.StatusInternalServerError)
			return
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(refundInvitations.Close)
	t.Setenv("WALLET_REFUND_INVITATIONS_URL", refundInvitations.URL)
	t.Setenv("WALLET_REFUND_INVITATIONS_SECRET_FILE", "")
	t.Setenv("WALLET_REFUND_INVITATIONS_SECRET", strings.Repeat("i", 32))
	for _, decision := range []string{"reserve", "settle"} {
		applied, usageErr := model.SetWalletRefundUsage(user.Id, "bonus-wallet-refund-usage", consumed, decision)
		require.NoError(t, usageErr)
		require.True(t, applied)
	}
	refund, err := service.WalletAdminRefundQuote(t.Context(), service.RefundScope{UserID: user.Id, ActorID: 1, Role: common.RoleRootUser})
	require.NoError(t, err)
	require.True(t, refund.Confirmable, "%v", refund.Blockers)
	require.Len(t, refund.Items, 1)
	item := refund.Items[0]
	assert.Equal(t, order.Id, item.TopUpID)
	assert.EqualValues(t, quota-consumed, refund.ClearQuota)
	assert.EqualValues(t, consumed, item.ConsumedQuota)
	require.NotNil(t, item.GrossRefund)
	require.NotNil(t, item.Fee)
	require.NotNil(t, item.Refund)
	assert.Equal(t, gross, item.GrossRefund.AmountMinor)
	assert.Equal(t, fee, item.Fee.AmountMinor)
	assert.Equal(t, refundAmount, item.Refund.AmountMinor)
}
