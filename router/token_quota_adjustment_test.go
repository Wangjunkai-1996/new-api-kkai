package router

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTokenQuotaAdjustmentRoute(t *testing.T) {
	oldDB, oldLog := model.DB, model.LOG_DB
	t.Cleanup(func() { model.DB, model.LOG_DB = oldDB, oldLog })
	setupRelayRouterTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.UserAccessToken{}, &model.UserSession{}, &model.AuditLog{}, &model.KKAIIdempotencyKey{}))
	global, critical, batch := common.GlobalApiRateLimitEnable, common.CriticalRateLimitEnable, common.BatchUpdateEnabled
	common.GlobalApiRateLimitEnable, common.CriticalRateLimitEnable, common.BatchUpdateEnabled = false, false, false
	common.OptionMapRWMutex.Lock()
	oldOptions := common.OptionMap
	common.OptionMap = map[string]string{}
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		common.GlobalApiRateLimitEnable, common.CriticalRateLimitEnable, common.BatchUpdateEnabled = global, critical, batch
		common.OptionMapRWMutex.Lock()
		common.OptionMap = oldOptions
		common.OptionMapRWMutex.Unlock()
	})
	engine := gin.New()
	SetApiRouter(engine)
	user := model.User{Username: "quota-owner", AffCode: "owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Quota: 9000000, UsedQuota: 99}
	other := model.User{Username: "quota-other", AffCode: "other", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, model.DB.Create(&user).Error)
	require.NoError(t, model.DB.Create(&other).Error)
	token := model.Token{UserId: user.Id, Key: "quotaownersecret", Name: "limited", Group: "default", ExpiredTime: -1,
		RemainQuota: 100, UsedQuota: 40, AccessedTime: 123, ModelLimitsEnabled: true, ModelLimits: "model-a", AllowIps: common.GetPointer("127.0.0.1")}
	require.NoError(t, model.DB.Create(&token).Error)
	second := model.Token{UserId: user.Id, Key: "quotasecondsecret", RemainQuota: 100}
	require.NoError(t, model.DB.Create(&second).Error)

	pat := func(userID int, scope string) string {
		t.Helper()
		suffix, err := common.GenerateRandomCharsKey(43)
		require.NoError(t, err)
		raw := model.AccessTokenPrefix + suffix
		grant := model.UserAccessToken{Name: scope, TokenHash: model.AccessTokenFingerprint(raw), TokenHint: model.AccessTokenHint(raw)}
		require.NoError(t, grant.SetScopes([]string{scope}))
		require.NoError(t, model.CreateUserAccessToken(userID, &grant, service.AccessTokenMaxPerUser))
		return raw
	}
	write := pat(user.Id, "api_key:write")
	post := func(id int, credential, body string, status int, code string, epoch ...string) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/token/"+strconv.Itoa(id)+"/quota", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if credential != "" {
			req.Header.Set("Authorization", "Bearer "+credential)
		}
		if len(epoch) > 0 {
			req.Header.Set("X-KKAI-Credit-Epoch", epoch[0])
		}
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		require.Equal(t, status, rec.Code, rec.Body.String())
		assert.NotContains(t, rec.Body.String(), token.Key)
		var response struct {
			Success *bool  `json:"success"`
			Code    string `json:"code"`
		}
		require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &response))
		require.NotNil(t, response.Success)
		assert.Equal(t, status == http.StatusOK, *response.Success)
		if code != "" {
			assert.Equal(t, code, response.Code)
		}
		return rec.Body.String()
	}

	const add = `{"action":"increase","quota":30,"request_id":"order_1"}`
	post(token.Id, "", add, 401, "")
	post(token.Id, "sk-"+token.Key, add, 401, "")
	for _, scope := range []string{"api_key:read", "api_key:reveal"} {
		post(token.Id, pat(user.Id, scope), add, 403, "ACCESS_TOKEN_SCOPE_DENIED")
	}
	session, err := service.CreateLoginSession(user.Id, "test", "127.0.0.1", "quota-adjust")
	require.NoError(t, err)
	for _, tc := range []struct {
		credential, body     string
		before, delta, after int
		replayed             bool
	}{
		{write, add, 100, 30, 130, false},
		{session.AccessToken, `{"action":"decrease","quota":20,"request_id":"order_2"}`, 130, -20, 110, false},
		{write, add, 100, 30, 130, true},
	} {
		raw := post(token.Id, tc.credential, tc.body, 200, "")
		var response struct {
			Data map[string]any `json:"data"`
		}
		require.NoError(t, common.UnmarshalJsonStr(raw, &response))
		assert.Equal(t, float64(token.Id), response.Data["token_id"])
		assert.Equal(t, float64(tc.before), response.Data["before_quota"])
		assert.Equal(t, float64(tc.delta), response.Data["change_quota"])
		assert.Equal(t, float64(tc.after), response.Data["after_quota"])
		assert.Equal(t, tc.replayed, response.Data["replayed"])
		var audit model.AuditLog
		require.NoError(t, model.LOG_DB.Where("action = ? AND user_id = ?", "token.quota_adjust", user.Id).Last(&audit).Error)
		require.True(t, audit.Success)
		require.NotNil(t, audit.Other.Op)
		encoded, err := common.Marshal(audit)
		require.NoError(t, err)
		assert.NotContains(t, string(encoded), token.Key)
		assert.NotContains(t, string(encoded), tc.credential)
		assert.Equal(t, fmt.Sprint(tc.delta), fmt.Sprintf("%s", audit.Other.Op.Params["change_quota"]))
		assert.Equal(t, fmt.Sprint(tc.replayed), fmt.Sprintf("%s", audit.Other.Op.Params["replayed"]))
	}

	post(token.Id, pat(other.Id, "api_key:write"), add, 404, "token_not_found")
	post(99999, write, add, 404, "token_not_found")
	post(second.Id, write, add, 409, "idempotency_conflict")
	post(token.Id, write, `{"action":"increase","quota":31,"request_id":"order_1"}`, 409, "idempotency_conflict")
	post(token.Id, write, `{"action":"decrease","quota":30,"request_id":"order_1"}`, 409, "idempotency_conflict")
	post(token.Id, write, `{"action":"decrease","quota":111,"request_id":"insufficient"}`, 409, "quota_insufficient")
	post(token.Id, write, `{"action":"increase","quota":2147483647,"request_id":"overflow"}`, 409, "quota_overflow")
	post(0, write, add, 400, "invalid_quota_request")
	for _, body := range []string{
		`{"action":"set","quota":1,"request_id":"set"}`,
		`{"action":"increase","quota":0,"request_id":"zero"}`,
		`{"action":"decrease","quota":-1,"request_id":"negative"}`,
		`{"action":"increase","quota":1.5,"request_id":"fraction"}`,
		`{"action":"increase","quota":2147483648,"request_id":"oversize"}`,
		`{"action":"increase","quota":1}`,
		`{"action":"increase","quota":1,"request_id":" bad"}`,
		`{"action":"increase","quota":1,"request_id":"` + strings.Repeat("a", 129) + `"}`,
	} {
		post(token.Id, write, body, 400, "invalid_quota_request")
	}
	var stored model.Token
	require.NoError(t, model.DB.First(&stored, token.Id).Error)
	token.RemainQuota = 110
	assert.Equal(t, token, stored)
	var wallet model.User
	require.NoError(t, model.DB.First(&wallet, user.Id).Error)
	assert.Equal(t, user.Quota, wallet.Quota)
	assert.Equal(t, user.UsedQuota, wallet.UsedQuota)

	for _, tc := range []struct {
		status, want int
		expiry       int64
	}{
		{common.TokenStatusExhausted, common.TokenStatusEnabled, -1},
		{common.TokenStatusDisabled, common.TokenStatusDisabled, -1},
		{common.TokenStatusExhausted, common.TokenStatusExhausted, 1},
	} {
		require.NoError(t, model.DB.Model(&second).Updates(map[string]any{"remain_quota": 0, "status": tc.status, "expired_time": tc.expiry}).Error)
		body := fmt.Sprintf(`{"action":"increase","quota":1,"request_id":"recover:%d:%d"}`, tc.status, tc.expiry)
		post(second.Id, write, body, 200, "")
		var changed model.Token
		require.NoError(t, model.DB.First(&changed, second.Id).Error)
		assert.Equal(t, tc.want, changed.Status)
		assert.Equal(t, 1, changed.RemainQuota)
	}
	require.NoError(t, model.DB.Model(&second).Update("unlimited_quota", true).Error)
	post(second.Id, write, `{"action":"increase","quota":1,"request_id":"unlimited"}`, 409, "quota_unlimited")
	common.OptionMapRWMutex.Lock()
	common.OptionMap[common.CreditEpochOption] = `{"version":1,"migration_id":"cutover-1","source_epoch":"legacy_075","target_epoch":"usd_credit_v1","numerator":3,"denominator":40,"plan_hash":"wallet-plan","pricing_plan_hash":"price-plan","legacy_max_ids":{},"applied_at":1,"legacy_topup_policy":"hold"}`
	common.OptionMapRWMutex.Unlock()
	post(token.Id, write, add, 409, "credit_epoch_mismatch")
	post(token.Id, write, `{"action":"increase","quota":1,"request_id":"epoch-ok"}`, 200, "", "usd_credit_v1:cutover-1")
}
