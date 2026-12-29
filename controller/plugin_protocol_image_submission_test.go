package controller

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	pluginruntime "github.com/QuantumNous/new-api/pkg/jsplugin"
	taskjsplugin "github.com/QuantumNous/new-api/relay/channel/task/jsplugin"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestImageProtocolOverridesPreservePluginJSONOrder(t *testing.T) {
	const source = `
export const meta = {apiVersion:1,key:"image-bridge",name:"Image Bridge",version:"1.0.0",author:{name:"Test"},models:["image-model"],fetchMode:"per_task",requiredCapabilities:["json-order@1"],protocols:["openai_image"]};
export function buildSubmitRequest(ctx){return {url:ctx.baseUrl+"/images",body:ctx.requestBody};}
export function parseSubmitResponse(){return {taskId:"vendor"};}
export function buildQueryRequest(){return {url:"https://provider.example"};}
export function parseTaskResult(){return {status:"SUCCESS"};}
export const protocols={openai_image:{
  decodeRequest(ctx){return {kind:"submit",model:ctx.model,requestBody:ctx.body.value};},
  render(){return {data:[]};}
}};`
	plugin, err := pluginruntime.NewRegistry().Register(source, pluginruntime.Options{})
	require.NoError(t, err)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	client := `{"model":"image-model","prompt":"a cat","metadata":{"zeta":1,"alpha":2}}`
	var value map[string]any
	require.NoError(t, common.UnmarshalJsonStr(client, &value))
	c.Set(pluginruntime.ContextKeyProtocolRequest, pluginruntime.ProtocolRequestContext{
		RouteRequestContext: pluginruntime.RouteRequestContext{Body: map[string]any{"kind": "json", "value": value}, BodyText: []byte(client)},
		Protocol:            pluginruntime.ProtocolOpenAIImage, Model: "image-model",
	})
	c.Set(pluginruntime.ContextKeyPinnedEndpoint, pluginruntime.PinnedEndpoint{Plugin: plugin, Protocol: pluginruntime.ProtocolOpenAIImage, Model: "image-model"})
	info := &relaycommon.RelayInfo{
		ChannelMeta:     &relaycommon.ChannelMeta{ChannelBaseUrl: "https://provider.example", UpstreamModelName: "image-model", ParamOverride: map[string]any{"response_format": "b64_json"}},
		OriginModelName: "image-model", TaskRelayInfo: &relaycommon.TaskRelayInfo{},
	}
	adaptor := taskjsplugin.New(plugin)
	adaptor.Init(info)
	require.Nil(t, adaptor.ValidateRequestAndSetAction(c, info))
	body, err := adaptor.BuildRequestBody(c, info)
	require.NoError(t, err)
	raw, err := io.ReadAll(body)
	require.NoError(t, err)
	assert.Equal(t, `{"model":"image-model","prompt":"a cat","metadata":{"zeta":1,"alpha":2},"response_format":"b64_json"}`, string(raw))
}

func TestServeTaskPluginImageProtocolAppliesChannelOverrides(t *testing.T) {
	testPluginImageSubmission(t, false)
}

func TestServeTaskPluginImageProtocolDisconnectDuringSubmissionKeepsDurableSettlement(t *testing.T) {
	testPluginImageSubmission(t, true)
}

func testPluginImageSubmission(t *testing.T, disconnect bool) {
	t.Helper()
	setupVideoProxyTestDB(t)
	require.NoError(t, i18n.Init())
	require.NoError(t, model.DB.AutoMigrate(&model.User{}, &model.KKAIOutboxEvent{}))
	if model.MembershipEnabled() {
		require.NoError(t, model.DB.AutoMigrate(model.MembershipModels()...))
	}
	require.NoError(t, model.DB.Create(&model.User{Id: 7, Username: "image-plugin-user", Group: "default", Quota: 1_000_000, Status: common.UserStatusEnabled}).Error)
	prices := ratio_setting.ModelPrice2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(prices)) })
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"doubao-seedream-5-0-lite-260128":0.01}`))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.False(t, gjson.GetBytes(raw, "response_format").Exists())
		assert.Equal(t, "updated", gjson.GetBytes(raw, "prompt").Str)
		if disconnect {
			cancel()
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":[{"url":"https://cdn.example/image.png"}],"usage":{"generated_images":1}}`)
	}))
	t.Cleanup(upstream.Close)
	const name = "doubao-seedream-5-0-lite-260128"
	const client = `{"model":"doubao-seedream-5-0-lite-260128","prompt":"cat","response_format":"url"}`
	channel := model.Channel{Type: constant.ChannelTypeDoubaoVideo, Name: "doubao", Key: "sk-test", BaseURL: &upstream.URL, Status: common.ChannelStatusEnabled, Models: name, Group: "default", ParamOverride: common.GetPointer(`{"response_format":"b64_json","prompt":"updated"}`)}
	require.NoError(t, model.DB.Create(&channel).Error)
	plugin, found := pluginruntime.DefaultRegistry.Get("doubao")
	require.True(t, found)
	pinned := pluginruntime.PinnedEndpoint{Plugin: plugin, Model: name, Protocol: pluginruntime.ProtocolOpenAIImage}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/images/generations", strings.NewReader(client))
	c.Request.Header.Set("Content-Type", "application/json")
	defer common.CleanupBodyStorage(c)
	var value map[string]any
	require.NoError(t, common.UnmarshalJsonStr(client, &value))
	c.Set(pluginruntime.ContextKeyPinnedEndpoint, pinned)
	c.Set(pluginruntime.ContextKeyProtocolRequest, pluginruntime.ProtocolRequestContext{
		RouteRequestContext: pluginruntime.RouteRequestContext{Body: map[string]any{"kind": "json", "value": value}, BodyText: []byte(client)},
		Protocol:            pinned.Protocol, Operation: "generate", Model: name})
	c.Set("resolved_task_model", name)
	common.SetContextKey(c, constant.ContextKeyUserId, 7)
	common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
	common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
	common.SetContextKey(c, constant.ContextKeyTokenGroup, "default")
	common.SetContextKey(c, constant.ContextKeyUserQuota, 1_000_000)
	require.Nil(t, middleware.SetupContextForSelectedChannel(c, &channel, name))
	deps := pluginProtocolBridgeDeps{submit: func(c *gin.Context, info *relaycommon.RelayInfo) (*taskSubmissionOutcome, *dto.TaskError) {
		info.IsPlayground = true
		info.UserSetting.BillingPreference = "wallet_only"
		// Keep the unrelated async reminder out of fixture teardown.
		info.UserSetting.QuotaWarningEnabled = common.GetPointer(false)
		info.PublicTaskID, info.LockedChannel = "task_image", &channel
		outcome, taskErr := executeTaskSubmission(c, info)
		require.Nil(t, taskErr, "submission error: %+v", taskErr)
		return outcome, taskErr
	}, downloadImage: func(url string) (string, string, error) {
		assert.False(t, disconnect)
		assert.Equal(t, "https://cdn.example/image.png", url)
		return "image/png", "QUFB", nil
	}}
	serveTaskPluginImageProtocol(c, pinned, deps)
	assert.Equal(t, "cat", value["prompt"])
	if disconnect {
		assert.False(t, c.Writer.Written())
	} else {
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		assert.Equal(t, "QUFB", gjson.Get(w.Body.String(), "data.0.b64_json").Str, w.Body.String())
	}
	var task model.Task
	require.NoError(t, model.DB.Where("task_id = ?", "task_image").First(&task).Error)
	assert.Equal(t, model.TaskStatus(model.TaskStatusSuccess), task.Status)
	assert.True(t, task.PrivateData.ResultDiscarded)
	assert.Empty(t, task.Data)
	assert.Empty(t, task.PrivateData.ResultURL)
	var user model.User
	require.NoError(t, model.DB.First(&user, 7).Error)
	assert.Positive(t, task.Quota)
	assert.EqualValues(t, task.Quota, 1_000_000-user.Quota)
}
