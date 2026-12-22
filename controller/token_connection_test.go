package controller

import (
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type connectionPreview struct {
	Preferred *model.Token
	Model     string
	Total     int
}

func readConnection(t *testing.T, user *model.User) connectionPreview {
	t.Helper()
	ctx, rec := newAuthenticatedContext(t, http.MethodGet, "/api/token/connection", nil, user.Id)
	common.SetContextKey(ctx, constant.ContextKeyTenantID, user.TenantID)
	GetTokenConnection(ctx)
	require.Equal(t, http.StatusOK, rec.Code)
	resp := decodeAPIResponse(t, rec)
	require.True(t, resp.Success, resp.Message)
	var result connectionPreview
	require.NoError(t, common.Unmarshal(resp.Data, &result))
	return result
}

func TestTokenConnectionPagesAndSharesCatalogs(t *testing.T) {
	user := customTokenFixture(t)
	require.NoError(t, model.DB.Create(&[]model.Ability{
		{Group: "default", Model: "gpt-IMAGE-1", Enabled: true, ChannelId: 4},
		{Group: "default", Model: "chat-z", Enabled: true, ChannelId: 4},
		{Group: "default", Model: "chat-A", Enabled: true, ChannelId: 4},
		{Group: "default", Model: "another", Enabled: true, ChannelId: 4},
	}).Error)
	images := make([]model.Token, 51)
	for i := range images {
		images[i] = model.Token{UserId: user.Id, Group: "default", Key: "image-secret-" + stringInt(i),
			UnlimitedQuota: true, ModelLimitsEnabled: true, ModelLimits: "gpt-IMAGE-1"}
	}
	require.NoError(t, model.DB.Create(&images).Error)

	catalogReads := 0
	require.NoError(t, model.DB.Callback().Query().After("gorm:query").Register("test:catalog_reads", func(db *gorm.DB) {
		if db.Statement.Table == "abilities" {
			catalogReads++
		}
	}))
	result := readConnection(t, user)
	require.NotNil(t, result.Preferred)
	assert.Equal(t, 51, result.Total)
	assert.Equal(t, images[50].Id, result.Preferred.Id)
	assert.Equal(t, images[50].GetMaskedKey(), result.Preferred.Key)
	assert.Empty(t, result.Model)
	assert.Equal(t, 1, catalogReads)

	// Only the last key on page two can use text. Its own limits still apply.
	require.NoError(t, model.DB.Model(&images[0]).Update("model_limits", "chat-z,chat-A").Error)
	catalogReads = 0
	result = readConnection(t, user)
	require.NotNil(t, result.Preferred)
	assert.Equal(t, images[0].Id, result.Preferred.Id)
	assert.Equal(t, "chat-A", result.Model)
	assert.Equal(t, 1, catalogReads)
}

func TestTokenConnectionEligibilityAndIsolation(t *testing.T) {
	user := customTokenFixture(t)
	keys := []model.Token{
		{UserId: user.Id, Key: "no-credit"},
		{UserId: user.Id, Key: "expired", ExpiredTime: common.GetTimestamp(), UnlimitedQuota: true},
		{UserId: user.Id, Key: "disabled", Status: common.TokenStatusDisabled, RemainQuota: 1},
		{UserId: user.Id + 1, Key: "another-user", UnlimitedQuota: true},
		{UserId: user.Id, TenantID: 42, Key: "another-site", UnlimitedQuota: true},
	}
	require.NoError(t, model.DB.Create(&keys).Error)
	assert.Equal(t, connectionPreview{Total: 3}, readConnection(t, user))

	key := model.Token{UserId: user.Id, Key: "custom-group-secret", Name: "Custom", RemainQuota: 1,
		Group: service.CustomTokenGroup, ModelLimitsEnabled: true, ModelLimits: "gpt-4-gizmo-*"}
	require.NoError(t, key.SetAutoGroups([]string{"vip"}))
	require.NoError(t, model.DB.Create(&key).Error)
	result := readConnection(t, user)
	require.NotNil(t, result.Preferred)
	assert.Equal(t, 4, result.Total)
	assert.Equal(t, key.Id, result.Preferred.Id)
	assert.Equal(t, key.Name, result.Preferred.Name)
	assert.Equal(t, key.GetMaskedKey(), result.Preferred.Key)
	assert.Equal(t, "gpt-4-gizmo-demo", result.Model)

	ctx, rec := newAuthenticatedContext(t, http.MethodGet, "/api/token/connection", nil, user.Id)
	common.SetContextKey(ctx, constant.ContextKeyTenantID, int64(42))
	GetTokenConnection(ctx)
	assert.Equal(t, http.StatusForbidden, rec.Code)
}

func TestTokenConnectionStopsOnInvalidRouting(t *testing.T) {
	user := customTokenFixture(t)
	require.NoError(t, model.DB.Create(&[]model.Token{
		{UserId: user.Id, Key: "older-secret", Group: "vip", UnlimitedQuota: true},
		{UserId: user.Id, Key: "broken-secret", Group: service.CustomTokenGroup, AutoGroups: "invalid", UnlimitedQuota: true},
	}).Error)
	ctx, rec := newAuthenticatedContext(t, http.MethodGet, "/api/token/connection", nil, user.Id)
	GetTokenConnection(ctx)
	assert.False(t, decodeAPIResponse(t, rec).Success)
	assert.NotContains(t, rec.Body.String(), "secret")
}
