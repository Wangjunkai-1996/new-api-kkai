package model

import (
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const ShopAdminNotificationPrefix = "shop:admin-notice:"

// Keep the encrypted destination in the existing settings document. The
// public reminder policy and the administrator's notification DTO are separate.
type ShopReminderSettings struct {
	ShopReminderPolicy
	Notifications *ShopNotificationSettings `json:"notifications,omitempty"`
}

type ShopNotificationSettings struct {
	EmailEnabled        bool       `json:"email_enabled"`
	Email               string     `json:"email"`
	PushPlusEnabled     bool       `json:"pushplus_enabled"`
	PushPlusToken       ShopSecret `json:"pushplus_token"`
	ManualPaid          bool       `json:"manual_paid"`
	BuyerInputCompleted bool       `json:"buyer_input_completed"`
	AftersaleCreated    bool       `json:"aftersale_created"`
}

func (s ShopSettings) NotificationSettings() (ShopNotificationSettings, error) {
	var policy ShopReminderSettings
	if s.ReminderPolicyJSON != "" && common.UnmarshalJsonStr(s.ReminderPolicyJSON, &policy) != nil {
		return ShopNotificationSettings{}, ErrShopInvalid
	}
	if policy.Notifications == nil {
		return ShopNotificationSettings{ManualPaid: true, BuyerInputCompleted: true, AftersaleCreated: true}, nil
	}
	return *policy.Notifications, nil
}

func (s ShopNotificationSettings) Enabled(kind, channel string) bool {
	switch channel {
	case "email":
		if !s.EmailEnabled || s.Email == "" {
			return false
		}
	case "pushplus":
		if !s.PushPlusEnabled || s.PushPlusToken.Ciphertext == "" || s.PushPlusToken.KeyVersion == "" {
			return false
		}
	default:
		return false
	}
	switch kind {
	case "manual_paid":
		return s.ManualPaid
	case "buyer_input_completed":
		return s.BuyerInputCompleted
	case "aftersale_created":
		return s.AftersaleCreated
	case "test":
		return true
	default:
		return false
	}
}

// A queued reminder must never be redirected by a later settings change.
func (s ShopNotificationSettings) DestinationHash(channel string) string {
	switch channel {
	case "email":
		return shopDigest(s.Email)
	case "pushplus":
		return shopDigest(s.PushPlusToken.Ciphertext)
	default:
		return ""
	}
}

type ShopAdminNotification struct {
	SchemaVersion   int    `json:"schema_version"`
	OrderID         int64  `json:"order_id"`
	AftersaleID     int64  `json:"aftersale_id,omitempty"`
	Kind            string `json:"kind"`
	Channel         string `json:"channel"`
	DestinationHash string `json:"destination_hash"`
}

func (n ShopAdminNotification) MatchesDestination(s ShopNotificationSettings) bool {
	return n.DestinationHash != "" && n.DestinationHash == s.DestinationHash(n.Channel)
}

func (s ShopSettings) enqueueAdminNotifications(tx *gorm.DB, n ShopAdminNotification, aggregate, occurrence string, now int64) error {
	settings, err := s.NotificationSettings()
	if err != nil {
		if n.Kind == "test" {
			return err
		}
		// Invalid optional settings must not prevent a verified payment.
		common.SysError("invalid shop notification settings, skipping administrator alert")
		return nil
	}
	queued := false
	n.SchemaVersion = 1
	for _, channel := range []string{"email", "pushplus"} {
		if !settings.Enabled(n.Kind, channel) {
			continue
		}
		n.Channel = channel
		n.DestinationHash = settings.DestinationHash(channel)
		key := ShopAdminNotificationPrefix + n.Kind + ":" + channel + ":" + occurrence
		// Delivery is ordered per aggregate. A retry in one channel must
		// not hold up the other channel or a buyer's delivery email.
		if err = shopEnqueue(tx, ShopTopicAdminNotification, key, channel+":"+aggregate, n, now); err != nil {
			return err
		}
		queued = true
	}
	if n.Kind == "test" && !queued {
		return ErrShopAction
	}
	return nil
}

func enqueueShopOrderNotification(tx *gorm.DB, order *ShopOrder, kind string, occurrence, now int64) error {
	settings, err := GetShopSettings(tx)
	if err != nil {
		return err
	}
	n := ShopAdminNotification{OrderID: order.ID, Kind: kind}
	if kind == "aftersale_created" {
		n.AftersaleID = occurrence
	}
	return settings.enqueueAdminNotifications(tx, n, order.PublicID, fmt.Sprintf("%d:%d", order.ID, occurrence), now)
}

func QueueShopNotificationTest(db *gorm.DB, c ShopCommand) error {
	return shopTransaction(db, func(tx *gorm.DB) error {
		if err := shopAuthorize(tx, c, true); err != nil {
			return err
		}
		var settings ShopSettings
		if err := lockForUpdate(tx).First(&settings, 1).Error; err != nil {
			return shopNotFound(err)
		}
		previous, err := shopIdempotency(tx, c, "notification-test", "1")
		if err != nil || previous != nil {
			return err
		}
		if err = shopVersion(settings.Version, c.ExpectedVersion); err != nil {
			return err
		}
		key := shopDigest([]any{c.ActorID, c.Key})
		if err = settings.enqueueAdminNotifications(tx, ShopAdminNotification{Kind: "test"}, "shop-test", key, shopNow(c.Now)); err != nil {
			return err
		}
		return shopRemember(tx, c, "notification-test", "1", "settings", "1", nil)
	})
}
