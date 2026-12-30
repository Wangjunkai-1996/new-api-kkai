package controller

import (
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func qualityError(c *gin.Context, err error) {
	status, code := http.StatusServiceUnavailable, "QUALITY_UNAVAILABLE"
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		status, code = 404, "NOT_FOUND"
	case errors.Is(err, model.ErrQualityConflict):
		status, code = 409, "VERSION_CONFLICT"
	case errors.Is(err, model.ErrQualityInvalid):
		status, code = 400, "INVALID_REQUEST"
	case errors.Is(err, model.ErrQualityCoverage):
		status, code = 409, "MISSING_CHARGE_COVERAGE"
	}
	c.AbortWithStatusJSON(status, gin.H{"success": false, "code": code, "message": code})
}

func QualityPublic(c *gin.Context) {
	scope, ok := middleware.GetTenantScope(c)
	enabled := ok && scope.TenantID == 0 && model.QualityReady() && model.QualityPromotion(model.DB.WithContext(c.Request.Context()))
	common.ApiSuccess(c, gin.H{"promotion_enabled": enabled})
}

func QualitySessionRequired(c *gin.Context) {
	scope, ok := middleware.GetTenantScope(c)
	identity, session := middleware.GetSessionAuthIdentity(c)
	if !ok || scope.TenantID != 0 || !session || identity.UserID != c.GetInt("id") || c.GetBool("use_access_token") {
		c.AbortWithStatusJSON(403, gin.H{"success": false, "code": "AUTH_SESSION_REQUIRED", "message": "AUTH_SESSION_REQUIRED"})
		return
	}
	if !model.QualityReady() {
		qualityError(c, model.ErrQualityReview)
		return
	}
	c.Next()
}

func qualityFilter(c *gin.Context) (model.QualityFilter, error) {
	f := model.QualityFilter{StatementID: c.Query("statement_id"), GroupUID: c.Query("group_uid"), Day: c.Query("day"), EventID: c.Query("event_id"), RequestID: c.Query("request_id"), State: c.Query("state")}
	for _, v := range []string{f.StatementID, f.EventID, f.RequestID, f.GroupUID, f.State, c.Param("id")} {
		if len(v) > 128 {
			return f, model.ErrQualityInvalid
		}
	}
	if f.Day != "" {
		_, err := time.Parse(time.DateOnly, f.Day)
		if err != nil {
			return f, model.ErrQualityInvalid
		}
	}
	if f.Day == "" && f.StatementID == "" && f.RequestID == "" && c.Param("id") == "" {
		var err error
		f.FromDay, f.ToDay, err = model.QualityDateRange(c.Query("from_day"), c.Query("to_day"), time.Now())
		return f, err
	}
	return f, nil
}

func QualitySelf(kind string) gin.HandlerFunc {
	return func(c *gin.Context) {
		f, err := qualityFilter(c)
		page := common.GetPageQuery(c)
		if err != nil || page.Page > 1000000 {
			qualityError(c, model.ErrQualityInvalid)
			return
		}
		page.PageSize = min(page.PageSize, 100)
		reader, err := service.QualitySession(c.Request.Context(), c.GetInt("id"))
		if err != nil {
			qualityError(c, err)
			return
		}
		id := c.Param("id")
		if kind == "read" {
			var body struct {
				Expected int64 `json:"expected_revision,string"`
			}
			if common.DecodeJsonBody(http.MaxBytesReader(c.Writer, c.Request.Body, 1024), &body) != nil || body.Expected <= 0 {
				qualityError(c, model.ErrQualityInvalid)
				return
			}
			if err = reader.MarkRead(id, body.Expected); err != nil {
				qualityError(c, err)
				return
			}
			common.ApiSuccess(c, true)
			return
		}
		var result any = page
		err = reader.DB.Transaction(func(tx *gorm.DB) error {
			reader.DB = tx
			switch kind {
			case "probes":
				v, err := reader.Probe(id)
				result = v
				return err
			case "notifications":
				count, err := reader.Notifications(page)
				result = struct {
					*common.PageInfo
					UnreadCount int64 `json:"unread_count"`
				}{page, count}
				return err
			case "statements":
				if id != "" {
					f = model.QualityFilter{StatementID: id}
				}
				rows, err := reader.Statements(f, page)
				if id != "" && err == nil {
					if len(rows) != 1 {
						return gorm.ErrRecordNotFound
					}
					result = rows[0]
				}
				return err
			case "charges":
				if id != "" {
					f = model.QualityFilter{ChargeID: id}
				}
				rows, err := reader.Charges(f, page)
				if id != "" && err == nil {
					if len(rows) != 1 {
						return gorm.ErrRecordNotFound
					}
					result = rows[0]
				}
				return err
			}
			return model.ErrQualityInvalid
		})
		if err != nil {
			qualityError(c, err)
			return
		}
		common.ApiSuccess(c, result)
	}
}

// Reject unknown money, user or override fields rather than silently
// ignoring them and recording an operation the caller did not intend.
func qualityCommandBody(c *gin.Context, kind string, in *model.QualityCommand) error {
	var fields map[string]common.RawMessage
	if err := common.DecodeJsonBody(http.MaxBytesReader(c.Writer, c.Request.Body, 8192), &fields); err != nil {
		return err
	}
	allowed := map[string][]string{
		"groups":   {"action", "simulation_id", "initial_window"},
		"verify":   {"initial_window"},
		"trial":    {"charge_ids"},
		"settings": {"settlement_time", "paused", "promotion_enabled"},
		"simulate": {"group_uid", "day", "initial_window"},
		"resolve":  {"action", "evidence"},
	}
	for k := range fields {
		if k != "expected_version" && k != "reason" && !slices.Contains(allowed[kind], k) {
			return model.ErrQualityInvalid
		}
	}
	data, err := common.Marshal(fields)
	if err != nil {
		return err
	}
	return common.Unmarshal(data, in)
}

func QualityAdmin(kind string) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		if c.Request.Method != http.MethodGet {
			var in model.QualityCommand
			if qualityCommandBody(c, kind, &in) != nil {
				qualityError(c, model.ErrQualityInvalid)
				return
			}
			result, err := model.ExecuteQualityCommand(ctx, c.GetInt("id"), kind, c.Param("id"), c.GetHeader("Idempotency-Key"), in)
			if err != nil {
				qualityError(c, err)
				return
			}
			common.ApiSuccess(c, common.RawMessage(result))
			return
		}
		page := common.GetPageQuery(c)
		if page.Page > 1000000 {
			qualityError(c, model.ErrQualityInvalid)
			return
		}
		page.PageSize = min(page.PageSize, 100)
		if kind == "groups" {
			rows, err := model.QualityGroups(ctx)
			if err != nil {
				qualityError(c, err)
				return
			}
			page.Items = rows
			page.Total = len(rows)
			common.ApiSuccess(c, page)
			return
		}
		result, err := model.QualityAdminRead(model.DB.WithContext(ctx), kind, c.Param("id"), c.Query("group_uid"), c.Query("state"), page)
		if err != nil {
			qualityError(c, err)
			return
		}
		common.ApiSuccess(c, result)
	}
}
