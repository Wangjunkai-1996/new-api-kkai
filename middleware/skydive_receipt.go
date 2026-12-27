package middleware

import (
	"net/http"
	"os"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// Follows TokenAuthReadOnly on the receipt GET only. Exhaustion after the
// final second must not hide a receipt. Recheck mutable policy on the writer.
func SkydiveReceiptScope(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	uid, tid := c.GetInt("id"), c.GetInt("token_id")
	group := os.Getenv("KKAI_SKYDIVE_GROUP")
	if group == "" {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	if uid <= 0 || tid <= 0 || c.Request.URL.RawQuery != "" || common.GetContextKeyInt64(c, constant.ContextKeyTenantID) != model.PlatformTenantID {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	db := model.DB.WithContext(c.Request.Context())
	var user model.User
	var token model.Token
	if db.Select("id", "status", "tenant_id", "group", "username").Where("id = ?", uid).First(&user).Error != nil ||
		db.Where("id = ? AND user_id = ?", tid, uid).First(&token).Error != nil ||
		user.Status != common.UserStatusEnabled || user.TenantID != model.PlatformTenantID ||
		token.TenantID != user.TenantID || token.Key != c.GetString("token_key") ||
		(token.Status != common.TokenStatusEnabled && token.Status != common.TokenStatusExhausted) ||
		(token.ExpiredTime != -1 && token.ExpiredTime <= time.Now().Unix()) ||
		(token.ModelLimitsEnabled && !token.GetModelLimitsMap()["skydive"]) ||
		model.ValidateUserTokenIP(&token, c.ClientIP()) != nil {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	selected := user.Group
	if token.Group != "" {
		if !service.IsUserTokenGroupUsable(user.Group, token.Group) {
			c.AbortWithStatus(http.StatusForbidden)
			return
		}
		selected = token.Group
	}
	if selected != group {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	common.SetContextKey(c, constant.ContextKeyUserGroup, user.Group)
	common.SetContextKey(c, constant.ContextKeyUserName, user.Username)
	common.SetContextKey(c, constant.ContextKeyUsingGroup, selected)
	if err := SetupContextForToken(c, &token); err != nil {
		return
	}
	c.Next()
}
