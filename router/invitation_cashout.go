package router

import (
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

func registerInvitationCashoutRoutes(api *gin.RouterGroup) {
	user := api.Group("/invitation-cashouts", middleware.SensitiveResponseAudit(), middleware.UserAuth(), middleware.DisableCache())
	admin := api.Group("/admin/invitation-cashouts", middleware.SensitiveResponseAudit(), middleware.AdminAuth(), middleware.DisableCache())
	for _, group := range []*gin.RouterGroup{user, admin} {
		manager := group == admin
		group.GET("/capabilities", controller.CashoutRead(manager, "capabilities"))
		group.GET("/notifications", controller.CashoutRead(manager, "notifications"))
		group.POST("/notifications-read", middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("cashout-notifications"), controller.CashoutWrite(manager, "notifications-read"))
		group.POST("/operations/:operation/resolve", middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("cashout-resolve"), controller.CashoutWrite(manager, "resolve-operation"))
		group.GET("/operations/:operation", controller.CashoutRead(manager, "operations"))
		group.GET("/:id", controller.CashoutRead(manager, "detail"))
	}
	user.GET("/quotes/preview", middleware.WalletPaymentRateLimit("quote"), controller.CashoutRead(false, "preview"))
	user.GET("/:id/receipt", controller.CashoutRead(false, "user-receipt"))
	user.GET("/:id/receipt/image", controller.CashoutImage(false, "user-receipt"))
	ticketGate := middleware.RequestTicketSchemaGate(model.DB)
	user.GET("/:id/feedback", ticketGate, controller.CashoutRead(false, "feedback"))
	user.POST("/:id/feedback", ticketGate, middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("cashout-feedback"), controller.CashoutWrite(false, "feedback"))
	for path, action := range map[string]string{"": "create", "/quotes": "quotes", "/collection-profiles": "collection-profiles", "/:id/withdraw": "withdraw"} {
		user.POST(path, middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("cashout-"+action), controller.CashoutWrite(false, action))
	}
	admin.GET("", controller.CashoutRead(true, "list"))
	admin.GET("/policy", controller.CashoutRead(true, "policy"))
	admin.GET("/:id/attempt", controller.CashoutRead(true, "attempt"))
	admin.GET("/:id/collection", controller.CashoutRead(true, "collection"))
	admin.GET("/:id/collection/image", controller.CashoutImage(true, "collection"))
	admin.GET("/:id/proofs/current", controller.CashoutImage(true, "proofs"))
	admin.GET("/:id/redactions/current", controller.CashoutImage(true, "redactions"))
	admin.POST("/policy", middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("cashout-policy"), controller.CashoutWrite(true, "update-policy"))
	for _, action := range []string{"approve", "reject", "review", "claim", "hide-collection", "report-paid", "reconcile", "assign-reconciliation", "proofs", "receipt", "redactions", "settle", "close-unpaid", "audit-access", "withhold", "republish"} {
		admin.POST("/:id/"+action, middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("cashout-"+action), controller.CashoutWrite(true, action))
	}
}
