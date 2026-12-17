package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func shopTestNotifications(t *testing.T, db *gorm.DB) ShopNotificationSettings {
	t.Helper()
	settings := ShopNotificationSettings{
		EmailEnabled: true, Email: "shop@example.test",
		PushPlusEnabled: true, PushPlusToken: ShopSecret{Ciphertext: "sealed-destination", KeyVersion: "v1"},
		ManualPaid: true, BuyerInputCompleted: true, AftersaleCreated: true,
	}
	data, err := common.Marshal(ShopReminderSettings{Notifications: &settings})
	require.NoError(t, err)
	require.NoError(t, db.Create(&ShopSettings{ID: 1, Version: 2, ReminderPolicyJSON: string(data)}).Error)
	return settings
}

func shopTestAdminNotices(t *testing.T, db *gorm.DB, settings ShopNotificationSettings, aggregate string) []ShopAdminNotification {
	t.Helper()
	var events []KKAIOutboxEvent
	require.NoError(t, db.Where("topic = ?", ShopTopicAdminNotification).Order("id").Find(&events).Error)
	var notices []ShopAdminNotification
	for _, event := range events {
		assert.NotContains(t, event.Payload, settings.Email)
		assert.NotContains(t, event.Payload, settings.PushPlusToken.Ciphertext)
		assert.NotContains(t, event.Payload, "private-buyer-data")
		var notice ShopAdminNotification
		require.NoError(t, common.UnmarshalStrict([]byte(event.Payload), &notice))
		assert.Equal(t, notice.Channel+":"+aggregate, event.AggregateID)
		assert.True(t, notice.MatchesDestination(settings))
		other := settings
		other.Email = "other@example.test"
		other.PushPlusToken.Ciphertext = "another-destination"
		assert.False(t, notice.MatchesDestination(other))
		notices = append(notices, notice)
	}
	return notices
}

func TestShopAdminNotificationsOnlyForMatchedManualPaymentAndNewInput(t *testing.T) {
	db := shopTestDB(t)
	settings := shopTestNotifications(t, db)
	order, _, receipt := shopTestOrder(t, db)
	// The catalog has since changed to automatic delivery.
	snapshot, err := common.Marshal(ShopOrderSnapshot{DeliveryType: "manual", Terms: ShopProductTerms{BuyerInputSchema: []ShopField{{Key: "account_identifier", Required: true}}}})
	require.NoError(t, err)
	require.NoError(t, db.Model(&order).Updates(map[string]any{"snapshot_json": string(snapshot), "manual_capacity_held": true, "input_complete_at": 0, "missing_input_keys_json": `["account_identifier"]`}).Error)
	receipt.ProviderSessionID = "mismatch"
	stored, err := SaveShopVerifiedReceipt(db, ShopVerifiedReceiptInput{Receipt: receipt, Verified: true, Now: 200})
	require.NoError(t, err)
	_, err = MatchShopPaymentReceipt(db, stored.ID, 200)
	require.NoError(t, err)
	assert.Empty(t, shopTestAdminNotices(t, db, settings, order.PublicID))
	receipt.ProviderSessionID = "provider-session"
	receipt.ProviderTransactionID = "correct-payment"
	stored, err = SaveShopVerifiedReceipt(db, ShopVerifiedReceiptInput{Receipt: receipt, Verified: true, Now: 201})
	require.NoError(t, err)
	_, err = MatchShopPaymentReceipt(db, stored.ID, 201)
	require.NoError(t, err)
	_, err = MatchShopPaymentReceipt(db, stored.ID, 202)
	require.NoError(t, err)
	receipt.ProviderTransactionID = "extra-payment"
	extra, err := SaveShopVerifiedReceipt(db, ShopVerifiedReceiptInput{Receipt: receipt, Verified: true, Now: 203})
	require.NoError(t, err)
	_, err = MatchShopPaymentReceipt(db, extra.ID, 203)
	require.NoError(t, err)
	notices := shopTestAdminNotices(t, db, settings, order.PublicID)
	require.Len(t, notices, 2)
	assert.ElementsMatch(t, []string{"email", "pushplus"}, []string{notices[0].Channel, notices[1].Channel})
	for _, n := range notices {
		assert.Equal(t, "manual_paid", n.Kind)
		assert.Equal(t, order.ID, n.OrderID)
	}

	require.NoError(t, db.First(&order, order.ID).Error)
	c := shopTestCommand("first-input", order.Version, 204)
	c.ActorID, c.Admin = 1, false
	update := ShopBuyerInputUpdate{Command: c, OrderPublicID: order.PublicID, Secret: ShopSecret{Ciphertext: "private-buyer-data", KeyVersion: "v1"}, InputKeys: []string{"account_identifier"}}
	updated, err := UpdateShopBuyerInput(db, update)
	require.NoError(t, err)
	update.Command.Key, update.Command.ExpectedVersion = "correct-input", updated.Version
	updated, err = UpdateShopBuyerInput(db, update)
	require.NoError(t, err)
	require.Len(t, shopTestAdminNotices(t, db, settings, order.PublicID), 4, "editing complete data is not a new completion")
	updated, err = MutateShopOrder(db, ShopOrderActionInput{Command: shopTestCommand("request-again", updated.Version, 205), OrderPublicID: order.PublicID, Action: "request-input", MissingFieldKeys: update.InputKeys, Reason: "invalid field", PublicReason: "resubmit"})
	require.NoError(t, err)
	update.Command.Key, update.Command.ExpectedVersion, update.Command.Now = "resubmit-input", updated.Version, 206
	_, err = UpdateShopBuyerInput(db, update)
	require.NoError(t, err)
	notices = shopTestAdminNotices(t, db, settings, order.PublicID)
	require.Len(t, notices, 6)
	for _, n := range notices[2:] {
		assert.Equal(t, "buyer_input_completed", n.Kind)
	}
}

func TestShopAutomaticPaymentOnlyNotifiesForNewAftersale(t *testing.T) {
	db := shopTestDB(t)
	settings := shopTestNotifications(t, db)
	order, _, receipt := shopTestOrder(t, db)
	stored, err := SaveShopVerifiedReceipt(db, ShopVerifiedReceiptInput{Receipt: receipt, Verified: true, Now: 200})
	require.NoError(t, err)
	_, err = MatchShopPaymentReceipt(db, stored.ID, 200)
	require.NoError(t, err)
	assert.Empty(t, shopTestAdminNotices(t, db, settings, order.PublicID))
	c := shopTestCommand("first-case", 0, 201)
	c.ActorID, c.Admin = 1, false
	in := ShopAftersaleInput{Command: c, OrderPublicID: order.PublicID, IssueType: "other", DesiredResolution: "investigate", Description: "private-buyer-data"}
	first, err := CreateShopAftersale(db, in)
	require.NoError(t, err)
	in.Command.Key = "duplicate-case"
	_, err = CreateShopAftersale(db, in)
	require.NoError(t, err)
	notices := shopTestAdminNotices(t, db, settings, order.PublicID)
	require.Len(t, notices, 2)
	for _, n := range notices {
		assert.Equal(t, "aftersale_created", n.Kind)
		assert.Equal(t, first.ID, n.AftersaleID)
	}
}

func TestShopNotificationTestRequiresSavedAdminSettingsAndIsIdempotent(t *testing.T) {
	db := shopTestDB(t)
	settings := shopTestNotifications(t, db)
	c := shopTestCommand("test-notifications", 1, 200)
	assert.ErrorIs(t, QueueShopNotificationTest(db, c), ErrShopVersion)
	c.ActorID, c.ExpectedVersion = 1, 2
	assert.ErrorIs(t, QueueShopNotificationTest(db, c), ErrShopNotFound)
	c.ActorID = 2
	require.NoError(t, QueueShopNotificationTest(db, c))
	require.NoError(t, QueueShopNotificationTest(db, c))
	notices := shopTestAdminNotices(t, db, settings, "shop-test")
	require.Len(t, notices, 2)
	for _, n := range notices {
		assert.Equal(t, "test", n.Kind)
		assert.Zero(t, n.OrderID)
	}
	require.NoError(t, db.Model(&ShopSettings{}).Where("id = 1").Update("reminder_policy_json", `{"payment_unknown_seconds":300}`).Error)
	c.Key = "no-channel"
	assert.ErrorIs(t, QueueShopNotificationTest(db, c), ErrShopAction)
}
