package controller

import (
	"bytes"
	"context"
	"github.com/QuantumNous/new-api/setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stripe/stripe-go/v81/webhook"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"github.com/stripe/stripe-go/v81"
	"gorm.io/gorm"
)

func TestStripeSessionCompletedPropagatesFulfillmentFailure(t *testing.T) {
	previousDB := model.DB
	previousMainDatabaseType := common.MainDatabaseType()
	previousLogDatabaseType := common.LogDatabaseType()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.SubscriptionOrder{}))
	model.DB = db
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	t.Cleanup(func() {
		model.DB = previousDB
		common.SetDatabaseTypes(previousMainDatabaseType, previousLogDatabaseType)
	})

	event := stripe.Event{
		Type: stripe.EventTypeCheckoutSessionCompleted,
		Data: &stripe.EventData{Object: map[string]any{
			"status":              "complete",
			"payment_status":      "paid",
			"client_reference_id": "stripe-missing-topup",
			"customer":            "cus_test",
			"amount_total":        "100",
			"currency":            "usd",
		}},
	}

	err = sessionCompleted(context.Background(), event, "127.0.0.1")
	require.Error(t, err)
}

func TestStripeCheckoutRequiresMatchingOrderMetadata(t *testing.T) {
	previous := setting.StripeWebhookSecret
	t.Cleanup(func() { setting.StripeWebhookSecret = previous })
	setting.StripeWebhookSecret = "whsec_checkout_fixture"
	for _, metadata := range []string{"", "stripe_v2_sub_ref_other"} {
		payload, err := common.Marshal(map[string]any{
			"id": "evt_test", "object": "event", "api_version": stripe.APIVersion, "type": stripe.EventTypeCheckoutSessionCompleted,
			"data": map[string]any{"object": map[string]any{
				"id": "cs_test", "object": "checkout.session", "client_reference_id": "stripe_v2_sub_ref_123", "metadata": map[string]string{"kkai_trade_no": metadata},
			}},
		})
		require.NoError(t, err)
		signed := webhook.GenerateTestSignedPayload(&webhook.UnsignedPayload{Payload: payload, Secret: setting.StripeWebhookSecret})
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/api/stripe/webhook", bytes.NewReader(payload))
		c.Request.Header.Set("Stripe-Signature", signed.Header)
		StripeWebhook(c)
		assert.Equal(t, http.StatusBadRequest, w.Code)
	}
}
