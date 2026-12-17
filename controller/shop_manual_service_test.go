package controller

import (
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestShopManualServiceCompletionAndAppeal(t *testing.T) {
	db := shopControllerDB(t)
	require.NoError(t, db.AutoMigrate(&model.KKAIOutboxEvent{}))
	terms := model.ShopProductTerms{
		TemplateVersion: 1, UsageConditions: "Provide account ID only",
		DeliveryPolicy:    model.ShopDeliveryPolicy{Mode: "manual", PublicTerms: "After payment", SLA: &model.ShopSLA{Clock: "elapsed", DurationMinutes: 60, Timezone: "UTC"}},
		WarrantyPolicy:    model.ShopPeriodPolicy{Mode: "none", PublicTerms: "No additional warranty"},
		EntitlementPolicy: model.ShopPeriodPolicy{Mode: "described", PublicTerms: "One service"},
		RefundPolicy:      model.ShopRefundPolicy{GoodsRefundMode: "full_only", Execution: "manual_original_channel", PublicTerms: "Review required"},
	}
	raw, err := common.Marshal(terms)
	require.NoError(t, err)
	product := model.ShopProduct{ShopRecord: model.ShopRecord{PublicID: "sp_service", Version: 1}, TenantID: model.PlatformTenantID, Name: "Membership", ProductKind: "service", Status: "published", DeliveryType: "manual", PriceMinor: 100, Currency: "CNY", CurrencyExponent: 2, TermsVersion: 1, TermsJSON: string(raw), ManualCapacity: 1}
	require.NoError(t, model.ValidateShopProduct(&product, true))
	invalid := product
	invalid.ProductKind = "account"
	assert.ErrorIs(t, model.ValidateShopProduct(&invalid, true), model.ErrShopInvalid)
	invalid = product
	invalid.DeliveryType = "automatic"
	assert.ErrorIs(t, model.ValidateShopProduct(&invalid, true), model.ErrShopInvalid)
	require.NoError(t, db.Create(&product).Error)
	reminders, err := common.Marshal(model.ShopReminderSettings{Notifications: &model.ShopNotificationSettings{
		EmailEnabled: true, Email: "shop@example.test", ManualPaid: true, AftersaleCreated: true,
	}})
	require.NoError(t, err)
	require.NoError(t, db.Create(&model.ShopSettings{
		ID: 1, Version: 1, SalesEnabled: true, Currency: "CNY", CurrencyExponent: 2,
		Provider: "epay", ProviderAccountRef: "merchant", Environment: "sandbox",
		MinAmountMinor: 1, MaxAmountMinor: 10000, ReservationSeconds: 300, MaxUnpaidOrders: 2,
		RetentionPolicyJSON: "{}", ReminderPolicyJSON: string(reminders),
	}).Error)
	now := time.Now().Unix()
	buyer := model.ShopCommand{ActorID: 10, TenantID: model.PlatformTenantID, Key: "service-order", RequestHash: strings.Repeat("a", 64), HashKeyVersion: "k1", Now: now - 100}
	order, err := model.CreateShopOrder(db, model.ShopCreateOrderInput{Command: buyer, ProductPublicID: product.PublicID, ProductVersion: 1, TermsVersion: 1, AcceptedTerms: true})
	require.NoError(t, err)
	require.True(t, order.ManualCapacityHeld)
	admin := model.ShopCommand{ActorID: 20, Admin: true, TenantID: model.PlatformTenantID, Key: "complete-service", RequestHash: strings.Repeat("b", 64), HashKeyVersion: "k1", ExpectedVersion: order.Version, Now: now}
	in := service.ShopDeliveryRequest{OrderPublicID: order.PublicID, TemplateVersion: 1, Reason: "Service complete"}
	_, err = service.DeliverShopOrder(t.Context(), db, admin, in)
	require.ErrorIs(t, err, model.ErrShopRevealBlocked)

	payment := buyer
	payment.Key, payment.Now, payment.ExpectedVersion = "service-payment", now-90, order.Version
	attempt, created, err := model.CreateShopPaymentAttempt(db, model.ShopPaymentAttemptInput{
		Command: payment, OrderPublicID: order.PublicID, PublicID: "spt_service", TradeNo: "KSservice",
		Provider: "epay", ProviderAccountRef: "merchant", Environment: "sandbox", PaymentMethod: "alipay",
		ProviderSnapshot: model.ShopSecret{Ciphertext: "test-snapshot", KeyVersion: "k1"},
	})
	require.NoError(t, err)
	require.True(t, created)
	receipt, err := model.SaveShopVerifiedReceipt(db, model.ShopVerifiedReceiptInput{
		Verified: true, Now: now - 80,
		Receipt: model.ShopPaymentReceipt{
			Provider: attempt.Provider, ProviderAccountRef: attempt.ProviderAccountRef, Environment: attempt.Environment,
			ProviderTransactionID: "transaction", OriginalTradeRef: attempt.TradeNo,
			AmountMinor: 100, Currency: "CNY", CurrencyExponent: 2, ProviderPaidAt: now - 80,
			PricingVerified: true, VerificationSource: "provider_query", EvidenceRef: "verified-query",
		},
	})
	require.NoError(t, err)
	_, err = model.MatchShopPaymentReceipt(db, receipt.ID, now-79)
	require.NoError(t, err)
	var event model.KKAIOutboxEvent
	require.NoError(t, db.Where("topic = ?", model.ShopTopicAdminNotification).First(&event).Error)
	var notification model.ShopAdminNotification
	require.NoError(t, common.UnmarshalJsonStr(event.Payload, &notification))
	assert.Equal(t, "manual_paid", notification.Kind)
	assert.Equal(t, order.ID, notification.OrderID)
	scope := model.ShopScope{UserID: 10, TenantID: model.PlatformTenantID}
	detail, err := model.GetShopOrderDetail(db, scope, order.PublicID)
	require.NoError(t, err)
	admin.ExpectedVersion = detail.Order.Version
	assert.Zero(t, detail.AppealDeadline)
	assert.Contains(t, shopOrderDTO(detail, true)["allowed_actions"], "deliver")
	detail.Order.DeliveryState = "awaiting_input"
	assert.NotContains(t, shopOrderDTO(detail, true)["allowed_actions"], "deliver")
	in.SecretFields = []service.ShopSecretField{{Key: "password", Value: "unexpected"}}
	_, err = service.DeliverShopOrder(t.Context(), db, admin, in)
	require.ErrorIs(t, err, model.ErrShopAction)
	in.SecretFields = nil
	delivered, err := service.DeliverShopOrder(t.Context(), db, admin, in)
	require.NoError(t, err)
	assert.Empty(t, delivered.ManualCiphertext)
	assert.Zero(t, delivered.ViewExpiresAt)
	replay, err := service.DeliverShopOrder(t.Context(), db, admin, in)
	require.NoError(t, err)
	assert.Equal(t, delivered.ID, replay.ID)
	require.NoError(t, db.First(&product, product.ID).Error)
	assert.Zero(t, product.ManualUsed)
	detail, err = model.GetShopOrderDetail(db, scope, order.PublicID)
	require.NoError(t, err)
	require.Len(t, detail.Deliveries, 1)
	deadline := now + 86400
	out := shopOrderDTO(detail, false)
	assert.Equal(t, "delivered", out["display_status"])
	assert.Equal(t, shopTime(deadline), out["appeal_deadline"])
	current := out["current_delivery"].(gin.H)
	assert.Equal(t, false, current["can_reveal"])
	assert.Nil(t, current["unavailable_reason_code"])
	assert.NotContains(t, out["allowed_actions"], "reveal")
	assert.Contains(t, out["allowed_actions"], "create_aftersale")
	assert.NotContains(t, shopOrderDTO(detail, true)["allowed_actions"], "deliver")
	rows, _, err := model.ListShopOrderSummaries(db, scope, model.ShopOrderFilter{})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, deadline, rows[0].AppealDeadline)

	buyer.Key, buyer.Now = "first-appeal", deadline-1
	appeal := model.ShopAftersaleInput{Command: buyer, OrderPublicID: order.PublicID, IssueType: "not_delivered", DesiredResolution: "replace", Description: "Service missing"}
	_, err = model.CreateShopAftersale(db, appeal)
	require.ErrorIs(t, err, model.ErrShopInvalid)
	appeal.DesiredResolution = "investigate"
	row, err := model.CreateShopAftersale(db, appeal)
	require.NoError(t, err)
	appeal.Command.Now = deadline
	existing, err := model.CreateShopAftersale(db, appeal)
	require.NoError(t, err)
	assert.Equal(t, row.ID, existing.ID)
	var notices []model.KKAIOutboxEvent
	require.NoError(t, db.Where("topic = ?", model.ShopTopicAdminNotification).Order("id").Find(&notices).Error)
	require.Len(t, notices, 2)
	var appealNotice model.ShopAdminNotification
	require.NoError(t, common.UnmarshalJsonStr(notices[1].Payload, &appealNotice))
	assert.Equal(t, "aftersale_created", appealNotice.Kind)
	assert.Equal(t, row.ID, appealNotice.AftersaleID)
	admin.Key, admin.ExpectedVersion, admin.Now = "resolve-appeal", row.Version, deadline+1
	_, err = model.DecideShopAftersale(db, model.ShopAftersaleDecisionInput{Command: admin, AftersalePublicID: row.PublicID, Decision: "resolve", PublicReason: "Fixed"})
	require.NoError(t, err)
	appeal.Command.Key = "second-appeal"
	_, err = model.CreateShopAftersale(db, appeal)
	assert.ErrorIs(t, err, model.ErrShopAppealExpired)
	appeal.Command.Now = deadline + 1
	_, err = model.CreateShopAftersale(db, appeal)
	assert.ErrorIs(t, err, model.ErrShopAppealExpired)
	detail, err = model.GetShopOrderDetail(db, scope, order.PublicID)
	require.NoError(t, err)
	detail.AppealDeadline = now - 1
	actions := shopOrderDTO(detail, false)["allowed_actions"]
	assert.NotContains(t, actions, "create_aftersale")
	assert.Contains(t, actions, "view_aftersale")
}
