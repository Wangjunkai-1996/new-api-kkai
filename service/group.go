package service

import (
	"math"
	"sort"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/gin-gonic/gin"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
)

func GetUserUsableGroups(userGroup string) map[string]string {
	groupsCopy := setting.GetUserUsableGroupsCopy()
	if userGroup != "" {
		specialSettings, b := ratio_setting.GetGroupRatioSetting().GroupSpecialUsableGroup.Get(userGroup)
		if b {
			// 处理特殊可用分组
			for specialGroup, desc := range specialSettings {
				if strings.HasPrefix(specialGroup, "-:") {
					// 移除分组
					groupToRemove := strings.TrimPrefix(specialGroup, "-:")
					delete(groupsCopy, groupToRemove)
				} else if strings.HasPrefix(specialGroup, "+:") {
					// 添加分组
					groupToAdd := strings.TrimPrefix(specialGroup, "+:")
					groupsCopy[groupToAdd] = desc
				} else {
					// 直接添加分组
					groupsCopy[specialGroup] = desc
				}
			}
		}
		// 如果userGroup不在UserUsableGroups中，返回UserUsableGroups + userGroup。
		// 描述是英文源文本，由 web 控制台翻译；管理员配置的描述原样显示。
		if _, ok := groupsCopy[userGroup]; !ok {
			groupsCopy[userGroup] = "User group"
		}
	}
	return groupsCopy
}

func GroupInUserUsableGroups(userGroup, groupName string) bool {
	_, ok := GetUserUsableGroups(userGroup)[groupName]
	return ok
}

// IsUserTokenGroupUsable reports whether a token may explicitly use group.
// Empty means that the token follows the user's current group.
func IsUserTokenGroupUsable(userGroup, group string) bool {
	if group == CustomTokenGroup {
		return false
	}
	if group == "" {
		return true
	}
	if IsAutoGroup(group) {
		for _, autoGroup := range GetUserAutoGroups(userGroup) {
			if autoGroup == group {
				return true
			}
		}
		return false
	}
	if !GroupInUserUsableGroups(userGroup, group) {
		return false
	}
	return ratio_setting.ContainsGroupRatio(group)
}

// GetUserAutoGroup 根据用户分组获取自动分组设置
func GetUserAutoGroup(userGroup string) []string {
	return GetUserAutoGroupCandidates(userGroup, "auto")
}

// GetUserAutoGroupCandidates returns the configured candidate order for a
// virtual auto group, filtered by the user's usable groups.
func GetUserAutoGroupCandidates(userGroup, autoGroup string) []string {
	if !setting.IsAutoGroup(autoGroup) {
		return []string{}
	}
	usableGroups := GetUserUsableGroups(userGroup)
	candidates := setting.GetAutoGroupCandidates(autoGroup)
	result := make([]string, 0, len(candidates))
	for _, group := range candidates {
		if group == CustomTokenGroup || setting.ContainsAutoGroupProfile(group) {
			continue
		}
		if _, ok := usableGroups[group]; ok {
			result = append(result, group)
		}
	}
	return result
}

// GetUserAutoGroups returns virtual auto groups the user is allowed to use.
func GetUserAutoGroups(userGroup string) []string {
	usableGroups := GetUserUsableGroups(userGroup)
	result := make([]string, 0, len(setting.GetAutoGroupProfilesCopy())+1)
	for _, autoGroup := range setting.GetAutoGroupNames() {
		if _, ok := usableGroups[autoGroup]; ok {
			result = append(result, autoGroup)
		}
	}
	return result
}

func IsAutoGroup(group string) bool {
	return setting.IsAutoGroup(group)
}

// GetUserGroupRatio 获取用户使用某个分组的倍率
// userGroup 用户分组
// group 需要获取倍率的分组
func GetUserGroupRatio(userGroup, group string) float64 {
	ratio, ok := ratio_setting.GetGroupGroupRatio(userGroup, group)
	if ok {
		return ratio
	}
	return ratio_setting.GetGroupRatio(group)
}

func GetGroupsEnabledModels(groups []string) []string {
	seen := make(map[string]struct{})
	models := make([]string, 0)
	for _, group := range groups {
		for _, modelName := range model.GetGroupEnabledModels(group) {
			if _, ok := seen[modelName]; !ok {
				seen[modelName] = struct{}{}
				models = append(models, modelName)
			}
		}
	}
	return models
}

// FilterUserTokenAutoGroups preserves a token's order within the current profile
// and permissions. An emptied explicit list must never fall back to global Auto.
func FilterUserTokenAutoGroups(userGroup, profile string, groups []string) []string {
	if profile == CustomTokenGroup {
		if len(groups) == 0 || ratio_setting.ContainsGroupRatio(CustomTokenGroup) {
			return []string{}
		}
		usable := GetUserUsableGroups(userGroup)
		seen := make(map[string]bool, len(groups))
		filtered := make([]string, 0, len(groups))
		limit := setting.GetMaxTokenAutoGroups()
		for _, group := range groups {
			if seen[group] || strings.TrimSpace(group) == "" || IsTokenRoutingGroup(group) {
				return []string{}
			}
			seen[group] = true
			if len(filtered) < limit && customGroupAllowed(usable, userGroup, group) {
				filtered = append(filtered, group)
			}
		}
		return filtered
	}
	allowed := GetUserAutoGroupCandidates(userGroup, profile)
	maxCount := setting.GetMaxTokenAutoGroups()
	filtered := make([]string, 0, min(len(groups), maxCount))
	seen := make(map[string]bool, len(groups))
	for _, group := range groups {
		if seen[group] || !common.StringsContains(allowed, group) {
			continue
		}
		seen[group] = true
		filtered = append(filtered, group)
		if len(filtered) == maxCount {
			break
		}
	}
	return filtered
}

// GetRequestAutoGroupCandidates resolves inherited versus explicit per-token
// routing consistently for normal selection and affinity restoration.
func GetRequestAutoGroupCandidates(c *gin.Context, userGroup, profile string) []string {
	value, exists := common.GetContextKey(c, constant.ContextKeyTokenAutoGroups)
	if !exists {
		return GetUserAutoGroupCandidates(userGroup, profile)
	}
	groups, ok := value.([]string)
	if !ok {
		return []string{}
	}
	return FilterUserTokenAutoGroups(userGroup, profile, groups)
}

const CustomTokenGroup = common.CustomTokenGroup

func IsTokenRoutingGroup(group string) bool {
	return group == CustomTokenGroup || IsAutoGroup(group)
}

func customGroupAllowed(usable map[string]string, userGroup, group string) bool {
	if _, ok := usable[group]; !ok || group == VideoStudioTokenGroup || group == ImageStudioTokenGroup || !ratio_setting.ContainsGroupRatio(group) {
		return false
	}
	ratio := GetUserGroupRatio(userGroup, group)
	return ratio >= 0 && !math.IsNaN(ratio) && !math.IsInf(ratio, 0)
}

// CustomTokenGroupOptions is for the editor only. Requests must use the explicit
// order on the key, even when that order is empty or has lost all permissions.
func CustomTokenGroupOptions(userGroup string) []string {
	groups := []string{}
	if ratio_setting.ContainsGroupRatio(CustomTokenGroup) {
		return groups
	}
	usable := GetUserUsableGroups(userGroup)
	for group := range usable {
		if strings.TrimSpace(group) != "" && !IsTokenRoutingGroup(group) && customGroupAllowed(usable, userGroup, group) {
			groups = append(groups, group)
		}
	}
	sort.Strings(groups)
	return groups
}
