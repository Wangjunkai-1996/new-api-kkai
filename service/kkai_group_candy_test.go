package service

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGroupCandyRecentHistoryForVisibleGroups(t *testing.T) {
	truncate(t)
	now := time.Unix(1800000000, 0)
	withKKAIGroupStatusSources(t, now, nil, perfmetrics.KKAIGroupBucketResult{}, perfmetrics.KKAIGroupBucketResult{}, perfmetrics.KKAIGroupSignalResult{})
	previous, ratios := common.OptionMap, ratio_setting.GroupRatio2JSONString()
	t.Cleanup(func() {
		common.OptionMap = previous
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(ratios))
	})
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"vip":1,"hidden":1,"default":1}`))
	common.OptionMap = map[string]string{model.GroupCandyModelsOption: `{"vip":"gpt-5","hidden":"gpt-6"}`}
	view := KKAIGroupStatusRequest{UsableGroups: map[string]string{"vip": "VIP", "default": "Default"}, Window: "now"}
	var want []CandyEvent
	for i := 0; i < 62; i++ {
		timestamp := now.Add(time.Duration(i-61) * CandyInterval).Unix()
		stored, expected := CandyPassed, CandyPassed
		answer := ""
		switch i {
		case 59:
			stored, expected = CandyFailed, CandyFailed
		case 60:
			stored, expected = CandyDegraded, CandyPassed
			answer = "正确答案是 21，并非 29"
		case 61:
			stored, expected = CandyWrong, CandyDegraded
			answer = "29"
		}
		result, err := common.Marshal(map[string]CandySample{
			"vip":    {Model: "gpt-5", Status: stored, Answer: answer, CheckedAt: timestamp},
			"hidden": {Model: "gpt-6", Status: CandyWrong, CheckedAt: timestamp},
		})
		require.NoError(t, err)
		id, err := model.GenerateSystemTaskID()
		require.NoError(t, err)
		require.NoError(t, model.DB.Create(&model.SystemTask{Type: model.SystemTaskTypeGroupCandy, TaskID: id, Status: model.SystemTaskStatusSucceeded, Result: string(result)}).Error)
		want = append(want, CandyEvent{Timestamp: timestamp, Status: expected, Answer: answer})
	}
	status, err := GetKKAIGroupStatuses(view)
	require.NoError(t, err)
	require.Len(t, status.Groups, 2)
	assert.Nil(t, status.Groups[0].CandyCheck)
	entry := status.Groups[1]
	require.NotNil(t, entry.CandyCheck)
	assert.Equal(t, "gpt-5", entry.CandyCheck.Model)
	assert.Equal(t, want[2:], entry.CandyCheck.RecentEvents)
	assert.Zero(t, entry.RequestCount)
	assert.Empty(t, entry.RecentEvents)

	common.OptionMap[model.GroupCandyModelsOption] = `{"vip":"gpt-6"}`
	pending := groupCandyChecks(now, []string{"vip"})["vip"]
	assert.Empty(t, pending.RecentEvents)
}

func TestClassifyCandyAnswer(t *testing.T) {
	for _, tc := range []struct{ answer, status string }{
		{"21", CandyPassed},
		{"29", CandyDegraded},
		{"22", CandySuspected},
		{"121", CandySuspected},
		{"答案是21，最终答案29", CandyPassed},
		{"取21个，其中圆形9个", CandyPassed},
		{"121、-21、21.5，最终答案29", CandyDegraded},
		{"29 或 22", CandySuspected},
		{"无法确定", CandyFailed},
	} {
		assert.Equal(t, tc.status, ClassifyCandyAnswer(tc.answer), tc.answer)
	}
}

func TestGroupCandyScheduleDoesNotDriftWithInferenceTime(t *testing.T) {
	truncate(t)
	handler := &stubScheduledHandler{taskType: model.SystemTaskTypeGroupCandy, enabled: true, interval: CandyInterval}
	withSystemTaskRegistry(t, handler)
	now := common.GetTimestamp()
	require.NoError(t, model.DB.Create(&model.SystemTask{Type: handler.Type(), TaskID: "previous", Status: model.SystemTaskStatusSucceeded, CreatedAt: now - 301, UpdatedAt: now - 240}).Error)
	runSystemTaskScheduler()
	runSystemTaskScheduler()
	assert.EqualValues(t, 2, countSystemTasks(t, handler.Type()))
}
