package controller

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/request_plugin_setting"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupTaskPluginControllerTest(t *testing.T) {
	t.Helper()
	originalDB := model.DB
	database, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, database.AutoMigrate(&model.TaskPlugin{}, &model.Channel{}, &model.Ability{}, &model.Task{}, &model.Option{}))
	model.DB = database
	t.Cleanup(func() { model.DB = originalDB })
}

func TestGetTaskPluginOptionsReportChannelCapabilities(t *testing.T) {
	setupTaskPluginControllerTest(t)
	const head = `export const meta = {apiVersion: 1, key: %q, name: "Caps", version: "1.0.0", author: {name: "Test"}, relay: %s%s};`
	register := func(key, relay, extra, exports string) {
		_, err := jsplugin.DefaultRegistry.Register(fmt.Sprintf(head, key, relay, extra)+exports, jsplugin.Options{})
		require.NoError(t, err)
		t.Cleanup(func() { jsplugin.DefaultRegistry.Unregister(key) })
	}
	register("caps-full", `[
  {incoming_path: "/v1/responses", upstream_path: "/responses"},
  {incoming_path: "/v1/chat/completions", upstream_path: "/chat-pro", models: ["pro"]},
  {incoming_path: "/v1/chat/completions", upstream_path: "/chat"},
]`, `, channelConfig: {type: "object", properties: {region: {type: "string", title: {en: "Region"}, default: "us"}}}, keyHint: {en: "AccessKey|SecretKey"}`, `
export function checkKey() {}
export function buildBalanceRequest() { return {path: "/balance"}; }
export function parseBalance() { return {unlimited: true}; }
`)
	register("caps-bare", `[{incoming_path: "/v1/chat/completions", upstream_path: "/chat"}]`, "", "")

	recorder := httptest.NewRecorder()
	context, _ := gin.CreateTestContext(recorder)
	context.Request = httptest.NewRequest(http.MethodGet, "/api/task_plugin_options", nil)
	GetTaskPluginOptions(context)

	var response struct {
		Success bool `json:"success"`
		Data    []struct {
			Key                string                 `json:"key"`
			ChannelConfig      json.RawMessage        `json:"channelConfig"`
			KeyHint            jsplugin.LocalizedText `json:"keyHint"`
			CheckKey           bool                   `json:"checkKey"`
			Balance            bool                   `json:"balance"`
			RelayPaths         []string               `json:"relayPaths"`
			ResponsesWebsocket bool                   `json:"responsesWebsocket"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.True(t, response.Success)
	found := 0
	for _, option := range response.Data {
		switch option.Key {
		case "caps-full":
			found++
			assert.JSONEq(t, `{"type":"object","properties":{"region":{"type":"string","title":{"en":"Region"},"default":"us"}}}`, string(option.ChannelConfig))
			assert.Equal(t, jsplugin.LocalizedText{"en": "AccessKey|SecretKey"}, option.KeyHint)
			assert.True(t, option.CheckKey)
			assert.True(t, option.Balance)
			assert.Equal(t, []string{"/v1/responses", "/v1/chat/completions"}, option.RelayPaths, "each incoming path once")
			assert.True(t, option.ResponsesWebsocket)
		case "caps-bare":
			found++
			assert.Equal(t, "null", string(option.ChannelConfig))
			assert.Nil(t, option.KeyHint)
			assert.False(t, option.CheckKey)
			assert.False(t, option.Balance)
			assert.Equal(t, []string{"/v1/chat/completions"}, option.RelayPaths)
			assert.False(t, option.ResponsesWebsocket)
		}
	}
	assert.Equal(t, 2, found)
}

func TestRequestPluginInstancesAPI(t *testing.T) {
	setupTaskPluginControllerTest(t)
	originalOptions := common.OptionMap
	common.OptionMap = map[string]string{}
	t.Cleanup(func() { common.OptionMap = originalOptions })
	for _, source := range []string{
		`export const meta = {apiVersion: 1, key: "rp-api", name: {en: "Limit", zh: "限制"}, version: "1.0.0", author: {name: "Test"},
  configSchema: {type: "object", properties: {limit: {type: "integer", title: "Limit", default: 3, minimum: 1}}}};
export function ingress() { return {action: "continue", findings: [{rule: "seen", count: 1}]}; }
export function validateConfig(config) { if (config.limit === 13) throw new Error("13 is unlucky"); }`,
		`export const meta = {apiVersion: 1, key: "rp-api-task", name: "Task", version: "1.0.0", author: {name: "Test"}, models: ["m"], fetchMode: "per_task"};
export function buildSubmitRequest() { return {}; }
export function parseSubmitResponse() { return {}; }
export function buildQueryRequest() { return {}; }
export function parseTaskResult() { return {}; }`,
	} {
		plugin, err := jsplugin.DefaultRegistry.Register(source, jsplugin.Options{})
		require.NoError(t, err)
		t.Cleanup(func() { _ = jsplugin.DefaultRegistry.Unregister(plugin.Meta.Key) })
	}
	t.Cleanup(func() {
		require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{request_plugin_setting.InstancesOption: "[]"}))
	})
	call := func(handler gin.HandlerFunc, method, body string) (int, string) {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(method, "/api/request_plugin/instances", strings.NewReader(body))
		c.Set("role", common.RoleRootUser)
		handler(c)
		return recorder.Code, recorder.Body.String()
	}

	models := make([]string, 101)
	for index := range models {
		models[index] = fmt.Sprintf("model-%d", index)
	}
	for name, tc := range map[string]struct{ body, message string }{
		"enabled missing plugin": {`{"instances":[{"name":"A","plugin":"missing","enabled":true}]}`, "Plugin missing is not installed or is turned off"},
		"no stage hooks":         {`{"instances":[{"name":"A","plugin":"rp-api-task"}]}`, "Plugin rp-api-task has no request processing hooks"},
		"schema":                 {`{"instances":[{"name":"A","plugin":"rp-api","config":{"limit":0}}]}`, "Request plugin instance A has an invalid config"},
		"validateConfig":         {`{"instances":[{"name":"A","plugin":"rp-api","config":{"limit":13}}]}`, "13 is unlucky"},
		"empty name":             {`{"instances":[{"name":"  ","plugin":"rp-api"}]}`, "names must be 1 to 64 characters"},
		"long name":              {`{"instances":[{"name":"` + strings.Repeat("名", 65) + `","plugin":"rp-api"}]}`, "names must be 1 to 64 characters"},
		"duplicate ids":          {`{"instances":[{"id":"rp_same","name":"A","plugin":"rp-api"},{"id":"rp_same","name":"B","plugin":"rp-api"}]}`, "rp_same is used more than once"},
		"empty group":            {`{"instances":[{"name":"A","plugin":"rp-api","groups":["vip",""]}]}`, "has an empty group"},
		"too large":              {`{"instances":[{"name":"A","plugin":"rp-api","groups":["` + strings.Repeat("g", 3<<20) + `"]}]}`, fmt.Sprintf("must not exceed %d bytes", 3<<20)},
		"empty model":            {`{"instances":[{"name":"A","plugin":"rp-api","models":["gpt"," "]}]}`, "Request plugin instance A has an empty model name"},
		"long model":             {`{"instances":[{"name":"A","plugin":"rp-api","models":["` + strings.Repeat("m", 129) + `"]}]}`, "has a model name longer than 128 characters"},
		"too many models":        {`{"instances":[{"name":"A","plugin":"rp-api","models":["` + strings.Join(models, `","`) + `"]}]}`, "lists more than 100 models"},
	} {
		t.Run(name, func(t *testing.T) {
			code, body := call(UpdateRequestPluginInstances, http.MethodPut, tc.body)
			assert.Equal(t, http.StatusBadRequest, code)
			assert.Contains(t, body, tc.message)
			assert.Empty(t, request_plugin_setting.GetInstances())
		})
	}

	// An older console still sends required; the plugin decides failures now.
	code, body := call(UpdateRequestPluginInstances, http.MethodPut, `{"instances":[
		{"name":" First ","plugin":"rp-api","enabled":true,"required":true,"global":true},
		{"id":"rp_keepme1","name":"Second","plugin":"rp-api","groups":["vip"],"models":[" gpt-4o ","gpt-4o","claude"],"config":{"limit":5}},
		{"name":"Gone","plugin":"missing"}]}`)
	require.Equal(t, http.StatusOK, code, body)
	assert.NotContains(t, body, `"required"`)
	var saved struct {
		Data struct {
			Instances []request_plugin_setting.Instance `json:"instances"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal([]byte(body), &saved))
	instances := saved.Data.Instances
	require.Len(t, instances, 3)
	assert.Regexp(t, `^rp_[a-z0-9]{8}$`, instances[0].ID)
	assert.Equal(t, "First", instances[0].Name)
	assert.JSONEq(t, `{"limit":3}`, string(instances[0].Config))
	assert.Equal(t, []string{}, instances[0].Groups)
	// Models are trimmed and listed once; none means every model.
	assert.Equal(t, []string{}, instances[0].Models)
	assert.Contains(t, body, `"models":[]`)
	assert.Equal(t, []string{"gpt-4o", "claude"}, instances[1].Models)
	assert.Equal(t, "rp_keepme1", instances[1].ID)
	assert.JSONEq(t, `{"limit":5}`, string(instances[1].Config))
	assert.JSONEq(t, `{}`, string(instances[2].Config))
	assert.Equal(t, instances, request_plugin_setting.GetInstances())

	code, body = call(GetRequestPluginInstances, http.MethodGet, "")
	require.Equal(t, http.StatusOK, code)
	var read struct {
		Data struct {
			Instances []request_plugin_setting.Instance `json:"instances"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal([]byte(body), &read))
	assert.Equal(t, instances, read.Data.Instances)

	// The general settings API cannot skip the checks.
	code, body = call(UpdateOption, http.MethodPut, `{"key":"request_plugin_setting.instances","value":"[]"}`)
	assert.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, `"success":false`)
	assert.Len(t, request_plugin_setting.GetInstances(), 3)

	code, body = call(DryRunRequestPlugins, http.MethodPost, `{"format":"openai","model":"gpt","body":{"model":"gpt"}}`)
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, `"success":true`)
	assert.Contains(t, body, `"instance":"`+instances[0].ID+`"`)
	assert.Contains(t, body, `"record":[{"plugin":"rp-api","name":{"en":"Limit","zh":"限制"},"stage":"ingress","findings":[{"count":1}]}]`)

	// An editor tries its unsaved settings: that instance runs alone, even
	// while it is switched off or bound to channels only.
	code, body = call(DryRunRequestPlugins, http.MethodPost, `{"format":"openai","model":"gpt","body":{"model":"gpt"},
		"instance":{"id":"rp_keepme1","name":"","plugin":"rp-api","enabled":false,"config":{"limit":5}}}`)
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, `"instance":"rp_keepme1"`)
	assert.NotContains(t, body, instances[0].ID)
	code, body = call(DryRunRequestPlugins, http.MethodPost, `{"format":"openai","model":"gpt","body":{"model":"gpt"},
		"instance":{"name":"A","plugin":"rp-api","config":{"limit":13}}}`)
	assert.Equal(t, http.StatusBadRequest, code)
	assert.Contains(t, body, "13 is unlucky")
	// A reply runs the reply checks; without one the result has no reply.
	code, body = call(DryRunRequestPlugins, http.MethodPost, `{"format":"openai","model":"gpt@effort:low","body":{"model":"gpt"},"reply":"Hello"}`)
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, `"reply":{"text":"Hello","stopped":null}`)
	assert.Contains(t, body, `"reasoning_effort_before":"low"`)
	code, body = call(DryRunRequestPlugins, http.MethodPost, `{"format":"openai","model":"gpt","body":{"model":"gpt"}}`)
	require.Equal(t, http.StatusOK, code, body)
	assert.NotContains(t, body, `"reply"`)
	assert.Contains(t, body, `"reasoning_effort_before":""`)
	for _, bad := range []string{`{"format":"openai","model":"gpt"}`, `{"format":"openai","model":"gpt","body":[1]}`, `{"model":"gpt","body":{}}`, `{"format":"openai","model":"gpt","body":{},"channel_id":99}`,
		`{"format":"openai","model":"gpt","body":{},"reply":"` + strings.Repeat("a", 16<<10+1) + `"}`} {
		code, body = call(DryRunRequestPlugins, http.MethodPost, bad)
		assert.Equal(t, http.StatusBadRequest, code, bad)
		assert.Contains(t, body, `"success":false`)
	}
}

func TestRequestPluginInstancesConfirmThePluginScope(t *testing.T) {
	setupTaskPluginControllerTest(t)
	originalOptions := common.OptionMap
	common.OptionMap = map[string]string{}
	t.Cleanup(func() { common.OptionMap = originalOptions })
	register := func(scope string) {
		t.Helper()
		plugin, err := jsplugin.DefaultRegistry.Register(`export const meta = {apiVersion: 1, key: "rp-scoped", name: "Scoped", version: "1.0.0", author: {name: "Test"}`+scope+`};
export function outbound() { return {action: "continue"}; }`, jsplugin.Options{})
		require.NoError(t, err)
		t.Cleanup(func() { _ = jsplugin.DefaultRegistry.Unregister(plugin.Meta.Key) })
	}
	t.Cleanup(func() {
		require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{request_plugin_setting.InstancesOption: "[]"}))
	})
	save := func(body string) (int, string) {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPut, "/api/request_plugin/instances", strings.NewReader(body))
		c.Set("role", common.RoleRootUser)
		UpdateRequestPluginInstances(c)
		return recorder.Code, recorder.Body.String()
	}
	register(`, scope: {models: ["gpt-4o", "claude"], channelTypes: [1]}`)

	// Confirming the plugin's scope, in any order, saves it; the members of a
	// hand-placed instance are cleared.
	code, body := save(`{"instances":[{"id":"rp_scoped1","name":"Scoped","plugin":"rp-scoped","enabled":true,"global":true,"groups":["vip"],"models":["x"],
		"plugin_scope":{"models":["claude","gpt-4o"],"channel_types":[1]}}]}`)
	require.Equal(t, http.StatusOK, code, body)
	saved := request_plugin_setting.GetInstances()
	require.Len(t, saved, 1)
	assert.Equal(t, &request_plugin_setting.Scope{Models: []string{"claude", "gpt-4o"}, ChannelTypes: []int{1}}, saved[0].PluginScope)
	assert.False(t, saved[0].Global)
	assert.Equal(t, []string{}, saved[0].Groups)
	assert.Equal(t, []string{}, saved[0].Models)

	// A scope the plugin does not declare cannot be confirmed: the console
	// cannot widen it, and a new instance cannot take one.
	for name, scope := range map[string]string{
		"wider":       `{"models":["gpt-4o","claude","gemini"],"channel_types":[1]}`,
		"open models": `{"models":[],"channel_types":[1]}`,
		"open":        `{"models":[],"channel_types":[]}`,
	} {
		code, body = save(`{"instances":[{"name":"New","plugin":"rp-scoped","enabled":true,"plugin_scope":` + scope + `}]}`)
		assert.Equal(t, http.StatusBadRequest, code, name)
		assert.Contains(t, body, "Plugin rp-scoped changed where it runs", name)
	}
	assert.Equal(t, saved, request_plugin_setting.GetInstances())

	// The plugin widens its scope: the saved instance keeps the scope it
	// confirmed while other edits save, and confirms the new one on review.
	register(`, scope: {models: ["gpt-4o", "claude", "gemini"], channelTypes: [1, 3]}`)
	code, body = save(`{"instances":[{"id":"rp_scoped1","name":"Renamed","plugin":"rp-scoped","enabled":false,
		"plugin_scope":{"models":["claude","gpt-4o"],"channel_types":[1]}}]}`)
	require.Equal(t, http.StatusOK, code, body)
	assert.Equal(t, "Renamed", request_plugin_setting.GetInstances()[0].Name)
	code, body = save(`{"instances":[{"id":"rp_scoped1","name":"Renamed","plugin":"rp-scoped","enabled":true,
		"plugin_scope":{"models":["gpt-4o","claude","gemini"],"channel_types":[1,3]}}]}`)
	require.Equal(t, http.StatusOK, code, body)
	assert.Equal(t, []int{1, 3}, request_plugin_setting.GetInstances()[0].PluginScope.ChannelTypes)

	// A plugin without a scope has none to confirm.
	register(``)
	code, body = save(`{"instances":[{"name":"New","plugin":"rp-scoped","enabled":true,"plugin_scope":{"models":["claude"],"channel_types":[]}}]}`)
	assert.Equal(t, http.StatusBadRequest, code)
	assert.Contains(t, body, "Plugin rp-scoped changed where it runs")
}
