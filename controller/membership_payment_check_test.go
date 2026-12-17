package controller

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Calcium-Ion/go-epay/epay"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMembershipPaymentCheckRejectsForeignOrMissingIdentity(t *testing.T) {
	for _, userID := range []int{8, 0} {
		t.Run(fmt.Sprintf("user_%d", userID), func(t *testing.T) {
			db, order := membershipEpayFixture(t)
			before, err := model.GetMembershipPaymentCheck(context.Background(), order.ID)
			require.NoError(t, err)
			router := gin.New()
			router.POST("/orders/:trade_no/check", func(c *gin.Context) { c.Set("id", userID) }, CheckMembershipPayment)
			response := httptest.NewRecorder()
			router.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/orders/"+order.TradeNo+"/check", strings.NewReader(`{"user_id":7,"paid":true,"amount":9900}`)))
			want := http.StatusNotFound
			if userID == 0 {
				want = http.StatusBadRequest
			}
			assert.Equal(t, want, response.Code)
			assert.NotContains(t, response.Body.String(), order.TradeNo)
			after, err := model.GetMembershipPaymentCheck(context.Background(), order.ID)
			require.NoError(t, err)
			assert.Equal(t, before, after)
			var count int64
			require.NoError(t, db.Model(&model.MembershipPaymentEvidence{}).Count(&count).Error)
			assert.Zero(t, count)
		})
	}
}

func TestMembershipPaymentCheckOnlySchedulesOriginalOrder(t *testing.T) {
	db, order := membershipEpayFixture(t)
	router := gin.New()
	router.POST("/orders/:trade_no/check", func(c *gin.Context) { c.Set("id", order.UserID) }, CheckMembershipPayment)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/orders/"+order.TradeNo+"/check", strings.NewReader(`{"user_id":8,"paid":true,"receipt_id":"stolen"}`)))
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var body struct {
		Data membershipOrderView `json:"data"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &body))
	assert.Equal(t, order.TradeNo, body.Data.TradeNo)
	assert.Equal(t, "checking", body.Data.PaymentState)
	assert.Zero(t, body.Data.PaidAt)
	for _, secret := range []string{"test-secret", "EncryptedSnapshot", "encrypted_snapshot", "merchant", "stolen"} {
		assert.NotContains(t, response.Body.String(), secret)
	}
	check, err := model.GetMembershipPaymentCheck(context.Background(), order.ID)
	require.NoError(t, err)
	assert.Equal(t, "self", check.LastSource)
	assert.Equal(t, order.UserID, check.UserID)
	for _, record := range []any{&model.MembershipPaymentEvidence{}, &model.MembershipPaymentReceipt{}, &model.MembershipAccount{}} {
		var count int64
		require.NoError(t, db.Model(record).Count(&count).Error)
		assert.Zero(t, count)
	}
}

func TestMembershipPaymentCheckCannotClaimSchedulingWhenWorkerDisabled(t *testing.T) {
	_, order := membershipEpayFixture(t)
	t.Setenv("KKAI_MEMBERSHIP_PAYMENT_RECONCILE_ENABLED", "false")
	router := gin.New()
	router.POST("/orders/:trade_no/check", func(c *gin.Context) { c.Set("id", order.UserID) }, CheckMembershipPayment)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/orders/"+order.TradeNo+"/check", nil))
	assert.Equal(t, http.StatusServiceUnavailable, response.Code)
	check, err := model.GetMembershipPaymentCheck(context.Background(), order.ID)
	require.NoError(t, err)
	assert.Equal(t, "checkout", check.LastSource)
}

func TestMembershipPaymentCheckDoesNotClaimSchedulingForCompleteOrder(t *testing.T) {
	db, order := membershipEpayFixture(t)
	require.NoError(t, db.Model(order).Update("status", model.MembershipOrderSuccess).Error)
	router := gin.New()
	router.POST("/orders/:trade_no/check", func(c *gin.Context) { c.Set("id", order.UserID) }, CheckMembershipPayment)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/orders/"+order.TradeNo+"/check", nil))
	assert.Equal(t, http.StatusConflict, response.Code)
	check, err := model.GetMembershipPaymentCheck(context.Background(), order.ID)
	require.NoError(t, err)
	assert.Equal(t, "checkout", check.LastSource)
}

func TestMembershipPaymentProgressCancellationAfterCheckTimeout(t *testing.T) {
	db, order := membershipEpayFixture(t)
	now := common.GetTimestamp()
	require.NoError(t, db.Model(order).Updates(map[string]any{
		"checkout_state": "ready", "created_at": now - 3600, "expires_at": now - 60,
	}).Error)
	require.NoError(t, db.Model(&model.MembershipPaymentCheck{}).Where("order_id = ?", order.ID).Updates(map[string]any{
		"last_source": "self", "last_error": "PAYMENT_QUERY_TRANSPORT_UNAVAILABLE", "claim_token": "private-claim", "claim_until": now + 60,
	}).Error)
	router := gin.New()
	router.GET("/orders", func(c *gin.Context) { c.Set("id", order.UserID) }, GetMembershipOrders)
	assertCancellation := func(allowed bool) {
		t.Helper()
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/orders", nil))
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		assert.NotContains(t, response.Body.String(), "private-claim")
		var body struct {
			Data []membershipOrderView `json:"data"`
		}
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &body))
		require.Len(t, body.Data, 1)
		view := body.Data[0]
		assert.Equal(t, now-60, view.ExpiresAt)
		assert.Equal(t, "checking", view.PaymentState)
		require.NotNil(t, view.CanCancel)
		assert.Equal(t, allowed, *view.CanCancel)
	}
	assertCancellation(false)
	require.NoError(t, db.Model(&model.MembershipPaymentCheck{}).Where("order_id = ?", order.ID).Update("claim_until", now-1).Error)
	assertCancellation(true)
	require.NoError(t, db.Create(&model.MembershipPaymentEvidence{OrderID: order.ID, ReceiptKey: "prior-review", Status: model.MembershipPaymentReview}).Error)
	assertCancellation(false)
}

func TestMembershipPaymentProgressDistinguishesReviewFromVerifiedMoney(t *testing.T) {
	db, order := membershipEpayFixture(t)
	router := gin.New()
	router.GET("/orders/:trade_no", func(c *gin.Context) { c.Set("id", order.UserID) }, GetMembershipOrder)
	router.POST("/orders/:trade_no/pay", func(c *gin.Context) { c.Set("id", order.UserID) }, ResumeMembershipPayment)
	require.NoError(t, db.Model(&model.MembershipPaymentCheck{}).Where("order_id = ?", order.ID).Updates(map[string]any{"status": model.MembershipPaymentReview, "last_error": "PAYMENT_SNAPSHOT_INVALID"}).Error)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/orders/"+order.TradeNo, nil))
	require.Equal(t, http.StatusOK, response.Code)
	var body struct {
		Data membershipOrderView `json:"data"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &body))
	assert.Equal(t, "review", body.Data.PaymentState)
	assert.Equal(t, model.MembershipOrderPending, body.Data.Status)
	assert.Zero(t, body.Data.PaidAt)
	assert.False(t, body.Data.CanCheckPayment)

	now := common.GetTimestamp()
	require.NoError(t, db.Model(&model.MembershipPaymentCheck{}).Where("order_id = ?", order.ID).Updates(map[string]any{"status": model.MembershipPaymentPending, "next_check_at": now, "last_error": ""}).Error)
	claim, err := model.ClaimMembershipPaymentCheck(context.Background(), order.ID, now)
	require.NoError(t, err)
	_, err = model.PersistVerifiedMembershipPayment(context.Background(), model.MembershipVerifiedPaymentInput{OrderID: order.ID, ClaimToken: claim.ClaimToken, MerchantID: "merchant", ReceiptID: "paid-original", AmountMinor: order.AmountMinor, Currency: order.Currency, ProviderPaidAt: now})
	require.NoError(t, err)
	response = httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/orders/"+order.TradeNo, nil))
	require.Equal(t, http.StatusOK, response.Code)
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &body))
	assert.Equal(t, "processing", body.Data.PaymentState)
	assert.False(t, body.Data.CanCheckPayment)
	require.NoError(t, db.Model(&model.MembershipPaymentEvidence{}).Where("order_id = ?", order.ID).Update("validation_error", "provider payment time unavailable").Error)
	response = httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/orders/"+order.TradeNo, nil))
	require.Equal(t, http.StatusOK, response.Code)
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &body))
	assert.Equal(t, "review", body.Data.PaymentState)
	assert.Zero(t, body.Data.PaidAt)
	response = httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/orders/"+order.TradeNo+"/pay", nil))
	assert.Equal(t, http.StatusConflict, response.Code, response.Body.String())
	assert.NotContains(t, response.Body.String(), "form_fields")
	var accounts int64
	require.NoError(t, db.Model(&model.MembershipAccount{}).Count(&accounts).Error)
	assert.Zero(t, accounts)
}

func TestMembershipPaymentProgressShowsLegacyCredentialReviewWithoutPaidClaim(t *testing.T) {
	db, order := membershipEpayFixture(t)
	require.NoError(t, db.Where("order_id = ?", order.ID).Delete(&model.MembershipPaymentCheck{}).Error)
	require.NoError(t, model.RecordMembershipLegacyReview(context.Background(), order.ID, model.MembershipLegacyCredentialReview))
	router := gin.New()
	router.GET("/orders/:trade_no", func(c *gin.Context) { c.Set("id", order.UserID) }, GetMembershipOrder)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/orders/"+order.TradeNo, nil))
	require.Equal(t, http.StatusOK, response.Code)
	var body struct {
		Data membershipOrderView `json:"data"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &body))
	assert.Equal(t, "review", body.Data.PaymentState)
	assert.Equal(t, model.MembershipOrderPending, body.Data.Status)
	assert.Zero(t, body.Data.PaidAt)
	assert.Empty(t, body.Data.ExceptionReason)
	// Once original credentials are restored, recovery clears the marker and
	// the order can be checked again without treating it as paid.
	assert.False(t, body.Data.CanCheckPayment)
}

func TestMembershipPaymentCallbackUpdatesProgressAndBlocksCheckoutReuse(t *testing.T) {
	db, order := membershipEpayFixture(t)
	router := gin.New()
	owner := func(c *gin.Context) { c.Set("id", order.UserID) }
	router.GET("/orders/:trade_no", owner, GetMembershipOrder)
	router.POST("/orders/:trade_no/pay", owner, ResumeMembershipPayment)
	router.GET("/notify", MembershipEpayNotify)
	getOrder := func() membershipOrderView {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/orders/"+order.TradeNo, nil))
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		var body struct {
			Data membershipOrderView `json:"data"`
		}
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &body))
		return body.Data
	}
	assert.Empty(t, getOrder().PaymentState)
	ready := httptest.NewRecorder()
	router.ServeHTTP(ready, httptest.NewRequest(http.MethodPost, "/orders/"+order.TradeNo+"/pay", nil))
	require.Equal(t, http.StatusOK, ready.Code, ready.Body.String())
	assert.Contains(t, ready.Body.String(), "form_fields")

	params, err := epay.GenerateParamsWithError(map[string]string{"pid": "merchant", "type": "alipay", "out_trade_no": order.TradeNo, "trade_no": "provider-payment", "trade_status": epay.StatusTradeSuccess, "money": "99.00"}, "test-secret")
	require.NoError(t, err)
	values := url.Values{}
	for key, value := range params {
		values.Set(key, value)
	}
	callback := func() {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/notify?"+values.Encode(), nil))
		require.Equal(t, http.StatusOK, response.Code)
		require.Equal(t, "success", response.Body.String())
	}
	callback()
	view := getOrder()
	assert.Equal(t, "verifying", view.PaymentState)
	assert.Equal(t, order.ExpiresAt, view.ExpiresAt)
	require.NotNil(t, view.CanCancel)
	assert.False(t, *view.CanCancel)
	assert.True(t, view.CanCheckPayment)
	assert.Zero(t, view.PaidAt)
	firstCallbackAt := common.GetTimestamp() - (2 * model.PaymentFollowUpDelaySeconds)
	require.NoError(t, db.Model(&model.MembershipPaymentCheck{}).Where("order_id = ?", order.ID).Update("callback_received_at", firstCallbackAt).Error)
	callback()
	check, err := model.GetMembershipPaymentCheck(context.Background(), order.ID)
	require.NoError(t, err)
	assert.Equal(t, firstCallbackAt, check.CallbackReceivedAt)

	blocked := httptest.NewRecorder()
	router.ServeHTTP(blocked, httptest.NewRequest(http.MethodPost, "/orders/"+order.TradeNo+"/pay", nil))
	assert.Equal(t, http.StatusConflict, blocked.Code, blocked.Body.String())
	assert.Contains(t, blocked.Body.String(), "membership_payment_checking")
	assert.NotContains(t, blocked.Body.String(), "form_fields")
}

func TestAdminMembershipPaymentFollowUpOnlyListsOverdueUnresolvedEvidence(t *testing.T) {
	db, first := membershipEpayFixture(t)
	add := func(suffix string, status string, resolvedAt int64) *model.MembershipOrder {
		copy := *first
		copy.ID, copy.TradeNo, copy.Status, copy.ResolvedAt = 0, first.TradeNo+"-"+suffix, status, resolvedAt
		require.NoError(t, db.Create(&copy).Error)
		return &copy
	}
	now := common.GetTimestamp()
	old := now - 2*model.PaymentFollowUpDelaySeconds
	confirmed := add("verified", model.MembershipOrderPending, 0)
	recent := add("recent", model.MembershipOrderPending, 0)
	unpaid := add("unpaid", model.MembershipOrderPending, 0)
	resolved := add("resolved", model.MembershipOrderException, now)
	completed := add("completed", model.MembershipOrderSuccess, 0)
	for _, evidence := range []struct {
		orderID int64
		at      int64
	}{
		{first.ID, old}, {recent.ID, now}, {unpaid.ID, 0}, {resolved.ID, old}, {completed.ID, old},
	} {
		if evidence.orderID == first.ID {
			require.NoError(t, db.Model(&model.MembershipPaymentCheck{}).Where("order_id = ?", first.ID).Update("callback_received_at", evidence.at).Error)
			continue
		}
		require.NoError(t, db.Create(&model.MembershipPaymentCheck{OrderID: evidence.orderID, TradeNo: fmt.Sprintf("evidence-%d", evidence.orderID), Status: model.MembershipPaymentPending, CallbackReceivedAt: evidence.at}).Error)
	}
	require.NoError(t, db.Create(&model.MembershipPaymentEvidence{OrderID: confirmed.ID, ReceiptKey: "verified-operator-test", VerifiedAt: old, Status: model.MembershipPaymentPending}).Error)

	router := gin.New()
	router.GET("/admin/orders", AdminGetMembershipOrders)
	router.GET("/orders", func(c *gin.Context) { c.Set("id", first.UserID) }, GetMembershipOrders)
	read := func(cursor string) []membershipOrderView {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/admin/orders?payment_follow_up=true&limit=1"+cursor, nil))
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		var body struct {
			Data []membershipOrderView `json:"data"`
		}
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &body))
		return body.Data
	}
	page1 := read("")
	require.Len(t, page1, 1)
	assert.Equal(t, confirmed.TradeNo, page1[0].TradeNo)
	page2 := read(fmt.Sprintf("&before_id=%d", page1[0].ID))
	require.Len(t, page2, 1)
	assert.Equal(t, first.TradeNo, page2[0].TradeNo)
	assert.Empty(t, read(fmt.Sprintf("&before_id=%d", page2[0].ID)))

	personal := httptest.NewRecorder()
	router.ServeHTTP(personal, httptest.NewRequest(http.MethodGet, "/orders?payment_follow_up=true", nil))
	assert.Equal(t, http.StatusBadRequest, personal.Code)
}
