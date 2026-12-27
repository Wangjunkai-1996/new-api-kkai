package router

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/console_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAnnouncementReceiptsRequireSessionAndStayPrivate(t *testing.T) {
	oldDB, oldLogDB := model.DB, model.LOG_DB
	settings := console_setting.GetConsoleSetting()
	saved := settings.Announcements
	t.Cleanup(func() {
		model.DB, model.LOG_DB = oldDB, oldLogDB
		settings.Announcements = saved
	})
	setupRelayRouterTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.UserSession{}, &model.AuditLog{}))
	settings.Announcements = `[{"id":7,"content":"published","publishDate":"2020-06-07T04:30:00Z"}]`
	user := model.User{Id: 912, Username: "reader", AffCode: "read", Status: common.UserStatusEnabled, Role: common.RoleCommonUser, Group: "default"}
	require.NoError(t, model.DB.Create(&user).Error)
	session, err := service.CreateLoginSession(user.Id, "test", "127.0.0.1", "announcements")
	require.NoError(t, err)
	engine := gin.New()
	engine.Use(middleware.TenantRouting(nil, false, "api.kkai.win"))
	SetApiRouter(engine)
	for _, tc := range []struct {
		method        string
		authenticated bool
		want          int
	}{
		{http.MethodGet, false, http.StatusUnauthorized},
		{http.MethodPut, false, http.StatusUnauthorized},
		{http.MethodPut, true, http.StatusOK},
		{http.MethodGet, true, http.StatusOK},
	} {
		var body string
		if tc.method == http.MethodPut {
			body = `{"userId":912,"changes":{"id:7":{"read":true}}}`
		}
		req := httptest.NewRequest(tc.method, "https://api.kkai.win/api/user/announcement-receipts", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "https://api.kkai.win")
		if tc.authenticated {
			req.Header.Set("Authorization", "Bearer "+session.AccessToken)
		}
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		require.Equal(t, tc.want, w.Code, w.Body.String())
		if tc.authenticated {
			assert.Contains(t, w.Header().Get("Cache-Control"), "no-store")
			assert.Contains(t, w.Body.String(), `"id:7":{"read":true}`)
		}
	}
}
