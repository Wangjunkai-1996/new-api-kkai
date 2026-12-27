package controller

import (
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/console_setting"
	"github.com/gin-gonic/gin"
)

func AnnouncementReceipts(c *gin.Context) {
	scope, ok := middleware.GetTenantScope(c)
	userID := c.GetInt("id")
	if !ok || scope.TenantID != model.PlatformTenantID || userID <= 0 {
		c.JSON(http.StatusForbidden, gin.H{"success": false, "code": "ANNOUNCEMENTS_FORBIDDEN"})
		return
	}
	db := model.DB.WithContext(c.Request.Context())
	var receipts model.AnnouncementReceipts
	var err error
	if c.Request.Method == http.MethodGet {
		receipts, err = model.GetAnnouncementReceipts(db, userID)
	} else {
		var request struct {
			UserID  int                        `json:"userId"`
			Changes model.AnnouncementReceipts `json:"changes"`
		}
		// Reject writes queued before a different account signed in.
		if c.ShouldBindJSON(&request) != nil || request.UserID != userID || len(request.Changes) == 0 || len(request.Changes) > 100 {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "code": "INVALID_ANNOUNCEMENT_RECEIPTS"})
			return
		}
		common.OptionMapRWMutex.RLock()
		items := console_setting.GetAnnouncements()
		common.OptionMapRWMutex.RUnlock()
		published := make(map[string]bool, len(items))
		for _, item := range items {
			published[item["readKey"].(string)] = true
		}
		limit := time.Now().Add(24 * time.Hour).UnixMilli()
		for key, receipt := range request.Changes {
			receipt.SnoozedUntil = min(receipt.SnoozedUntil, limit)
			request.Changes[key] = receipt
		}
		receipts, err = model.UpdateAnnouncementReceipts(db, userID, published, request.Changes)
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "code": "ANNOUNCEMENT_RECEIPTS_FAILED"})
		return
	}
	common.ApiSuccess(c, receipts)
}
