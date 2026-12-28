package controller

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const candyReply = `{"id":"resp_test","object":"response","status":"completed","model":"gpt-5","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"%s"}]}],"usage":{"input_tokens":200,"output_tokens":5,"total_tokens":205}}`

func TestGroupCandyOnlyGradesCompletedAnswers(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{fmt.Sprintf(candyReply, " 21 "), service.CandyPassed},
		{fmt.Sprintf(candyReply, "121"), service.CandyWrong},
		{fmt.Sprintf(candyReply, "21 个"), service.CandyPassed},
		{fmt.Sprintf(candyReply, ""), service.CandyFailed},
		{`{"status":"completed","output":[{"type":"reasoning","content":[{"type":"output_text","text":"21"}]}]}`, service.CandyFailed},
		{`{"status":"incomplete","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"21"}]}]}`, service.CandyFailed},
		{`data: {"type":"response.output_text.delta","delta":"21"}`, service.CandyFailed},
		{`data: {"type":"response.output_text.delta","delta":"21"}
data: {"type":"response.completed","response":{"status":"completed"}}
data: [DONE]`, service.CandyPassed},
		{`data: {"type":"response.completed","response":` + fmt.Sprintf(candyReply, "20") + `}`, service.CandyWrong},
		{`data: {"type":"response.output_text.delta","delta":"21"}
data: {"type":"response.completed","response":{"status":"completed","output":[{"type":"message","role":"assistant","content":[]}]}}`, service.CandyFailed},
		{`data: {"type":"response.completed","response":{"status":"completed"}}
data: {"type":"response.output_text.delta","delta":"21"}`, service.CandyFailed},
		{`data: {"type":"response.output_text.delta","delta":"21"}
data: {"type":"response.refusal.done","refusal":"no"}
data: {"type":"response.completed","response":{"status":"completed"}}`, service.CandyFailed},
		{`data: {"type":"response.output_text.delta","delta":"21"}
data: {"type":"response.completed","response":` + fmt.Sprintf(candyReply, "22") + `}`, service.CandyWrong},
	} {
		sample := gradeCandyResponse([]byte(tc.body))
		assert.Equal(t, tc.want, sample.Status, tc.body)
		if tc.want == service.CandyFailed {
			assert.Empty(t, sample.Answer)
			assert.Empty(t, sample.Reason)
		}
	}
}

func TestGroupCandyFinalAnswer(t *testing.T) {
	for _, tc := range []struct{ text, want string }{
		{" 21 ", service.CandyPassed},
		{" 20 ", service.CandySuspected},
		{"121", service.CandySuspected},
		{"-21", service.CandySuspected},
		{"021", service.CandySuspected},
		{"21个", service.CandyPassed},
		{"9+12=21", service.CandyPassed},
		{"答案是21", service.CandyPassed},
		{"210", service.CandySuspected},
		{"21.5", service.CandySuspected},
		{"**21**", service.CandyPassed},
		{"29", service.CandyDegraded},
		{"正确答案是 21，并非 29", service.CandyPassed},
	} {
		sample := gradeCandyResponse([]byte(fmt.Sprintf(candyReply, tc.text)))
		assert.Equal(t, tc.text, sample.Answer)
		assert.Empty(t, sample.Reason, tc.text)
		assert.Equal(t, tc.want, sample.Status, tc.text)
	}
	body := `data: {"type":"response.output_text.delta","delta":"21"}
data: {"type":"response.completed","response":{"status":"completed","output":[{"type":"reasoning","content":[{"type":"output_text","text":"private"}]},{"type":"message","role":"assistant","content":[{"type":"output_text","text":"23"}]}]}}`
	assert.Equal(t, service.CandySample{Status: service.CandySuspected, Answer: "23"}, gradeCandyResponse([]byte(body)))
}

func TestGroupCandyInstructionsByEndpoint(t *testing.T) {
	for _, tc := range []struct {
		channelType int
		baseURL     string
		want        bool
	}{
		{constant.ChannelTypeOpenAI, "", false},
		{constant.ChannelTypeOpenAI, "https://API.OpenAI.com./v1", false},
		{constant.ChannelTypeSub2API, "https://api.openai.com.example.org", true},
		{constant.ChannelTypeCodex, "", true},
	} {
		req, err := newGroupCandyRequest(&model.Channel{Type: tc.channelType, BaseURL: &tc.baseURL}, "gpt-5")
		require.NoError(t, err)
		assert.Equal(t, tc.want, len(req.Instructions) != 0, "channel %d %q", tc.channelType, tc.baseURL)
	}
}

func TestGroupCandyScheduledCheck(t *testing.T) {
	oldStreamingTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldStreamingTimeout })
	setupAutoGroupAccessRouter(t)
	db := model.DB
	require.NoError(t, db.AutoMigrate(&model.SystemTask{}, &model.SystemTaskLock{}, &model.Option{}, &model.Log{}))
	originalOptions, originalPrice := common.OptionMap, ratio_setting.ModelPrice2JSONString()
	oldLogging, oldExport := common.LogConsumeEnabled, common.DataExportEnabled
	model.CacheQuotaDataLock.Lock()
	originalData := model.CacheQuotaData
	model.CacheQuotaData = make(map[string]*model.QuotaData)
	model.CacheQuotaDataLock.Unlock()
	t.Cleanup(func() {
		model.CacheQuotaDataLock.Lock()
		model.CacheQuotaData = originalData
		model.CacheQuotaDataLock.Unlock()
		common.OptionMap = originalOptions
		common.LogConsumeEnabled, common.DataExportEnabled = oldLogging, oldExport
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(originalPrice))
	})
	common.LogConsumeEnabled, common.DataExportEnabled = true, true
	common.OptionMap = map[string]string{}
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"gpt-5":0.1}`))
	require.NoError(t, db.Model(&model.User{}).Where("id = 1").Updates(map[string]any{"role": common.RoleRootUser, "quota": 1000}).Error)
	require.NoError(t, db.Create(&model.Ability{Group: "vip", Model: "gpt-5", ChannelId: 2, Enabled: true}).Error)
	service.InitHttpClient()
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		assert.Equal(t, "/v1/responses", r.URL.Path)
		var request dto.OpenAIResponsesRequest
		assert.NoError(t, common.DecodeJson(r.Body, &request))
		assert.Equal(t, "gpt-5", request.Model)
		assert.Empty(t, request.Tools)
		assert.Nil(t, request.Store)
		assert.Nil(t, request.MaxOutputTokens)
		assert.True(t, request.Stream != nil && *request.Stream)
		instructions, err := common.Marshal(candyProbeInstructions)
		require.NoError(t, err)
		assert.JSONEq(t, string(instructions), string(request.Instructions))
		var input []map[string]any
		assert.NoError(t, common.Unmarshal(request.Input, &input))
		assert.Equal(t, []map[string]any{{
			"role": "user", "content": []any{map[string]any{"type": "input_text", "text": candyPrompt}},
		}}, input)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, "data: {\"type\":\"response.completed\",\"response\":%s}\n\ndata: [DONE]\n\n", fmt.Sprintf(candyReply, " 答案是21。 "))
	}))
	t.Cleanup(upstream.Close)
	require.NoError(t, db.Model(&model.Channel{}).Where("id = 2").Updates(map[string]any{"base_url": upstream.URL, "models": "gpt-5"}).Error)
	handler := groupCandyHandler{}
	catalog, err := model.GroupCandyCatalog(t.Context())
	require.NoError(t, err)
	assert.Equal(t, map[string][]string{"vip": {"gpt-4-gizmo-demo", "gpt-5"}}, catalog)
	assert.False(t, handler.Enabled())
	assert.Equal(t, 5*time.Minute, handler.Interval())
	for _, raw := range []string{`null`, `{"auto":"gpt-5"}`, `{"vip":"zz-shared-model"}`, `{"vip":"gpt-9"}`} {
		require.Error(t, model.UpdateOption(model.GroupCandyModelsOption, raw))
	}
	require.NoError(t, model.UpdateOption(model.GroupCandyModelsOption, `{"vip":"gpt-5"}`))
	require.True(t, handler.Enabled())
	task, err := model.CreateSystemTask(handler.Type(), nil, nil)
	require.NoError(t, err)
	task, claimed, err := model.ClaimSystemTask(task.ID, handler.Type(), "test", common.GetTimestamp()+60)
	require.NoError(t, err)
	require.True(t, claimed)
	handler.Run(t.Context(), task, "test")
	view := service.KKAIGroupStatusRequest{UsableGroups: map[string]string{"vip": "VIP"}, Window: "now"}
	result, err := service.GetKKAIGroupStatuses(view)
	require.NoError(t, err)
	require.Len(t, result.Groups, 1)
	check := result.Groups[0].CandyCheck
	require.NotNil(t, check)
	assert.Equal(t, "gpt-5", check.Model)
	require.Len(t, check.RecentEvents, 1)
	assert.Equal(t, service.CandyPassed, check.RecentEvents[0].Status)
	assert.Equal(t, " 答案是21。 ", check.RecentEvents[0].Answer)
	assert.Empty(t, check.RecentEvents[0].Reason)
	assert.Positive(t, check.RecentEvents[0].Timestamp)
	assert.EqualValues(t, 1, calls.Load())
	var user model.User
	require.NoError(t, db.First(&user, 1).Error)
	assert.EqualValues(t, 1000, user.Quota)
	var log model.Log
	require.NoError(t, db.Where("token_name = ?", "GPT candy check").First(&log).Error)
	assert.Equal(t, "vip", log.Group)
	assert.Equal(t, 2, log.ChannelId)
	model.CacheQuotaDataLock.Lock()
	assert.Empty(t, model.CacheQuotaData, "scheduled diagnostics must not inflate dashboard traffic or spend")
	model.CacheQuotaDataLock.Unlock()

	require.NoError(t, db.Model(&model.Channel{}).Where("id = 2").Update("param_override", `{"tools":[{"type":"web_search"}]}`).Error)
	assert.Equal(t, service.CandyFailed, checkGroupCandy(t.Context(), user.Id, "vip", "gpt-5").Status)
	assert.EqualValues(t, 1, calls.Load(), "reject tool overrides before dispatch")
	require.NoError(t, model.UpdateOption(model.GroupCandyModelsOption, "{}"))
	result, err = service.GetKKAIGroupStatuses(view)
	require.NoError(t, err)
	assert.Nil(t, result.Groups[0].CandyCheck)
	assert.False(t, handler.Enabled())

	// Ordinary customer usage is still exported with diagnostic logging enabled.
	ctx, _ := newAuthenticatedContext(t, http.MethodPost, "/v1/responses", nil, user.Id)
	model.RecordConsumeLog(ctx, user.Id, model.RecordConsumeLogParams{ModelName: "gpt-5", TokenId: 42, Quota: 3})
	model.CacheQuotaDataLock.Lock()
	defer model.CacheQuotaDataLock.Unlock()
	require.Len(t, model.CacheQuotaData, 1)
	for _, row := range model.CacheQuotaData {
		assert.Equal(t, 42, row.TokenID)
		assert.Equal(t, 3, row.Quota)
	}
}

func TestQualityDetectionArchivePrivate(t *testing.T) {
	sample := gradeCandyResponse([]byte(fmt.Sprintf(candyReply, "无解")))
	assert.Equal(t, service.CandyFailed, sample.Status)
	assert.Empty(t, sample.Answer)
	assert.Equal(t, "无解", sample.ArchiveAnswer)
	encoded, err := common.Marshal(sample)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "无解")
}
