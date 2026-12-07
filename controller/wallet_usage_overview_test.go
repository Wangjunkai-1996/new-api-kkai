package controller

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWalletUsageOverviewSessionAndResponse(t *testing.T) {
	db := walletCallbackDB(t)
	useEmptyWalletUsageOverviewOptions(t)
	require.NoError(t, db.AutoMigrate(&model.MembershipBillingRecord{}))
	require.NoError(t, db.Create(&model.User{Id: 61, Username: "wallet-overview", AffCode: "overview-1", Quota: 41900000}).Error)
	require.NoError(t, db.Create(&model.User{Id: 62, Username: "wallet-other-user", AffCode: "overview-2", Quota: 90000}).Error)
	require.NoError(t, db.Create(&model.MembershipBillingRecord{
		RequestID: "private-request-id", UserID: 61, Scope: model.MembershipBillingScopeRelay,
		Source: model.MembershipWalletSource, State: "reserved", ReservedQuota: 28935000,
		Snapshot: `{"account_id":72,"internal":"private-snapshot"}`,
	}).Error)

	for _, test := range []struct {
		name, enabled, code string
		tenant              *model.TenantContext
		authVersion         int64
		useAccessToken      bool
		status              int
	}{
		{"default off", "", "NOT_FOUND", &model.TenantContext{}, 1, false, http.StatusNotFound},
		{"enabled platform session", "true", "", &model.TenantContext{}, 1, false, http.StatusOK},
		{"explicitly paused", "false", "NOT_FOUND", &model.TenantContext{}, 1, false, http.StatusNotFound},
		{"tenant host", "true", "NOT_FOUND", &model.TenantContext{TenantID: 7}, 1, false, http.StatusNotFound},
		{"missing host context", "true", "NOT_FOUND", nil, 1, false, http.StatusNotFound},
		{"missing session", "true", "AUTH_UNAUTHORIZED", &model.TenantContext{}, 0, false, http.StatusUnauthorized},
		{"personal access token", "true", "AUTH_UNAUTHORIZED", &model.TenantContext{}, 1, true, http.StatusUnauthorized},
		{"stale session", "true", "AUTH_SESSION_REVOKED", &model.TenantContext{}, 2, false, http.StatusUnauthorized},
		{"unreadable ledger", "true", "WALLET_STATE_UNAVAILABLE", &model.TenantContext{}, 1, false, http.StatusServiceUnavailable},
	} {
		t.Run(test.name, func(t *testing.T) {
			if test.enabled != "" {
				require.NoError(t, model.UpdateOption(model.MemberWalletUsageOverviewOption, test.enabled))
			}
			if test.status == http.StatusServiceUnavailable {
				require.NoError(t, db.Model(&model.MembershipBillingRecord{}).Where("request_id = ?", "private-request-id").Update("snapshot", "private-invalid-snapshot").Error)
			}
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodGet, "/api/user/topup/usage-overview?user_id=62&tenant_id=7", nil)
			if test.tenant != nil {
				common.SetContextKey(c, constant.ContextKeyTenantContext, *test.tenant)
			}
			c.Set("id", 61)
			c.Set("session_id", "dashboard-session")
			c.Set("auth_version", test.authVersion)
			c.Set("session_version", int64(1))
			c.Set("use_access_token", test.useAccessToken)
			GetWalletUsageOverview(c)

			assert.Equal(t, test.status, recorder.Code)
			assert.Equal(t, "private, no-store", recorder.Header().Get("Cache-Control"))
			assert.NotContains(t, recorder.Body.String(), "private-")
			var result struct {
				Success bool                     `json:"success"`
				Code    string                   `json:"code"`
				Data    *dto.WalletUsageOverview `json:"data"`
			}
			require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &result))
			assert.Equal(t, test.code, result.Code)
			if test.status == http.StatusOK {
				assert.True(t, result.Success)
				require.NotNil(t, result.Data)
				assert.Equal(t, "41900000", result.Data.AvailableQuota)
				assert.Equal(t, "28935000", result.Data.MemberWalletReservedQuota)
				assert.EqualValues(t, 1, result.Data.MemberWalletReservedCount)
				assert.Equal(t, "0", result.Data.MemberWalletSettledTodayQuota)
				assert.Equal(t, "Asia/Shanghai", result.Data.SettlementTimezone)
			} else {
				assert.False(t, result.Success)
				assert.Nil(t, result.Data)
			}
		})
	}
}

func TestWalletUsageOverviewStatusCapability(t *testing.T) {
	walletCallbackDB(t)
	useEmptyWalletUsageOverviewOptions(t)
	require.Error(t, model.UpdateOption(model.MemberWalletUsageOverviewOption, "TRUE"))
	for _, test := range []struct {
		name, enabled string
		platform      bool
		wantField     bool
	}{
		{"default off", "", true, false},
		{"platform enabled", "true", true, true},
		{"host context missing", "true", false, false},
		{"explicitly paused", "false", true, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if test.enabled != "" {
				require.NoError(t, model.UpdateOption(model.MemberWalletUsageOverviewOption, test.enabled))
			}
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodGet, "/api/status", nil)
			if test.platform {
				common.SetContextKey(c, constant.ContextKeyTenantContext, model.TenantContext{})
			}
			GetStatus(c)
			require.Equal(t, http.StatusOK, recorder.Code)
			var result struct {
				Data map[string]any `json:"data"`
			}
			require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &result))
			capability, present := result.Data["member_wallet_usage_overview_enabled"]
			assert.Equal(t, test.wantField, present)
			if test.wantField {
				assert.Equal(t, true, capability)
			}
		})
	}
}

func useEmptyWalletUsageOverviewOptions(t *testing.T) {
	t.Helper()
	common.OptionMapRWMutex.Lock()
	previousOptions := common.OptionMap
	common.OptionMap = make(map[string]string)
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		common.OptionMap = previousOptions
		common.OptionMapRWMutex.Unlock()
	})
}
