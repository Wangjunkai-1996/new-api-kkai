package model

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/bytedance/gopkg/util/gopool"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type Token struct {
	Id                  int            `json:"id"`
	UserId              int            `json:"user_id" gorm:"index"`
	TenantID            int64          `json:"-" gorm:"type:bigint;not null;default:0;index"`
	Key                 string         `json:"key" gorm:"type:varchar(128);uniqueIndex"`
	Status              int            `json:"status" gorm:"default:1"`
	Name                string         `json:"name" gorm:"index" `
	CreatedTime         int64          `json:"created_time" gorm:"bigint"`
	AccessedTime        int64          `json:"accessed_time" gorm:"bigint"`
	ExpiredTime         int64          `json:"expired_time" gorm:"bigint;default:-1"` // -1 means never expired
	RemainQuota         int            `json:"remain_quota" gorm:"default:0"`
	UnlimitedQuota      bool           `json:"unlimited_quota"`
	ModelLimitsEnabled  bool           `json:"model_limits_enabled"`
	ModelLimits         string         `json:"model_limits" gorm:"type:text"`
	AllowIps            *string        `json:"allow_ips" gorm:"default:''"`
	UsedQuota           int            `json:"used_quota" gorm:"default:0"` // used quota
	Group               string         `json:"group" gorm:"default:''"`
	CrossGroupRetry     bool           `json:"cross_group_retry"` // 跨分组重试，适用于 Auto 和自定义聚合分组
	AllowUserQuotaQuery bool           `json:"allow_user_quota_query" gorm:"not null;default:false"`
	AutoGroups          string         `json:"-" gorm:"type:text"`
	DeletedAt           gorm.DeletedAt `gorm:"index"`
	CacheMAC            string         `json:"-" gorm:"-"`
	CacheExpiresAt      int64          `json:"-" gorm:"-"`
}

// BeforeCreate snapshots the owner's tenant for token-side authorization and
// reporting. Legacy fixtures without a corresponding user keep tenant 0;
// production token creation always has an existing owner row.
func (token *Token) BeforeCreate(tx *gorm.DB) error {
	if token == nil || token.TenantID != 0 || token.UserId <= 0 || tx == nil {
		return nil
	}
	var user User
	if err := tx.Select("tenant_id").First(&user, token.UserId).Error; err == nil {
		token.TenantID = user.TenantID
	}
	return nil
}

// InitializeTokenTenantIDs backfills the tenant snapshot for legacy tokens
// after the column is added. It intentionally uses GORM updates so the same
// migration works with SQLite, MySQL, and PostgreSQL.
func InitializeTokenTenantIDs() error {
	if DB == nil {
		return errors.New("database is not initialized")
	}
	var owners []User
	if err := DB.Select("id", "tenant_id").Where("tenant_id <> ?", PlatformTenantID).Find(&owners).Error; err != nil {
		return err
	}
	for _, owner := range owners {
		if err := DB.Model(&Token{}).Where("user_id = ? AND tenant_id = ?", owner.Id, PlatformTenantID).Update("tenant_id", owner.TenantID).Error; err != nil {
			return err
		}
	}
	return nil
}

func (token *Token) GetAutoGroups() ([]string, error) {
	if token == nil || token.AutoGroups == "" {
		return nil, nil
	}
	var groups []string
	if err := common.UnmarshalJsonStr(token.AutoGroups, &groups); err != nil {
		return nil, err
	}
	return groups, nil
}

func (token *Token) SetAutoGroups(groups []string) error {
	if token == nil {
		return errors.New("token is nil")
	}
	if len(groups) == 0 {
		token.AutoGroups = ""
		return nil
	}
	data, err := common.Marshal(groups)
	if err != nil {
		return err
	}
	token.AutoGroups = string(data)
	return nil
}

func (token *Token) Clean() {
	token.Key = ""
}

func MaskTokenKey(key string) string {
	if key == "" {
		return ""
	}
	if len(key) <= 4 {
		return strings.Repeat("*", len(key))
	}
	if len(key) <= 8 {
		return key[:2] + "****" + key[len(key)-2:]
	}
	return key[:4] + "**********" + key[len(key)-4:]
}

const (
	TokenUsageInvalidReasonStatusUnavailable = "token_status_unavailable"
	TokenUsageInvalidReasonDisabled          = "token_disabled"
	TokenUsageInvalidReasonExpired           = "token_expired"
	TokenUsageInvalidReasonExhausted         = "token_exhausted"
)

// GetUsageValidity reports whether a token may expose its owner's balance to
// a read-only usage client. It does not mutate token state.
func (token *Token) GetUsageValidity(now int64) (bool, string) {
	if token == nil {
		return false, TokenUsageInvalidReasonStatusUnavailable
	}

	switch token.Status {
	case common.TokenStatusEnabled:
	case common.TokenStatusDisabled:
		return false, TokenUsageInvalidReasonDisabled
	case common.TokenStatusExpired:
		return false, TokenUsageInvalidReasonExpired
	case common.TokenStatusExhausted:
		return false, TokenUsageInvalidReasonExhausted
	default:
		return false, TokenUsageInvalidReasonStatusUnavailable
	}

	if token.ExpiredTime != -1 && token.ExpiredTime < now {
		return false, TokenUsageInvalidReasonExpired
	}
	if !token.UnlimitedQuota && token.RemainQuota <= 0 {
		return false, TokenUsageInvalidReasonExhausted
	}
	return true, ""
}

func (token *Token) GetFullKey() string {
	return token.Key
}

func (token *Token) GetMaskedKey() string {
	return MaskTokenKey(token.Key)
}

func (token *Token) GetIpLimits() []string {
	// delete empty spaces
	//split with \n
	ipLimits := make([]string, 0)
	if token.AllowIps == nil {
		return ipLimits
	}
	cleanIps := strings.ReplaceAll(*token.AllowIps, " ", "")
	if cleanIps == "" {
		return ipLimits
	}
	ips := strings.Split(cleanIps, "\n")
	for _, ip := range ips {
		ip = strings.TrimSpace(ip)
		ip = strings.ReplaceAll(ip, ",", "")
		if ip != "" {
			ipLimits = append(ipLimits, ip)
		}
	}
	return ipLimits
}

func GetAllUserTokens(userId int, startIdx int, num int) ([]*Token, error) {
	var tokens []*Token
	var err error
	err = DB.Where("user_id = ?", userId).Order("id desc").Limit(num).Offset(startIdx).Find(&tokens).Error
	return tokens, err
}

// sanitizeLikePattern 校验并清洗用户输入的 LIKE 搜索模式。
// 规则：
//  1. 转义 ! 和 _（使用 ! 作为 ESCAPE 字符，兼容 MySQL/PostgreSQL/SQLite）
//  2. 连续的 % 合并为单个 %
//  3. 最多允许 2 个 %
//  4. 含 % 时（模糊搜索），去掉 % 后关键词长度必须 >= 2
//  5. 不含 % 时按精确匹配
func sanitizeLikePattern(input string) (string, error) {
	// 1. 先转义 ESCAPE 字符 ! 自身，再转义 _
	//    使用 ! 而非 \ 作为 ESCAPE 字符，避免 MySQL 中反斜杠的字符串转义问题
	input = strings.ReplaceAll(input, "!", "!!")
	input = strings.ReplaceAll(input, `_`, `!_`)

	if err := validateLikePattern(input); err != nil {
		return "", err
	}

	// 5. 无 % 时，精确全匹配
	return input, nil
}

func validateLikePattern(input string) error {
	// 1. 连续的 % 直接拒绝
	if strings.Contains(input, "%%") {
		return common.NewMessage("The search pattern cannot contain consecutive % wildcards")
	}

	// 2. 统计 % 数量，不得超过 2
	count := strings.Count(input, "%")
	if count > 2 {
		return common.NewMessage("The search pattern can contain at most 2 % wildcards")
	}

	// 3. 含 % 时，去掉 % 后关键词长度必须 >= 2
	if count > 0 {
		stripped := strings.ReplaceAll(input, "%", "")
		if len(stripped) < 2 {
			return common.NewMessage("Fuzzy search keywords must be at least 2 characters long")
		}
	}

	return nil
}

const searchHardLimit = 100

type TokenSearch struct {
	Keyword    string   `json:"keyword"`
	Token      string   `json:"token"`
	Query      string   `json:"q" binding:"max=256"`
	Status     []int    `json:"status" binding:"max=4,dive,oneof=1 2 3 4"`
	Route      string   `json:"route" binding:"omitempty,oneof=single custom"`
	Attention  bool     `json:"attention"`
	GroupNames []string `json:"-"`
}

func SearchUserTokens(userId int, filter TokenSearch, offset int, limit int) (tokens []*Token, total int64, err error) {
	// model 层强制截断
	if limit <= 0 || limit > searchHardLimit {
		limit = searchHardLimit
	}
	if offset < 0 {
		offset = 0
	}

	keyword, token := filter.Keyword, filter.Token
	if token != "" {
		token = strings.TrimPrefix(token, "sk-")
	}

	// 超量用户（令牌数超过上限）只允许精确搜索，禁止模糊搜索
	maxTokens := operation_setting.GetMaxUserTokens()
	hasFuzzy := filter.Query != "" || strings.Contains(keyword, "%") || strings.Contains(token, "%")
	if hasFuzzy {
		count, err := CountUserTokens(userId)
		if err != nil {
			common.SysLog(common.LogText("failed to count user tokens: %s", err.Error()))
			return nil, 0, common.NewMessage("Failed to get the token count")
		}
		if int(count) > maxTokens {
			return nil, 0, common.NewMessage("Token count exceeds the limit. Only exact search is allowed, do not use the % wildcard")
		}
	}

	baseQuery := DB.Model(&Token{}).Where("user_id = ?", userId)

	if len(filter.Status) > 0 {
		baseQuery = baseQuery.Where("status IN ?", filter.Status)
	}
	if filter.Attention {
		baseQuery = baseQuery.Where("(status IN ? OR (expired_time <> -1 AND expired_time <= ?) OR (unlimited_quota = ? AND remain_quota <= 0))", []int{common.TokenStatusExpired, common.TokenStatusExhausted}, common.GetTimestamp()+7*86400, false)
	}
	switch filter.Route {
	case "custom":
		baseQuery = baseQuery.Where(map[string]any{"group": common.CustomTokenGroup})
	case "single":
		baseQuery = nonAggregateToken(baseQuery)
	}
	if filter.Query != "" {
		// Literal matching across the entire account, before count and pagination.
		escape := strings.NewReplacer("!", "!!", "_", "!_", "%", "!%")
		pattern := "%" + escape.Replace(strings.ToLower(filter.Query)) + "%"
		match := DB.Where("LOWER(name) LIKE ? ESCAPE '!'", pattern).
			Or("LOWER("+commonGroupCol+") LIKE ? ESCAPE '!'", pattern).
			Or("LOWER(auto_groups) LIKE ? ESCAPE '!'", pattern).
			Or("(model_limits_enabled = ? AND LOWER(model_limits) LIKE ? ESCAPE '!')", true, pattern)
		if key := strings.TrimPrefix(filter.Query, "sk-"); len(key) >= 2 {
			match = match.Or(commonKeyCol+" LIKE ? ESCAPE '!'", escape.Replace(key)+"%")
		}
		if len(filter.GroupNames) > 0 {
			match = match.Or(commonGroupCol+" IN ?", filter.GroupNames)
			for _, group := range filter.GroupNames {
				encoded, err := common.Marshal(group)
				if err != nil {
					return nil, 0, err
				}
				match = match.Or("auto_groups LIKE ? ESCAPE '!'", "%"+escape.Replace(string(encoded))+"%")
			}
		}
		baseQuery = baseQuery.Where(match)
	}

	// 非空才加 LIKE 条件，空则跳过（不过滤该字段）
	if keyword != "" {
		keywordPattern, err := sanitizeLikePattern(keyword)
		if err != nil {
			return nil, 0, err
		}
		baseQuery = baseQuery.Where("name LIKE ? ESCAPE '!'", keywordPattern)
	}
	if token != "" {
		tokenPattern, err := sanitizeLikePattern(token)
		if err != nil {
			return nil, 0, err
		}
		baseQuery = baseQuery.Where(commonKeyCol+" LIKE ? ESCAPE '!'", tokenPattern)
	}

	// 先查匹配总数（用于分页，受 maxTokens 上限保护，避免全表 COUNT）
	err = baseQuery.Limit(maxTokens).Count(&total).Error
	if err != nil {
		common.SysError(common.LogText("failed to count search tokens: %s", err.Error()))
		return nil, 0, common.NewMessage("Failed to search tokens")
	}

	// 再分页查数据
	err = baseQuery.Order("id desc").Offset(offset).Limit(limit).Find(&tokens).Error
	if err != nil {
		common.SysError(common.LogText("failed to search tokens: %s", err.Error()))
		return nil, 0, common.NewMessage("Failed to search tokens")
	}
	return tokens, total, nil
}

func ValidateUserToken(key string) (token *Token, err error) {
	if key == "" {
		return nil, ErrTokenNotProvided
	}
	token, err = GetTokenByKey(key, false)
	if err == nil {
		return token, ValidateUserTokenRecord(token)
	}
	common.SysLog(common.LogText("ValidateUserToken: failed to get token: %s", err.Error()))
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrTokenInvalid
	}
	return nil, fmt.Errorf("%w: %v", ErrDatabase, err)
}

// CheckUserTokenRecord validates token state without mutating the token or database.
func CheckUserTokenRecord(token *Token) error {
	_, err := invalidUserTokenStatus(token)
	return err
}

// ValidateUserTokenRecord preserves bearer-token authentication's status updates.
func ValidateUserTokenRecord(token *Token) error {
	invalidStatus, err := invalidUserTokenStatus(token)
	if err == nil {
		return nil
	}
	if invalidStatus == 0 || common.RedisEnabled {
		return err
	}
	if invalidStatus == common.TokenStatusExhausted {
		result := DB.Model(&Token{}).Where("id = ? AND status = ? AND unlimited_quota = ? AND remain_quota <= ?", token.Id, common.TokenStatusEnabled, false, 0).Update("status", common.TokenStatusExhausted)
		if result.Error != nil {
			common.SysLog("failed to update token status" + result.Error.Error())
		}
		return err
	}
	if invalidStatus == common.TokenStatusExpired {
		result := DB.Model(&Token{}).Where("id = ? AND status = ? AND expired_time <> ? AND expired_time < ?", token.Id, common.TokenStatusEnabled, -1, common.GetTimestamp()).Update("status", common.TokenStatusExpired)
		if result.Error != nil {
			common.SysLog("failed to update token status" + result.Error.Error())
		}
		return err
	}
	token.Status = invalidStatus
	if updateErr := token.SelectUpdate(); updateErr != nil {
		common.SysLog("failed to update token status" + updateErr.Error())
	}
	return err
}

func invalidUserTokenStatus(token *Token) (int, error) {
	if token == nil || token.Status != common.TokenStatusEnabled {
		return 0, ErrTokenInvalid
	}
	if token.ExpiredTime != -1 && token.ExpiredTime < common.GetTimestamp() {
		return common.TokenStatusExpired, ErrTokenInvalid
	}
	if !token.UnlimitedQuota && token.RemainQuota <= 0 {
		return common.TokenStatusExhausted, ErrTokenInvalid
	}
	return 0, nil
}

func ValidateUserTokenIP(token *Token, clientIP string) error {
	if token == nil {
		return ErrTokenInvalid
	}
	allowIPs := token.GetIpLimits()
	if len(allowIPs) == 0 {
		return nil
	}
	ip := common.ParseIP(strings.TrimSpace(clientIP))
	if ip == nil {
		return ErrTokenClientIPInvalid
	}
	if !common.IsIpInCIDRList(ip, allowIPs) {
		return ErrTokenIPNotAllowed
	}
	return nil
}

func GetTokenByIds(id int, userId int) (*Token, error) {
	if id == 0 || userId == 0 {
		return nil, common.NewMessage("Token ID or user ID is empty")
	}
	token := Token{Id: id, UserId: userId}
	var err error = nil
	err = DB.First(&token, "id = ? and user_id = ?", id, userId).Error
	return &token, err
}

func GetTokenById(id int) (*Token, error) {
	if id == 0 {
		return nil, errors.New("token id is empty")
	}
	token := Token{Id: id}
	var err error = nil
	err = DB.First(&token, "id = ?", id).Error
	return &token, err
}

func GetTokenByKey(key string, fromDB bool) (token *Token, err error) {
	if !fromDB && common.RedisEnabled {
		// Try Redis first
		token, err := cacheGetTokenByKey(key)
		if err == nil {
			return token, nil
		}
		// Don't return error - fall through to DB
	}
	for attempt := range 3 {
		cacheGeneration, cacheErr := beginTokenCacheRead(key)
		var observed map[string]string
		if common.RedisEnabled && cacheErr == nil && cacheGeneration != "" {
			observed, cacheErr = common.RDB.HGetAll(context.Background(), getTokenCacheKey(key)).Result()
		}
		if attempt > 0 && cacheErr != nil {
			return nil, cacheErr
		}
		token = &Token{}
		if err = DB.Where(commonKeyCol+" = ?", key).First(token).Error; err != nil {
			return nil, err
		}
		if !common.RedisEnabled || cacheErr != nil || cacheGeneration == "" {
			// No trustworthy pre-read observation: serve SQL without filling.
			return token, nil
		}
		result, cacheErr := repairTokenCache(*token, cacheGeneration, observed)
		if errors.Is(cacheErr, errAuthCacheUnsafeCounters) {
			return nil, cacheErr
		}
		if errors.Is(cacheErr, errAuthCacheSnapshotChanged) || (cacheErr == nil && result == 0) {
			continue
		}
		if cacheErr != nil {
			// A mutation may have committed after the SQL read. If its guard
			// cannot be checked, do not authorize that earlier snapshot.
			return nil, cacheErr
		}
		return token, nil
	}
	// A busy cache must not cause unbounded retries or renew an invalid hash.
	// Recheck the authority after the final conflict, without another cache fill.
	token = &Token{}
	if err = DB.Where(commonKeyCol+" = ?", key).First(token).Error; err != nil {
		return nil, err
	}
	return token, nil
}

func (token *Token) Insert() error {
	var err error
	err = DB.Create(token).Error
	return err
}

// Update Make sure your token's fields is completed, because this will update non-zero values
func (token *Token) Update() (err error) {
	return token.updateFields(DB.Model(token), token.Group == common.CustomTokenGroup)
}

func nonAggregateToken(db *gorm.DB) *gorm.DB {
	return db.Where(clause.Or(clause.Eq{Column: "group", Value: nil}, clause.Neq{Column: "group", Value: common.CustomTokenGroup}))
}

// UpdateFrom protects the edit from concurrent switches into or out of an
// aggregate. A status-only request must never write back a stale route.
func (token *Token) UpdateFrom(previous Token, statusOnly bool) error {
	if statusOnly {
		return token.updateFields(token.editScope(previous), previous.Group == common.CustomTokenGroup, "status")
	}
	return token.updateFields(token.editScope(previous), previous.Group == common.CustomTokenGroup || token.Group == common.CustomTokenGroup)
}

// ChangedSettings is the shared allowlist for partial edits and their audit trail.
func (token *Token) ChangedSettings(previous Token) []string {
	changedFields := []string{}
	for _, field := range []struct {
		name    string
		changed bool
	}{
		{"name", previous.Name != token.Name},
		{"expired_time", previous.ExpiredTime != token.ExpiredTime},
		{"remain_quota", previous.RemainQuota != token.RemainQuota},
		{"unlimited_quota", previous.UnlimitedQuota != token.UnlimitedQuota},
		{"model_limits_enabled", previous.ModelLimitsEnabled != token.ModelLimitsEnabled},
		{"model_limits", previous.ModelLimits != token.ModelLimits},
		{"allow_ips", (previous.AllowIps == nil) != (token.AllowIps == nil) ||
			(previous.AllowIps != nil && token.AllowIps != nil && *previous.AllowIps != *token.AllowIps)},
		{"allow_user_quota_query", previous.AllowUserQuotaQuery != token.AllowUserQuotaQuery},
		{"group", previous.Group != token.Group},
		{"cross_group_retry", previous.CrossGroupRetry != token.CrossGroupRetry},
		{"auto_groups", previous.AutoGroups != token.AutoGroups},
	} {
		if field.changed {
			changedFields = append(changedFields, field.name)
		}
	}
	return changedFields
}

// UpdateSettingsFrom never writes status, consumption or untouched settings.
func (token *Token) UpdateSettingsFrom(previous Token) ([]string, error) {
	fields := token.ChangedSettings(previous)
	if len(fields) == 0 {
		return fields, nil
	}
	custom := previous.Group == common.CustomTokenGroup || token.Group == common.CustomTokenGroup
	return fields, token.updateFields(token.editScope(previous), custom, fields...)
}

func (token *Token) editScope(previous Token) *gorm.DB {
	db := DB.Model(token).Where("user_id = ?", previous.UserId)
	if previous.Group == common.CustomTokenGroup {
		db = db.Where(map[string]any{"group": previous.Group, "cross_group_retry": previous.CrossGroupRetry}).Where("COALESCE(auto_groups,'') = ?", previous.AutoGroups)
	} else {
		db = db.Scopes(nonAggregateToken)
	}
	return db
}

func (token *Token) updateFields(db *gorm.DB, custom bool, fields ...string) error {
	// 写库前失效缓存并设置 fence，防止并发读者把过期快照重新写回缓存。
	if cacheErr := invalidateTokenCacheForMutation(token.Key); cacheErr != nil {
		if custom {
			return cacheErr
		}
		common.SysLog(common.LogText("failed to invalidate token cache before update: %s", cacheErr.Error()))
	}
	if len(fields) > 0 {
		db = db.Select(fields)
	} else {
		db = db.Select("name", "status", "expired_time", "remain_quota", "unlimited_quota",
			"model_limits_enabled", "model_limits", "allow_ips", "group", "cross_group_retry", "auto_groups", "allow_user_quota_query")
	}
	result := db.Updates(token)
	err := result.Error
	// MySQL can return zero for an unchanged row.
	if err == nil && result.RowsAffected == 0 {
		var saved Token
		err = DB.Select("group", "auto_groups", "cross_group_retry", "status").First(&saved, token.Id).Error
		if err == nil && (saved.Group != token.Group || saved.AutoGroups != token.AutoGroups || saved.CrossGroupRetry != token.CrossGroupRetry || saved.Status != token.Status) {
			err = errors.New("token routing changed, refresh and retry")
		}
	}
	return invalidateTokenCacheAfterMutation(token.Key, err)
}

// UpdateGroup updates only the token's group routing fields. A nil retry
// override preserves the existing cross-group retry setting; non-nil values
// apply the setting for the new group.
func (token *Token) UpdateGroup(group string, retryOverride *bool) error {
	if group == common.CustomTokenGroup {
		return errors.New("custom routing requires an explicit group order")
	}
	if token == nil || token.Id == 0 || token.UserId == 0 {
		return errors.New("token 为空！")
	}
	if common.RedisEnabled && token.Key == "" {
		return errors.New("token key 为空！")
	}
	if cacheErr := invalidateTokenCacheForMutation(token.Key); cacheErr != nil {
		return fmt.Errorf("failed to invalidate token cache before group update: %w", cacheErr)
	}

	updates := map[string]any{"group": group}
	if token.Group != group {
		updates["auto_groups"] = ""
	}
	if retryOverride != nil {
		updates["cross_group_retry"] = *retryOverride
	}
	tx := DB.Begin()
	if tx.Error != nil {
		return tx.Error
	}
	result := tx.Model(&Token{}).
		Where("id = ? AND user_id = ?", token.Id, token.UserId).
		Scopes(nonAggregateToken).
		Updates(updates)
	if result.Error != nil {
		tx.Rollback()
		return result.Error
	}
	if result.RowsAffected == 0 {
		var existing Token
		if err := tx.Where("id = ? AND user_id = ?", token.Id, token.UserId).Scopes(nonAggregateToken).First(&existing).Error; err != nil {
			tx.Rollback()
			return err
		}
	}
	if err := tx.Commit().Error; err != nil {
		return err
	}
	if token.Group != group {
		token.AutoGroups = ""
	}
	token.Group = group
	if retryOverride != nil {
		token.CrossGroupRetry = *retryOverride
	}
	return invalidateTokenCacheAfterMutation(token.Key, nil)
}

func (token *Token) SelectUpdate() (err error) {
	if cacheErr := invalidateTokenCacheForMutation(token.Key); cacheErr != nil {
		common.SysLog(common.LogText("failed to invalidate token cache before status update: %s", cacheErr.Error()))
	}
	// This can update zero values
	return invalidateTokenCacheAfterMutation(token.Key, DB.Model(token).Select("accessed_time", "status").Updates(token).Error)
}

func (token *Token) Delete() (err error) {
	if cacheErr := invalidateTokenCacheForMutation(token.Key); cacheErr != nil {
		common.SysLog(common.LogText("failed to invalidate token cache before delete: %s", cacheErr.Error()))
	}
	return invalidateTokenCacheAfterMutation(token.Key, DB.Delete(token).Error)
}

func (token *Token) IsModelLimitsEnabled() bool {
	return token.ModelLimitsEnabled
}

func (token *Token) GetModelLimits() []string {
	if token.ModelLimits == "" {
		return []string{}
	}
	return strings.Split(token.ModelLimits, ",")
}

func (token *Token) GetModelLimitsMap() map[string]bool {
	limits := token.GetModelLimits()
	limitsMap := make(map[string]bool)
	for _, limit := range limits {
		limitsMap[limit] = true
	}
	return limitsMap
}

func DisableModelLimits(tokenId int) error {
	token, err := GetTokenById(tokenId)
	if err != nil {
		return err
	}
	token.ModelLimitsEnabled = false
	token.ModelLimits = ""
	return token.Update()
}

func DeleteTokenById(id int, userId int) (err error) {
	// Why we need userId here? In case user want to delete other's token.
	if id == 0 || userId == 0 {
		return common.NewMessage("Token ID or user ID is empty")
	}
	token := Token{Id: id, UserId: userId}
	err = DB.Where(token).First(&token).Error
	if err != nil {
		return err
	}
	return token.Delete()
}

func IncreaseTokenQuota(tokenId int, key string, quota int) (err error) {
	if quota < 0 {
		return errors.New("quota cannot be negative")
	}
	if common.RedisEnabled {
		gopool.Go(func() {
			// 守卫式增量：哈希不存在时跳过，由下次读取从数据库水合，
			// 绝不创建只有配额字段的残缺哈希。
			if _, err := cacheApplyTokenQuotaDelta(tokenId, key, int64(quota)); err != nil {
				common.SysLog(common.LogText("failed to increase token quota: %s", err.Error()))
			}
		})
	}
	if common.BatchUpdateEnabled {
		addNewRecord(BatchUpdateTypeTokenQuota, tokenId, int64(quota))
		return nil
	}
	return increaseTokenQuota(tokenId, int64(quota))
}

func increaseTokenQuota(id int, quota int64) (err error) {
	err = DB.Model(&Token{}).Where("id = ?", id).Updates(
		map[string]interface{}{
			"remain_quota":  gorm.Expr("remain_quota + ?", quota),
			"used_quota":    gorm.Expr("used_quota - ?", quota),
			"accessed_time": common.GetTimestamp(),
		},
	).Error
	return err
}

func DecreaseTokenQuota(id int, key string, quota int) (err error) {
	if quota < 0 {
		return errors.New("quota cannot be negative")
	}
	if common.RedisEnabled {
		gopool.Go(func() {
			if _, err := cacheApplyTokenQuotaDelta(id, key, int64(-quota)); err != nil {
				common.SysLog(common.LogText("failed to decrease token quota: %s", err.Error()))
			}
		})
	}
	if common.BatchUpdateEnabled {
		addNewRecord(BatchUpdateTypeTokenQuota, id, -int64(quota))
		return nil
	}
	return decreaseTokenQuota(id, int64(quota))
}

func decreaseTokenQuota(id int, quota int64) (err error) {
	err = DB.Model(&Token{}).Where("id = ?", id).Updates(
		map[string]interface{}{
			"remain_quota":  gorm.Expr("remain_quota - ?", quota),
			"used_quota":    gorm.Expr("used_quota + ?", quota),
			"accessed_time": common.GetTimestamp(),
		},
	).Error
	return err
}

// CountUserTokens returns total number of tokens for the given user, used for pagination
func CountUserTokens(userId int) (int64, error) {
	var total int64
	err := DB.Model(&Token{}).Where("user_id = ?", userId).Count(&total).Error
	return total, err
}

// BatchDeleteTokens 删除指定用户的一组令牌，返回成功删除数量
func BatchDeleteTokens(ids []int, userId int) (int, error) {
	if len(ids) == 0 {
		return 0, common.NewMessage("Token IDs cannot be empty")
	}

	tx := DB.Begin()

	var tokens []Token
	if err := tx.Where("user_id = ? AND id IN (?)", userId, ids).Find(&tokens).Error; err != nil {
		tx.Rollback()
		return 0, err
	}
	if err := invalidateTokensCache(tokens); err != nil {
		common.SysLog(common.LogText("failed to invalidate token cache before batch delete: %s", err.Error()))
	}

	if err := tx.Where("user_id = ? AND id IN (?)", userId, ids).Delete(&Token{}).Error; err != nil {
		tx.Rollback()
		return 0, err
	}

	if err := tx.Commit().Error; err != nil {
		return 0, err
	}
	if err := invalidateTokensCache(tokens); err != nil {
		return len(tokens), fmt.Errorf("token database deletion committed but cache invalidation failed: %w", err)
	}

	return len(tokens), nil
}

func GetTokenKeysByIds(ids []int, userId int) ([]Token, error) {
	var tokens []Token
	err := DB.Select("id", commonKeyCol).
		Where("user_id = ? AND id IN (?)", userId, ids).
		Find(&tokens).Error
	return tokens, err
}

// InvalidateUserTokensCache 清理指定用户所有令牌在 Redis 中的缓存，
// 配合 InvalidateUserCache 使用，可在用户被禁用/删除时立即阻断其令牌的请求。
// 下一次请求将从数据库重新加载令牌及用户状态，从而立即识别出被禁用的用户。
func InvalidateUserTokensCache(userId int) error {
	if !common.RedisEnabled {
		return nil
	}
	if userId <= 0 {
		return errors.New("invalid user id")
	}
	var tokens []Token
	if err := DB.Unscoped().
		Select("id", commonKeyCol).
		Where("user_id = ?", userId).
		Find(&tokens).Error; err != nil {
		return err
	}
	var firstErr error
	for _, t := range tokens {
		if t.Key == "" {
			continue
		}
		if err := invalidateTokenCacheForMutation(t.Key); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
