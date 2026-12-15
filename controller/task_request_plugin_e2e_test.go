package controller

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	pluginruntime "github.com/QuantumNous/new-api/pkg/jsplugin"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/setting/request_plugin_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestTaskSubmissionRunsRequestPlugins(t *testing.T) {
	testTaskPluginSubmission(t, false)
}

func TestNativeRouteDecodesTheIngressBody(t *testing.T) {
	testTaskPluginSubmission(t, true)
}

func testTaskPluginSubmission(t *testing.T, native bool) {
	t.Helper()
	setupVideoProxyTestDB(t)
	require.NoError(t, i18n.Init())
	require.NoError(t, model.DB.AutoMigrate(&model.Log{}, &model.User{}, &model.KKAIOutboxEvent{}))
	require.NoError(t, model.DB.Create(&model.User{Id: 7, Username: "task-plugin-user", Group: "default", Quota: 1_000_000, Status: common.UserStatusEnabled}).Error)
	oldPrices, oldErrors, oldBatch := ratio_setting.ModelPrice2JSONString(), constant.ErrorLogEnabled, common.BatchUpdateEnabled
	oldInstances, err := common.Marshal(request_plugin_setting.GetInstances())
	require.NoError(t, err)
	t.Cleanup(func() {
		constant.ErrorLogEnabled, common.BatchUpdateEnabled = oldErrors, oldBatch
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(oldPrices))
		require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{request_plugin_setting.InstancesOption: string(oldInstances)}))
	})
	constant.ErrorLogEnabled, common.BatchUpdateEnabled = true, false
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"rp-video-1":0.01,"kling-v3":0.01}`))
	for _, source := range []string{`export const meta = {apiVersion: 1, key: "rp-video", name: "Video", version: "1.0.0", author: {name: "Test"}, models: ["rp-video-1"], fetchMode: "per_task"};
export function buildSubmitRequest(ctx) { return {url: ctx.baseUrl + "/submit", method: "POST", body: {model: ctx.requestBody.model, prompt: ctx.requestBody.prompt}}; }
export function parseSubmitResponse(ctx) { return {taskId: "up-1", taskData: {prompt: ctx.requestBody.prompt}}; }
export function buildQueryRequest(ctx) { return {url: ctx.baseUrl + "/query"}; }
export function parseTaskResult() { return {status: "SUCCESS"}; }`,
		`export const meta = {apiVersion: 1, key: "rp-task", name: "Task", version: "1.0.0", author: {name: "Test"}};
export function ingress(ctx, req) {
  if (ctx.config.reject) return {action: "reject", code: "blocked.task", message: "No " + ctx.format};
  return {action: "continue", effects: [{type: "json.patch", ops: [{op: "replace", path: "/prompt", value: req.body.prompt.replace("a@b.c", "[email]")}]}]};
}
export function egress(ctx, req) {
  if (ctx.config.egress) return {action: "reject", code: "blocked.egress", message: ctx.format + " " + req.body.prompt};
  return {action: "continue"};
}`} {
		plugin, registerErr := pluginruntime.DefaultRegistry.Register(source, pluginruntime.Options{})
		require.NoError(t, registerErr)
		t.Cleanup(func() { _ = pluginruntime.DefaultRegistry.Unregister(plugin.Meta.Key) })
	}

	sent := make(chan string, 5)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		sent <- string(body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"up-1","code":0,"message":"","data":{"task_id":"kling-private","task_status":"submitted"}}`)
	}))
	t.Cleanup(upstream.Close)
	path, body := "/v1/tasks/rp-video", `{"model":"rp-video-1","prompt":"mail a@b.c a cat"}`
	channel := model.Channel{Type: constant.ChannelTypeTaskPlugin, Name: "rp-video", Key: "sk-test", BaseURL: &upstream.URL, Status: common.ChannelStatusEnabled, Models: "rp-video-1", Group: "default"}
	if native {
		channel.Type, channel.Models = constant.ChannelTypeKling, "kling-v3"
		path, body = "/kling/v1/videos/text2video", `{"model_name":"kling-v3","prompt":"mail a@b.c a cat"}`
	} else {
		channel.SetSetting(dto.ChannelSettings{TaskPluginKey: "rp-video"})
	}
	require.NoError(t, model.DB.Create(&channel).Error)
	submit := func(id, cfg string) *httptest.ResponseRecorder {
		t.Helper()
		require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{request_plugin_setting.InstancesOption: `[{"id":"redact","name":"Redact","plugin":"rp-task","enabled":true,"global":true,"config":` + cfg + `}]`}))
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		c.Request.Header.Set("Content-Type", "application/json")
		defer common.CleanupBodyStorage(c)
		common.SetContextKey(c, constant.ContextKeyUserId, 7)
		common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
		common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
		common.SetContextKey(c, constant.ContextKeyTokenGroup, "default")
		common.SetContextKey(c, constant.ContextKeyUserQuota, 1_000_000)
		if native {
			generation := pluginruntime.DefaultRegistry.Generation()
			binding, found := generation.LookupDeclaredRoute(http.MethodPost, path)
			require.True(t, found)
			c.Set(pluginruntime.ContextKeyPinnedRoute, pluginruntime.PinnedRoute{Generation: generation, Plugin: binding.Plugin, Route: binding.Route})
			middleware.PrepareTaskPluginRoute()(c)
		} else {
			c.Params = gin.Params{{Key: "key", Value: "rp-video"}}
			middleware.PrepareTaskPluginSubmit()(c)
		}
		require.False(t, c.IsAborted(), w.Body.String())
		require.Nil(t, middleware.SetupContextForSelectedChannel(c, &channel, channel.Models))
		info := &relaycommon.RelayInfo{UserId: 7, UserGroup: "default", UsingGroup: "default", UserQuota: 1_000_000, TokenGroup: "default", IsPlayground: true, OriginModelName: channel.Models,
			TaskRelayInfo: &relaycommon.TaskRelayInfo{Action: c.GetString("task_action"), PublicTaskID: id, LockedChannel: &channel}}
		info.UserSetting.BillingPreference = "wallet_only"
		outcome, taskErr := executeTaskSubmission(c, info)
		if taskErr != nil {
			respondTaskSubmissionError(c, taskErr)
		} else {
			presentTaskSubmission(c, outcome)
		}
		return w
	}
	quota := func() int64 {
		var user model.User
		require.NoError(t, model.DB.First(&user, 7).Error)
		return user.Quota
	}
	if !native {
		for _, stage := range []string{"ingress", "egress"} {
			cfg := `{"reject":true}`
			if stage == "egress" {
				cfg = `{"egress":true}`
			}
			w := submit("task_blocked_"+stage, cfg)
			require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
			assert.Equal(t, "request_rejected", gjson.Get(w.Body.String(), "code").Str)
			if stage == "egress" {
				assert.Contains(t, w.Body.String(), "task mail [email] a cat")
			}
			assert.Empty(t, sent)
			assert.EqualValues(t, 1_000_000, quota())
			var count int64
			require.NoError(t, model.DB.Model(&model.Task{}).Count(&count).Error)
			assert.Zero(t, count, "rejection must precede the durable claim and reservation")
			var log model.Log
			require.NoError(t, model.DB.Where("type = ?", model.LogTypeError).Order("id DESC").First(&log).Error)
			assert.Equal(t, stage, gjson.Get(log.Other, `request_plugins.#(rejected.code).stage`).Str, log.Other)
		}
	}
	w := submit("task_accepted", `{}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Len(t, sent, 1)
	request := <-sent
	assert.Equal(t, "mail [email] a cat", gjson.Get(request, "prompt").Str, request)
	if native {
		assert.Equal(t, "kling-v3", gjson.Get(request, "model_name").Str)
	}
	var task model.Task
	require.NoError(t, model.DB.Where("task_id = ?", "task_accepted").First(&task).Error)
	assert.Positive(t, task.Quota)
	assert.EqualValues(t, task.Quota, 1_000_000-quota())
	if !native {
		assert.JSONEq(t, `{"prompt":"mail [email] a cat"}`, string(task.Data))
	}
	require.NotNil(t, task.PrivateData.RequestPlugins)
	audit, err := common.Marshal(task.PrivateData.RequestPlugins)
	require.NoError(t, err)
	assert.Equal(t, "mail [email] a cat", gjson.GetBytes(audit, "record.0.changes.0.value").Str)
	assert.NotContains(t, string(audit), "a@b.c")
}
