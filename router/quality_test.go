package router

import (
	"context"
	"github.com/QuantumNous/new-api/pkg/qualitynotice"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/kkaimigrate"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestQualityGuaranteeRoutes(t *testing.T) {
	old, logs := model.DB, model.LOG_DB
	t.Cleanup(func() { model.DB, model.LOG_DB = old, logs; require.NoError(t, model.InitQuality(old)) })
	t.Setenv("KKAI_QUALITY_ENABLED", "0")
	setupRelayRouterTestDB(t)
	db := model.DB
	require.NoError(t, db.AutoMigrate(&model.UserSession{}, &model.AuditLog{}))
	r := gin.New()
	r.Use(middleware.TenantRouting(nil, false, "quality.test"))
	registerQualityRoutes(r.Group("/api"))
	for _, route := range r.Routes() {
		if route.Path == "/api/quality/unsubscribe" {
			continue
		}
		if route.Path == "/api/quality/public" {
			continue
		}
		rule, ok := middleware.AccessTokenRouteRule(route.Method + " " + route.Path)
		require.True(t, ok, route.Path)
		assert.Equal(t, "session", rule.Kind())
	}
	do := func(method, path, auth, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "https://quality.test/api/"+path, strings.NewReader(body))
		if auth != "" {
			req.Header.Set("Authorization", "Bearer "+auth)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "https://quality.test")
		req.Header.Set("Idempotency-Key", "test-once")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	public := do("GET", "quality/public", "", "")
	assert.Contains(t, public.Body.String(), `"promotion_enabled":false`)
	assert.Contains(t, public.Header().Get("Cache-Control"), "no-store")
	assert.Equal(t, http.StatusUnauthorized, do("GET", "quality/self/charges", "", "").Code)
	newSession := func(id, role int, name string) string {
		require.NoError(t, db.Create(&model.User{Id: id, Username: name, AffCode: name, Status: common.UserStatusEnabled, Role: role, Group: "default"}).Error)
		session, err := service.CreateLoginSession(id, "test", "127.0.0.1", "quality")
		require.NoError(t, err)
		return session.AccessToken
	}
	owner := newSession(801, common.RoleCommonUser, "owner")
	other := newSession(802, common.RoleCommonUser, "other")
	root := newSession(803, common.RoleRootUser, "admin")
	require.Equal(t, 503, do("GET", "quality/self/notifications", owner, "").Code)
	require.NoError(t, kkaimigrate.ApplyQualityV2Expansion(context.Background(), db, kkaimigrate.Options{Offline: true}))
	t.Setenv("KKAI_QUALITY_ENABLED", "1")
	require.NoError(t, model.InitQuality(db))
	require.NoError(t, db.Create(&model.QualityCharge{ChargeID: "one", BusinessKey: "relay:q", UserID: 801, RequestID: "q", GroupKey: "secret", GroupUID: "hidden", Model: "gpt-5", ChargedQuota: 42}).Error)
	require.NoError(t, db.Create(&model.QualityRefundItem{ChargeID: "one", ItemID: "item", UserID: 801, State: "pending", PendingQuota: 42, Day: "2026-12-26"}).Error)
	t.Run("dispatch evidence", func(t *testing.T) {
		t.Setenv("WALLET_REFUND_TRACKING_ENABLED", "false")
		t.Setenv("KKAI_QUALITY_MODEL_ALIASES", "")
		require.NoError(t, db.Create(&model.QualityPolicy{GroupUID: "protected", GroupKey: "default", Model: "gpt-5", Mode: "covered", PolicyVersion: 1}).Error)
		o := model.QualityOrigin{UserID: 801, GroupKey: "default", Model: "gpt-5", BusinessKey: "relay:dispatch", RequestID: "dispatch"}
		c, _, err := model.StartQualityReservation(o, "wallet", 0)
		require.NoError(t, err)
		require.NotNil(t, c)
		_, err = model.SettleQualityReservation(c.ChargeID, 20, o)
		require.NoError(t, err)
		var review model.QualityReview
		require.NoError(t, db.Take(&review, "charge_id=?", c.ChargeID).Error)
		list := do("GET", "admin/quality/reviews?state=open&group_uid=protected", root, "")
		require.Equal(t, 200, list.Code, list.Body.String())
		assert.Contains(t, list.Body.String(), `"request_id":"dispatch"`)
		assert.Contains(t, list.Body.String(), `"settled_at_ms":`)
		path := "admin/quality/reviews/" + review.ID + "/resolve"
		req := `{"action":"recheck","sent_at_ms":1700000000000,"expected_version":"1","reason":"verified","evidence":"request-log"}`
		assert.NotContains(t, do("POST", path, other, req).Body.String(), `"success":true`)
		assert.Equal(t, 400, do("POST", path, root, strings.Replace(req, "{", `{"charged_quota":200,`, 1)).Code)
		w := do("POST", path, root, req)
		require.Equal(t, 400, w.Code, w.Body.String())
		assert.Equal(t, 400, do("POST", path, root, strings.Replace(req, `"sent_at_ms":1700000000000`, `"prior_epoch_only":true`, 1)).Code)
		require.NoError(t, db.Take(&review, "id=?", review.ID).Error)
		assert.Equal(t, "open", review.State)
		require.NoError(t, db.Take(c, "charge_id=?", c.ChargeID).Error)
		assert.Zero(t, c.SentAtMS)
		assert.EqualValues(t, 20, c.ChargedQuota)
		assert.Zero(t, c.RefundedQuota)
	})
	t.Run("mail boundaries", func(t *testing.T) {
		path := "admin/quality/mail"
		require.Equal(t, 200, do("GET", path, root, "").Code)
		require.NotContains(t, do("POST", path, other, `{"action":"preview"}`).Body.String(), `"success":true`)
		require.Equal(t, 400, do("POST", path, root, `{"action":"send","address":"recipient@example.invalid"}`).Code)
		require.Equal(t, 400, do("POST", path, root, `{"action":"preview","limit":1}`).Code)
		token := strings.Repeat("a", 64)
		hash := qualitynotice.Fingerprint(token)
		require.NoError(t, db.Create(&model.QualityMailDelivery{UserID: 801, AddressHash: "example", Attempts: 1, State: qualitynotice.Accepted}).Error)
		require.NoError(t, db.Create(&model.QualityMailAttempt{UserID: 801, Number: 1, TokenHash: hash, State: qualitynotice.Accepted}).Error)
		get := do("GET", "quality/unsubscribe", "", "")
		require.Equal(t, 200, get.Code)
		require.Contains(t, get.Body.String(), "确认退订")
		require.Contains(t, get.Header().Get("Cache-Control"), "no-store")
		var d model.QualityMailDelivery
		require.NoError(t, db.First(&d).Error)
		require.False(t, d.Unsubscribed)
		post := func(token string) *httptest.ResponseRecorder {
			req := httptest.NewRequest("POST", "https://quality.test/api/quality/unsubscribe", strings.NewReader(url.Values{"token": {token}}.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			return w
		}
		require.Equal(t, 400, post(strings.Repeat("b", 64)).Code)
		for range 2 {
			w := post(token)
			require.Equal(t, 200, w.Code, w.Body.String())
			require.Contains(t, w.Body.String(), "已退订")
			require.NotContains(t, w.Body.String(), token)
		}
		require.NoError(t, db.First(&d).Error)
		require.True(t, d.Unsubscribed)
		require.Equal(t, qualitynotice.Accepted, d.State)
	})
	path := "quality/self/charges/one"
	w := do("GET", path, owner, "")
	require.Equal(t, 200, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"net_quota":42`)
	assert.NotContains(t, w.Body.String(), "secret")
	assert.Contains(t, w.Header().Get("Cache-Control"), "no-store")
	denied := do("GET", path, other, "")
	assert.Equal(t, 404, denied.Code)
	assert.Equal(t, do("GET", "quality/self/charges/none", other, "").Body.String(), denied.Body.String())
	assert.Equal(t, 400, do("GET", "quality/self/charges?from_day=2010-01-01&to_day=2025-01-01", owner, "").Code)
	req := `{"expected_version":"1","paused":true,"reason":"test pause"}`
	path = "admin/quality/settings"
	w = do("PUT", path, other, req)
	assert.NotContains(t, w.Body.String(), `"success":true`)
	assert.Equal(t, 400, do("PUT", path, root, strings.Replace(req, "{", `{"refunded_quota":100,`, 1)).Code)
	assert.Equal(t, 404, do("GET", "admin/quality/reviews/unknown", root, "").Code)
	w = do("PUT", path, root, req)
	require.Equal(t, 200, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"paused":true`)
	assert.Equal(t, w.Body.String(), do("PUT", path, root, req).Body.String())
	assert.Equal(t, 409, do("PUT", path, root, strings.Replace(req, "true", "false", 1)).Code)
	trialPath := "admin/quality/settlement-trials"
	trial := `{"expected_version":"2","charge_ids":["one"],"reason":"reviewed"}`
	assert.NotContains(t, do("POST", trialPath, other, trial).Body.String(), `"success":true`)
	assert.Equal(t, 400, do("POST", trialPath, root, strings.Replace(trial, "{", `{"paused":false,`, 1)).Code)
	assert.Equal(t, 400, do("POST", trialPath, root, strings.Replace(trial, "{", `{"quota":10,`, 1)).Code)
	assert.Equal(t, 409, do("POST", trialPath, root, trial).Code)
	assert.Contains(t, do("GET", path, root, "").Body.String(), `"paused":true`)
}
