package router

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestWalletRefundRoutesRespectDashboardAndPersonalLedger(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "refund-routes.db")), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
	oldDB, oldRedis := model.DB, common.RedisEnabled
	model.DB, common.RedisEnabled = db, false
	t.Cleanup(func() { model.DB, common.RedisEnabled = oldDB, oldRedis })
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.UserSession{}, &model.WalletRefundActivity{}))
	user := model.User{Id: 84321, Username: "refund-member", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default"}
	require.NoError(t, db.Create(&user).Error)
	bundle, err := service.CreateLoginSession(user.Id, "test", "192.0.2.109", "refund-test")
	require.NoError(t, err)
	require.NoError(t, db.Create(&[]model.WalletRefundActivity{
		{UserID: user.Id, ItemID: "private-reward", Kind: "rebate_return", Quota: -20, CreatedAt: 1},
		{UserID: user.Id + 1, ItemID: "other-refund", Kind: "refund_paid", AmountMinor: 50000, Currency: "CNY", Exponent: 2, CreatedAt: 2},
	}).Error)
	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		common.SetContextKey(c, constant.ContextKeyTenantContext, model.TenantContext{TenantID: model.PlatformTenantID})
	})
	SetApiRouter(engine)
	for _, test := range []struct {
		method, path, token string
		status              int
	}{
		{http.MethodGet, "/api/user/topup/refund-activity", "", http.StatusUnauthorized},
		{http.MethodGet, "/api/user/84321/refunds", "", http.StatusUnauthorized},
		{http.MethodPost, "/api/user/84321/refunds/quote", bundle.AccessToken, http.StatusForbidden},
		{http.MethodPost, "/api/user/84321/refunds", bundle.AccessToken, http.StatusForbidden},
		{http.MethodPost, "/api/user/84321/refunds/wr_test/items/item/mark-paid", bundle.AccessToken, http.StatusForbidden},
		{http.MethodPost, "/api/user/84321/refunds/evidence", bundle.AccessToken, http.StatusForbidden},
		{http.MethodGet, "/api/user/topup/refund-activity?user_id=84322", bundle.AccessToken, http.StatusOK},
	} {
		req := httptest.NewRequest(test.method, test.path, strings.NewReader("{}"))
		req.Header.Set("Content-Type", "application/json")
		if test.token != "" {
			req.Header.Set("Authorization", "Bearer "+test.token)
		}
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		require.Equal(t, test.status, rec.Code, "%s %s: %s", test.method, test.path, rec.Body.String())
		if test.status == http.StatusOK {
			var response struct {
				Data struct {
					Items []map[string]any `json:"items"`
					Total int              `json:"total"`
				} `json:"data"`
			}
			require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &response))
			require.Len(t, response.Data.Items, 1)
			assert.Equal(t, 1, response.Data.Total)
			assert.Equal(t, map[string]any{"id": "1", "kind": "rebate_return", "quota": "-20", "created_at": float64(1)}, response.Data.Items[0])
		}
	}
}
