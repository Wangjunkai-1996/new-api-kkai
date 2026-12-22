package controller

import (
	"net/http"
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTokenWorkbenchSearch(t *testing.T) {
	user := customTokenFixture(t)
	first := seedToken(t, model.DB, user.Id, "one", "prefix-1234567890")
	second := seedToken(t, model.DB, user.Id, "two", "another-123456789")
	seedToken(t, model.DB, user.Id+1, "vendor_a", "outside-123456789")
	require.NoError(t, model.DB.Model(first).Updates(map[string]any{"group": common.CustomTokenGroup, "auto_groups": `["vendor_a","vip"]`, "model_limits_enabled": true, "model_limits": "model-a,model-b", "status": 2}).Error)
	require.NoError(t, model.DB.Model(second).Updates(map[string]any{
		"group": "vendor_a", "expired_time": common.GetTimestamp() + 86400,
	}).Error)
	seedToken(t, model.DB, user.Id, "vendorXa", "literal-123456789")
	for _, tc := range []struct {
		filter    model.TokenSearch
		page      string
		id, total int
	}{
		{model.TokenSearch{Query: "VENDOR_A"}, "2", first.Id, 2},
		{model.TokenSearch{Query: "vendor_a", Route: "single"}, "1", second.Id, 1},
		{model.TokenSearch{Query: "model-b", Route: "custom", Status: []int{2}}, "1", first.Id, 1},
		{model.TokenSearch{Query: "sk-prefix"}, "1", first.Id, 1},
		{model.TokenSearch{Query: "%"}, "1", 0, 0},
		{model.TokenSearch{Attention: true}, "1", second.Id, 1},
		{model.TokenSearch{Query: "vendor_a", Route: "custom", Status: []int{1}}, "1", 0, 0},
	} {
		ctx, rec := newAuthenticatedContext(t, http.MethodPost, "/api/token/search?size=1&p="+tc.page, tc.filter, user.Id)
		SearchTokens(ctx)
		res := decodeAPIResponse(t, rec)
		require.True(t, res.Success, res.Message)
		var page struct {
			Items []tokenResponseItem
			Total int
		}
		require.NoError(t, common.Unmarshal(res.Data, &page))
		assert.Equal(t, tc.total, page.Total)
		if tc.id == 0 {
			assert.Empty(t, page.Items)
			continue
		}
		require.Len(t, page.Items, 1)
		assert.Equal(t, tc.id, page.Items[0].ID)
		assert.NotContains(t, rec.Body.String(), first.Key)
	}
}

func TestTokenWorkbenchPartialUpdate(t *testing.T) {
	user := customTokenFixture(t)
	key := seedToken(t, model.DB, user.Id, "active", "workbench-123456789")
	require.NoError(t, model.DB.Model(key).Updates(map[string]any{
		"unlimited_quota": false, "remain_quota": 90, "allow_ips": "192.0.2.1", "status": common.TokenStatusDisabled,
	}).Error)
	patch := func(userID int, body map[string]any) bool {
		t.Helper()
		id := strconv.Itoa(key.Id)
		ctx, rec := newTokenAutoGroupsAuthenticatedContext(t, http.MethodPatch, "/api/token/"+id, body, userID)
		ctx.Params = gin.Params{{Key: "id", Value: id}}
		UpdateToken(ctx)
		assert.NotContains(t, rec.Body.String(), key.Key)
		return decodeAPIResponse(t, rec).Success
	}
	assert.False(t, patch(user.Id+1, map[string]any{"name": "other"}))
	assert.False(t, patch(user.Id, map[string]any{"id": key.Id + 1, "name": "other"}))
	assert.False(t, patch(user.Id, map[string]any{"remain_quota": -1}))
	assert.False(t, patch(user.Id, map[string]any{"group": "unavailable"}))
	require.True(t, patch(user.Id, map[string]any{"group": common.CustomTokenGroup, "auto_groups": []string{"vip", "default"}, "cross_group_retry": true}))
	require.True(t, patch(user.Id, map[string]any{"name": "edited", "allow_ips": "", "status": common.TokenStatusEnabled}))
	var saved model.Token
	require.NoError(t, model.DB.First(&saved, key.Id).Error)
	assert.True(t, saved.CrossGroupRetry)
	assert.JSONEq(t, `["vip","default"]`, saved.AutoGroups)
	assert.Equal(t, common.TokenStatusDisabled, saved.Status)
	assert.Equal(t, "edited", saved.Name)
	require.NotNil(t, saved.AllowIps)
	assert.Empty(t, *saved.AllowIps)
	assert.Equal(t, 90, saved.RemainQuota)
	request := map[string]any{"group": "default", "auto_groups": []string{}, "cross_group_retry": false}
	assert.False(t, patch(user.Id, request))
	request["confirm_custom_group_exit"] = true
	require.NoError(t, model.DB.Model(key).Update("remain_quota", 43).Error)
	require.True(t, patch(user.Id, request))
	require.NoError(t, model.DB.First(&saved, key.Id).Error)
	assert.Equal(t, "default", saved.Group)
	assert.Empty(t, saved.AutoGroups)
	assert.False(t, saved.CrossGroupRetry)
	assert.Equal(t, 43, saved.RemainQuota)
	require.True(t, patch(user.Id, map[string]any{"remain_quota": 0}))
	require.NoError(t, model.DB.First(&saved, key.Id).Error)
	assert.Zero(t, saved.RemainQuota)
}

func TestTokenWorkbenchPreservesConcurrentUsage(t *testing.T) {
	user := customTokenFixture(t)
	key := seedToken(t, model.DB, user.Id, "before", "partial-123456789")
	previous := *key
	require.NoError(t, model.DB.Model(key).Updates(map[string]any{"remain_quota": 55, "used_quota": 45, "status": common.TokenStatusDisabled}).Error)
	edited := previous
	edited.Name = "after"
	edited.Group = "vip"
	fields, err := edited.UpdateSettingsFrom(previous)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"name", "group"}, fields)
	var saved model.Token
	require.NoError(t, model.DB.First(&saved, key.Id).Error)
	assert.Equal(t, 55, saved.RemainQuota)
	assert.Equal(t, 45, saved.UsedQuota)
	assert.Equal(t, common.TokenStatusDisabled, saved.Status)
	assert.Equal(t, "after", saved.Name)
	assert.Equal(t, "vip", saved.Group)
}
