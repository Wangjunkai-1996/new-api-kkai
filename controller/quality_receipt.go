package controller

import (
	"net/url"
	"regexp"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func QualityOverview(c *gin.Context) {
	if c.Request.URL.RawQuery != "" {
		qualityError(c, model.ErrQualityInvalid)
		return
	}
	reader, err := service.QualitySession(c.Request.Context(), c.GetInt("id"))
	if err != nil {
		qualityError(c, err)
		return
	}
	overview, err := reader.Overview()
	if err != nil {
		qualityError(c, err)
		return
	}
	common.ApiSuccess(c, overview)
}

var qualityNoticeID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,40}$`)

func qualityCreditQuery(raw string, now time.Time) (model.QualityCreditFilter, *common.PageInfo, error) {
	var f model.QualityCreditFilter
	params, err := url.ParseQuery(raw)
	if err != nil {
		return f, nil, model.ErrQualityInvalid
	}
	page := &common.PageInfo{Page: 1, PageSize: 20}
	for key, values := range params {
		if len(values) != 1 || values[0] == "" {
			return f, nil, model.ErrQualityInvalid
		}
		v := values[0]
		switch key {
		case "p", "page_size", "expected_revision":
			n, err := strconv.ParseUint(v, 10, 63)
			if err != nil || n == 0 || key == "p" && n > 1000000 || key == "page_size" && n > 100 {
				return f, nil, model.ErrQualityInvalid
			}
			switch key {
			case "p":
				page.Page = int(n)
			case "page_size":
				page.PageSize = int(n)
			case "expected_revision":
				f.ExpectedRevision = int64(n)
			}
		case "notification_id":
			if !qualityNoticeID.MatchString(v) {
				return f, nil, model.ErrQualityInvalid
			}
			f.NotificationID = v
		case "destination":
			if v != "wallet" && v != "membership" && v != "subscription" {
				return f, nil, model.ErrQualityInvalid
			}
			f.Destination = v
		case "delivery_day", "from_day", "to_day":
			// Parsed as a pair below. A lone delivery day bypasses the rolling window.
		default:
			return f, nil, model.ErrQualityInvalid
		}
	}
	from, to, day := params.Get("from_day"), params.Get("to_day"), params.Get("delivery_day")
	if day != "" {
		if from != "" || to != "" {
			return f, nil, model.ErrQualityInvalid
		}
		from, to = day, day
	}
	if f.Destination == "" {
		if f.NotificationID == "" || day == "" || f.ExpectedRevision == 0 {
			return f, nil, model.ErrQualityInvalid
		}
	} else if f.NotificationID != "" || f.ExpectedRevision != 0 {
		return f, nil, model.ErrQualityInvalid
	}
	f.FromDay, f.ToDay, err = model.QualityDateRange(from, to, now)
	return f, page, err
}

func QualityCredits(c *gin.Context) {
	f, page, err := qualityCreditQuery(c.Request.URL.RawQuery, time.Now())
	if err != nil {
		qualityError(c, err)
		return
	}
	reader, err := service.QualitySession(c.Request.Context(), c.GetInt("id"))
	if err != nil {
		qualityError(c, err)
		return
	}
	if err = reader.Credits(f, page); err != nil {
		qualityError(c, err)
		return
	}
	common.ApiSuccess(c, page)
}
