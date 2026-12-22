package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGroupCandyCatalogRequiresRoot(t *testing.T) {
	oldDB, oldLogDB := model.DB, model.LOG_DB
	t.Cleanup(func() { model.DB, model.LOG_DB = oldDB, oldLogDB })
	setupRelayRouterTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.UserSession{}, &model.UserAccessToken{}, &model.AuditLog{}))
	require.NoError(t, model.DB.Create(&model.Ability{Group: "default", Model: "gpt-5", ChannelId: 1, Enabled: true}).Error)
	engine := gin.New()
	SetApiRouter(engine)
	for _, actor := range []struct {
		name, scope string
		role, want  int
	}{
		{"admin", "", common.RoleAdminUser, http.StatusForbidden},
		{"root", "", common.RoleRootUser, http.StatusOK},
		{"admin-read", "option:read", common.RoleAdminUser, http.StatusForbidden},
		{"root-read", "option:read", common.RoleRootUser, http.StatusOK},
		{"root-other", "profile:read", common.RoleRootUser, http.StatusForbidden},
	} {
		t.Run(actor.name, func(t *testing.T) {
			user := model.User{Username: actor.name, AffCode: actor.name, Role: actor.role, Status: common.UserStatusEnabled, Group: "default"}
			require.NoError(t, model.DB.Create(&user).Error)
			var credential string
			if actor.scope == "" {
				session, err := service.CreateLoginSession(user.Id, "test", "127.0.0.1", "candy-check")
				require.NoError(t, err)
				credential = session.AccessToken
			} else {
				suffix, err := common.GenerateRandomCharsKey(43)
				require.NoError(t, err)
				credential = model.AccessTokenPrefix + suffix
				token := model.UserAccessToken{Name: actor.name, TokenHash: model.AccessTokenFingerprint(credential), TokenHint: model.AccessTokenHint(credential)}
				require.NoError(t, token.SetScopes([]string{actor.scope}))
				require.NoError(t, model.CreateUserAccessToken(user.Id, &token, service.AccessTokenMaxPerUser))
			}
			req := httptest.NewRequest(http.MethodGet, "/api/option/group_candy_models", nil)
			req.Header.Set("Authorization", "Bearer "+credential)
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, req)
			require.Equal(t, actor.want, w.Code, w.Body.String())
			if actor.want == http.StatusOK {
				assert.Contains(t, w.Body.String(), `"default":["gpt-5"]`)
			} else {
				assert.NotContains(t, w.Body.String(), "gpt-5")
			}
		})
	}
}
