package model

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/request_plugin_setting"
	"gorm.io/gorm"
)

// MigrateSensitiveWords is an explicit, one-time copy for a later cutover.
// Leave the old check and its options intact for mixed-version nodes and
// rollback. The new instance stays disabled until the operator switches over.
func MigrateSensitiveWords() error {
	if DB == nil {
		return errors.New("database is not initialized")
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		var source Option
		err := lockForUpdate(tx).Where(&Option{Key: "SensitiveWords"}).First(&source).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		words := sensitiveWordLines(source.Value)
		if words == "" {
			return nil
		}
		return addSensitiveWordInstance(tx, sensitiveWordInstanceName(), words)
	})
}

// sensitiveWordLines is the old word list, one word per line, as the check
// read it: lines trimmed, empty lines dropped.
func sensitiveWordLines(value string) string {
	var words []string
	for line := range strings.SplitSeq(value, "\n") {
		if word := strings.TrimSpace(line); word != "" {
			words = append(words, word)
		}
	}
	return strings.Join(words, "\n")
}

func sensitiveWordInstanceName() string {
	if language := strings.ToLower(strings.TrimSpace(common.DefaultLanguage)); language != "" && !strings.HasPrefix(language, "zh") {
		return "Sensitive words"
	}
	return "敏感词"
}

func lockedRequestPluginInstances(tx *gorm.DB) ([]json.RawMessage, error) {
	option := Option{Key: request_plugin_setting.InstancesOption}
	if err := lockForUpdate(tx).FirstOrCreate(&option, Option{Key: option.Key}).Error; err != nil {
		return nil, fmt.Errorf("read option %s: %w", option.Key, err)
	}
	var instances []json.RawMessage
	if strings.TrimSpace(option.Value) != "" {
		if err := common.UnmarshalJsonStr(option.Value, &instances); err != nil {
			return nil, fmt.Errorf("read option %s: %w", option.Key, err)
		}
	}
	return instances, nil
}

// addSensitiveWordInstance appends the instance to the saved instance list.
// The old check matched words in any letter case.
func addSensitiveWordInstance(tx *gorm.DB, name, words string) error {
	instances, err := lockedRequestPluginInstances(tx)
	if err != nil {
		return err
	}
	const id = request_plugin_setting.SensitiveWordDraftID
	for _, raw := range instances {
		var existing request_plugin_setting.Instance
		if err := common.Unmarshal(raw, &existing); err != nil {
			return err
		}
		if existing.ID == id {
			if existing.Plugin != "request-filter" {
				return fmt.Errorf("request plugin id %s is already taken", id)
			}
			return nil
		}
	}
	config, err := common.Marshal(map[string]any{
		"rules":                 []any{},
		"keywords":              words,
		"keywordsCaseSensitive": false,
		"message":               "",
		"replies":               false,
	})
	if err != nil {
		return err
	}
	instance, err := common.Marshal(request_plugin_setting.Instance{
		ID:      id,
		Name:    name,
		Plugin:  "request-filter",
		Enabled: false,
		Global:  true,
		Groups:  []string{},
		Models:  []string{},
		Config:  config,
	})
	if err != nil {
		return err
	}
	encoded, err := common.Marshal(append(instances, instance))
	if err != nil {
		return err
	}
	option := Option{Key: request_plugin_setting.InstancesOption, Value: string(encoded)}
	if err := tx.Save(&option).Error; err != nil {
		return fmt.Errorf("write option %s: %w", request_plugin_setting.InstancesOption, err)
	}
	return bumpSyncTopic(tx, SyncTopicOptions)
}

// SaveRequestPluginInstances replaces ordinary instances while retaining the
// migration draft, even if this node hasn't loaded it into its option cache.
func SaveRequestPluginInstances(instances []request_plugin_setting.Instance) error {
	list := make([]any, 0, len(instances)+1)
	for _, instance := range instances {
		if instance.ID == request_plugin_setting.SensitiveWordDraftID {
			return common.NewMessage("Invalid parameters")
		}
		list = append(list, instance)
	}
	option := Option{Key: request_plugin_setting.InstancesOption}
	err := DB.Transaction(func(tx *gorm.DB) error {
		saved, err := lockedRequestPluginInstances(tx)
		if err != nil {
			return err
		}
		for _, raw := range saved {
			var entry request_plugin_setting.Instance
			if err := common.Unmarshal(raw, &entry); err != nil {
				return err
			}
			if entry.ID == request_plugin_setting.SensitiveWordDraftID {
				list = append(list, raw)
			}
		}
		encoded, err := common.Marshal(list)
		if err != nil {
			return err
		}
		// The draft counts toward the limit, below MySQL's default 4 MiB packet.
		const maxRequestPluginOptionBytes = 3 << 20
		if len(encoded) > maxRequestPluginOptionBytes {
			return common.NewMessage("Request plugin settings must not exceed {{max}} bytes", map[string]any{"max": maxRequestPluginOptionBytes})
		}
		option.Value = string(encoded)
		return tx.Save(&option).Error
	})
	if err != nil {
		return err
	}
	BumpSyncTopic(SyncTopicOptions)
	return updateOptionMap(option.Key, option.Value)
}
