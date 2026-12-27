package controller

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func UploadShopCover(c *gin.Context) {
	uploadEditorialImage(c, service.ShopCovers, "SHOP_COVER")
}

func UploadAnnouncementImage(c *gin.Context) {
	uploadEditorialImage(c, service.AnnouncementImages, "ANNOUNCEMENT_IMAGE")
}

func uploadEditorialImage(c *gin.Context, collection service.EditorialCollection, code string) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, service.MaxEditorialImageBytes+(64<<10))
	parseErr := c.Request.ParseMultipartForm(service.MaxEditorialImageBytes)
	if c.Request.MultipartForm != nil {
		defer c.Request.MultipartForm.RemoveAll()
	}
	if parseErr != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(parseErr, &tooLarge) {
			shopError(c, http.StatusRequestEntityTooLarge, code+"_TOO_LARGE")
			return
		}
		shopError(c, http.StatusBadRequest, code+"_INVALID")
		return
	}
	form := c.Request.MultipartForm
	if form == nil || len(form.Value) != 0 || len(form.File) != 1 || len(form.File["file"]) != 1 {
		shopError(c, http.StatusBadRequest, code+"_INVALID")
		return
	}
	header := form.File["file"][0]
	if header.Size > service.MaxEditorialImageBytes {
		shopError(c, http.StatusRequestEntityTooLarge, code+"_TOO_LARGE")
		return
	}
	file, err := header.Open()
	if err != nil {
		shopError(c, http.StatusBadRequest, code+"_INVALID")
		return
	}
	defer file.Close()
	store, err := imageStudioAssetStore(c)
	if err != nil {
		shopError(c, http.StatusServiceUnavailable, code+"_STORAGE_UNAVAILABLE")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 20*time.Second)
	defer cancel()
	cover, err := collection.Save(ctx, store, file)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrEditorialImageTooLarge):
			shopError(c, http.StatusRequestEntityTooLarge, code+"_TOO_LARGE")
		case errors.Is(err, service.ErrInvalidEditorialImage):
			shopError(c, http.StatusBadRequest, code+"_INVALID")
		default:
			shopError(c, http.StatusServiceUnavailable, code+"_STORAGE_UNAVAILABLE")
		}
		return
	}
	shopSuccess(c, http.StatusCreated, cover)
}

func GetShopCover(c *gin.Context) {
	getEditorialImage(c, service.ShopCovers, "SHOP_COVER", "SHOP_NOT_FOUND", "cover.jpg")
}

func GetAnnouncementImage(c *gin.Context) {
	getEditorialImage(c, service.AnnouncementImages, "ANNOUNCEMENT_IMAGE", "ANNOUNCEMENT_IMAGE_NOT_FOUND", "announcement.jpg")
}

func getEditorialImage(c *gin.Context, collection service.EditorialCollection, code, notFound, name string) {
	store, err := imageStudioAssetStore(c)
	if err != nil {
		shopError(c, http.StatusServiceUnavailable, code+"_STORAGE_UNAVAILABLE")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 20*time.Second)
	defer cancel()
	filename := c.Param("filename")
	object, err := collection.Read(ctx, store, filename)
	if err != nil {
		if errors.Is(err, service.ErrVideoAssetObjectNotFound) {
			shopError(c, http.StatusNotFound, notFound)
			return
		}
		shopError(c, http.StatusServiceUnavailable, code+"_STORAGE_UNAVAILABLE")
		return
	}
	defer object.Body.Close()
	etag := `"` + strings.TrimSuffix(filename, ".jpg") + `"`
	c.Header("Cache-Control", "public, max-age=31536000, immutable")
	c.Header("ETag", etag)
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Disposition", `inline; filename="`+name+`"`)
	if c.GetHeader("If-None-Match") == etag {
		c.Status(http.StatusNotModified)
		return
	}
	c.DataFromReader(http.StatusOK, object.ContentLength, "image/jpeg", io.LimitReader(object.Body, service.MaxEditorialImageBytes), nil)
}
