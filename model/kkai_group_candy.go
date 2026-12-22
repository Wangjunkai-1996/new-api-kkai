package model

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
)

const GroupCandyModelsOption = "GroupCandyModels"

var candyGPTModel = regexp.MustCompile(`(?i)^gpt-[0-9][a-z0-9._-]{0,122}$`)

func validCandyTarget(group, name string) bool {
	return group != "" && group != common.CustomTokenGroup && !setting.IsAutoGroup(group) &&
		ratio_setting.ContainsGroupRatio(group) && candyGPTModel.MatchString(name)
}

func GroupCandyCatalog(ctx context.Context) (map[string][]string, error) {
	groups := slices.Collect(maps.Keys(ratio_setting.GetGroupRatioCopy()))
	catalog, err := ConfiguredGroupModels(ctx, groups)
	if err != nil {
		return nil, err
	}
	for group, names := range catalog {
		catalog[group] = slices.DeleteFunc(names, func(name string) bool {
			return !validCandyTarget(group, name)
		})
		if len(catalog[group]) == 0 {
			delete(catalog, group)
		}
	}
	return catalog, nil
}

func validateGroupCandyModels(raw string) error {
	var targets map[string]string
	if err := common.UnmarshalJsonStr(raw, &targets); err != nil || targets == nil {
		return errors.New("expected a map of groups to GPT models")
	}
	groups := make([]string, 0, len(targets))
	for group, name := range targets {
		if !validCandyTarget(group, name) {
			return fmt.Errorf("invalid GPT check target for group %q", group)
		}
		groups = append(groups, group)
	}
	catalog, err := ConfiguredGroupModels(context.Background(), groups)
	if err != nil {
		return err
	}
	for group, name := range targets {
		if !slices.Contains(catalog[group], name) {
			return fmt.Errorf("model %q is not configured for group %q", name, group)
		}
	}
	return nil
}

// Drop removed groups on every read, including after an options reload.
func GroupCandyModels() map[string]string {
	common.OptionMapRWMutex.RLock()
	raw := common.OptionMap[GroupCandyModelsOption]
	common.OptionMapRWMutex.RUnlock()
	var targets map[string]string
	if raw == "" || raw == "{}" || common.UnmarshalJsonStr(raw, &targets) != nil {
		return nil
	}
	for group, name := range targets {
		if !validCandyTarget(group, name) {
			delete(targets, group)
		}
	}
	return targets
}

// Read completed rounds only. The scheduler already persists and expires these
// results, so neither a new table nor a second write to Redis is needed.
func RecentGroupCandyResults(limit int) ([]string, error) {
	var results []string
	err := DB.Model(&SystemTask{}).Where("type = ? AND status = ?", SystemTaskTypeGroupCandy, SystemTaskStatusSucceeded).
		Order("id DESC").Limit(limit).Pluck("result", &results).Error
	return results, err
}
