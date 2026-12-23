package service

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCustomGroupRouting(t *testing.T) {
	previousGroups, previousRatios := setting.UserUsableGroups2JSONString(), ratio_setting.GroupRatio2JSONString()
	t.Cleanup(func() {
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(previousGroups))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(previousRatios))
	})
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Default","IMG":"Image","pro":"Pro"}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"IMG":1.5,"pro":3}`))
	for _, cache := range []bool{false, true} {
		t.Run(fmt.Sprintf("cache=%t", cache), func(t *testing.T) {
			db := newImageStudioChannelSelectionTestDB(t)
			first := seedImageStudioSelectionChannel(t, db, "default", "gpt-5.4", constant.ChannelTypeOpenAI, 10)
			second := seedImageStudioSelectionChannel(t, db, "default", "gpt-5.4", constant.ChannelTypeOpenAI, 5)
			pro := seedImageStudioSelectionChannel(t, db, "pro", "gpt-5.4", constant.ChannelTypeOpenAI, 50)
			image := seedImageStudioSelectionChannel(t, db, "IMG", "gpt-image-2", constant.ChannelTypeOpenAI, 50)
			common.MemoryCacheEnabled = cache
			if cache {
				require.NoError(t, model.SyncChannelCacheOnce())
			}
			request := func(name string, cross bool) *RetryParam {
				ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
				ctx.Request = httptest.NewRequest("POST", "/v1/responses", nil)
				common.SetContextKey(ctx, constant.ContextKeyTokenAutoGroups, []string{"default", "pro", "IMG"})
				common.SetContextKey(ctx, constant.ContextKeyUserGroup, "default")
				common.SetContextKey(ctx, constant.ContextKeyTokenGroup, CustomTokenGroup)
				common.SetContextKey(ctx, constant.ContextKeyTokenCrossGroupRetry, cross)
				return &RetryParam{Ctx: ctx, TokenGroup: CustomTokenGroup, ModelName: name}
			}
			affinity := operation_setting.GetChannelAffinitySetting()
			previous := *affinity
			t.Cleanup(func() { *affinity = previous })
			affinity.Enabled = true
			affinity.Rules = []operation_setting.ChannelAffinityRule{{
				Name: "group-test", ModelRegex: []string{"^gpt-5"}, SessionMode: "prefer",
				KeySources: []operation_setting.ChannelAffinityKeySource{{Type: "request_header", Key: "X-Session"}},
			}}
			bound := func(keyID int) *RetryParam {
				p := request("gpt-5.4", true)
				common.SetContextKey(p.Ctx, constant.ContextKeyTokenId, keyID)
				p.Ctx.Request.Header.Set("X-Session", "custom-group-request")
				return p
			}
			original := bound(45)
			GetPreferredChannelByAffinity(original.Ctx, original.ModelName, CustomTokenGroup)
			t.Cleanup(func() { ClearCurrentChannelAffinityCache(original.Ctx) })
			RecordChannelAffinity(original.Ctx, pro.Id)
			foreign := bound(46)
			_, found := GetPreferredChannelByAffinity(foreign.Ctx, foreign.ModelName, CustomTokenGroup)
			assert.False(t, found)
			affinity.Rules[0].SessionMode = "strict"
			strict := bound(45)
			ch, _, err := SelectChannelForRequest(strict.Ctx, strict.ModelName, strict)
			require.Nil(t, err)
			require.Equal(t, pro.Id, ch.Id)
			// A temporary outage must still respect strict affinity. Removing
			// the bound group from the key must let the very next request route.
			affinity.KeepOnChannelDisabled = true
			require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", pro.Id).Update("status", common.ChannelStatusManuallyDisabled).Error)
			if cache {
				require.NoError(t, model.SyncChannelCacheOnce())
			}
			unavailable := bound(45)
			_, _, err = SelectChannelForRequest(unavailable.Ctx, unavailable.ModelName, unavailable)
			require.NotNil(t, err)
			assert.Equal(t, http.StatusServiceUnavailable, err.StatusCode)
			require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", pro.Id).Update("status", common.ChannelStatusEnabled).Error)
			if cache {
				require.NoError(t, model.SyncChannelCacheOnce())
			}
			edited := bound(45)
			common.SetContextKey(edited.Ctx, constant.ContextKeyTokenAutoGroups, []string{"default", "IMG"})
			ch, routed, err := SelectChannelForRequest(edited.Ctx, edited.ModelName, edited)
			require.Nil(t, err)
			require.NotNil(t, ch)
			assert.Equal(t, first.Id, ch.Id)
			assert.Equal(t, "default", routed)
			assert.True(t, ShouldSkipRetryAfterChannelAffinityFailure(edited.Ctx))
			_, found = GetPreferredChannelByAffinity(original.Ctx, original.ModelName, CustomTokenGroup)
			assert.False(t, found)
			RecordChannelAffinity(original.Ctx, pro.Id)
			affinity.KeepOnChannelDisabled = previous.KeepOnChannelDisabled
			affinity.Rules[0].SessionMode = "prefer"
			prefer := bound(45)
			ch, _, err = SelectChannelForRequest(prefer.Ctx, prefer.ModelName, prefer)
			require.Nil(t, err)
			assert.Equal(t, first.Id, ch.Id)
			p := request("gpt-image-2", false)
			selected, group, selectErr := SelectChannelForRequest(p.Ctx, p.ModelName, p)
			require.Nil(t, selectErr)
			assert.Equal(t, "IMG", group)
			assert.Equal(t, image.Id, selected.Id)
			p = request("missing", true)
			_, _, selectErr = SelectChannelForRequest(p.Ctx, p.ModelName, p)
			require.NotNil(t, selectErr)
			assert.Equal(t, http.StatusNotFound, selectErr.StatusCode)
			p = request("gpt-5.4", true)
			GetChannelConstraints(p.Ctx).AddPin(dto.ChannelPin{ChannelId: image.Id})
			_, _, selectErr = SelectChannelForRequest(p.Ctx, p.ModelName, p)
			require.NotNil(t, selectErr)
			assert.Equal(t, http.StatusForbidden, selectErr.StatusCode)

			p = request("gpt-5.4", true)
			for index, want := range []model.Channel{first, second, pro} {
				channel, actualGroup, err := CacheGetRandomSatisfiedChannel(p)
				require.NoError(t, err)
				require.NotNil(t, channel)
				assert.Equal(t, want.Id, channel.Id)
				assert.Equal(t, want.Group, actualGroup)
				assert.Equal(t, index, p.GetRetry())
				p.ExcludedChannelIDs = append(p.ExcludedChannelIDs, channel.Id)
				p.IncreaseRetry()
			}
			require.NoError(t, db.Model(&model.Ability{}).Where("channel_id IN ?", []int{first.Id, second.Id}).Update("enabled", false).Error)
			require.NoError(t, db.Model(&model.Channel{}).Where("id IN ?", []int{first.Id, second.Id}).Update("status", common.ChannelStatusManuallyDisabled).Error)
			if cache {
				require.NoError(t, model.SyncChannelCacheOnce())
			}
			p = request("gpt-5.4", false)
			_, _, selectErr = SelectChannelForRequest(p.Ctx, p.ModelName, p)
			require.NotNil(t, selectErr)
			assert.Equal(t, http.StatusServiceUnavailable, selectErr.StatusCode)
			p = request("gpt-5.4", true)
			selected, group, selectErr = SelectChannelForRequest(p.Ctx, p.ModelName, p)
			require.Nil(t, selectErr)
			assert.Equal(t, pro.Id, selected.Id)
			assert.Equal(t, "pro", group)
			p = request("gpt-5.4", true)
			p.LockedGroup = "default"
			_, _, selectErr = SelectChannelForRequest(p.Ctx, p.ModelName, p)
			require.NotNil(t, selectErr)
			assert.Equal(t, http.StatusServiceUnavailable, selectErr.StatusCode)
		})
	}
}
