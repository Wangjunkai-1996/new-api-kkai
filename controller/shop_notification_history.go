package controller

import (
	"strings"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func ListShopAdminNotifications(c *gin.Context) {
	db := shopDB(c)
	if err := model.AuthorizeShopAdmin(db, shopScope(c)); err != nil {
		shopModelError(c, err)
		return
	}
	var events []model.KKAIOutboxEvent
	if err := db.Where("topic = ?", model.ShopTopicAdminNotification).Order("id DESC").Limit(10).Find(&events).Error; err != nil {
		shopModelError(c, err)
		return
	}
	items := make([]gin.H, 0, len(events))
	for _, event := range events {
		n, orderNo, err := service.ParseShopAdminNotification(event)
		if err != nil {
			continue
		}
		status := "pending"
		switch {
		case event.Status == model.KKAIOutboxStatusDelivered:
			status = "submitted"
		case event.Status == model.KKAIOutboxStatusDead:
			status = "failed"
			if strings.HasSuffix(event.LastError, service.ErrShopNotificationSkipped.Error()) {
				status = "skipped"
			}
		case event.Attempts > 0:
			status = "retrying"
		}
		items = append(items, gin.H{
			"id": shopID(event.ID), "kind": n.Kind, "channel": n.Channel,
			"order_no": orderNo, "status": status, "created_at": shopTime(event.CreatedAt),
		})
	}
	shopSuccess(c, 200, gin.H{"items": items})
}
