package router

import (
	"net/http"

	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

func academyMainSite(c *gin.Context) {
	site, ok := middleware.GetTenantContext(c)
	if !ok || site.TenantID != model.PlatformTenantID {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	c.Next()
}

func registerAcademyRoutes(api *gin.RouterGroup) {
	public := api.Group("/academy", academyMainSite, middleware.DisableCache())
	public.GET("", controller.AcademyIndex(false))
	public.GET("/articles/:id", controller.AcademyArticle(false))
	public.GET("/articles/:id/images/:key", controller.AcademyFile(false, true))
	public.GET("/articles/:id/files/:key", middleware.UserAuth(), middleware.DownloadRateLimit(), controller.AcademyFile(false, false))
	admin := api.Group("/admin/academy", academyMainSite, middleware.DisableCache(), middleware.SensitiveResponseAudit(), middleware.AdminAuth())
	admin.GET("", controller.AcademyIndex(true))
	admin.GET("/articles/:id", controller.AcademyArticle(true))
	admin.GET("/files/:key", middleware.DownloadRateLimit(), controller.AcademyFile(true, false))
	admin.Use(middleware.SessionCookieOriginGuard())
	admin.POST("/articles", controller.SaveAcademyArticle)
	admin.PUT("/settings", controller.SaveAcademySettings)
	admin.POST("/status", controller.ChangeAcademyStatus)
	admin.POST("/files", middleware.UploadRateLimit(), controller.UploadAcademyFile)
}
