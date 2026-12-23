package controller

import (
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func academyResult(c *gin.Context, data any, err error) {
	if err == nil {
		common.ApiSuccess(c, data)
		return
	}
	status, code := http.StatusServiceUnavailable, "ACADEMY_UNAVAILABLE"
	switch {
	case errors.Is(err, model.ErrAcademyConflict):
		status, code = http.StatusConflict, "ACADEMY_CONFLICT"
	case errors.Is(err, model.ErrAcademyInUse):
		status, code = http.StatusConflict, "ACADEMY_IN_USE"
	case errors.Is(err, model.ErrAcademyInvalid):
		status, code = http.StatusBadRequest, "ACADEMY_INVALID"
	case errors.Is(err, gorm.ErrRecordNotFound):
		status, code = http.StatusNotFound, "ACADEMY_NOT_FOUND"
	default:
		common.SysError("academy: " + err.Error())
	}
	c.AbortWithStatusJSON(status, gin.H{"success": false, "code": code, "message": code})
}

func AcademyIndex(admin bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		data, err := model.GetAcademyIndex(model.DB.WithContext(c.Request.Context()), admin)
		academyResult(c, data, err)
	}
}

func AcademyArticle(admin bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, _ := strconv.Atoi(c.Param("id"))
		data, err := model.GetAcademyEntry(model.DB.WithContext(c.Request.Context()), id, admin)
		academyResult(c, data, err)
	}
}

func academyDecode(c *gin.Context, target any) bool {
	if common.DecodeJsonSingle(http.MaxBytesReader(c.Writer, c.Request.Body, 512<<10), target) != nil {
		academyResult(c, nil, model.ErrAcademyInvalid)
		return false
	}
	return true
}

func SaveAcademyArticle(c *gin.Context) {
	var request struct {
		Entry   model.AcademyEntry `json:"entry"`
		Publish bool               `json:"publish"`
	}
	if !academyDecode(c, &request) {
		return
	}
	data, err := model.SaveAcademyEntry(model.DB.WithContext(c.Request.Context()), request.Entry, request.Publish, c.GetInt("id"))
	academyResult(c, data, err)
}

func SaveAcademySettings(c *gin.Context) {
	var settings model.AcademySettings
	if !academyDecode(c, &settings) {
		return
	}
	academyResult(c, nil, model.SaveAcademySettings(model.DB.WithContext(c.Request.Context()), settings))
}

func ChangeAcademyStatus(c *gin.Context) {
	var change model.AcademyChange
	if !academyDecode(c, &change) {
		return
	}
	academyResult(c, nil, model.ChangeAcademyStatus(model.DB.WithContext(c.Request.Context()), change, c.GetInt("id")))
}

func UploadAcademyFile(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, service.MaxAcademyFile+(64<<10))
	h, err := c.FormFile("file")
	if c.Request.MultipartForm != nil {
		defer c.Request.MultipartForm.RemoveAll()
	}
	if err != nil {
		academyResult(c, nil, model.ErrAcademyInvalid)
		return
	}
	f, err := h.Open()
	if err != nil {
		academyResult(c, nil, err)
		return
	}
	defer f.Close()
	store, err := imageStudioAssetStore(c)
	if err != nil {
		academyResult(c, nil, err)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
	defer cancel()
	data, err := service.UploadAcademyAsset(ctx, model.DB, store, h.Filename, c.Query("inline") == "1", f)
	academyResult(c, data, err)
}

func AcademyFile(admin, inline bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		key := c.Param("key")
		ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
		defer cancel()
		db := model.DB.WithContext(ctx)
		var asset model.AcademyAsset
		var err error
		if admin {
			err = db.Where("id = ?", key).First(&asset).Error
		} else {
			id, _ := strconv.Atoi(c.Param("id"))
			asset, err = model.AcademyFile(db, id, key, inline)
		}
		if err != nil {
			academyResult(c, nil, err)
			return
		}
		store, err := imageStudioAssetStore(c)
		if err != nil {
			academyResult(c, nil, err)
			return
		}
		obj, err := store.Get(ctx, service.AcademyAssetPrefix+asset.ID)
		if err != nil {
			academyResult(c, nil, err)
			return
		}
		defer obj.Body.Close()
		typ := "application/octet-stream"
		disposition := mime.FormatMediaType("attachment", map[string]string{"filename": asset.Name})
		if asset.Inline {
			typ = "image/jpeg"
			disposition = "inline"
		}
		c.Header("Content-Disposition", disposition)
		c.Header("X-Content-Type-Options", "nosniff")
		c.Header("Content-Security-Policy", "default-src 'none'; sandbox")
		c.DataFromReader(http.StatusOK, obj.ContentLength, typ, io.LimitReader(obj.Body, service.MaxAcademyFile), nil)
	}
}
