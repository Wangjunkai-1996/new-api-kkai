package controller

import (
	"errors"
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func walletUsageOverviewEnabled(c *gin.Context, optionValue string) bool {
	tenant, ok := middleware.GetTenantContext(c)
	return ok && tenant.TenantID == model.PlatformTenantID && optionValue == "true"
}

func GetWalletUsageOverview(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	common.OptionMapRWMutex.RLock()
	optionValue := common.OptionMap[model.MemberWalletUsageOverviewOption]
	common.OptionMapRWMutex.RUnlock()
	if !walletUsageOverviewEnabled(c, optionValue) {
		c.JSON(http.StatusNotFound, gin.H{"success": false, "code": "NOT_FOUND", "message": "NOT_FOUND"})
		return
	}
	identity, session := middleware.GetSessionAuthIdentity(c)
	if !session || c.GetBool("use_access_token") {
		c.JSON(http.StatusUnauthorized, gin.H{
			"success": false, "code": "AUTH_UNAUTHORIZED", "message": common.TranslateMessage(c, i18n.MsgAuthNotLoggedIn),
		})
		return
	}
	overview, err := model.GetWalletUsageOverview(c.Request.Context(), identity, time.Now())
	if errors.Is(err, gorm.ErrRecordNotFound) {
		c.JSON(http.StatusUnauthorized, gin.H{
			"success": false, "code": "AUTH_SESSION_REVOKED", "message": common.TranslateMessage(c, i18n.MsgAuthNotLoggedIn),
		})
		return
	}
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{
			"success": false, "code": "WALLET_STATE_UNAVAILABLE", "message": "WALLET_STATE_UNAVAILABLE",
		})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "", "data": overview})
}
