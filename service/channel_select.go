package service

import (
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting"
	"github.com/gin-gonic/gin"
)

func GetChannelConstraints(c *gin.Context) *dto.ChannelConstraints {
	if c == nil {
		return &dto.ChannelConstraints{}
	}
	constraints, _ := common.GetContextKeyType[*dto.ChannelConstraints](c, constant.ContextKeyChannelConstraints)
	if constraints == nil {
		constraints = &dto.ChannelConstraints{}
		common.SetContextKey(c, constant.ContextKeyChannelConstraints, constraints)
	}
	if common.GetContextKeyInt64(c, constant.ContextKeyTenantID) > 0 {
		allowed := constant.TenantTextChannelTypes()
		for _, filter := range constraints.Filters {
			if filter.Kind == dto.FilterAllowedChannelTypes && slices.Equal(filter.AllowedChannelTypes, allowed) {
				return constraints
			}
		}
		constraints.AddFilter(dto.ChannelFilter{Kind: dto.FilterAllowedChannelTypes, AllowedChannelTypes: allowed})
	}
	return constraints
}

// AppendTaskPluginIdentityFilter carries the selected plugin identity into
// channel selection while preserving the endpoint's concrete channel-type
// candidates when the router pinned a multi-endpoint generation.
func AppendTaskPluginIdentityFilter(c *gin.Context, pluginKey string) {
	if c == nil {
		return
	}
	channelTypes, pluginKeys := pinnedTaskPluginIdentities(c, pluginKey)
	filter := dto.ChannelFilter{
		Kind:                   dto.FilterTaskPluginIdentity,
		TaskPluginKey:          pluginKey,
		TaskPluginChannelTypes: channelTypes,
		TaskPluginKeys:         pluginKeys,
	}
	if c.Request != nil && c.Request.URL != nil {
		// An ordinary request may run on a plugin channel whose relay routes serve its path.
		filter.RequestPath = common.NormalizeRelayPath(c.Request.URL.Path)
	}
	GetChannelConstraints(c).AddFilter(filter)
}

func pinnedTaskPluginIdentities(c *gin.Context, expected string) ([]int, []string) {
	if c == nil || expected == "" {
		return nil, nil
	}
	// A shared host endpoint and a native route several plugins declare both
	// admit a channel of any candidate.
	var generation *jsplugin.RoutingGeneration
	var candidates []*jsplugin.LoadedPlugin
	if value, exists := c.Get(jsplugin.ContextKeyPinnedEndpoint); exists {
		if pinned, ok := value.(jsplugin.PinnedEndpoint); ok && len(pinned.Candidates) > 1 {
			generation = pinned.Generation
			for _, candidate := range pinned.Candidates {
				candidates = append(candidates, candidate.Plugin)
			}
		}
	} else if value, exists := c.Get(jsplugin.ContextKeyPinnedRoute); exists {
		if pinned, ok := value.(jsplugin.PinnedRoute); ok && len(pinned.Candidates) > 1 {
			generation = pinned.Generation
			for _, candidate := range pinned.Candidates {
				candidates = append(candidates, candidate.Plugin)
			}
		}
	}
	if generation != nil {
		expectedFound := false
		channelTypes := make([]int, 0, len(candidates))
		pluginKeys := make([]string, 0, len(candidates))
		seen := make(map[int]struct{}, len(candidates))
		for _, candidate := range candidates {
			if candidate == nil {
				continue
			}
			if candidate.Meta.Key == expected {
				expectedFound = true
			}
			pluginKeys = append(pluginKeys, candidate.Meta.Key)
			for _, channelType := range candidate.Meta.ChannelTypes {
				if channelType == 0 || channelType == constant.ChannelTypeTaskPlugin {
					continue
				}
				if _, duplicate := seen[channelType]; duplicate {
					continue
				}
				if slices.Contains(generation.PluginsByChannelType(channelType), candidate) {
					seen[channelType] = struct{}{}
					channelTypes = append(channelTypes, channelType)
				}
			}
		}
		if expectedFound {
			return channelTypes, pluginKeys
		}
	}
	value, exists := c.Get(jsplugin.ContextKeyPinnedPlugin)
	pinned, ok := value.(jsplugin.PinnedPlugin)
	if !exists || !ok || pinned.Generation == nil || pinned.Plugin == nil || pinned.Plugin.Meta.Key != expected {
		return nil, nil
	}
	channelTypes := make([]int, 0, len(pinned.Plugin.Meta.ChannelTypes))
	for _, channelType := range pinned.Plugin.Meta.ChannelTypes {
		if channelType == 0 || channelType == constant.ChannelTypeTaskPlugin {
			continue
		}
		channelTypes = append(channelTypes, channelType)
	}
	return channelTypes, []string{expected}
}

// ChannelSelectError explains why SelectChannelForRequest found no channel.
// Callers render it for their transport: the HTTP distributor localizes
// MessageID with its own helpers and the Responses WebSocket relay wraps it in
// a NewAPIError. Message is set instead of MessageID when the text is a fixed
// error code that clients match on.

type RetryParam struct {
	Ctx                *gin.Context
	TokenGroup         string
	ModelName          string
	RequestPath        string
	Retry              *int
	ExcludedChannelIDs []int
	PriorityRetry      int
	resetNextTry       bool
	LockedGroup        string
	customGroups       []string
}

func (p *RetryParam) GetRetry() int {
	if p.Retry == nil {
		return 0
	}
	return *p.Retry
}

func (p *RetryParam) SetRetry(retry int) {
	p.Retry = &retry
	p.PriorityRetry = retry
}

func (p *RetryParam) IncreaseRetry() {
	if p.resetNextTry {
		p.resetNextTry = false
		p.PriorityRetry = 0
		return
	}
	if p.Retry == nil {
		p.Retry = new(int)
	}
	*p.Retry++
}

func (p *RetryParam) ResetRetryNextTry() {
	p.resetNextTry = true
}

const customPreferredGroup = "custom_preferred_group"

// Custom group matching is independent of channel availability. An outage
// cannot turn a disabled fallback switch into permission to use a later group.
func (p *RetryParam) customModelGroups() ([]string, error) {
	c := p.Ctx
	if common.GetContextKeyInt64(c, constant.ContextKeyTenantID) != model.PlatformTenantID {
		return nil, errors.New("invalid group")
	}
	groups := GetRequestAutoGroupCandidates(c, common.GetContextKeyString(c, constant.ContextKeyUserGroup), CustomTokenGroup)
	if len(groups) == 0 {
		return nil, errors.New("no authorized groups")
	}
	configured, err := model.ConfiguredModelGroups(groups, p.ModelName)
	if err != nil || len(configured) == 0 {
		return nil, err
	}
	if p.GetRetry() == 0 {
		c.Set(customPreferredGroup, configured[0])
	}
	if !common.GetContextKeyBool(c, constant.ContextKeyTokenCrossGroupRetry) {
		configured = configured[:1]
	}
	if p.LockedGroup != "" {
		if !slices.Contains(configured, p.LockedGroup) {
			return nil, errors.New("authorized group unavailable")
		}
		return []string{p.LockedGroup}, nil
	}
	if p.GetRetry() > 0 {
		index := slices.Index(configured, common.GetContextKeyString(c, constant.ContextKeyAutoGroup))
		if index < 0 {
			return nil, errors.New("selected group unavailable")
		}
		return configured[index:], nil
	}
	return configured, nil
}

// CacheGetRandomSatisfiedChannel tries to get a random channel that satisfies the requirements.
// 尝试获取一个满足要求的随机渠道。
//
// For "auto" tokenGroup with cross-group Retry enabled:
// 对于启用了跨分组重试的 "auto" tokenGroup：
//
//   - Each group will exhaust all its priorities before moving to the next group.
//     每个分组会用完所有优先级后才会切换到下一个分组。
//
//   - Uses ContextKeyAutoGroupIndex to track current group index.
//     使用 ContextKeyAutoGroupIndex 跟踪当前分组索引。
//
//   - Uses ContextKeyAutoGroupRetryIndex to track the global Retry count when current group started.
//     使用 ContextKeyAutoGroupRetryIndex 跟踪当前分组开始时的全局重试次数。
//
//   - priorityRetry = Retry - startRetryIndex, represents the priority level within current group.
//     priorityRetry = Retry - startRetryIndex，表示当前分组内的优先级级别。
//
//   - When GetRandomSatisfiedChannel returns nil (priorities exhausted), moves to next group.
//     当 GetRandomSatisfiedChannel 返回 nil（优先级用完）时，切换到下一个分组。
//
// Example flow (2 groups, each with 2 priorities, RetryTimes=3):
// 示例流程（2个分组，每个有2个优先级，RetryTimes=3）：
//
//	Retry=0: GroupA, priority0 (startRetryIndex=0, priorityRetry=0)
//	         分组A, 优先级0
//
//	Retry=1: GroupA, priority1 (startRetryIndex=0, priorityRetry=1)
//	         分组A, 优先级1
//
//	Retry=2: GroupA exhausted → GroupB, priority0 (startRetryIndex=2, priorityRetry=0)
//	         分组A用完 → 分组B, 优先级0
//
//	Retry=3: GroupB, priority1 (startRetryIndex=2, priorityRetry=1)
//	         分组B, 优先级1
func CacheGetRandomSatisfiedChannel(param *RetryParam) (*model.Channel, string, error) {
	if tenantID := common.GetContextKeyInt64(param.Ctx, constant.ContextKeyTenantID); tenantID > 0 {
		entry, err := ResolveTenantRequestCatalog(param.Ctx.Request.Context(), tenantID, param.ModelName, param.TokenGroup)
		if err != nil {
			return nil, param.TokenGroup, err
		}
		// An accepted quote cannot move to a newly configured supply group.
		if entry.SalesGroup != param.TokenGroup {
			return nil, param.TokenGroup, model.ErrResellerInvalidCatalog
		}
	}
	var channel *model.Channel
	var err error
	selectGroup := param.TokenGroup
	userGroup := common.GetContextKeyString(param.Ctx, constant.ContextKeyUserGroup)
	allowedChannelTypes := channelTypesForRequest(param.Ctx)
	filters := append([]dto.ChannelFilter(nil), GetChannelConstraints(param.Ctx).Filters...)
	if param.RequestPath != "" {
		filters = append(filters, dto.ChannelFilter{Kind: dto.FilterRequestPath, RequestPath: param.RequestPath})
	}
	if len(allowedChannelTypes) > 0 {
		filters = append(filters, dto.ChannelFilter{Kind: dto.FilterAllowedChannelTypes, AllowedChannelTypes: allowedChannelTypes})
	}
	if len(param.ExcludedChannelIDs) > 0 {
		filters = append(filters, dto.ChannelFilter{Kind: dto.FilterExcludedChannels, ExcludedChannelIDs: param.ExcludedChannelIDs})
	}
	affinityRetryOffset := param.Ctx.GetInt(ginKeyChannelAffinityRetryOffset)

	if param.TokenGroup == CustomTokenGroup {
		groups := param.customGroups
		if groups == nil {
			groups, err = param.customModelGroups()
			if err != nil {
				return nil, "", err
			}
		}
		// Failed channel IDs are excluded from the request. Always select
		// the highest remaining priority without resetting the global budget.
		for _, group := range groups {
			channel, err = model.GetRandomSatisfiedChannel(group, param.ModelName, 0, filters)
			if err != nil {
				return nil, group, err
			}
			if channel != nil {
				common.SetContextKey(param.Ctx, constant.ContextKeyAutoGroup, group)
				return channel, group, nil
			}
		}
		return nil, "", nil
	}
	if setting.IsAutoGroup(param.TokenGroup) {
		autoGroups := GetRequestAutoGroupCandidates(param.Ctx, userGroup, param.TokenGroup)
		if len(autoGroups) == 0 {
			return nil, param.TokenGroup, errors.New("auto groups is not enabled")
		}

		// startGroupIndex: the group index to start searching from
		// startGroupIndex: 开始搜索的分组索引
		startGroupIndex := 0
		crossGroupRetry := common.GetContextKeyBool(param.Ctx, constant.ContextKeyTokenCrossGroupRetry)

		if lastGroupIndex, exists := common.GetContextKey(param.Ctx, constant.ContextKeyAutoGroupIndex); exists {
			if idx, ok := lastGroupIndex.(int); ok {
				startGroupIndex = idx
			}
		}

		// A later group can still serve the model after an earlier lookup fails.
		var lookupErr error
		for i := startGroupIndex; i < len(autoGroups); i++ {
			autoGroup := autoGroups[i]
			// Calculate priorityRetry for current group
			// 计算当前分组的 priorityRetry
			groupRetry := param.GetRetry()
			// A new group starts from its highest priority without the affinity offset.
			if i > startGroupIndex {
				groupRetry = 0
			}
			priorityRetry := max(groupRetry-affinityRetryOffset, 0)
			if len(param.ExcludedChannelIDs) > 0 {
				priorityRetry = param.PriorityRetry
			}
			logger.LogDebug(param.Ctx, "Auto selecting group: %s, priorityRetry: %d", autoGroup, priorityRetry)

			channel, err = model.GetRandomSatisfiedChannel(
				autoGroup, param.ModelName, priorityRetry, filters,
			)
			if err != nil {
				lookupErr = err
			}
			if channel == nil || err != nil {
				_, selectedBefore := common.GetContextKey(param.Ctx, constant.ContextKeyAutoGroup)
				if !crossGroupRetry && (selectedBefore || len(param.ExcludedChannelIDs) > 0) {
					return nil, autoGroup, err
				}
				// Current group has no available channel for this model, try next group
				// 当前分组没有该模型的可用渠道，尝试下一个分组
				logger.LogDebug(param.Ctx, "No available channel in group %s for model %s at priorityRetry %d, trying next group", autoGroup, param.ModelName, priorityRetry)
				// 重置状态以尝试下一个分组
				common.SetContextKey(param.Ctx, constant.ContextKeyAutoGroupIndex, i+1)
				common.SetContextKey(param.Ctx, constant.ContextKeyAutoGroupRetryIndex, 0)
				// Reset retry counter so outer loop can continue for next group
				// 重置重试计数器，以便外层循环可以为下一个分组继续
				param.SetRetry(0)
				affinityRetryOffset = 0
				param.Ctx.Set(ginKeyChannelAffinityRetryOffset, 0)
				continue
			}
			selectGroup = autoGroup
			common.SetContextKey(param.Ctx, constant.ContextKeyAutoGroup, autoGroup)
			logger.LogDebug(param.Ctx, "Auto selected group: %s", autoGroup)

			// Prepare state for next retry
			// 为下一次重试准备状态
			if crossGroupRetry && groupRetry >= common.RetryTimes {
				// Current group has exhausted all retries, prepare to switch to next group
				// This request still uses current group, but next retry will use next group
				// 当前分组已用完所有重试次数，准备切换到下一个分组
				// 本次请求仍使用当前分组，但下次重试将使用下一个分组
				logger.LogDebug(param.Ctx, "Current group %s retries exhausted (groupRetry=%d >= RetryTimes=%d), preparing switch to next group for next retry", autoGroup, groupRetry, common.RetryTimes)
				common.SetContextKey(param.Ctx, constant.ContextKeyAutoGroupIndex, i+1)
				// Reset retry counter so outer loop can continue for next group
				// 重置重试计数器，以便外层循环可以为下一个分组继续
				param.SetRetry(0)
				param.ResetRetryNextTry()
				param.Ctx.Set(ginKeyChannelAffinityRetryOffset, 0)
			} else {
				// Stay in current group, save current state
				// 保持在当前分组，保存当前状态
				common.SetContextKey(param.Ctx, constant.ContextKeyAutoGroupIndex, i)
			}
			break
		}
		if channel == nil && lookupErr != nil {
			return nil, param.TokenGroup, lookupErr
		}
	} else {
		priorityRetry := param.GetRetry()
		if len(param.ExcludedChannelIDs) > 0 {
			priorityRetry = param.PriorityRetry
		}
		channel, err = model.GetRandomSatisfiedChannel(
			param.TokenGroup, param.ModelName, max(priorityRetry-affinityRetryOffset, 0), filters,
		)
		if err != nil {
			return nil, param.TokenGroup, err
		}
	}
	if channel == nil && len(allowedChannelTypes) > 0 && len(param.ExcludedChannelIDs) == 0 {
		return nil, selectGroup, ErrNoChannelSupportsImageReferences
	}
	return channel, selectGroup, nil
}

// ChannelSelectError explains why SelectChannelForRequest found no channel.
// Callers render it for their transport: the HTTP distributor localizes
// MessageID with its own helpers and the Responses WebSocket relay wraps it in
// a NewAPIError. Message is set instead of MessageID when the text is a fixed
// error code that clients match on.
type ChannelSelectError struct {
	StatusCode int
	Code       types.ErrorCode
	MessageID  string
	Params     map[string]any
	Message    string
	// FilterKind and Channel identify a candidate rejected by request filters.
	FilterKind dto.ChannelFilterKind
	Channel    *model.Channel
	// NoAvailableChannel lets the distributor log any plugins claiming the model.
	NoAvailableChannel bool
}

// SelectChannelForRequest resolves the channel for one attempt with the rules
// shared by the HTTP distributor and the Responses WebSocket relay: a pinned
// channel wins, then session affinity (first attempt only), then a random
// eligible channel; every candidate must satisfy the request's channel
// filters. The group the channel was chosen from is returned for auto-group
// callers. The caller still applies SetupContextForSelectedChannel.
func SelectChannelForRequest(c *gin.Context, modelName string, retry *RetryParam) (*model.Channel, string, *ChannelSelectError) {
	tenantID := common.GetContextKeyInt64(c, constant.ContextKeyTenantID)
	custom := retry.TokenGroup == CustomTokenGroup
	if custom {
		groups, err := retry.customModelGroups()
		if err != nil {
			return nil, "", &ChannelSelectError{StatusCode: http.StatusServiceUnavailable, Code: types.ErrorCodeGetChannelFailed, Message: "custom group routing unavailable"}
		}
		if len(groups) == 0 {
			return nil, "", &ChannelSelectError{StatusCode: http.StatusNotFound, Code: types.ErrorCodeModelNotFound, MessageID: i18n.MsgDistributorModelNotFound, Params: map[string]any{"Group": retry.TokenGroup, "Model": modelName}, NoAvailableChannel: true}
		}
		retry.customGroups = groups
		defer func() { retry.customGroups = nil }()
	}
	if tenantID > 0 {
		entry, err := ResolveTenantRequestCatalog(c.Request.Context(), tenantID, modelName, retry.TokenGroup)
		if err != nil {
			return nil, "", &ChannelSelectError{StatusCode: http.StatusForbidden, Code: types.ErrorCodeModelNotFound, Message: "tenant model is unavailable"}
		}
		retry.TokenGroup = entry.SalesGroup
		common.SetContextKey(c, constant.ContextKeyUsingGroup, entry.SalesGroup)
		common.SetContextKey(c, constant.ContextKeyTokenGroup, entry.SalesGroup)
	}
	constraints := GetChannelConstraints(c)
	if pin, found, overridden := constraints.ResolvedPin(); found {
		for _, lost := range overridden {
			logger.LogWarn(c, common.LogText(
				"channel pin overridden: winning_source=%s winning_channel_id=%d overridden_source=%s overridden_channel_id=%d",
				pin.Source, pin.ChannelId, lost.Source, lost.ChannelId,
			))
		}
		if tenantID > 0 && !model.IsChannelEnabledForGroupModel(retry.TokenGroup, modelName, pin.ChannelId) {
			return nil, "", &ChannelSelectError{StatusCode: http.StatusForbidden, Code: types.ErrorCodeModelNotFound, Message: "tenant channel is unavailable"}
		}
		channel, err := model.CacheGetChannel(pin.ChannelId)
		if err != nil {
			return nil, "", pinnedChannelUnavailable(pin, http.StatusBadRequest, i18n.MsgDistributorInvalidChannelId)
		}
		if channel == nil || channel.Status != common.ChannelStatusEnabled {
			return nil, "", pinnedChannelUnavailable(pin, http.StatusForbidden, i18n.MsgDistributorChannelDisabled)
		}
		if !ChannelMeetsRequestCapabilities(c, channel) {
			return nil, "", &ChannelSelectError{StatusCode: http.StatusServiceUnavailable, Code: types.ErrorCodeModelNotFound, MessageID: i18n.MsgDistributorGetChannelFailed, Params: map[string]any{"Group": retry.TokenGroup, "Model": modelName, "Error": ErrNoChannelSupportsImageReferences.Error()}}
		}
		if ok, kind := model.ChannelSatisfiesFilters(channel, modelName, constraints.Filters); !ok {
			return nil, "", &ChannelSelectError{
				StatusCode: http.StatusBadRequest, Code: types.ErrorCode(kind), MessageID: i18n.MsgDistributorNoAvailableChannel,
				Params:     map[string]any{"Group": common.GetContextKeyString(c, constant.ContextKeyUsingGroup), "Model": modelName},
				FilterKind: kind, Channel: channel,
			}
		}
		if custom {
			tasks, _ := common.GetContextKeyType[[]*model.Task](c, constant.ContextKeyOriginTasks)
			for _, group := range retry.customGroups {
				if !model.IsChannelEnabledForGroupModel(group, modelName, channel.Id) {
					continue
				}
				if slices.ContainsFunc(tasks, func(task *model.Task) bool {
					return task == nil || task.Group != group || task.ChannelId != channel.Id
				}) {
					continue
				}
				common.SetContextKey(c, constant.ContextKeyAutoGroup, group)
				return channel, group, nil
			}
			return nil, "", &ChannelSelectError{StatusCode: http.StatusForbidden, Code: types.ErrorCodeAccessDenied, Message: "channel not authorized for group and model"}
		}
		return channel, "", nil
	}

	usingGroup := retry.TokenGroup
	var channel *model.Channel
	var selectGroup string
	if retry.GetRetry() == 0 {
		if preferredChannelID, found := GetPreferredChannelByAffinity(c, modelName, usingGroup); found {
			affinityUsable := false
			preferred, err := model.CacheGetChannel(preferredChannelID)
			affinitySatisfied := false
			capabilityMismatch := err == nil && preferred != nil && !ChannelMeetsRequestCapabilities(c, preferred)
			if !capabilityMismatch && err == nil && preferred != nil && preferred.Status == common.ChannelStatusEnabled {
				affinitySatisfied, _ = model.ChannelSatisfiesFilters(preferred, modelName, constraints.Filters)
			}
			if affinitySatisfied {
				if IsTokenRoutingGroup(usingGroup) {
					var candidates []string
					if custom {
						candidates = retry.customGroups
						if RequestPolicy(c).SessionMode != "strict" {
							candidates = candidates[:1]
						}
					} else {
						candidates = GetRequestAutoGroupCandidates(c, common.GetContextKeyString(c, constant.ContextKeyUserGroup), usingGroup)
					}
					for groupIndex, g := range candidates {
						if model.IsChannelEnabledForGroupModel(g, modelName, preferred.Id) {
							selectGroup = g
							common.SetContextKey(c, constant.ContextKeyAutoGroup, g)
							common.SetContextKey(c, constant.ContextKeyAutoGroupIndex, groupIndex)
							channel = preferred
							affinityUsable = true
							MarkChannelAffinityUsed(c, g, preferred.Id)
							break
						}
					}
				} else if model.IsChannelEnabledForGroupModel(usingGroup, modelName, preferred.Id) {
					channel = preferred
					selectGroup = usingGroup
					affinityUsable = true
					MarkChannelAffinityUsed(c, usingGroup, preferred.Id)
				}
			}
			// Compare against the saved groups, not the filtered candidates:
			// outages, permission changes and retry limits must not relax strict binding.
			outsideSelection := false
			if custom && !affinityUsable && retry.LockedGroup == "" && err == nil && preferred != nil {
				saved, _ := common.GetContextKeyType[[]string](c, constant.ContextKeyTokenAutoGroups)
				groups := preferred.GetGroups()
				outsideSelection = len(saved) > 0 && len(groups) > 0 && !slices.ContainsFunc(groups, func(group string) bool {
					return slices.Contains(saved, group)
				})
			}
			if outsideSelection {
				ClearCurrentChannelAffinityCache(c)
				// A fresh selection still follows the session rule on upstream failure.
				c.Set(ginKeyChannelAffinitySkipRetry, RequestPolicy(c).SessionMode == "strict")
			} else if !affinityUsable && !capabilityMismatch && !ShouldKeepChannelAffinityOnChannelDisabled() {
				ClearCurrentChannelAffinityCache(c)
			}
			if !affinityUsable && !outsideSelection && RequestPolicy(c).SessionMode == "strict" {
				RequestPolicy(c).AddEvent(PolicyEvent{ChannelID: preferredChannelID, Decision: PolicyDecision{Action: "stop", Reason: "strict_session_binding_unavailable", Source: "session_rule"}})
				return nil, "", &ChannelSelectError{StatusCode: http.StatusServiceUnavailable, Message: "strict_session_binding_unavailable"}
			}
		}
	}

	if channel == nil {
		var err error
		var configured bool
		channel, selectGroup, err = CacheGetRandomSatisfiedChannel(retry)
		if custom {
			configured = true
		} else if channel == nil && err == nil {
			groups := []string{usingGroup}
			if setting.IsAutoGroup(usingGroup) {
				groups = GetRequestAutoGroupCandidates(c, common.GetContextKeyString(c, constant.ContextKeyUserGroup), usingGroup)
			}
			configured, err = model.IsModelConfiguredForGroups(groups, modelName)
		}
		if err != nil {
			showGroup := usingGroup
			if setting.IsAutoGroup(usingGroup) {
				showGroup = fmt.Sprintf("%s(%s)", usingGroup, selectGroup)
			}
			return nil, selectGroup, &ChannelSelectError{
				StatusCode: http.StatusServiceUnavailable, Code: types.ErrorCodeModelNotFound, MessageID: i18n.MsgDistributorGetChannelFailed,
				Params: map[string]any{"Group": showGroup, "Model": modelName, "Error": err.Error()},
			}
		}
		if channel == nil {
			status, messageID := http.StatusNotFound, i18n.MsgDistributorModelNotFound
			if configured {
				status, messageID = http.StatusServiceUnavailable, i18n.MsgDistributorNoAvailableChannel
			}
			return nil, selectGroup, &ChannelSelectError{
				StatusCode: status, Code: types.ErrorCodeModelNotFound, MessageID: messageID,
				Params: map[string]any{"Group": usingGroup, "Model": modelName}, NoAvailableChannel: true,
			}
		}
	}
	if ok, kind := model.ChannelSatisfiesFilters(channel, modelName, constraints.Filters); !ok {
		return nil, selectGroup, &ChannelSelectError{
			StatusCode: http.StatusServiceUnavailable, Code: types.ErrorCodeModelNotFound, MessageID: i18n.MsgDistributorNoAvailableChannel,
			Params:     map[string]any{"Group": common.GetContextKeyString(c, constant.ContextKeyUsingGroup), "Model": modelName},
			FilterKind: kind, Channel: channel, NoAvailableChannel: true,
		}
	}
	return channel, selectGroup, nil
}

// Origin-task pins report a fixed code so task polling can tell a retired
// channel from a malformed request.
func pinnedChannelUnavailable(pin dto.ChannelPin, statusCode int, messageID string) *ChannelSelectError {
	if pin.Source == dto.PinSourceOriginTask {
		return &ChannelSelectError{StatusCode: http.StatusBadRequest, Code: "origin_task_channel_disabled", Message: "origin_task_channel_disabled"}
	}
	return &ChannelSelectError{StatusCode: statusCode, MessageID: messageID}
}

// AppendUsedChannel records an attempted channel in the request's channel
// trail, which the retry log and the consume log's admin_info both read.
func AppendUsedChannel(c *gin.Context, channelID int) {
	c.Set("use_channel", append(c.GetStringSlice("use_channel"), fmt.Sprintf("%d", channelID)))
}
