package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestAnnouncementImageRequiresRootAndTrustedOrigin(t *testing.T) {
	oldDB, oldLogDB := model.DB, model.LOG_DB
	t.Cleanup(func() { model.DB, model.LOG_DB = oldDB, oldLogDB })
	setupRelayRouterTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.UserSession{}, &model.AuditLog{}))
	engine := gin.New()
	SetApiRouter(engine)
	for i, tc := range []struct {
		name   string
		role   int
		origin string
		status int
		code   string
	}{
		{"admin", common.RoleAdminUser, "https://api.kkai.win", 403, "AUTH_INSUFFICIENT_PRIVILEGE"},
		{"foreign", common.RoleRootUser, "https://example.org", 403, "AUTH_ORIGIN_FORBIDDEN"},
		{"root", common.RoleRootUser, "https://api.kkai.win", 400, "ANNOUNCEMENT_IMAGE_INVALID"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			user := model.User{Id: 301 + i, Username: tc.name, AffCode: tc.name, Role: tc.role, Status: common.UserStatusEnabled, Group: "default"}
			require.NoError(t, model.DB.Create(&user).Error)
			session, err := service.CreateLoginSession(user.Id, "test", "127.0.0.1", "announcement-image")
			require.NoError(t, err)
			req := httptest.NewRequest(http.MethodPost, "https://api.kkai.win/api/option/announcement_image", nil)
			req.Header.Set("Authorization", "Bearer "+session.AccessToken)
			req.Header.Set("Origin", tc.origin)
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, req)
			require.Equal(t, tc.status, w.Code, w.Body.String())
			require.Contains(t, w.Body.String(), tc.code)
		})
	}
}
