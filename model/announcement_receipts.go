package model

import (
	"encoding/json"
	"errors"
	"maps"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

type AnnouncementReceipt struct {
	Read         bool  `json:"read,omitempty"`
	Dismissed    bool  `json:"dismissed,omitempty"`
	SnoozedUntil int64 `json:"snoozedUntil,omitempty"`
}

type AnnouncementReceipts map[string]AnnouncementReceipt

const announcementReceiptsKey = "announcement_receipts"

// Only the account settings endpoints need to decode receipts. Keep them out of
// the relay's UserSetting DTO and serialize both writers on the same user row.
func updateAccountSettings(db *gorm.DB, userID int, edit func(map[string]json.RawMessage) (string, error)) error {
	if userID <= 0 {
		return common.NewMessage("ID is empty!")
	}
	changed := false
	err := db.Transaction(func(tx *gorm.DB) error {
		var user User
		if err := lockForUpdate(tx).Select("id", "setting").First(&user, userID).Error; err != nil {
			return err
		}
		fields := make(map[string]json.RawMessage)
		if user.Setting != "" {
			if err := common.UnmarshalJsonStr(user.Setting, &fields); err != nil {
				return err
			}
			if fields == nil {
				fields = make(map[string]json.RawMessage)
			}
		}
		next, err := edit(fields)
		if err != nil || next == "" || next == user.Setting {
			return err
		}
		changed = true
		return tx.Model(&user).Update("setting", next).Error
	})
	if err != nil || !changed {
		return err
	}
	return PublishUserAuthCache(userID)
}

func GetAnnouncementReceipts(db *gorm.DB, userID int) (AnnouncementReceipts, error) {
	var user User
	if err := db.Select("setting").Where("tenant_id = ?", PlatformTenantID).First(&user, userID).Error; err != nil {
		return nil, err
	}
	var state struct {
		Receipts AnnouncementReceipts `json:"announcement_receipts"`
	}
	if user.Setting != "" {
		if err := common.UnmarshalJsonStr(user.Setting, &state); err != nil {
			return nil, err
		}
	}
	if state.Receipts == nil {
		state.Receipts = AnnouncementReceipts{}
	}
	return state.Receipts, nil
}

// Reads are final. A stale tab may extend a snooze but cannot undo a read.
// Only retain current versions of published announcements (at most 100).
func UpdateAnnouncementReceipts(db *gorm.DB, userID int, published map[string]bool, changes AnnouncementReceipts) (AnnouncementReceipts, error) {
	if len(published) > 100 {
		return nil, errors.New("invalid announcement count")
	}
	next := AnnouncementReceipts{}
	err := updateAccountSettings(db.Where("tenant_id = ?", PlatformTenantID), userID, func(fields map[string]json.RawMessage) (string, error) {
		var previous AnnouncementReceipts
		if raw := fields[announcementReceiptsKey]; len(raw) > 0 {
			if err := common.Unmarshal(raw, &previous); err != nil {
				return "", err
			}
		}
		for key := range published {
			stored, incoming := previous[key], changes[key]
			switch {
			case stored.Read || incoming.Read:
				next[key] = AnnouncementReceipt{Read: true}
			case stored.Dismissed || incoming.Dismissed:
				next[key] = AnnouncementReceipt{Dismissed: true}
			case stored.SnoozedUntil > 0 || incoming.SnoozedUntil > 0:
				next[key] = AnnouncementReceipt{SnoozedUntil: max(stored.SnoozedUntil, incoming.SnoozedUntil)}
			}
		}
		if maps.Equal(previous, next) {
			return "", nil
		}
		raw, err := common.Marshal(next)
		if err != nil {
			return "", err
		}
		fields[announcementReceiptsKey] = raw
		value, err := common.Marshal(fields)
		return string(value), err
	})
	return next, err
}
