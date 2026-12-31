package router

import (
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/gin-gonic/gin"
)

func registerQualityRoutes(r *gin.RouterGroup) {
	r.GET("/quality/unsubscribe", middleware.DisableCache(), controller.QualityUnsubscribe)
	r.POST("/quality/unsubscribe", middleware.DisableCache(), middleware.CriticalRateLimit(), controller.QualityUnsubscribe)
	r.GET("/quality/public", middleware.DisableCache(), controller.QualityPublic)
	self := r.Group("/quality/self", middleware.DisableCache(), middleware.UserAuth(), controller.QualitySessionRequired)
	self.GET("/overview", controller.QualityOverview)
	self.GET("/credits", controller.QualityCredits)
	self.GET("/probes/:id", controller.QualitySelf("probes"))
	self.GET("/charges", controller.QualitySelf("charges"))
	self.GET("/charges/:id", controller.QualitySelf("charges"))
	self.GET("/statements", controller.QualitySelf("statements"))
	self.GET("/statements/:id", controller.QualitySelf("statements"))
	self.GET("/notifications", controller.QualitySelf("notifications"))
	self.PUT("/notifications/:id/read", middleware.SessionCookieOriginGuard(), controller.QualitySelf("read"))
	admin := r.Group("/admin/quality", middleware.DisableCache(), middleware.RootAuth(), controller.QualitySessionRequired)
	admin.GET("/mail", controller.QualityLaunchMail)
	admin.POST("/mail", middleware.PlatformRootSessionOriginGuard(), middleware.CriticalRateLimit(), controller.QualityLaunchMail)
	admin.GET("/groups", controller.QualityAdmin("groups"))
	admin.GET("/settings", controller.QualityAdmin("settings"))
	admin.GET("/events", controller.QualityAdmin("events"))
	admin.GET("/events/:id", controller.QualityAdmin("events"))
	admin.GET("/reviews/:id", controller.QualityAdmin("reviews"))
	admin.GET("/reviews", controller.QualityAdmin("reviews"))
	admin.GET("/batches", controller.QualityAdmin("batches"))
	admin.GET("/batches/:id", controller.QualityAdmin("batches"))
	admin.GET("/simulations", controller.QualityAdmin("simulations"))
	admin.GET("/simulations/:id", controller.QualityAdmin("simulations"))
	admin.PUT("/groups/:id", middleware.PlatformRootSessionOriginGuard(), middleware.CriticalRateLimit(), controller.QualityAdmin("groups"))
	admin.POST("/settlement-trials", middleware.PlatformRootSessionOriginGuard(), middleware.CriticalRateLimit(), controller.QualityAdmin("trial"))
	admin.PUT("/settings", middleware.PlatformRootSessionOriginGuard(), middleware.CriticalRateLimit(), controller.QualityAdmin("settings"))
	admin.POST("/simulations", middleware.PlatformRootSessionOriginGuard(), middleware.CriticalRateLimit(), controller.QualityAdmin("simulate"))
	admin.POST("/simulations/:id/verify", middleware.PlatformRootSessionOriginGuard(), middleware.CriticalRateLimit(), controller.QualityAdmin("verify"))
	admin.POST("/batches/:id/retry", middleware.PlatformRootSessionOriginGuard(), middleware.CriticalRateLimit(), controller.QualityAdmin("retry"))
	admin.POST("/reviews/:id/resolve", middleware.PlatformRootSessionOriginGuard(), middleware.CriticalRateLimit(), controller.QualityAdmin("resolve"))
}
