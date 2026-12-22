package controller

import (
	"net/http"
	"regexp"
	"slices"
	"strings"
	"unicode/utf16"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

// Keep in sync with NON_TEXT_MODEL in features/keys/lib/cc-switch-defaults.ts.
var nonTextConnectionModel = regexp.MustCompile("(?:^|[/_.:-])(?:images?|video|audio|embeddings?|moderation|tts|transcribe|transcription|realtime|sora|dall-e|whisper|imagen|veo|nano-banana)(?:$|[/_.:-])")

func firstConnectionModel(names []string) string {
	// Match JavaScript's case-sensitive UTF-16 sort, including custom aliases.
	var first string
	var order []uint16
	for _, name := range names {
		if strings.TrimSpace(name) == "" || nonTextConnectionModel.MatchString(strings.ToLower(name)) {
			continue
		}
		key := utf16.Encode([]rune(name))
		if first == "" || slices.Compare(key, order) < 0 {
			first, order = name, key
		}
	}
	return first
}

func connectionTokenUnexpired(token *model.Token) bool {
	return token.ExpiredTime == -1 || token.ExpiredTime > common.GetTimestamp()
}

// GetTokenConnection returns only the preview. Revealing a key still requires
// a separately audited POST after the user confirms the selection.
func GetTokenConnection(c *gin.Context) {
	ctx := c.Request.Context()
	userID := c.GetInt("id")
	tenantID := common.GetContextKeyInt64(c, constant.ContextKeyTenantID)
	user, err := model.GetUserCache(userID)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if user.TenantID != tenantID {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}

	owned := model.DB.Model(&model.Token{}).Where("user_id = ? AND tenant_id = ?", userID, tenantID).WithContext(ctx)
	var total int64
	if err := owned.Count(&total).Error; err != nil {
		common.ApiError(c, err)
		return
	}

	// Only identical routing and model permissions share a result, including
	// an empty one. Both caches live for this user's request only.
	type scope struct {
		group, autoGroups, limits string
		limited                   bool
	}
	matches := make(map[scope]string)
	enabledModels := make(map[string][]string)
	var preferred *model.Token
	var selected string
	const batchSize = 50
	beforeID := 0
	for scanned := int64(0); scanned < total; scanned += batchSize {
		query := owned.Where("id > 0 AND status = ?", common.TokenStatusEnabled).
			Where("expired_time = ? OR expired_time > ?", -1, common.GetTimestamp()).
			Where("unlimited_quota = ? OR remain_quota > 0", true)
		if beforeID != 0 {
			query = query.Where("id < ?", beforeID)
		}
		var tokens []*model.Token
		if err := query.Order("id desc").Limit(batchSize).Find(&tokens).Error; err != nil {
			common.ApiError(c, err)
			return
		}
		for _, token := range tokens {
			if ctx.Err() != nil {
				return
			}
			if !connectionTokenUnexpired(token) {
				continue
			}
			if preferred == nil {
				preferred = token
			}
			key := scope{token.Group, token.AutoGroups, token.ModelLimits, token.ModelLimitsEnabled}
			name, cached := matches[key]
			if !cached {
				names, ok := tokenModelNames(c, token, user.Group, enabledModels)
				if !ok {
					return
				}
				name = firstConnectionModel(names)
				matches[key] = name
			}
			if name != "" && connectionTokenUnexpired(token) {
				preferred, selected = token, name
				break
			}
		}
		if selected != "" || len(tokens) < batchSize {
			break
		}
		beforeID = tokens[len(tokens)-1].Id
	}

	result := gin.H{"total": total}
	if preferred != nil && connectionTokenUnexpired(preferred) {
		result["preferred"] = gin.H{
			"id": preferred.Id, "name": preferred.Name, "key": preferred.GetMaskedKey(),
			"status": preferred.Status, "expired_time": preferred.ExpiredTime,
			"unlimited_quota": preferred.UnlimitedQuota, "remain_quota": preferred.RemainQuota,
		}
		if selected != "" {
			result["model"] = selected
		}
	}
	common.ApiSuccess(c, result)
}
