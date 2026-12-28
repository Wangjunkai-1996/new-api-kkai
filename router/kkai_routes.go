package router

import (
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/gin-gonic/gin"
)

func registerKKAIRoutes(apiRouter *gin.RouterGroup, anonymousRequestBodyLimit gin.HandlerFunc) {
	apiRouter.GET("/status/groups", middleware.UserAuth(), controller.GetKKAIGroupStatus)
	apiRouter.POST("/studio/media-urls", middleware.UserAuth(), controller.SignStudioMediaURLs)
	registerQualityRoutes(apiRouter)
	registerVideoStudioAPIRoutes(apiRouter)
	registerImageStudioAPIRoutes(apiRouter)

	internalRoute := apiRouter.Group("/internal")
	internalRoute.Use(middleware.KKAIBalanceAdjustmentAuth(), anonymousRequestBodyLimit)
	internalRoute.POST("/balance-adjustments", controller.CreateKKAIBalanceAdjustment)
}

func registerImageStudioAPIRoutes(apiRouter *gin.RouterGroup) {
	imageStudio := apiRouter.Group("/image-studio")
	imageStudio.Use(middleware.UserAuth(), middleware.ImageStudioAccess())
	{
		imageStudio.GET("/models", controller.ListImageStudioModels)
		imageStudio.GET("/token", controller.GetImageStudioTokenStatus)
		imageStudio.POST("/token", controller.EnsureImageStudioToken)
		imageStudio.GET("/samples", controller.ListImageStudioSamples)
		imageStudio.GET("/samples/:id", controller.GetImageStudioSample)
		imageStudio.GET("/submissions/lookup", controller.LookupImageStudioSubmission)
		imageStudio.POST("/uploads", controller.CreateImageStudioUpload)
		imageStudio.GET("/uploads/:id", controller.GetImageStudioUpload)
		imageStudio.POST("/uploads/:id/parts/:part_number", controller.SignImageStudioUploadPart)
		imageStudio.GET("/uploads/:id/parts", controller.ListImageStudioUploadParts)
		imageStudio.POST("/uploads/:id/complete", controller.CompleteImageStudioUpload)
		imageStudio.DELETE("/uploads/:id", controller.AbortImageStudioUpload)
		imageStudio.POST("/generations/quote", controller.QuoteAsyncImageStudioGeneration)
		imageStudio.POST("/generations", controller.SubmitAsyncImageStudioGeneration)
		imageStudio.GET("/generations", controller.ListImageStudioGenerations)
		imageStudio.GET("/generations/:id", controller.GetImageStudioGeneration)
		imageStudio.GET("/generations/:id/input", controller.GetImageStudioGenerationInput)
		imageStudio.DELETE("/generations/:id", controller.DeleteImageStudioGeneration)
		imageStudio.GET("/assets/:id", controller.GetImageStudioAsset)
		imageStudio.GET("/assets/:id/edit-source", controller.GetImageStudioAssetEditSource)
	}
	imageStudioMedia := apiRouter.Group("/image-studio")
	imageStudioMedia.Use(middleware.StudioMediaAuth(), middleware.ImageStudioAccess())
	{
		imageStudioMedia.GET("/assets/:id/content", controller.GetImageStudioAssetContent)
		imageStudioMedia.GET("/assets/:id/download", controller.DownloadImageStudioAsset)
	}

	adminImageStudio := apiRouter.Group("/admin/image-studio")
	adminImageStudio.Use(middleware.AdminAuth())
	{
		adminImageStudio.GET("/model-candidates", controller.AdminListImageStudioModelCandidates)
		adminImageStudio.GET("/model-profiles", controller.AdminListImageStudioModelProfiles)
		adminImageStudio.GET("/model-profiles/:id", controller.AdminGetImageStudioModelProfile)
		adminImageStudio.POST("/model-profiles", controller.AdminCreateImageStudioModelProfile)
		adminImageStudio.PUT("/model-profiles/:id", controller.AdminUpdateImageStudioModelProfile)
		adminImageStudio.DELETE("/model-profiles/:id", controller.AdminDeleteImageStudioModelProfile)
		adminImageStudio.GET("/samples", controller.AdminListImageStudioSamples)
		adminImageStudio.GET("/samples/:id", controller.AdminGetImageStudioSample)
		adminImageStudio.POST("/samples", controller.AdminCreateImageStudioSample)
		adminImageStudio.PUT("/samples/:id", controller.AdminUpdateImageStudioSample)
		adminImageStudio.DELETE("/samples/:id", controller.AdminDeleteImageStudioSample)
		adminImageStudio.POST("/sample-assets", controller.AdminUploadImageStudioSampleAsset)
		adminImageStudio.POST("/outbox/:id/redrive", middleware.CriticalRateLimit(), controller.AdminRedriveImageStudioOutboxEvent)
	}
}

func registerVideoStudioAPIRoutes(apiRouter *gin.RouterGroup) {
	videoStudio := apiRouter.Group("/video-studio")
	videoStudio.Use(middleware.UserAuth(), middleware.VideoStudioAccess(), controller.VideoStudioAPIContract)
	{
		videoStudio.GET("/models", controller.ListVideoStudioModels)
		videoStudio.GET("/token", controller.GetVideoStudioTokenStatus)
		videoStudio.POST("/token", controller.EnsureVideoStudioToken)
		videoStudio.GET("/samples", controller.ListVideoStudioSamples)
		videoStudio.GET("/samples/:id", controller.GetVideoStudioSample)
		videoStudio.GET("/submissions/by-key", controller.LookupVideoStudioSubmission)
		videoStudio.POST("/uploads", controller.CreateVideoStudioUpload)
		videoStudio.GET("/uploads/:id", controller.GetVideoStudioUpload)
		videoStudio.POST("/uploads/:id/parts/:part_number", controller.SignVideoStudioUploadPart)
		videoStudio.GET("/uploads/:id/parts", controller.ListVideoStudioUploadParts)
		videoStudio.POST("/uploads/:id/complete", controller.CompleteVideoStudioUpload)
		videoStudio.DELETE("/uploads/:id", controller.AbortVideoStudioUpload)
		videoStudio.GET("/generations", controller.ListVideoStudioGenerations)
		videoStudio.GET("/generations/:id", controller.GetVideoStudioGeneration)
		videoStudio.DELETE("/generations/:id", controller.DeleteVideoStudioGeneration)
		videoStudio.GET("/assets/:id", controller.GetVideoStudioAsset)
		videoStudio.DELETE("/assets/:id", controller.DeleteVideoStudioReferenceAsset)
	}
	videoStudioMedia := apiRouter.Group("/video-studio")
	videoStudioMedia.Use(middleware.VideoStudioMediaAuth(), middleware.VideoStudioAccess())
	{
		videoStudioMedia.GET("/assets/:id/content", controller.GetVideoStudioAssetContent)
		videoStudioMedia.GET("/assets/:id/download", controller.DownloadVideoStudioAsset)
	}

	adminVideoStudio := apiRouter.Group("/admin/video-studio")
	adminVideoStudio.Use(middleware.AdminAuth(), controller.VideoStudioAPIContract)
	{
		adminVideoStudio.GET("/model-candidates", controller.AdminListVideoStudioModelCandidates)
		adminVideoStudio.GET("/model-profiles", controller.AdminListVideoStudioModelProfiles)
		adminVideoStudio.GET("/model-profiles/:id", controller.AdminGetVideoStudioModelProfile)
		adminVideoStudio.POST("/model-profiles", controller.AdminCreateVideoStudioModelProfile)
		adminVideoStudio.PUT("/model-profiles/:id", controller.AdminUpdateVideoStudioModelProfile)
		adminVideoStudio.DELETE("/model-profiles/:id", controller.AdminDeleteVideoStudioModelProfile)
		adminVideoStudio.GET("/samples", controller.AdminListVideoStudioSamples)
		adminVideoStudio.GET("/samples/:id", controller.AdminGetVideoStudioSample)
		adminVideoStudio.POST("/samples", controller.AdminCreateVideoStudioSample)
		adminVideoStudio.PUT("/samples/:id", controller.AdminUpdateVideoStudioSample)
		adminVideoStudio.DELETE("/samples/:id", controller.AdminDeleteVideoStudioSample)
		adminVideoStudio.GET("/assets/:id", controller.GetVideoStudioAsset)
		adminVideoStudio.POST("/uploads", controller.AdminCreateVideoStudioUpload)
		adminVideoStudio.GET("/uploads/:id", controller.AdminGetVideoStudioUpload)
		adminVideoStudio.POST("/uploads/:id/parts/:part_number", controller.AdminSignVideoStudioUploadPart)
		adminVideoStudio.GET("/uploads/:id/parts", controller.AdminListVideoStudioUploadParts)
		adminVideoStudio.POST("/uploads/:id/complete", controller.AdminCompleteVideoStudioUpload)
		adminVideoStudio.DELETE("/uploads/:id", controller.AdminAbortVideoStudioUpload)
		adminVideoStudio.POST("/outbox/:id/redrive", middleware.CriticalRateLimit(), controller.AdminRedriveVideoStudioOutboxEvent)
	}
}
