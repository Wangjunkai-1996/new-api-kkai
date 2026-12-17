package controller

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestShopSettingsNotificationsPreserveSecretsAndQueueOnlySavedChannels(t *testing.T) {
	db := shopControllerDB(t)
	require.NoError(t, db.AutoMigrate(&model.KKAIOutboxEvent{}))
	common.OptionMapRWMutex.Lock()
	options := common.OptionMap
	common.OptionMap = map[string]string{"EmailProvider": "resend", "ResendFrom": "shop@example.invalid"}
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		common.OptionMap = options
		common.OptionMapRWMutex.Unlock()
	})
	for purpose, value := range map[string]string{"SECRET": "s", "FINGERPRINT": "f"} {
		keys, err := common.Marshal(map[string]string{"test": base64.StdEncoding.EncodeToString([]byte(strings.Repeat(value, 32)))})
		require.NoError(t, err)
		t.Setenv("SHOP_"+purpose+"_ACTIVE_KEY_ID", "test")
		t.Setenv("SHOP_"+purpose+"_KEYS", string(keys))
	}

	const token = "pushplus_test_secret_12345"
	api := gin.New()
	api.Use(func(c *gin.Context) {
		c.Set("id", 20)
		c.Set("shop_admin", true)
		common.SetContextKey(c, constant.ContextKeyTenantID, model.PlatformTenantID)
	})
	api.GET("/settings", GetShopSettings)
	api.PATCH("/settings", UpdateShopSettings)
	api.POST("/notifications/test", QueueShopNotificationTest)
	request := func(method string, key int64, body gin.H, status int) map[string]any {
		path := "/settings"
		if method == http.MethodPost {
			path = "/notifications/test"
		}
		raw, err := common.Marshal(body)
		require.NoError(t, err)
		req := httptest.NewRequest(method, path, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", fmt.Sprintf("10000000-0000-0000-0000-%012d", key))
		w := httptest.NewRecorder()
		api.ServeHTTP(w, req)
		require.Equal(t, status, w.Code, w.Body.String())
		assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		assert.NotContains(t, w.Body.String(), token)
		assert.NotContains(t, w.Body.String(), "pushplus_token")
		assert.NotContains(t, w.Body.String(), "ciphertext")
		var result struct {
			Code string         `json:"code"`
			Data map[string]any `json:"data"`
		}
		require.NoError(t, common.Unmarshal(w.Body.Bytes(), &result))
		if status == http.StatusConflict && key == 9 {
			assert.Equal(t, "SHOP_NOTIFICATION_EMAIL_UNAVAILABLE", result.Code)
		}
		return result.Data
	}

	data := request(http.MethodGet, 0, nil, http.StatusOK)
	defaults := data["notifications"].(map[string]any)
	assert.Equal(t, false, defaults["email_configured"])
	assert.Equal(t, false, defaults["email_enabled"])
	assert.Equal(t, false, defaults["pushplus_enabled"])
	assert.Equal(t, false, defaults["pushplus_configured"])
	for _, name := range []string{"manual_paid", "buyer_input_completed", "aftersale_created"} {
		assert.Equal(t, true, defaults[name])
	}
	notifications := gin.H{"email_enabled": false, "email": "", "pushplus_enabled": true, "manual_paid": true, "buyer_input_completed": false, "aftersale_created": true, "pushplus_token": token}
	body := gin.H{"provider_account_ref": "epay:merchant", "reason": "Set alerts", "notifications": notifications}
	for _, name := range []string{"new_orders_enabled", "provider", "environment", "currency", "reservation_minutes", "pending_order_limit", "min_amount_minor", "max_amount_minor", "retention_policy", "reminder_policy"} {
		body[name] = data[name]
	}
	for idx, invalid := range []gin.H{
		{"pushplus_token": ""},
		{"pushplus_token": "bad-token"},
		{"manual_paid": false, "aftersale_created": false},
		{"email_enabled": true, "email": "operator@example.invalid;other@example.invalid"},
		{"pushplus_configured": true},
	} {
		draft := maps.Clone(notifications)
		maps.Copy(draft, invalid)
		body["notifications"] = draft
		request(http.MethodPatch, int64(idx+10), body, http.StatusBadRequest)
	}
	body["notifications"] = notifications
	request(http.MethodPatch, 1, body, http.StatusOK)
	assert.Equal(t, "1", request(http.MethodPatch, 1, body, http.StatusOK)["version"])
	notifications["pushplus_token"] = "different_test_secret_12345"
	request(http.MethodPatch, 1, body, http.StatusConflict)
	stored, err := model.GetShopSettings(db)
	require.NoError(t, err)
	assert.NotContains(t, stored.ReminderPolicyJSON, token)
	saved, err := stored.NotificationSettings()
	require.NoError(t, err)
	require.NotEmpty(t, saved.PushPlusToken.Ciphertext)
	assert.Equal(t, "test", saved.PushPlusToken.KeyVersion)

	body["expected_version"] = "1"
	notifications["pushplus_token"] = ""
	request(http.MethodPatch, 2, body, http.StatusOK)
	body["expected_version"] = "2"
	delete(body, "notifications")
	request(http.MethodPatch, 3, body, http.StatusOK)
	stored, err = model.GetShopSettings(db)
	require.NoError(t, err)
	current, err := stored.NotificationSettings()
	require.NoError(t, err)
	assert.Equal(t, saved, current)
	data = request(http.MethodGet, 0, nil, http.StatusOK)
	active := data["notifications"].(map[string]any)
	assert.Equal(t, true, active["pushplus_configured"])
	assert.Equal(t, false, active["buyer_input_completed"])

	request(http.MethodPost, 4, gin.H{"expected_version": "2"}, http.StatusConflict)
	for range 2 {
		queued := request(http.MethodPost, 5, gin.H{"expected_version": "3"}, http.StatusAccepted)
		assert.Equal(t, true, queued["queued"])
	}
	var events []model.KKAIOutboxEvent
	require.NoError(t, db.Find(&events).Error)
	require.Len(t, events, 1)
	assert.NotContains(t, events[0].Payload, token)
	assert.NotContains(t, events[0].Payload, saved.PushPlusToken.Ciphertext)
	assert.Contains(t, events[0].Payload, `"channel":"pushplus"`)

	body["expected_version"] = "3"
	body["notifications"] = notifications
	notifications["clear_pushplus_token"] = true
	request(http.MethodPatch, 6, body, http.StatusBadRequest)
	notifications["pushplus_enabled"] = false
	disabled := request(http.MethodPatch, 7, body, http.StatusOK)
	assert.Equal(t, false, disabled["notifications"].(map[string]any)["pushplus_configured"])
	request(http.MethodPost, 8, gin.H{"expected_version": "4"}, http.StatusConflict)

	body["expected_version"] = "4"
	notifications["email_enabled"] = true
	notifications["email"] = "operator@example.invalid"
	request(http.MethodPatch, 9, body, http.StatusConflict)
	common.OptionMapRWMutex.Lock()
	common.OptionMap["ResendApiKey"] = "test-key"
	common.OptionMapRWMutex.Unlock()
	enabled := request(http.MethodPatch, 9, body, http.StatusOK)
	email := enabled["notifications"].(map[string]any)
	assert.Equal(t, true, email["email_configured"])
	assert.Equal(t, true, email["email_enabled"])
	assert.Equal(t, "operator@example.invalid", email["email"])
}

func TestShopAdminNotificationHistoryShowsOnlyRecentSanitizedRecords(t *testing.T) {
	db := shopControllerDB(t)
	require.NoError(t, db.AutoMigrate(&model.KKAIOutboxEvent{}))
	event := model.KKAIOutboxEvent{
		Topic: model.ShopTopicAdminNotification, AggregateID: "email:so_example", CreatedAt: 1700000000,
		Payload: `{"schema_version":1,"order_id":1,"kind":"manual_paid","channel":"email","destination_hash":"private-digest"}`,
		Status:  model.KKAIOutboxStatusPending,
	}
	for i := 1; i <= 12; i++ {
		row := event
		row.EventKey = fmt.Sprintf("shop:admin-notice:manual_paid:email:%d:1", i)
		switch i {
		case 8:
			row.Attempts = 1
		case 9:
			row.Status, row.LastError = model.KKAIOutboxStatusDead, "private provider error"
		case 10:
			row.Status, row.LastError = model.KKAIOutboxStatusDead, service.ErrShopNotificationSkipped.Error()
		case 11:
			row.Status, row.AggregateID = model.KKAIOutboxStatusDelivered, "pushplus:shop-test"
			row.EventKey = "shop:admin-notice:test:pushplus:example"
			row.Payload = `{"schema_version":1,"kind":"test","channel":"pushplus","destination_hash":"private-digest"}`
		case 12:
			row.Topic = model.ShopTopicNotification
		}
		require.NoError(t, db.Create(&row).Error)
	}
	history := func(userID int) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(w)
		ctx.Request = httptest.NewRequest(http.MethodGet, "/notifications", nil)
		ctx.Set("id", userID)
		ctx.Set("shop_admin", true)
		common.SetContextKey(ctx, constant.ContextKeyTenantID, model.PlatformTenantID)
		ListShopAdminNotifications(ctx)
		return w
	}
	require.Equal(t, http.StatusNotFound, history(10).Code)
	w := history(20)
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	var result struct {
		Data struct {
			Items []map[string]string `json:"items"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &result))
	items := result.Data.Items
	require.Len(t, items, 10)
	for i, item := range items {
		assert.Len(t, item, 6)
		assert.Equal(t, fmt.Sprint(11-i), item["id"])
		assert.Equal(t, "2023-11-14T22:13:20Z", item["created_at"])
	}
	assert.Equal(t, "test", items[0]["kind"])
	assert.Equal(t, "pushplus", items[0]["channel"])
	assert.Empty(t, items[0]["order_no"])
	assert.Equal(t, "so_example", items[1]["order_no"])
	for i, status := range []string{"submitted", "skipped", "failed", "retrying", "pending"} {
		assert.Equal(t, status, items[i]["status"])
	}
	for _, hidden := range []string{"private", "payload", "destination_hash", "last_error", "token"} {
		assert.NotContains(t, w.Body.String(), hidden)
	}
}
