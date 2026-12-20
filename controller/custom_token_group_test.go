package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func customTokenFixture(t *testing.T) *model.User {
	t.Helper()
	initModelListColumnNames(t)
	configureTokenAutoGroupsTest(t, "2", `["default"]`)
	user := setupTokenAutoGroupsControllerTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Ability{}, &model.Channel{}))
	require.NoError(t, model.DB.Create(&[]model.Ability{
		{Group: "default", Model: "shared", ChannelId: 1, Enabled: false},
		{Group: "vip", Model: "shared", ChannelId: 2, Enabled: true},
		{Group: "vip", Model: "private-model", ChannelId: 2, Enabled: true},
		{Group: "vip", Model: "gpt-4-gizmo-demo", ChannelId: 2, Enabled: true},
		{Group: "other", Model: "outside", ChannelId: 3, Enabled: true},
	}).Error)
	previous := operation_setting.SelfUseModeEnabled
	operation_setting.SelfUseModeEnabled = true
	t.Cleanup(func() { operation_setting.SelfUseModeEnabled = previous })
	return user
}

func TestCustomTokenLifecycle(t *testing.T) {
	user := customTokenFixture(t)
	request := baseAutoTokenRequest("custom-key")
	request["group"] = service.CustomTokenGroup
	request["auto_groups"] = []string{"vip", "default"}
	delete(request, "cross_group_retry")
	ctx, rec := newTokenAutoGroupsAuthenticatedContext(t, http.MethodPost, "/api/token/", request, user.Id)
	AddToken(ctx)
	resp := decodeAPIResponse(t, rec)
	require.True(t, resp.Success, resp.Message)
	var token model.Token
	require.NoError(t, model.DB.First(&token).Error)
	assert.True(t, token.CrossGroupRetry)
	assert.JSONEq(t, `["vip","default"]`, token.AutoGroups)
	assert.False(t, updateTokenGroup(t, token.Id, user.Id, "default").Success)

	request["id"] = token.Id
	update := func() tokenAPIResponse {
		ctx, rec := newTokenAutoGroupsAuthenticatedContext(t, http.MethodPut, "/api/token/", request, user.Id)
		UpdateToken(ctx)
		return decodeAPIResponse(t, rec)
	}
	delete(request, "auto_groups")
	request["cross_group_retry"] = false
	require.True(t, update().Success)
	delete(request, "cross_group_retry")
	request["name"] = "renamed"
	require.True(t, update().Success)
	require.NoError(t, model.DB.First(&token, token.Id).Error)
	assert.False(t, token.CrossGroupRetry)
	assert.JSONEq(t, `["vip","default"]`, token.AutoGroups)
	request["auto_groups"] = nil
	assert.False(t, update().Success)
	request["auto_groups"] = []string{}
	assert.False(t, update().Success)
	request["group"] = "default"
	delete(request, "auto_groups")
	assert.False(t, update().Success)
	request["auto_groups"] = []string{}
	assert.False(t, update().Success, "legacy forms also submit an empty array")
	request["confirm_custom_group_exit"] = true
	require.True(t, update().Success)
	require.NoError(t, model.DB.First(&token, token.Id).Error)
	assert.Empty(t, token.AutoGroups)
	assert.False(t, token.CrossGroupRetry)
	assert.False(t, updateTokenGroup(t, token.Id, user.Id, service.CustomTokenGroup).Success)
	stale := token
	request["group"] = service.CustomTokenGroup
	request["auto_groups"] = []string{"vip"}
	require.True(t, update().Success)
	assert.Error(t, stale.UpdateGroup("default", nil))
	assert.Error(t, stale.UpdateFrom(stale, false))
	require.NoError(t, model.DB.First(&token, token.Id).Error)
	assert.True(t, token.CrossGroupRetry)
	assert.JSONEq(t, `["vip"]`, token.AutoGroups)
}

func TestCustomTokenRejectsInvalidSelections(t *testing.T) {
	user := customTokenFixture(t)
	for _, groups := range [][]string{nil, {}, {"auto"}, {"missing"}, {"default", "default"}, {"default", "vip", "third"}, {service.CustomTokenGroup}, {""}} {
		req := baseAutoTokenRequest("invalid")
		req["group"] = service.CustomTokenGroup
		if groups != nil {
			req["auto_groups"] = groups
		}
		ctx, rec := newTokenAutoGroupsAuthenticatedContext(t, http.MethodPost, "/api/token/", req, user.Id)
		AddToken(ctx)
		assert.False(t, decodeAPIResponse(t, rec).Success, "%v", groups)
	}
	req := baseAutoTokenRequest("tenant")
	req["group"] = service.CustomTokenGroup
	req["auto_groups"] = []string{"vip"}
	ctx, rec := newTokenAutoGroupsAuthenticatedContext(t, http.MethodPost, "/api/token/", req, user.Id)
	common.SetContextKey(ctx, constant.ContextKeyTenantID, int64(1))
	AddToken(ctx)
	assert.False(t, decodeAPIResponse(t, rec).Success)
	var count int64
	require.NoError(t, model.DB.Model(&model.Token{}).Count(&count).Error)
	assert.Zero(t, count)
}

func TestCustomTokenModelScope(t *testing.T) {
	user := customTokenFixture(t)
	ctx, rec := newTokenAutoGroupsAuthenticatedContext(t, http.MethodGet, "/api/token/auto-groups?group="+service.CustomTokenGroup, nil, user.Id)
	GetTokenAutoGroups(ctx)
	resp := decodeAPIResponse(t, rec)
	require.True(t, resp.Success, resp.Message)
	assert.JSONEq(t, `{"groups":["default","vip"],"max_count":2,"models":{"default":["shared"],"vip":["gpt-4-gizmo-demo","private-model","shared"]},"model_match_names":{"gpt-4-gizmo-demo":["gpt-4-gizmo-*"]}}`, string(resp.Data))
	token := model.Token{UserId: user.Id, Group: service.CustomTokenGroup, Name: "limited", Key: "example", ModelLimitsEnabled: true, ModelLimits: "shared"}
	require.NoError(t, token.SetAutoGroups([]string{"default", "vip"}))
	require.NoError(t, token.Insert())
	ctx, rec = newTokenAutoGroupsAuthenticatedContext(t, http.MethodGet, "/api/token/1/models", nil, user.Id)
	ctx.Params = gin.Params{{Key: "id", Value: stringInt(token.Id)}}
	GetTokenModels(ctx)
	assert.JSONEq(t, `["shared"]`, string(decodeAPIResponse(t, rec).Data))

	operation_setting.SelfUseModeEnabled = false
	require.NoError(t, model.DB.Model(&model.Ability{}).Where("channel_id = ?", 1).Update("model", "zz-unpriced-demo").Error)
	ctx, rec = newTokenAutoGroupsAuthenticatedContext(t, http.MethodGet, "/api/token/auto-groups?group="+service.CustomTokenGroup, nil, user.Id)
	GetTokenAutoGroups(ctx)
	resp = decodeAPIResponse(t, rec)
	require.True(t, resp.Success, resp.Message)
	var catalog customGroupCatalog
	require.NoError(t, common.Unmarshal(resp.Data, &catalog))
	assert.NotContains(t, catalog.Groups, "default")
	assert.NotContains(t, catalog.Models, "default")
}

func TestCustomTokenAccessAndDistribution(t *testing.T) {
	router := setupAutoGroupAccessRouter(t)
	router.GET("/v1/models/:model", middleware.TokenAuth(), func(c *gin.Context) { RetrieveModel(c, constant.ChannelTypeOpenAI) })
	for _, token := range []model.Token{
		{Key: "multi", AutoGroups: `["vip","default"]`, CrossGroupRetry: true},
		{Key: "locked", AutoGroups: `["vip","default"]`},
		{Key: "limited", AutoGroups: `["vip","default"]`, ModelLimitsEnabled: true, ModelLimits: "zz-shared-model"},
		{Key: "empty"},
		{Key: "duplicate", AutoGroups: `["vip","vip"]`},
		{Key: "revoked", AutoGroups: `["restricted"]`},
	} {
		token.UserId, token.Group, token.Status, token.ExpiredTime, token.UnlimitedQuota = 1, service.CustomTokenGroup, common.TokenStatusEnabled, -1, true
		require.NoError(t, model.DB.Create(&token).Error)
	}
	call := func(key, path, modelName string) *httptest.ResponseRecorder {
		var req *http.Request
		if modelName != "" {
			req = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"`+modelName+`"}`))
			req.Header.Set("Content-Type", "application/json")
		} else {
			req = httptest.NewRequest(http.MethodGet, path, nil)
		}
		req.Header.Set("Authorization", "Bearer sk-"+key)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	for _, key := range []string{"empty", "duplicate", "revoked"} {
		assert.Equal(t, http.StatusForbidden, call(key, "/v1/models", "").Code)
	}
	first := call("multi", "", "zz-shared-model")
	require.Equal(t, 200, first.Code, first.Body.String())
	assert.JSONEq(t, `{"auto_group":"vip","channel_id":2,"token_group":"`+service.CustomTokenGroup+`"}`, first.Body.String())
	assert.Equal(t, 200, call("locked", "", "zz-default-model").Code)
	assert.Equal(t, 404, call("multi", "", "zz-restricted-model").Code)
	assert.Equal(t, 403, call("limited", "", "zz-vip-model").Code)
	assert.Equal(t, 404, call("limited", "/v1/models/zz-vip-model", "").Code)
	assert.Equal(t, 200, call("limited", "/v1/models/zz-shared-model", "").Code)
	assert.Equal(t, map[string]struct{}{"zz-shared-model": {}}, decodeListModelsResponse(t, call("limited", "/v1/models", "")))
	require.NoError(t, model.DB.Model(&model.Ability{}).Where("channel_id = ?", 2).Update("enabled", false).Error)
	assert.Equal(t, 503, call("locked", "", "zz-shared-model").Code)
	fallback := call("multi", "", "zz-shared-model")
	require.Equal(t, 200, fallback.Code, fallback.Body.String())
	assert.JSONEq(t, `{"auto_group":"default","channel_id":1,"token_group":"`+service.CustomTokenGroup+`"}`, fallback.Body.String())
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Default"}`))
	assert.Equal(t, map[string]struct{}{"zz-default-model": {}, "zz-shared-model": {}}, decodeListModelsResponse(t, call("multi", "/v1/models", "")))
}

func TestCustomTokenReservedGroup(t *testing.T) {
	const reserved = common.CustomTokenGroup
	assert.Error(t, ratio_setting.CheckGroupRatio(`{"`+reserved+`":1}`))
	assert.Error(t, setting.ValidateAutoGroupsJSON(`["`+reserved+`"]`))
	assert.Error(t, setting.ValidateAutoGroupProfilesJSON(`{"auto2":["`+reserved+`"]}`))
	assert.ErrorContains(t, validateChannel(&model.Channel{Group: "default, " + reserved}, false), "reserved")
	assert.NoError(t, ratio_setting.CheckGroupRatio(`{"custom":1}`))
	assert.NoError(t, setting.ValidateAutoGroupProfilesJSON(`{"auto2":["custom"]}`))
}

func TestCustomTokenDisabledRetryAndRevocation(t *testing.T) {
	user := customTokenFixture(t)
	req := baseAutoTokenRequest("manual")
	req["group"] = service.CustomTokenGroup
	req["auto_groups"] = []string{"vip"}
	req["cross_group_retry"] = false
	ctx, rec := newTokenAutoGroupsAuthenticatedContext(t, http.MethodPost, "/api/token/", req, user.Id)
	AddToken(ctx)
	require.True(t, decodeAPIResponse(t, rec).Success)
	var token model.Token
	require.NoError(t, model.DB.First(&token).Error)
	assert.False(t, token.CrossGroupRetry)

	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Default"}`))
	for _, status := range []int{common.TokenStatusDisabled, common.TokenStatusEnabled} {
		statusChange := map[string]any{"id": token.Id, "status": status, "group": "default", "auto_groups": []string{}}
		ctx, rec = newTokenAutoGroupsAuthenticatedContext(t, http.MethodPut, "/api/token/?status_only=true", statusChange, user.Id)
		UpdateToken(ctx)
		assert.Equal(t, status == common.TokenStatusDisabled, decodeAPIResponse(t, rec).Success)
	}
	require.NoError(t, model.DB.First(&token, token.Id).Error)
	assert.Equal(t, common.TokenStatusDisabled, token.Status)
	assert.Equal(t, service.CustomTokenGroup, token.Group)
	assert.JSONEq(t, `["vip"]`, token.AutoGroups)
}
