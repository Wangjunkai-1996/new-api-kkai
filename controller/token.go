package controller

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

type tokenAutoGroupsInput struct {
	Set    bool
	Groups []string
}

func (input *tokenAutoGroupsInput) UnmarshalJSON(data []byte) error {
	input.Set = true
	if strings.TrimSpace(string(data)) == "null" {
		input.Groups = nil
		return nil
	}
	return common.Unmarshal(data, &input.Groups)
}

type tokenRequest struct {
	ConfirmCustomGroupExit bool `json:"confirm_custom_group_exit"`
	model.Token
	AutoGroups      tokenAutoGroupsInput `json:"auto_groups"`
	CrossGroupRetry tokenRetryInput      `json:"cross_group_retry"`
	// 指针区分“未传”和显式 false：新建时未传即开启，更新时未传则保留原值。
	AllowUserQuotaQuery *bool `json:"allow_user_quota_query"`
}

type tokenResponse struct {
	VideoWebhook bool `json:"video_webhook,omitempty"`
	*model.Token
	AutoGroups []string `json:"auto_groups"`
}

func maxTokenQuota() int {
	quota, err := common.QuotaFromDecimalStrict(
		decimal.NewFromInt(1_000_000_000).Mul(decimal.NewFromFloat(common.QuotaPerUnit)),
	)
	if err != nil {
		return common.MaxQuota
	}
	return quota
}

func buildMaskedTokenResponse(token *model.Token) *tokenResponse {
	if token == nil {
		return nil
	}
	maskedToken := *token
	maskedToken.Key = token.GetMaskedKey()
	autoGroups, err := token.GetAutoGroups()
	if err != nil {
		common.SysError(common.LogText("failed to parse auto groups for token %d: %v", token.Id, err))
		autoGroups = nil
	}
	if len(autoGroups) == 0 {
		autoGroups = nil
	}
	return &tokenResponse{Token: &maskedToken, AutoGroups: autoGroups, VideoWebhook: token.TenantID == model.PlatformTenantID && service.VideoWebhookTokenEnabled(token.Id)}
}

func buildMaskedTokenResponses(tokens []*model.Token) []*tokenResponse {
	maskedTokens := make([]*tokenResponse, 0, len(tokens))
	for _, token := range tokens {
		maskedTokens = append(maskedTokens, buildMaskedTokenResponse(token))
	}
	return maskedTokens
}

func getTokenRequestUserGroup(c *gin.Context) (string, error) {
	if userGroup := common.GetContextKeyString(c, constant.ContextKeyUserGroup); userGroup != "" {
		return userGroup, nil
	}
	if userGroup := c.GetString("group"); userGroup != "" {
		return userGroup, nil
	}
	return model.GetUserGroup(c.GetInt("id"), false)
}

func validateTenantTokenGroup(c *gin.Context, group string) bool {
	tenantID := common.GetContextKeyInt64(c, constant.ContextKeyTenantID)
	if tenantID <= model.PlatformTenantID {
		return true
	}
	userGroup, err := getTokenRequestUserGroup(c)
	if err == nil {
		_, err = service.NewTenantPricingService(model.DB).ResolveTokenGroup(c.Request.Context(), tenantID, userGroup, group)
	}
	if err == nil {
		return true
	}
	if errors.Is(err, model.ErrResellerInvalidCatalog) {
		common.ApiErrorI18n(c, i18n.MsgTokenGroupInvalid)
	} else {
		common.ApiError(c, err)
	}
	return false
}

func validateTokenGroupForCreate(c *gin.Context, group string) bool {
	tenantID := common.GetContextKeyInt64(c, constant.ContextKeyTenantID)
	if tenantID > model.PlatformTenantID {
		return validateTenantTokenGroup(c, group)
	}

	userGroup, err := getTokenRequestUserGroup(c)
	if err != nil {
		common.ApiError(c, err)
		return false
	}
	if service.IsUserTokenGroupUsable(userGroup, group) {
		return true
	}
	common.ApiErrorI18n(c, i18n.MsgTokenGroupInvalid)
	return false
}

func setTokenAutoGroups(c *gin.Context, token *model.Token, groups []string) bool {
	if len(groups) == 0 {
		if err := token.SetAutoGroups(nil); err != nil {
			common.ApiError(c, err)
			return false
		}
		return true
	}

	maxCount := setting.GetMaxTokenAutoGroups()
	if len(groups) > maxCount {
		common.ApiErrorT(c, "A token can select at most {{max}} Auto groups", map[string]any{"max": maxCount})
		return false
	}

	userGroup, err := getTokenRequestUserGroup(c)
	if err != nil {
		common.ApiError(c, err)
		return false
	}
	allowed := service.GetUserAutoGroupCandidates(userGroup, token.Group)
	seen := make(map[string]struct{}, len(groups))
	for _, group := range groups {
		if _, ok := seen[group]; ok {
			common.ApiErrorT(c, "Auto group {{group}} is duplicated", map[string]any{"group": group})
			return false
		}
		seen[group] = struct{}{}
		if !common.StringsContains(allowed, group) || !ratio_setting.ContainsGroupRatio(group) {
			common.ApiErrorI18n(c, i18n.MsgTokenAutoGroupsInvalid, map[string]any{"Group": group})
			return false
		}
	}

	if err := token.SetAutoGroups(groups); err != nil {
		common.ApiError(c, err)
		return false
	}
	return true
}

func GetAllTokens(c *gin.Context) {
	userId := c.GetInt("id")
	pageInfo := common.GetPageQuery(c)
	tokens, err := model.GetAllUserTokens(userId, pageInfo.GetStartIdx(), pageInfo.GetPageSize())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	total, _ := model.CountUserTokens(userId)
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(buildMaskedTokenResponses(tokens))
	common.ApiSuccess(c, pageInfo)
}

func SearchTokens(c *gin.Context) {
	userId := c.GetInt("id")
	keyword := c.Query("keyword")
	token := c.Query("token")

	pageInfo := common.GetPageQuery(c)

	tokens, total, err := model.SearchUserTokens(userId, keyword, token, pageInfo.GetStartIdx(), pageInfo.GetPageSize())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(buildMaskedTokenResponses(tokens))
	common.ApiSuccess(c, pageInfo)
}

func GetToken(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	userId := c.GetInt("id")
	if err != nil {
		common.ApiError(c, err)
		return
	}
	token, err := model.GetTokenByIds(id, userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, buildMaskedTokenResponse(token))
}

func GetTokenModels(c *gin.Context) {
	tokenId, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}

	userId := c.GetInt("id")
	token, err := model.GetTokenByIds(tokenId, userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}

	if tenantID := common.GetContextKeyInt64(c, constant.ContextKeyTenantID); tenantID > 0 {
		if token.TenantID != tenantID {
			c.AbortWithStatus(http.StatusForbidden)
			return
		}
		user, err := model.GetUserCache(userId)
		if err != nil {
			common.ApiError(c, err)
			return
		}
		group, err := service.NewTenantPricingService(model.DB).ResolveTokenGroup(c.Request.Context(), tenantID, user.Group, token.Group)
		if err != nil {
			common.ApiError(c, err)
			return
		}
		common.SetContextKey(c, constant.ContextKeyUsingGroup, group)
		common.SetContextKey(c, constant.ContextKeyTokenModelLimitEnabled, token.ModelLimitsEnabled)
		common.SetContextKey(c, constant.ContextKeyTokenModelLimit, token.GetModelLimitsMap())
		names, err := tenantModelNames(c, true)
		if err != nil {
			common.ApiError(c, err)
			return
		}
		common.ApiSuccess(c, names)
		return
	}
	user, err := model.GetUserCache(userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}

	if token.Group == service.CustomTokenGroup {
		order, err := token.GetAutoGroups()
		if err != nil || token.TenantID != model.PlatformTenantID {
			common.ApiErrorI18n(c, i18n.MsgTokenGroupInvalid)
			return
		}
		groups := service.FilterUserTokenAutoGroups(user.Group, token.Group, order)
		policy := requestModelListPolicy(c)
		policy.limited = token.ModelLimitsEnabled
		policy.models = token.GetModelLimitsMap()
		catalog, err := loadCustomGroupCatalog(c, groups, policy)
		if err != nil {
			common.ApiError(c, err)
			return
		}
		common.ApiSuccess(c, catalog.modelNames())
		return
	}
	usableGroups := service.GetUserUsableGroups(user.Group)
	effectiveGroup := token.Group
	if effectiveGroup == "" {
		effectiveGroup = user.Group
	}

	groups := make([]string, 0)
	explicitGroupValid := token.Group == "" || service.IsAutoGroup(token.Group) || ratio_setting.ContainsGroupRatio(token.Group)
	if _, ok := usableGroups[effectiveGroup]; ok && explicitGroupValid {
		if service.IsAutoGroup(effectiveGroup) {
			groups = service.GetUserAutoGroupCandidates(user.Group, effectiveGroup)
			if token.AutoGroups != "" {
				customGroups, parseErr := token.GetAutoGroups()
				if parseErr != nil {
					common.ApiError(c, parseErr)
					return
				}
				groups = service.FilterUserTokenAutoGroups(user.Group, effectiveGroup, customGroups)
			}
		} else {
			groups = append(groups, effectiveGroup)
		}
	}

	models := make([]string, 0)
	for _, group := range groups {
		for _, modelName := range model.GetGroupEnabledModels(group) {
			if !common.StringsContains(models, modelName) {
				models = append(models, modelName)
			}
		}
	}

	if token.ModelLimitsEnabled {
		limits := token.GetModelLimitsMap()
		filteredModels := make([]string, 0, len(models))
		for _, modelName := range models {
			matchingName := ratio_setting.RoutingMatchModelName(modelName)
			if limits[matchingName] {
				filteredModels = append(filteredModels, modelName)
			}
		}
		models = filteredModels
	}

	common.ApiSuccess(c, models)
}

func GetTokenKey(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	userId := c.GetInt("id")
	if err != nil {
		common.ApiError(c, err)
		return
	}
	token, err := model.GetTokenByIds(id, userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	params := tokenAuditParams(c)
	params["id"], params["name"] = token.Id, token.Name
	common.SetContextKey(c, constant.ContextKeyTokenAuditSucceeded, true)
	common.ApiSuccess(c, gin.H{
		"key": token.GetFullKey(),
	})
}

func GetTokenStatus(c *gin.Context) {
	tokenId := c.GetInt("token_id")
	userId := c.GetInt("id")
	token, err := model.GetTokenByIds(tokenId, userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	expiredAt := token.ExpiredTime
	if expiredAt == -1 {
		expiredAt = 0
	}
	c.JSON(http.StatusOK, gin.H{
		"object":          "credit_summary",
		"total_granted":   token.RemainQuota,
		"total_used":      0, // not supported currently
		"total_available": token.RemainQuota,
		"expires_at":      expiredAt * 1000,
	})
}

func GetTokenUsage(c *gin.Context) {
	authHeader := c.GetHeader("Authorization")
	if authHeader == "" {
		c.JSON(http.StatusUnauthorized, gin.H{
			"success": false,
			"message": "No Authorization header",
		})
		return
	}

	parts := strings.Split(authHeader, " ")
	if len(parts) != 2 || strings.ToLower(parts[0]) != "bearer" {
		c.JSON(http.StatusUnauthorized, gin.H{
			"success": false,
			"message": "Invalid Bearer token",
		})
		return
	}
	tokenKey := parts[1]

	token, err := model.GetTokenByKey(strings.TrimPrefix(tokenKey, "sk-"), false)
	if err != nil {
		common.SysError(common.LogText("failed to get token by key: %s", err.Error()))
		common.ApiErrorI18n(c, i18n.MsgTokenGetInfoFailed)
		return
	}

	tokenIsValid, tokenInvalidReason := token.GetUsageValidity(common.GetTimestamp())
	var userQuota, userUsedQuota int64
	if tokenIsValid && token.AllowUserQuotaQuery {
		userQuota, err = model.GetUserQuota(token.UserId, false)
		if err != nil {
			common.SysError("failed to get user quota by token: " + err.Error())
			common.ApiErrorI18n(c, i18n.MsgTokenGetInfoFailed)
			return
		}
		userUsedQuota, err = model.GetUserUsedQuota(token.UserId)
		if err != nil {
			common.SysError("failed to get user used quota by token: " + err.Error())
			common.ApiErrorI18n(c, i18n.MsgTokenGetInfoFailed)
			return
		}
	}

	expiredAt := token.ExpiredTime
	if expiredAt == -1 {
		expiredAt = 0
	}
	generalSetting := operation_setting.GetGeneralSetting()
	data := gin.H{
		"object":                        "token_usage",
		"name":                          token.Name,
		"total_granted":                 token.RemainQuota + token.UsedQuota,
		"total_used":                    token.UsedQuota,
		"total_available":               token.RemainQuota,
		"token_total_granted":           token.RemainQuota + token.UsedQuota,
		"token_total_used":              token.UsedQuota,
		"token_total_available":         token.RemainQuota,
		"token_is_valid":                tokenIsValid,
		"token_invalid_reason":          tokenInvalidReason,
		"quota_display_type":            operation_setting.GetQuotaDisplayType(),
		"quota_per_unit":                common.QuotaPerUnit,
		"usd_exchange_rate":             operation_setting.USDExchangeRate,
		"custom_currency_exchange_rate": generalSetting.CustomCurrencyExchangeRate,
		"custom_currency_symbol":        generalSetting.CustomCurrencySymbol,
		"unlimited_quota":               token.UnlimitedQuota,
		"model_limits":                  token.GetModelLimitsMap(),
		"model_limits_enabled":          token.ModelLimitsEnabled,
		"expires_at":                    expiredAt,
	}

	// A token without this permission must not reveal wallet balances through
	// either the legacy flat response or the rc49 structured response.
	if tokenIsValid && token.AllowUserQuotaQuery {
		data["user_total_granted"] = userQuota + userUsedQuota
		data["user_total_used"] = userUsedQuota
		data["user_total_available"] = userQuota
		data["user_quota"] = gin.H{"total_available": userQuota, "total_used": userUsedQuota}
	}

	c.JSON(http.StatusOK, gin.H{
		"code":    true,
		"message": "ok",
		"data":    data,
	})
}

func AddToken(c *gin.Context) {
	request := tokenRequest{}
	err := c.ShouldBindJSON(&request)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	token := request.Token
	token.CrossGroupRetry = request.CrossGroupRetry.Value
	if len(token.Name) > 50 {
		common.ApiErrorT(c, "Token name is too long")
		return
	}
	params := tokenAuditParams(c)
	params["name"] = token.Name
	// 非无限额度时，检查额度值是否超出有效范围
	if !token.UnlimitedQuota {
		if token.RemainQuota < 0 {
			common.ApiErrorT(c, "Quota value cannot be negative")
			return
		}
		maxQuotaValue := maxTokenQuota()
		if token.RemainQuota > maxQuotaValue {
			common.ApiErrorT(c, "Quota value exceeds valid range, maximum is {{max}}", map[string]any{"max": logger.FormatQuota(maxQuotaValue)})
			return
		}
	}
	// 检查用户令牌数量是否已达上限
	maxTokens := operation_setting.GetMaxUserTokens()
	count, err := model.CountUserTokens(c.GetInt("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if int(count) >= maxTokens {
		common.ApiErrorT(c, "Maximum number of tokens reached ({{max}})", map[string]any{"max": maxTokens})
		return
	}
	if token.Group == service.CustomTokenGroup {
		token.Group = "" // Creation has no previous routing policy.
		if !applyCustomTokenGroup(c, &token, request) {
			return
		}
	} else if !validateTokenGroupForCreate(c, token.Group) {
		return
	} else if service.IsAutoGroup(token.Group) {
		if !setTokenAutoGroups(c, &token, request.AutoGroups.Groups) {
			return
		}
	} else {
		token.CrossGroupRetry = false
	}
	key, err := common.GenerateKey()
	if err != nil {
		common.ApiErrorT(c, "Failed to generate token")
		common.SysLog(common.LogText("failed to generate token key: %s", err.Error()))
		return
	}
	cleanToken := model.Token{
		UserId:             c.GetInt("id"),
		Name:               token.Name,
		Key:                key,
		CreatedTime:        common.GetTimestamp(),
		AccessedTime:       common.GetTimestamp(),
		ExpiredTime:        token.ExpiredTime,
		RemainQuota:        token.RemainQuota,
		UnlimitedQuota:     token.UnlimitedQuota,
		ModelLimitsEnabled: token.ModelLimitsEnabled,
		ModelLimits:        token.ModelLimits,
		AllowIps:           token.AllowIps,
		Group:              token.Group,
		CrossGroupRetry:    token.CrossGroupRetry,
		AutoGroups:         token.AutoGroups,
	}
	cleanToken.AllowUserQuotaQuery = request.AllowUserQuotaQuery == nil || *request.AllowUserQuotaQuery
	err = cleanToken.Insert()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	params["id"] = cleanToken.Id
	common.SetContextKey(c, constant.ContextKeyTokenAuditSucceeded, true)
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    gin.H{"id": cleanToken.Id},
	})
}

func DeleteToken(c *gin.Context) {
	id, _ := strconv.Atoi(c.Param("id"))
	userId := c.GetInt("id")
	token, err := model.GetTokenByIds(id, userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	params := tokenAuditParams(c)
	params["id"], params["name"] = token.Id, token.Name
	err = token.Delete()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.SetContextKey(c, constant.ContextKeyTokenAuditSucceeded, true)
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
	})
}

func UpdateToken(c *gin.Context) {
	userId := c.GetInt("id")
	statusOnly := c.Query("status_only")
	request := tokenRequest{}
	err := c.ShouldBindJSON(&request)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	token := request.Token
	token.CrossGroupRetry = request.CrossGroupRetry.Value
	params := tokenAuditParams(c)
	params["id"] = token.Id
	if len(token.Name) > 50 {
		common.ApiErrorT(c, "Token name is too long")
		return
	}
	if !token.UnlimitedQuota {
		if token.RemainQuota < 0 {
			common.ApiErrorT(c, "Quota value cannot be negative")
			return
		}
		maxQuotaValue := maxTokenQuota()
		if token.RemainQuota > maxQuotaValue {
			common.ApiErrorT(c, "Quota value exceeds valid range, maximum is {{max}}", map[string]any{"max": logger.FormatQuota(maxQuotaValue)})
			return
		}
	}
	cleanToken, err := model.GetTokenByIds(token.Id, userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	previous := *cleanToken
	if token.Status == common.TokenStatusEnabled {
		if cleanToken.Status == common.TokenStatusExpired && cleanToken.ExpiredTime <= common.GetTimestamp() && cleanToken.ExpiredTime != -1 {
			common.ApiErrorT(c, "Token has expired and cannot be enabled. Please modify the expiration time or set it to never expire")
			return
		}
		if cleanToken.Status == common.TokenStatusExhausted && cleanToken.RemainQuota <= 0 && !cleanToken.UnlimitedQuota {
			common.ApiErrorT(c, "Token quota is exhausted and cannot be enabled. Please modify the remaining quota or set it to unlimited")
			return
		}
	}
	if statusOnly != "" {
		if token.Status == common.TokenStatusEnabled {
			if cleanToken.Group == service.CustomTokenGroup {
				if !applyCustomTokenGroup(c, cleanToken, tokenRequest{}) {
					return
				}
			} else if !validateTenantTokenGroup(c, cleanToken.Group) {
				return
			}
		}
		cleanToken.Status = token.Status
	} else {
		if token.Group == service.CustomTokenGroup {
			if !applyCustomTokenGroup(c, cleanToken, request) {
				return
			}
		} else if previous.Group == service.CustomTokenGroup {
			if !request.ConfirmCustomGroupExit || !request.AutoGroups.Set || (!service.IsAutoGroup(token.Group) && len(request.AutoGroups.Groups) > 0) {
				common.ApiErrorI18n(c, i18n.MsgTokenGroupInvalid)
				return
			}
			if !validateTokenGroupForCreate(c, token.Group) {
				return
			}
		} else if !validateTenantTokenGroup(c, token.Group) {
			return
		}
		// If you add more fields, please also update token.Update()
		cleanToken.Name = token.Name
		cleanToken.ExpiredTime = token.ExpiredTime
		cleanToken.RemainQuota = token.RemainQuota
		cleanToken.UnlimitedQuota = token.UnlimitedQuota
		cleanToken.ModelLimitsEnabled = token.ModelLimitsEnabled
		cleanToken.ModelLimits = token.ModelLimits
		cleanToken.AllowIps = token.AllowIps
		if request.AllowUserQuotaQuery != nil {
			cleanToken.AllowUserQuotaQuery = *request.AllowUserQuotaQuery
		}
		if token.Group != service.CustomTokenGroup {
			cleanToken.Group = token.Group
			cleanToken.CrossGroupRetry = token.CrossGroupRetry
			if !service.IsAutoGroup(token.Group) {
				cleanToken.CrossGroupRetry = false
				_ = cleanToken.SetAutoGroups(nil)
			} else if request.AutoGroups.Set {
				if !setTokenAutoGroups(c, cleanToken, request.AutoGroups.Groups) {
					return
				}
			} else if previous.Group != token.Group {
				_ = cleanToken.SetAutoGroups(nil)
			}
		}
	}
	err = cleanToken.UpdateFrom(previous, statusOnly != "")
	if err != nil {
		common.ApiError(c, err)
		return
	}
	params["name"] = cleanToken.Name
	if statusOnly != "" {
		params["from"], params["to"] = previous.Status, cleanToken.Status
	} else {
		changedFields := []string{}
		for _, field := range []struct {
			name    string
			changed bool
		}{
			{"name", previous.Name != cleanToken.Name},
			{"expired_time", previous.ExpiredTime != cleanToken.ExpiredTime},
			{"remain_quota", previous.RemainQuota != cleanToken.RemainQuota},
			{"unlimited_quota", previous.UnlimitedQuota != cleanToken.UnlimitedQuota},
			{"model_limits_enabled", previous.ModelLimitsEnabled != cleanToken.ModelLimitsEnabled},
			{"model_limits", previous.ModelLimits != cleanToken.ModelLimits},
			{"allow_ips", (previous.AllowIps == nil) != (cleanToken.AllowIps == nil) ||
				(previous.AllowIps != nil && cleanToken.AllowIps != nil && *previous.AllowIps != *cleanToken.AllowIps)},
			{"allow_user_quota_query", previous.AllowUserQuotaQuery != cleanToken.AllowUserQuotaQuery},
			{"group", previous.Group != cleanToken.Group},
			{"cross_group_retry", previous.CrossGroupRetry != cleanToken.CrossGroupRetry},
			{"auto_groups", previous.AutoGroups != cleanToken.AutoGroups},
		} {
			if field.changed {
				changedFields = append(changedFields, field.name)
			}
		}
		params["changed_fields"] = changedFields
	}
	common.SetContextKey(c, constant.ContextKeyTokenAuditSucceeded, true)
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    buildMaskedTokenResponse(cleanToken),
	})
}

type TokenGroupUpdate struct {
	Group *string `json:"group"`
}

func UpdateTokenGroup(c *gin.Context) {
	tokenID, err := strconv.Atoi(c.Param("id"))
	if err != nil || tokenID <= 0 {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}

	var request TokenGroupUpdate
	if err := c.ShouldBindJSON(&request); err != nil {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	if request.Group == nil {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	group := *request.Group
	userID := c.GetInt("id")
	token, err := model.GetTokenByIds(tokenID, userID)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if group == service.CustomTokenGroup || token.Group == service.CustomTokenGroup {
		common.ApiErrorI18n(c, i18n.MsgTokenGroupInvalid)
		return
	}
	if common.GetContextKeyInt64(c, constant.ContextKeyTenantID) > model.PlatformTenantID {
		if !validateTenantTokenGroup(c, group) {
			return
		}
	} else {
		user, err := model.GetUserById(userID, false)
		if err != nil {
			common.ApiError(c, err)
			return
		}
		if !service.IsUserTokenGroupUsable(user.Group, group) {
			common.ApiErrorI18n(c, i18n.MsgTokenGroupInvalid)
			return
		}
	}

	var retryOverride *bool
	if !service.IsAutoGroup(group) {
		retryOverride = common.GetPointer(false)
	} else if group != token.Group {
		retryOverride = common.GetPointer(true)
	}
	if err := token.UpdateGroup(group, retryOverride); err != nil {
		common.ApiError(c, err)
		return
	}
	updatedToken, err := model.GetTokenByIds(tokenID, userID)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, buildMaskedTokenResponse(updatedToken))
}

type TokenBatch struct {
	Ids []int `json:"ids"`
}

func DeleteTokenBatch(c *gin.Context) {
	tokenBatch := TokenBatch{}
	if err := c.ShouldBindJSON(&tokenBatch); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	params := tokenBatchAuditParams(c, tokenBatch.Ids)
	if len(tokenBatch.Ids) == 0 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	userId := c.GetInt("id")
	count, err := model.BatchDeleteTokens(tokenBatch.Ids, userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	params["count"] = count
	common.SetContextKey(c, constant.ContextKeyTokenAuditSucceeded, true)
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    count,
	})
}

func GetTokenKeysBatch(c *gin.Context) {
	tokenBatch := TokenBatch{}
	if err := c.ShouldBindJSON(&tokenBatch); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	params := tokenBatchAuditParams(c, tokenBatch.Ids)
	if len(tokenBatch.Ids) == 0 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if len(tokenBatch.Ids) > 100 {
		common.ApiErrorT(c, "Too many items in batch request, maximum is {{max}}", map[string]any{"max": 100})
		return
	}
	userId := c.GetInt("id")
	tokens, err := model.GetTokenKeysByIds(tokenBatch.Ids, userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	keysMap := make(map[int]string)
	returnedIDs := make([]int, 0, len(tokens))
	for _, t := range tokens {
		keysMap[t.Id] = t.GetFullKey()
		returnedIDs = append(returnedIDs, t.Id)
	}
	params["count"] = len(tokens)
	params["returned_ids"] = returnedIDs
	common.SetContextKey(c, constant.ContextKeyTokenAuditSucceeded, true)
	common.ApiSuccess(c, gin.H{"keys": keysMap})
}

func GetTokenAutoGroups(c *gin.Context) {
	if common.GetContextKeyInt64(c, constant.ContextKeyTenantID) > model.PlatformTenantID {
		common.ApiSuccess(c, gin.H{"groups": []string{}, "max_count": 0})
		return
	}
	profile := c.DefaultQuery("group", "auto")
	if profile == service.CustomTokenGroup {
		user, err := model.GetUserById(c.GetInt("id"), false)
		if err != nil {
			common.ApiError(c, err)
			return
		}
		if user.TenantID != model.PlatformTenantID {
			common.ApiErrorI18n(c, i18n.MsgTokenGroupInvalid)
			return
		}
		catalog, err := loadCustomGroupCatalog(c, service.CustomTokenGroupOptions(user.Group), requestModelListPolicy(c))
		if err != nil {
			common.ApiError(c, err)
			return
		}
		// Let previews recognize the same aliases as TokenModelLimitAllows.
		catalog.ModelMatchNames = make(map[string][]string)
		for _, name := range catalog.modelNames() {
			formatted := ratio_setting.FormatMatchingModelName(name)
			if formatted != name {
				catalog.ModelMatchNames[name] = []string{formatted}
			}
			if normalized := ratio_setting.RoutingMatchModelName(name); normalized != name && normalized != formatted {
				catalog.ModelMatchNames[name] = append(catalog.ModelMatchNames[name], normalized)
			}
		}
		c.Header("Cache-Control", "no-store")
		common.ApiSuccess(c, catalog)
		return
	}
	userGroup, err := getTokenRequestUserGroup(c)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if !service.IsAutoGroup(profile) || !service.IsUserTokenGroupUsable(userGroup, profile) {
		common.ApiErrorI18n(c, i18n.MsgTokenGroupInvalid)
		return
	}
	common.ApiSuccess(c, gin.H{
		"groups":    service.GetUserAutoGroupCandidates(userGroup, profile),
		"max_count": setting.GetMaxTokenAutoGroups(),
	})
}

type tokenQuotaAdjustmentRequest struct {
	Action    string `json:"action"`
	Quota     int64  `json:"quota"`
	RequestID string `json:"request_id"`
}

func AdjustTokenQuota(c *gin.Context) {
	tokenID, err := strconv.Atoi(c.Param("id"))
	if err != nil || tokenID <= 0 {
		writeTokenQuotaAdjustmentError(c, http.StatusBadRequest, "invalid_quota_request", model.ErrTokenQuotaInvalidRequest)
		return
	}
	var request tokenQuotaAdjustmentRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		writeTokenQuotaAdjustmentError(c, http.StatusBadRequest, "invalid_quota_request", model.ErrTokenQuotaInvalidRequest)
		return
	}
	if request.Quota <= 0 || request.Quota > int64(common.MaxQuota) ||
		(request.Action != "increase" && request.Action != "decrease") ||
		request.RequestID == "" || len(request.RequestID) > 128 ||
		!model.ValidTokenQuotaRequestID(request.RequestID) {
		writeTokenQuotaAdjustmentError(c, http.StatusBadRequest, "invalid_quota_request", model.ErrTokenQuotaInvalidRequest)
		return
	}
	params := tokenAuditParams(c)
	params["id"], params["action"], params["quota"], params["request_id"] = tokenID, request.Action, request.Quota, request.RequestID
	result, err := model.AdjustTokenQuota(c.Request.Context(), model.TokenQuotaAdjustmentInput{
		UserID: c.GetInt("id"), TenantID: common.GetContextKeyInt64(c, constant.ContextKeyTenantID),
		TokenID: tokenID, Action: request.Action, Quota: request.Quota, RequestID: request.RequestID,
	})
	if err != nil {
		switch {
		case errors.Is(err, gorm.ErrRecordNotFound):
			writeTokenQuotaAdjustmentError(c, http.StatusNotFound, "token_not_found", errors.New("token not found"))
		case errors.Is(err, model.ErrTokenQuotaInvalidRequest):
			writeTokenQuotaAdjustmentError(c, http.StatusBadRequest, "invalid_quota_request", err)
		case errors.Is(err, model.ErrTokenQuotaUnlimited):
			writeTokenQuotaAdjustmentError(c, http.StatusConflict, "quota_unlimited", err)
		case errors.Is(err, model.ErrTokenQuotaInsufficient):
			writeTokenQuotaAdjustmentError(c, http.StatusConflict, "quota_insufficient", err)
		case errors.Is(err, model.ErrTokenQuotaOverflow):
			writeTokenQuotaAdjustmentError(c, http.StatusConflict, "quota_overflow", err)
		case errors.Is(err, model.ErrTokenQuotaIdempotency):
			writeTokenQuotaAdjustmentError(c, http.StatusConflict, "idempotency_conflict", err)
		default:
			writeTokenQuotaAdjustmentError(c, http.StatusServiceUnavailable, "quota_unavailable", errors.New("quota adjustment is temporarily unavailable"))
		}
		return
	}
	params["before_quota"], params["after_quota"], params["change_quota"], params["replayed"] = result.BeforeQuota, result.AfterQuota, result.ChangeQuota, result.Replayed
	common.SetContextKey(c, constant.ContextKeyTokenAuditSucceeded, true)
	common.ApiSuccess(c, result)
}

func writeTokenQuotaAdjustmentError(c *gin.Context, status int, code string, err error) {
	common.ApiErrorStatus(c, status, err, gin.H{"code": code})
}
