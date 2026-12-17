package service

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type shopPushPlusTransport func(*http.Request) (*http.Response, error)

func (f shopPushPlusTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestShopAdminNotificationRetriesOnlyFailedChannelAndChecksDestination(t *testing.T) {
	db, order, cmd := shopPaymentIntegrationDB(t)
	ctx := context.Background()
	previousURL, previousTransport := system_setting.ServerAddress, shopPushPlusClient.Transport
	t.Cleanup(func() {
		system_setting.ServerAddress, shopPushPlusClient.Transport = previousURL, previousTransport
	})
	system_setting.ServerAddress = "https://shop.example.invalid/?discard=yes"
	const token = "token_for_test_only_12345"
	sealed, err := SealShopPushPlusToken(token)
	require.NoError(t, err)
	settings := model.ShopNotificationSettings{EmailEnabled: true, Email: "ops@example.invalid", PushPlusEnabled: true, PushPlusToken: sealed, AftersaleCreated: true}
	save := func() {
		policy, err := common.Marshal(model.ShopReminderSettings{Notifications: &settings})
		require.NoError(t, err)
		require.NoError(t, db.Model(&model.ShopSettings{}).Where("id = 1").Update("reminder_policy_json", string(policy)).Error)
	}
	save()
	snapshot, err := common.Marshal(model.ShopOrderSnapshot{Name: "<img> & Plus", DeliveryType: "manual"})
	require.NoError(t, err)
	require.NoError(t, db.Model(&order).Updates(map[string]any{"payment_state": "paid", "amount_minor": 101, "snapshot_json": string(snapshot), "buyer_input_ciphertext": "private-ciphertext"}).Error)
	sale, err := model.CreateShopAftersale(db, model.ShopAftersaleInput{Command: cmd, OrderPublicID: order.PublicID, IssueType: "other", DesiredResolution: "investigate", Description: "private complaint"})
	require.NoError(t, err)

	checkContent := func(body string) {
		assert.Contains(t, body, "&lt;img&gt; &amp; Plus")
		assert.Contains(t, body, "¥1.01")
		assert.Contains(t, body, order.PublicID)
		assert.Contains(t, body, "https://shop.example.invalid/shop-admin/aftersales/"+sale.PublicID)
		for _, secret := range []string{token, "private complaint", "private-ciphertext", "discard=yes", "<img>"} {
			assert.NotContains(t, body, secret)
		}
	}
	var emails, pushes int
	handler := ShopOutboxHandler{Send: func(title, recipient, content string) error {
		emails++
		assert.Equal(t, "KK 商城 · 新售后申请", title)
		assert.Equal(t, settings.Email, recipient)
		checkContent(content)
		return errors.New("private transport error")
	}}
	shopPushPlusClient.Transport = shopPushPlusTransport(func(req *http.Request) (*http.Response, error) {
		pushes++
		assert.Equal(t, http.MethodPost, req.Method)
		assert.Equal(t, "https://www.pushplus.plus/send", req.URL.String())
		assert.Equal(t, "application/json", req.Header.Get("Content-Type"))
		var body map[string]string
		require.NoError(t, common.DecodeJson(req.Body, &body))
		assert.Equal(t, token, body["token"])
		assert.Equal(t, "wechat", body["channel"])
		assert.Equal(t, "html", body["template"])
		checkContent(body["content"])
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"code":200,"data":"queued"}`))}, nil
	})
	worker := NewKKAIOutboxProcessor(db, "shop-notification-test")
	now := time.Unix(cmd.Now, 0)
	worker.now = func() time.Time { return now }
	require.NoError(t, worker.Register(model.ShopTopicAdminNotification, func(ctx context.Context, event model.KKAIOutboxEvent) error {
		return handler.sendAdminNotification(ctx, db, event)
	}))
	batch, err := worker.ProcessBatch(ctx, 5)
	require.NoError(t, err)
	assert.Equal(t, 1, batch.Delivered)
	assert.Equal(t, 1, batch.Retried)
	assert.Equal(t, 1, emails)
	assert.Equal(t, 1, pushes)
	var pending model.KKAIOutboxEvent
	require.NoError(t, db.Where("status = ?", model.KKAIOutboxStatusPending).First(&pending).Error)
	assert.NotContains(t, pending.LastError, "private")
	settings.Email = "different@example.invalid"
	save()
	now = now.Add(time.Hour)
	batch, err = worker.ProcessBatch(ctx, 5)
	require.NoError(t, err)
	assert.Equal(t, 1, batch.Dead)
	assert.Equal(t, 1, emails, "must not redirect existing attempts")
	assert.Equal(t, 1, pushes, "successful channel must not repeat")
	require.NoError(t, db.First(&pending, pending.ID).Error)
	assert.Equal(t, ErrShopNotificationSkipped.Error(), pending.LastError)
}

func TestShopPushPlusRejectsRedirectsAndUnacceptedMessages(t *testing.T) {
	previous := shopPushPlusClient.Transport
	t.Cleanup(func() { shopPushPlusClient.Transport = previous })
	for _, tc := range []struct {
		name      string
		status    int
		response  string
		permanent bool
	}{
		{"redirect", 307, "", false},
		{"http error", 503, `{"code":200}`, false},
		{"unverified", 200, `{"code":905,"msg":"private details"}`, true},
		{"transient", 200, `{"code":500}`, false},
		{"malformed", 200, `{}`, false},
		{"too large", 200, `{"code":200}` + strings.Repeat(" ", 8192), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			shopPushPlusClient.Transport = shopPushPlusTransport(func(req *http.Request) (*http.Response, error) {
				require.Equal(t, "www.pushplus.plus", req.URL.Host)
				return &http.Response{StatusCode: tc.status, Header: http.Header{"Location": {"https://invalid.example/"}}, Body: io.NopCloser(strings.NewReader(tc.response))}, nil
			})
			err := sendShopPushPlus(context.Background(), "private token", "title", "private contents")
			require.Error(t, err)
			assert.NotContains(t, err.Error(), "private")
			var permanent permanentKKAIOutboxError
			assert.Equal(t, tc.permanent, errors.As(err, &permanent))
		})
	}
}

func TestShopPushPlusStopsRequestsForRestrictedToken(t *testing.T) {
	previous, blocked := shopPushPlusClient.Transport, shopPushPlusBlocked.Load()
	t.Cleanup(func() {
		shopPushPlusClient.Transport = previous
		shopPushPlusBlocked.Store(blocked)
	})
	requests := 0
	shopPushPlusClient.Transport = shopPushPlusTransport(func(req *http.Request) (*http.Response, error) {
		requests++
		response := `{"code":900}`
		if requests > 1 {
			response = `{"code":200}`
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(response))}, nil
	})
	for range 2 {
		err := sendShopPushPlus(context.Background(), "restricted", "title", "body")
		var permanent permanentKKAIOutboxError
		require.ErrorAs(t, err, &permanent)
	}
	require.Equal(t, 1, requests)
	require.NoError(t, sendShopPushPlus(context.Background(), "replacement", "title", "body"))
	assert.Equal(t, 2, requests)
}

func TestShopNotificationManualPaymentAndInputOnlyUsePaidOrderSnapshot(t *testing.T) {
	db, order, _ := shopPaymentIntegrationDB(t)
	ctx := context.Background()
	settings := model.ShopNotificationSettings{EmailEnabled: true, Email: "ops@example.invalid", ManualPaid: true, BuyerInputCompleted: true}
	data, err := common.Marshal(model.ShopReminderSettings{Notifications: &settings})
	require.NoError(t, err)
	require.NoError(t, db.Model(&model.ShopSettings{}).Where("id = 1").Update("reminder_policy_json", string(data)).Error)
	var subject, body string
	handler := ShopOutboxHandler{Send: func(title, recipient, content string) error { subject, body = title, content; return nil }}
	send := func(kind string) error {
		payload, err := common.Marshal(model.ShopAdminNotification{Kind: kind, Channel: "email", SchemaVersion: 1, OrderID: order.ID, DestinationHash: settings.DestinationHash("email")})
		require.NoError(t, err)
		return handler.sendAdminNotification(ctx, db, model.KKAIOutboxEvent{EventKey: model.ShopAdminNotificationPrefix + kind + ":email:1:1", Topic: model.ShopTopicAdminNotification, AggregateID: "email:" + order.PublicID, Payload: string(payload)})
	}
	require.Error(t, send("manual_paid"))
	assert.Empty(t, subject)
	require.NoError(t, db.Model(&order).Updates(map[string]any{"payment_state": "paid", "delivery_state": "awaiting_input"}).Error)
	require.NoError(t, send("manual_paid"))
	assert.Contains(t, subject, "人工订单已付款")
	assert.Contains(t, body, "等待买家补充资料")
	require.NoError(t, db.Model(&order).Update("delivery_state", "pending").Error)
	require.NoError(t, send("buyer_input_completed"))
	assert.Contains(t, subject, "已补齐资料")
	assert.NotContains(t, body, "等待买家补充资料")
}
