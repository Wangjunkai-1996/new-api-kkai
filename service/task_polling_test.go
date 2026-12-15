package service

import (
	"bytes"
	"context"
	"fmt"
	relaydto "github.com/QuantumNous/new-api/relaykit/dto"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/bytedance/gopkg/util/gopool"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type taskPollingFetchAdaptor struct {
	mu           sync.Mutex
	taskIDs      []string
	fetched      chan string
	blockTaskID  string
	blockStarted chan struct{}
	releaseBlock chan struct{}
	blockOnce    sync.Once
}

type completedArchiveSourceAdaptor struct {
	taskPollingFetchAdaptor
	result *relaycommon.TaskInfo
	body   string
}

type taskPollingResponseAdaptor struct {
	taskPollingFetchAdaptor
	statusCode int
	body       string
	result     *relaycommon.TaskInfo
	parseCalls int
}

func (a *completedArchiveSourceAdaptor) ParseTaskResult(_ *model.Task, _ *http.Response, _ []byte) (*relaycommon.TaskInfo, error) {
	return a.result, nil
}

func (a *completedArchiveSourceAdaptor) FetchTask(_ string, _ string, _ *model.Task, _ string) (*http.Response, error) {
	body := a.body
	if body == "" {
		body = `{"response":{"videos":[{"bytesBase64Encoded":"dmlkZW8=","mimeType":"video/mp4"}]}}`
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(bytes.NewBufferString(body)),
	}, nil
}

func (a *taskPollingResponseAdaptor) FetchTask(_ string, _ string, _ *model.Task, _ string) (*http.Response, error) {
	return &http.Response{
		StatusCode: a.statusCode,
		Body:       io.NopCloser(bytes.NewBufferString(a.body)),
	}, nil
}

func (a *taskPollingResponseAdaptor) ParseTaskResult(_ *model.Task, _ *http.Response, _ []byte) (*relaycommon.TaskInfo, error) {
	a.parseCalls++
	return a.result, nil
}

func (a *taskPollingFetchAdaptor) Init(_ *relaycommon.RelayInfo) {}

func (a *taskPollingFetchAdaptor) FetchTask(_ string, _ string, task *model.Task, _ string) (*http.Response, error) {
	taskID := task.GetUpstreamTaskID()
	if taskID == a.blockTaskID && a.releaseBlock != nil {
		a.blockOnce.Do(func() {
			if a.blockStarted != nil {
				close(a.blockStarted)
			}
		})
		<-a.releaseBlock
	}

	a.mu.Lock()
	a.taskIDs = append(a.taskIDs, taskID)
	a.mu.Unlock()
	if a.fetched != nil {
		select {
		case a.fetched <- taskID:
		default:
		}
	}

	response := dto.TaskResponse[model.Task]{
		Code: dto.TaskSuccessCode,
		Data: model.Task{
			TaskID:   taskID,
			Status:   model.TaskStatusInProgress,
			Progress: "30%",
		},
	}
	responseBody, err := common.Marshal(response)
	if err != nil {
		return nil, err
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(bytes.NewReader(responseBody)),
	}, nil
}

func (a *taskPollingFetchAdaptor) ParseTaskResult(_ *model.Task, _ *http.Response, _ []byte) (*relaycommon.TaskInfo, error) {
	return &relaycommon.TaskInfo{Status: model.TaskStatusInProgress}, nil
}

func (a *taskPollingFetchAdaptor) AdjustBillingOnComplete(_ *model.Task, _ *relaycommon.TaskInfo) int {
	return 0
}

func (a *taskPollingFetchAdaptor) fetchCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.taskIDs)
}

func (a *taskPollingFetchAdaptor) fetchedTaskIDs() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.taskIDs...)
}

func seedTaskPollingChannel(t *testing.T, id int, disableSleep bool) {
	t.Helper()
	ch := &model.Channel{
		Id:     id,
		Type:   constant.ChannelTypeKling,
		Name:   "polling_channel",
		Key:    "sk-test",
		Status: common.ChannelStatusEnabled,
	}
	if disableSleep {
		ch.SetOtherSettings(relaydto.ChannelOtherSettings{DisableTaskPollingSleep: true})
	}
	require.NoError(t, model.DB.Create(ch).Error)
}

func seedPollingTask(t *testing.T, channelID int, publicID string, upstreamID string) *model.Task {
	t.Helper()
	task := &model.Task{
		TaskID:    publicID,
		Platform:  constant.TaskPlatform("kling"),
		UserId:    1,
		ChannelId: channelID,
		Action:    constant.TaskActionGenerate,
		Status:    model.TaskStatusInProgress,
		Progress:  "30%",
		CreatedAt: time.Now().Unix(),
		UpdatedAt: time.Now().Unix(),
		PrivateData: model.TaskPrivateData{
			UpstreamTaskID: upstreamID,
		},
	}
	require.NoError(t, model.DB.Create(task).Error)
	return task
}

func TestUpdateVideoTasksDefaultSleepWaitsBetweenTasks(t *testing.T) {
	truncate(t)

	const channelID = 101
	seedTaskPollingChannel(t, channelID, false)
	first := seedPollingTask(t, channelID, "task_public_1", "upstream_1")
	second := seedPollingTask(t, channelID, "task_public_2", "upstream_2")

	adaptor := &taskPollingFetchAdaptor{}
	previousFactory := GetTaskAdaptorFunc
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor { return adaptor }
	t.Cleanup(func() { GetTaskAdaptorFunc = previousFactory })

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	err := UpdateVideoTasks(ctx, constant.TaskPlatform("kling"), map[int][]string{
		channelID: {
			first.GetUpstreamTaskID(),
			second.GetUpstreamTaskID(),
		},
	}, map[string]*model.Task{
		first.GetUpstreamTaskID():  first,
		second.GetUpstreamTaskID(): second,
	})

	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Equal(t, 1, adaptor.fetchCount())
}

func TestUpdateVideoTasksCanSkipPollingSleepPerChannel(t *testing.T) {
	truncate(t)

	const channelID = 102
	seedTaskPollingChannel(t, channelID, true)
	first := seedPollingTask(t, channelID, "task_public_3", "upstream_3")
	second := seedPollingTask(t, channelID, "task_public_4", "upstream_4")

	adaptor := &taskPollingFetchAdaptor{}
	previousFactory := GetTaskAdaptorFunc
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor { return adaptor }
	t.Cleanup(func() { GetTaskAdaptorFunc = previousFactory })

	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()

	err := UpdateVideoTasks(ctx, constant.TaskPlatform("kling"), map[int][]string{
		channelID: {
			first.GetUpstreamTaskID(),
			second.GetUpstreamTaskID(),
		},
	}, map[string]*model.Task{
		first.GetUpstreamTaskID():  first,
		second.GetUpstreamTaskID(): second,
	})

	require.NoError(t, err)
	assert.Equal(t, 2, adaptor.fetchCount())
}

func TestUpdateVideoTasksDoesNotMutateCallerOwnedTaskSnapshots(t *testing.T) {
	truncate(t)

	const channelID = 103
	seedTaskPollingChannel(t, channelID, true)
	task := seedPollingTask(t, channelID, "task_public_snapshot", "upstream_snapshot")

	adaptor := &taskPollingFetchAdaptor{}
	previousFactory := GetTaskAdaptorFunc
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor { return adaptor }
	t.Cleanup(func() { GetTaskAdaptorFunc = previousFactory })

	upstreamID := task.GetUpstreamTaskID()
	require.NoError(t, UpdateVideoTasks(context.Background(), constant.TaskPlatform("kling"), map[int][]string{
		channelID: {upstreamID},
	}, map[string]*model.Task{
		upstreamID: task,
	}))

	assert.Nil(t, task.Data)
	assert.Equal(t, model.TaskStatus(model.TaskStatusInProgress), task.Status)
	assert.Equal(t, "30%", task.Progress)

	var persisted model.Task
	require.NoError(t, model.DB.First(&persisted, task.ID).Error)
	assert.NotEmpty(t, persisted.Data)
}

func TestUpdateVideoSingleTaskPersistsManagedArchiveSourceBeforeRedactingRawResponse(t *testing.T) {
	truncate(t)

	const channelID = 104
	seedTaskPollingChannel(t, channelID, true)
	task := seedPollingTask(t, channelID, "task_public_data_archive", "upstream_data_archive")
	task.PrivateData.AssetHostedResult = true
	require.NoError(t, model.DB.Model(task).Update("private_data", task.PrivateData).Error)
	archiveSource := "data:video/mp4;base64,dmlkZW8="
	adaptor := &completedArchiveSourceAdaptor{result: &relaycommon.TaskInfo{
		Status: model.TaskStatusSuccess, Progress: "100%", Url: archiveSource,
	}}
	var channel model.Channel
	require.NoError(t, model.DB.First(&channel, channelID).Error)

	err := updateVideoSingleTask(context.Background(), adaptor, &channel, task.GetUpstreamTaskID(), map[string]*model.Task{
		task.GetUpstreamTaskID(): task,
	})
	require.NoError(t, err)

	var persisted model.Task
	require.NoError(t, model.DB.First(&persisted, task.ID).Error)
	assert.Equal(t, model.TaskStatus(model.TaskStatusSuccess), persisted.Status)
	assert.Equal(t, archiveSource, persisted.PrivateData.ArchiveSource)
	assert.Contains(t, persisted.PrivateData.ResultURL, "/v1/videos/"+task.TaskID+"/content")
	assert.NotContains(t, string(persisted.Data), "dmlkZW8=")
}

func TestUpdateVideoSingleTaskPreservesManagedArchiveSourceWhenProviderOmitsURL(t *testing.T) {
	truncate(t)

	const channelID = 105
	seedTaskPollingChannel(t, channelID, true)
	task := seedPollingTask(t, channelID, "task_public_existing_archive", "upstream_existing_archive")
	existingSource := "https://provider.example/existing.mp4"
	task.PrivateData.AssetHostedResult = true
	task.PrivateData.ArchiveSource = existingSource
	require.NoError(t, model.DB.Model(task).Update("private_data", task.PrivateData).Error)
	adaptor := &completedArchiveSourceAdaptor{result: &relaycommon.TaskInfo{
		Status: model.TaskStatusSuccess, Progress: "100%",
	}}
	var channel model.Channel
	require.NoError(t, model.DB.First(&channel, channelID).Error)

	err := updateVideoSingleTask(context.Background(), adaptor, &channel, task.GetUpstreamTaskID(), map[string]*model.Task{
		task.GetUpstreamTaskID(): task,
	})
	require.NoError(t, err)

	var persisted model.Task
	require.NoError(t, model.DB.First(&persisted, task.ID).Error)
	assert.Equal(t, model.TaskStatus(model.TaskStatusSuccess), persisted.Status)
	assert.Equal(t, existingSource, persisted.PrivateData.ArchiveSource)
}

func TestUpdateVideoSingleTaskKeepsPollingStateOnHTTPError(t *testing.T) {
	for _, statusCode := range []int{http.StatusBadGateway, http.StatusGatewayTimeout} {
		t.Run(http.StatusText(statusCode), func(t *testing.T) {
			truncate(t)

			const channelID = 109
			seedTaskPollingChannel(t, channelID, true)
			task := seedPollingTask(t, channelID, fmt.Sprintf("task_public_http_%d", statusCode), fmt.Sprintf("upstream_http_%d", statusCode))
			adaptor := &taskPollingResponseAdaptor{
				statusCode: statusCode,
				body:       `{"error":{"message":"upstream request failed","type":"upstream_error","code":"upstream_failure"}}`,
				result:     &relaycommon.TaskInfo{Status: model.TaskStatusFailure, Reason: "must not be parsed"},
			}
			var channel model.Channel
			require.NoError(t, model.DB.First(&channel, channelID).Error)

			err := updateVideoSingleTask(context.Background(), adaptor, &channel, task.GetUpstreamTaskID(), map[string]*model.Task{
				task.GetUpstreamTaskID(): task,
			})
			require.ErrorContains(t, err, fmt.Sprintf("HTTP %d", statusCode))
			assert.Zero(t, adaptor.parseCalls)

			var persisted model.Task
			require.NoError(t, model.DB.First(&persisted, task.ID).Error)
			assert.Equal(t, model.TaskStatus(model.TaskStatusInProgress), persisted.Status)
			assert.Equal(t, "30%", persisted.Progress)
			assert.Zero(t, persisted.FinishTime)
			assert.Empty(t, persisted.FailReason)
		})
	}
}

func TestUpdateVideoSingleTaskHTTPErrorDoesNotRefund(t *testing.T) {
	truncate(t)

	const userID, tokenID, channelID = 112, 112, 112
	const chargedQuota = 1_000
	seedUser(t, userID, 9_000)
	seedToken(t, tokenID, userID, "sk-transient-polling", 7_000)
	require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", tokenID).Update("used_quota", chargedQuota).Error)
	seedTaskPollingChannel(t, channelID, true)

	task := makeTask(userID, channelID, chargedQuota, tokenID, BillingSourceWallet, 0)
	task.TaskID = "task_public_transient_billing"
	task.Progress = "60%"
	task.PrivateData.UpstreamTaskID = "upstream_transient_billing"
	task.PrivateData.BillingState = model.TaskBillingStateAccepted
	task.PrivateData.TokenQuota = chargedQuota
	task.PrivateData.TokenBilling = true
	task.PrivateData.BillingRevision = 1
	require.NoError(t, model.DB.Create(task).Error)

	adaptor := &taskPollingResponseAdaptor{
		statusCode: http.StatusBadGateway,
		body:       `{"error":{"message":"upstream request failed","type":"upstream_error","code":"upstream_failure"}}`,
		result:     &relaycommon.TaskInfo{Status: model.TaskStatusFailure, Reason: "must not be parsed"},
	}
	var channel model.Channel
	require.NoError(t, model.DB.First(&channel, channelID).Error)

	require.Error(t, updateVideoSingleTask(context.Background(), adaptor, &channel, task.GetUpstreamTaskID(), map[string]*model.Task{
		task.GetUpstreamTaskID(): task,
	}))

	var persisted model.Task
	require.NoError(t, model.DB.First(&persisted, task.ID).Error)
	assert.Equal(t, model.TaskStatus(model.TaskStatusInProgress), persisted.Status)
	assert.Equal(t, "60%", persisted.Progress)
	assert.Equal(t, chargedQuota, persisted.Quota)
	assert.Equal(t, model.TaskBillingStateAccepted, persisted.PrivateData.BillingState)
	assert.EqualValues(t, 9_000, getUserQuota(t, userID))
	assert.Equal(t, 7_000, getTokenRemainQuota(t, tokenID))
	assert.Equal(t, chargedQuota, getTokenUsedQuota(t, tokenID))
}

func TestUpdateVideoSingleTaskKeepsPollingStateOnEmptyStatus(t *testing.T) {
	truncate(t)

	const channelID = 110
	seedTaskPollingChannel(t, channelID, true)
	task := seedPollingTask(t, channelID, "task_public_empty_status", "upstream_empty_status")
	adaptor := &taskPollingResponseAdaptor{
		statusCode: http.StatusOK,
		body:       `{"error":{"message":"temporary query error","type":"upstream_error","code":"upstream_failure"}}`,
		result:     &relaycommon.TaskInfo{},
	}
	var channel model.Channel
	require.NoError(t, model.DB.First(&channel, channelID).Error)

	err := updateVideoSingleTask(context.Background(), adaptor, &channel, task.GetUpstreamTaskID(), map[string]*model.Task{
		task.GetUpstreamTaskID(): task,
	})
	require.ErrorContains(t, err, "empty status")
	assert.Equal(t, 1, adaptor.parseCalls)

	var persisted model.Task
	require.NoError(t, model.DB.First(&persisted, task.ID).Error)
	assert.Equal(t, model.TaskStatus(model.TaskStatusInProgress), persisted.Status)
	assert.Equal(t, "30%", persisted.Progress)
	assert.Zero(t, persisted.FinishTime)
	assert.Empty(t, persisted.FailReason)
}

func TestUpdateVideoSingleTaskRecoversAfterTransientHTTPError(t *testing.T) {
	truncate(t)

	const channelID = 111
	seedTaskPollingChannel(t, channelID, true)
	task := seedPollingTask(t, channelID, "task_public_transient_recovery", "upstream_transient_recovery")
	transientAdaptor := &taskPollingResponseAdaptor{
		statusCode: http.StatusBadGateway,
		body:       `{"error":{"message":"upstream request failed","type":"upstream_error","code":"upstream_failure"}}`,
	}
	var channel model.Channel
	require.NoError(t, model.DB.First(&channel, channelID).Error)
	tasks := map[string]*model.Task{task.GetUpstreamTaskID(): task}

	require.Error(t, updateVideoSingleTask(context.Background(), transientAdaptor, &channel, task.GetUpstreamTaskID(), tasks))

	completedAdaptor := &completedArchiveSourceAdaptor{
		result: &relaycommon.TaskInfo{
			Status:   model.TaskStatusSuccess,
			Progress: "100%",
			Url:      "https://provider.example/completed.mp4",
		},
		body: `{"status":"completed"}`,
	}
	require.NoError(t, updateVideoSingleTask(context.Background(), completedAdaptor, &channel, task.GetUpstreamTaskID(), tasks))

	var persisted model.Task
	require.NoError(t, model.DB.First(&persisted, task.ID).Error)
	assert.Equal(t, model.TaskStatus(model.TaskStatusSuccess), persisted.Status)
	assert.Equal(t, "100%", persisted.Progress)
	assert.Equal(t, "https://provider.example/completed.mp4", persisted.GetResultURL())
	assert.Empty(t, persisted.FailReason)
}

func TestUpdateVideoSingleTaskManagedPollingLogsOnlyBoundedMetadata(t *testing.T) {
	truncate(t)

	const channelID = 106
	seedTaskPollingChannel(t, channelID, true)
	task := seedPollingTask(t, channelID, "task_public_managed_logs", "upstream_managed_logs")
	task.PrivateData.AssetHostedResult = true
	require.NoError(t, model.DB.Model(task).Update("private_data", task.PrivateData).Error)

	base64Secret := "base64-provider-secret-payload"
	temporaryURL := "https://provider.example/temporary.mp4?token=temporary-secret"
	responseBody := fmt.Sprintf(`{"response":{"videos":[{"bytesBase64Encoded":%q,"uri":%q,"mimeType":"video/mp4"}]}}`, base64Secret, temporaryURL)
	adaptor := &completedArchiveSourceAdaptor{
		result: &relaycommon.TaskInfo{Status: model.TaskStatusSuccess, Progress: "100%", Url: temporaryURL},
		body:   responseBody,
	}
	var channel model.Channel
	require.NoError(t, model.DB.First(&channel, channelID).Error)

	previousDebug := common.DebugEnabled
	common.DebugEnabled = true
	var logs bytes.Buffer
	common.LogWriterMu.Lock()
	previousWriter := gin.DefaultWriter
	previousErrorWriter := gin.DefaultErrorWriter
	gin.DefaultWriter = &logs
	gin.DefaultErrorWriter = &logs
	common.LogWriterMu.Unlock()
	t.Cleanup(func() {
		common.DebugEnabled = previousDebug
		common.LogWriterMu.Lock()
		gin.DefaultWriter = previousWriter
		gin.DefaultErrorWriter = previousErrorWriter
		common.LogWriterMu.Unlock()
	})

	err := updateVideoSingleTask(context.Background(), adaptor, &channel, task.GetUpstreamTaskID(), map[string]*model.Task{
		task.GetUpstreamTaskID(): task,
	})
	require.NoError(t, err)

	assert.Contains(t, logs.String(), "managed response")
	assert.Contains(t, logs.String(), fmt.Sprintf("response_bytes=%d", len(responseBody)))
	assert.NotContains(t, logs.String(), base64Secret)
	assert.NotContains(t, logs.String(), temporaryURL)
	assert.NotContains(t, logs.String(), "temporary-secret")
}

func TestUpdateVideoSingleTaskManagedFailureKeepsProviderReasonOutOfUserLogs(t *testing.T) {
	truncate(t)

	const userID, tokenID, channelID = 108, 108, 108
	const chargedQuota = 1_000
	const rawProviderReason = "provider rejected https://provider.example/temp.mp4?token=query-secret api_key=echoed-provider-key"
	const publicFailureReason = "video generation failed"

	seedUser(t, userID, 9_000)
	seedToken(t, tokenID, userID, "sk-managed-failure", 7_000)
	require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", tokenID).Update("used_quota", chargedQuota).Error)
	seedTaskPollingChannel(t, channelID, true)

	task := makeTask(userID, channelID, chargedQuota, tokenID, BillingSourceWallet, 0)
	task.TaskID = "task_public_managed_failure"
	task.Status = model.TaskStatusInProgress
	task.Progress = "60%"
	task.PrivateData.AssetHostedResult = true
	task.PrivateData.UpstreamTaskID = "upstream_managed_failure"
	task.PrivateData.BillingState = model.TaskBillingStateAccepted
	task.PrivateData.TokenQuota = chargedQuota
	task.PrivateData.TokenBilling = true
	task.PrivateData.BillingRevision = 1
	require.NoError(t, model.DB.Create(task).Error)

	adaptor := &completedArchiveSourceAdaptor{
		result: &relaycommon.TaskInfo{
			Status: model.TaskStatusFailure,
			Reason: rawProviderReason,
		},
		body: `{"status":"failed"}`,
	}
	var channel model.Channel
	require.NoError(t, model.DB.First(&channel, channelID).Error)

	require.NoError(t, updateVideoSingleTask(context.Background(), adaptor, &channel, task.GetUpstreamTaskID(), map[string]*model.Task{
		task.GetUpstreamTaskID(): task,
	}))

	var persisted model.Task
	require.NoError(t, model.DB.First(&persisted, task.ID).Error)
	assert.EqualValues(t, model.TaskStatusFailure, persisted.Status)
	assert.Equal(t, publicFailureReason, persisted.FailReason)
	assert.Equal(t, publicFailureReason, persisted.PublicFailReason())
	require.NotNil(t, persisted.PrivateData.Failure)
	assert.Equal(t, "generation_failure", persisted.PrivateData.Failure.Code)
	assert.Empty(t, persisted.PrivateData.Failure.Message, "unstructured provider text must not become public")
	assert.NotContains(t, persisted.FailReason, "provider.example")
	assert.NotContains(t, persisted.FailReason, "query-secret")
	assert.NotContains(t, persisted.FailReason, "echoed-provider-key")
	assert.Equal(t, model.TaskBillingStateRefunded, persisted.PrivateData.BillingState)
	assert.Zero(t, persisted.Quota)
	assert.EqualValues(t, 10_000, getUserQuota(t, userID))
	assert.Equal(t, 8_000, getTokenRemainQuota(t, tokenID))

	var event model.KKAIOutboxEvent
	require.NoError(t, model.DB.Where("topic = ?", model.KKAIOutboxTopicTaskBillingAudit).First(&event).Error)
	handler := TaskBillingAuditHandler{}
	require.NoError(t, handler.Handle(context.Background(), event))
	require.NoError(t, handler.Handle(context.Background(), event))

	userLogs, total, err := model.GetUserLogs(userID, model.LogTypeRefund, 0, 0, "", "", 0, 10, "", "", "")
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	require.Len(t, userLogs, 1)
	assert.NotContains(t, userLogs[0].Other, "provider.example")
	assert.NotContains(t, userLogs[0].Other, "query-secret")
	assert.NotContains(t, userLogs[0].Other, "echoed-provider-key")
	var userOther map[string]any
	require.NoError(t, common.UnmarshalJsonStr(userLogs[0].Other, &userOther))
	assert.Equal(t, publicFailureReason, userOther["reason"])
	assert.NotContains(t, userOther, "admin_info")

	adminLogs, adminTotal, err := model.GetAllLogs(model.LogTypeRefund, 0, 0, "", "", "", 0, 10, 0, "", "", "")
	require.NoError(t, err)
	require.EqualValues(t, 1, adminTotal)
	require.Len(t, adminLogs, 1)
	var adminOther map[string]any
	require.NoError(t, common.UnmarshalJsonStr(adminLogs[0].Other, &adminOther))
	assert.Equal(t, publicFailureReason, adminOther["reason"])
	adminInfo, ok := adminOther["admin_info"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, rawProviderReason, adminInfo["provider_failure_reason"])
}

func TestUpdateVideoSingleTaskUnmanagedPollingLogsOnlyBoundedMetadata(t *testing.T) {
	truncate(t)

	const channelID = 107
	seedTaskPollingChannel(t, channelID, true)
	task := seedPollingTask(t, channelID, "task_public_unmanaged_logs", "upstream_unmanaged_logs")
	debugMarker := "unmanaged-debug-response-marker"
	responseBody := fmt.Sprintf(`{"marker":%q}`, debugMarker)
	adaptor := &completedArchiveSourceAdaptor{
		result: &relaycommon.TaskInfo{Status: model.TaskStatusInProgress, Progress: "50%"},
		body:   responseBody,
	}
	var channel model.Channel
	require.NoError(t, model.DB.First(&channel, channelID).Error)

	previousDebug := common.DebugEnabled
	common.DebugEnabled = true
	var logs bytes.Buffer
	common.LogWriterMu.Lock()
	previousWriter, previousErrorWriter := gin.DefaultWriter, gin.DefaultErrorWriter
	gin.DefaultWriter = &logs
	gin.DefaultErrorWriter = &logs
	common.LogWriterMu.Unlock()
	t.Cleanup(func() {
		common.DebugEnabled = previousDebug
		common.LogWriterMu.Lock()
		gin.DefaultWriter, gin.DefaultErrorWriter = previousWriter, previousErrorWriter
		common.LogWriterMu.Unlock()
	})

	err := updateVideoSingleTask(context.Background(), adaptor, &channel, task.GetUpstreamTaskID(), map[string]*model.Task{
		task.GetUpstreamTaskID(): task,
	})
	require.NoError(t, err)
	assert.Contains(t, logs.String(), fmt.Sprintf("response_bytes=%d", len(responseBody)))
	assert.NotContains(t, logs.String(), debugMarker)
	adaptor.result = &relaycommon.TaskInfo{Status: model.TaskStatusFailure, Reason: "https://example.test/failure?signature=provider-secret"}
	require.NoError(t, model.DB.First(task, task.ID).Error)
	require.NoError(t, pollVideoTask(context.Background(), adaptor, &channel, channel.Key, task))
	assert.Contains(t, logs.String(), fmt.Sprintf("local_id=%d", task.ID))
	assert.NotContains(t, logs.String(), task.GetUpstreamTaskID())
	assert.NotContains(t, logs.String(), "provider-secret")
	assert.NotContains(t, logs.String(), debugMarker)
}

func TestUpdateVideoTasksDefaultSleepDoesNotBlockOtherChannels(t *testing.T) {
	truncate(t)

	const firstChannelID = 201
	const secondChannelID = 202
	seedTaskPollingChannel(t, firstChannelID, false)
	seedTaskPollingChannel(t, secondChannelID, false)
	firstChannelFirst := seedPollingTask(t, firstChannelID, "task_public_5", "upstream_a_1")
	firstChannelSecond := seedPollingTask(t, firstChannelID, "task_public_6", "upstream_a_2")
	secondChannelFirst := seedPollingTask(t, secondChannelID, "task_public_7", "upstream_b_1")
	secondChannelSecond := seedPollingTask(t, secondChannelID, "task_public_8", "upstream_b_2")

	adaptor := &taskPollingFetchAdaptor{}
	previousFactory := GetTaskAdaptorFunc
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor { return adaptor }
	t.Cleanup(func() { GetTaskAdaptorFunc = previousFactory })

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	err := UpdateVideoTasks(ctx, constant.TaskPlatform("kling"), map[int][]string{
		firstChannelID: {
			firstChannelFirst.GetUpstreamTaskID(),
			firstChannelSecond.GetUpstreamTaskID(),
		},
		secondChannelID: {
			secondChannelFirst.GetUpstreamTaskID(),
			secondChannelSecond.GetUpstreamTaskID(),
		},
	}, map[string]*model.Task{
		firstChannelFirst.GetUpstreamTaskID():   firstChannelFirst,
		firstChannelSecond.GetUpstreamTaskID():  firstChannelSecond,
		secondChannelFirst.GetUpstreamTaskID():  secondChannelFirst,
		secondChannelSecond.GetUpstreamTaskID(): secondChannelSecond,
	})

	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.ElementsMatch(t, []string{"upstream_a_1", "upstream_b_1"}, adaptor.fetchedTaskIDs())
}

func TestUpdateVideoTasksSlowChannelDoesNotBlockOtherChannels(t *testing.T) {
	truncate(t)

	const slowChannelID = 251
	const fastChannelID = 252
	seedTaskPollingChannel(t, slowChannelID, false)
	seedTaskPollingChannel(t, fastChannelID, true)
	slowTask := seedPollingTask(t, slowChannelID, "task_public_slow", "upstream_slow_1")
	fastFirst := seedPollingTask(t, fastChannelID, "task_public_fast_1", "upstream_fast_parallel_1")
	fastSecond := seedPollingTask(t, fastChannelID, "task_public_fast_2", "upstream_fast_parallel_2")

	adaptor := &taskPollingFetchAdaptor{
		fetched:      make(chan string, 4),
		blockTaskID:  slowTask.GetUpstreamTaskID(),
		blockStarted: make(chan struct{}),
		releaseBlock: make(chan struct{}),
	}
	var releaseOnce sync.Once
	releaseBlockedTask := func() {
		releaseOnce.Do(func() {
			close(adaptor.releaseBlock)
		})
	}
	t.Cleanup(releaseBlockedTask)
	previousFactory := GetTaskAdaptorFunc
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor { return adaptor }
	t.Cleanup(func() { GetTaskAdaptorFunc = previousFactory })

	errCh := make(chan error, 1)
	gopool.Go(func() {
		errCh <- UpdateVideoTasks(context.Background(), constant.TaskPlatform("kling"), map[int][]string{
			slowChannelID: {
				slowTask.GetUpstreamTaskID(),
			},
			fastChannelID: {
				fastFirst.GetUpstreamTaskID(),
				fastSecond.GetUpstreamTaskID(),
			},
		}, map[string]*model.Task{
			slowTask.GetUpstreamTaskID():   slowTask,
			fastFirst.GetUpstreamTaskID():  fastFirst,
			fastSecond.GetUpstreamTaskID(): fastSecond,
		})
	})

	select {
	case <-adaptor.blockStarted:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("slow channel did not start blocking")
	}

	require.Eventually(t, func() bool {
		fetchedTaskIDs := adaptor.fetchedTaskIDs()
		return len(fetchedTaskIDs) == 2 &&
			fetchedTaskIDs[0] == fastFirst.GetUpstreamTaskID() &&
			fetchedTaskIDs[1] == fastSecond.GetUpstreamTaskID()
	}, 500*time.Millisecond, 10*time.Millisecond)

	releaseBlockedTask()
	require.NoError(t, <-errCh)
	assert.ElementsMatch(t, []string{
		slowTask.GetUpstreamTaskID(),
		fastFirst.GetUpstreamTaskID(),
		fastSecond.GetUpstreamTaskID(),
	}, adaptor.fetchedTaskIDs())
}

func TestUpdateVideoTasksMixedChannelSleepSettings(t *testing.T) {
	truncate(t)

	const sleepyChannelID = 301
	const fastChannelID = 302
	seedTaskPollingChannel(t, sleepyChannelID, false)
	seedTaskPollingChannel(t, fastChannelID, true)
	sleepyFirst := seedPollingTask(t, sleepyChannelID, "task_public_9", "upstream_sleepy_1")
	sleepySecond := seedPollingTask(t, sleepyChannelID, "task_public_10", "upstream_sleepy_2")
	fastFirst := seedPollingTask(t, fastChannelID, "task_public_11", "upstream_fast_1")
	fastSecond := seedPollingTask(t, fastChannelID, "task_public_12", "upstream_fast_2")

	adaptor := &taskPollingFetchAdaptor{}
	previousFactory := GetTaskAdaptorFunc
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor { return adaptor }
	t.Cleanup(func() { GetTaskAdaptorFunc = previousFactory })

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	err := UpdateVideoTasks(ctx, constant.TaskPlatform("kling"), map[int][]string{
		sleepyChannelID: {
			sleepyFirst.GetUpstreamTaskID(),
			sleepySecond.GetUpstreamTaskID(),
		},
		fastChannelID: {
			fastFirst.GetUpstreamTaskID(),
			fastSecond.GetUpstreamTaskID(),
		},
	}, map[string]*model.Task{
		sleepyFirst.GetUpstreamTaskID():  sleepyFirst,
		sleepySecond.GetUpstreamTaskID(): sleepySecond,
		fastFirst.GetUpstreamTaskID():    fastFirst,
		fastSecond.GetUpstreamTaskID():   fastSecond,
	})

	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.ElementsMatch(t, []string{"upstream_sleepy_1", "upstream_fast_1", "upstream_fast_2"}, adaptor.fetchedTaskIDs())
}

func TestSweepTimedOutTasksLeavesAcceptedUnknownPollable(t *testing.T) {
	truncate(t)

	const userID, tokenID, channelID = 401, 401, 401
	const chargedQuota = 700
	seedUser(t, userID, 5_000)
	seedToken(t, tokenID, userID, "sk-accepted-unknown", 3_000)
	seedChannel(t, channelID)

	task := makeTask(userID, channelID, chargedQuota, tokenID, BillingSourceWallet, 0)
	task.Status = model.TaskStatusUnknown
	task.Progress = "10%"
	task.SubmitTime = time.Now().Add(-2 * time.Hour).Unix()
	task.PrivateData.UpstreamTaskID = "upstream-accepted-unknown"
	require.NoError(t, model.DB.Create(task).Error)

	previousTimeout := constant.TaskTimeoutMinutes
	constant.TaskTimeoutMinutes = 1
	t.Cleanup(func() { constant.TaskTimeoutMinutes = previousTimeout })

	sweepTimedOutTasks(context.Background())

	var persisted model.Task
	require.NoError(t, model.DB.First(&persisted, task.ID).Error)
	assert.EqualValues(t, model.TaskStatusUnknown, persisted.Status)
	assert.Equal(t, "10%", persisted.Progress)
	assert.Equal(t, "upstream-accepted-unknown", persisted.GetUpstreamTaskID())
	assert.EqualValues(t, 5_000, getUserQuota(t, userID))
	assert.Equal(t, 3_000, getTokenRemainQuota(t, tokenID))
	assert.Zero(t, countLogs(t))

	unfinished := model.GetAllUnFinishSyncTasks(10)
	require.Len(t, unfinished, 1)
	assert.Equal(t, task.ID, unfinished[0].ID)
}

func TestFailPollingTaskDoesNotOverwriteConcurrentSuccessOrRefund(t *testing.T) {
	truncate(t)

	const userID, channelID = 402, 402
	const chargedQuota = 700
	seedUser(t, userID, 4_300)
	seedChannel(t, channelID)

	task := makeTask(userID, channelID, chargedQuota, 0, BillingSourceWallet, 0)
	task.Status = model.TaskStatusInProgress
	task.Progress = "30%"
	task.PrivateData.BillingState = model.TaskBillingStateAccepted
	task.PrivateData.UpstreamTaskID = "upstream-concurrent-success"
	require.NoError(t, model.DB.Create(task).Error)

	stalePoller := *task
	successfulPoller := *task
	successSnapshot := successfulPoller.Snapshot()
	successfulPoller.Status = model.TaskStatusSuccess
	successfulPoller.Progress = "100%"
	successfulPoller.FinishTime = time.Now().Unix()
	won, err := successfulPoller.UpdateWithStatusPreservingBilling(successSnapshot)
	require.NoError(t, err)
	require.True(t, won)

	won, err = failPollingTask(context.Background(), &stalePoller, "stale channel failure")
	require.NoError(t, err)
	assert.False(t, won)

	var persisted model.Task
	require.NoError(t, model.DB.First(&persisted, task.ID).Error)
	assert.EqualValues(t, model.TaskStatusSuccess, persisted.Status)
	assert.Equal(t, model.TaskBillingStateAccepted, persisted.PrivateData.BillingState)
	assert.EqualValues(t, 4_300, getUserQuota(t, userID))

	var auditCount int64
	require.NoError(t, model.DB.Model(&model.KKAIOutboxEvent{}).
		Where("topic = ?", model.KKAIOutboxTopicTaskBillingAudit).
		Count(&auditCount).Error)
	assert.Zero(t, auditCount)
}

func TestMissingChannelPollingFailureKeepsTaskRecoverable(t *testing.T) {
	tests := []struct {
		name     string
		platform constant.TaskPlatform
		fail     func(context.Context, int, []string, map[string]*model.Task) error
	}{
		{
			name:     "suno",
			platform: constant.TaskPlatformSuno,
			fail:     updateSunoTasks,
		},
		{
			name:     "video",
			platform: constant.TaskPlatform("kling"),
			fail: func(ctx context.Context, channelID int, taskIDs []string, taskM map[string]*model.Task) error {
				return updateVideoTasks(ctx, constant.TaskPlatform("kling"), channelID, taskIDs, taskM)
			},
		},
	}

	for index, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			truncate(t)

			userID := 410 + index
			channelID := 510 + index
			const chargedQuota = 700
			seedUser(t, userID, 4_300)

			task := makeTask(userID, channelID, chargedQuota, 0, BillingSourceWallet, 0)
			task.Platform = test.platform
			task.Status = model.TaskStatusInProgress
			task.Progress = "30%"
			task.PrivateData.BillingState = model.TaskBillingStateAccepted
			task.PrivateData.UpstreamTaskID = "upstream-missing-channel-" + test.name
			require.NoError(t, model.DB.Create(task).Error)

			taskIDs := []string{task.PrivateData.UpstreamTaskID}
			taskM := map[string]*model.Task{task.PrivateData.UpstreamTaskID: task}
			require.Error(t, test.fail(context.Background(), channelID, taskIDs, taskM))
			require.Error(t, test.fail(context.Background(), channelID, taskIDs, taskM))

			var persisted model.Task
			require.NoError(t, model.DB.First(&persisted, task.ID).Error)
			assert.EqualValues(t, model.TaskStatusInProgress, persisted.Status)
			assert.Equal(t, "30%", persisted.Progress)
			assert.Empty(t, persisted.FailReason)
			assert.Equal(t, model.TaskBillingStateAccepted, persisted.PrivateData.BillingState)
			assert.Equal(t, chargedQuota, persisted.Quota)
			assert.EqualValues(t, 4_300, getUserQuota(t, userID))

			var auditCount int64
			require.NoError(t, model.DB.Model(&model.KKAIOutboxEvent{}).
				Where("topic = ?", model.KKAIOutboxTopicTaskBillingAudit).
				Count(&auditCount).Error)
			assert.Zero(t, auditCount)
		})
	}
}

func TestRunTaskPollingOnceContinuesAtFullProgress(t *testing.T) {
	previousLimit := constant.TaskQueryLimit
	constant.TaskQueryLimit = 100
	t.Cleanup(func() { constant.TaskQueryLimit = previousLimit })
	for _, action := range []string{constant.TaskActionTextToVideo, constant.TaskActionImageToVideo} {
		for _, progress := range []string{"99%", "100%"} {
			for _, terminal := range []string{model.TaskStatusSuccess, model.TaskStatusFailure} {
				t.Run(action+"/"+progress+"/"+terminal, func(t *testing.T) {
					truncate(t)
					const channelID, userID, initialQuota, taskQuota = 405, 405, 10_000, 1_200
					seedUser(t, userID, initialQuota)
					seedTaskPollingChannel(t, channelID, true)
					task := seedPollingTask(t, channelID, "task_progress", "upstream_progress")
					task.Action = action
					task.UserId = userID
					task.Quota = taskQuota
					task.SubmitTime = time.Now().Unix()
					require.NoError(t, model.DB.Save(task).Error)
					adaptor := &taskPollingResponseAdaptor{statusCode: http.StatusOK, body: "{}", result: &relaycommon.TaskInfo{
						TaskID: task.GetUpstreamTaskID(), Status: model.TaskStatusInProgress, Progress: progress,
					}}
					previousFactory := GetTaskAdaptorFunc
					GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor { return adaptor }
					t.Cleanup(func() { GetTaskAdaptorFunc = previousFactory })

					assert.Equal(t, 1, RunTaskPollingOnce(context.Background(), nil).UnfinishedTasks)
					var persisted model.Task
					require.NoError(t, model.DB.First(&persisted, task.ID).Error)
					assert.EqualValues(t, model.TaskStatusInProgress, persisted.Status)
					assert.Equal(t, progress, persisted.Progress)
					assert.Zero(t, persisted.FinishTime)
					assert.EqualValues(t, initialQuota, getUserQuota(t, userID))
					assert.Zero(t, countLogs(t))
					require.True(t, model.HasUnfinishedSyncTasks(), "the scheduler must run again even at 100%")

					adaptor.result = &relaycommon.TaskInfo{TaskID: task.GetUpstreamTaskID(), Status: terminal, Progress: "100%"}
					if terminal == model.TaskStatusFailure {
						adaptor.result.Reason = "upstream finalization failed"
					}
					assert.Equal(t, 1, RunTaskPollingOnce(context.Background(), nil).UnfinishedTasks)
					require.NoError(t, model.DB.First(&persisted, task.ID).Error)
					assert.EqualValues(t, terminal, persisted.Status)
					assert.NotZero(t, persisted.FinishTime)
					if terminal == model.TaskStatusFailure {
						assert.Zero(t, persisted.Quota)
						assert.EqualValues(t, initialQuota+taskQuota, getUserQuota(t, userID))
						assert.EqualValues(t, 1, countLogs(t))
					} else {
						assert.Equal(t, taskQuota, persisted.Quota)
						assert.EqualValues(t, initialQuota, getUserQuota(t, userID))
						assert.Zero(t, countLogs(t))
					}
					quota, logs := getUserQuota(t, userID), countLogs(t)
					assert.False(t, model.HasUnfinishedSyncTasks())
					assert.Zero(t, RunTaskPollingOnce(context.Background(), nil).UnfinishedTasks)
					assert.Equal(t, quota, getUserQuota(t, userID))
					assert.Equal(t, logs, countLogs(t), "terminal tasks must not be settled or refunded again")
				})
			}
		}
	}
}

func TestMissingVideoChannelPollingRecoversWithoutRefund(t *testing.T) {
	truncate(t)

	const userID, channelID = 420, 520
	const chargedQuota = 700
	seedUser(t, userID, 4_300)

	task := makeTask(userID, channelID, chargedQuota, 0, BillingSourceWallet, 0)
	task.Platform = constant.TaskPlatform("kling")
	task.Status = model.TaskStatusInProgress
	task.Progress = "30%"
	task.PrivateData.BillingState = model.TaskBillingStateAccepted
	task.PrivateData.UpstreamTaskID = "upstream-restored-channel"
	require.NoError(t, model.DB.Create(task).Error)

	taskIDs := []string{task.PrivateData.UpstreamTaskID}
	taskM := map[string]*model.Task{task.PrivateData.UpstreamTaskID: task}
	require.Error(t, updateVideoTasks(context.Background(), task.Platform, channelID, taskIDs, taskM))

	seedTaskPollingChannel(t, channelID, true)
	adaptor := &taskPollingFetchAdaptor{}
	previousFactory := GetTaskAdaptorFunc
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor { return adaptor }
	t.Cleanup(func() { GetTaskAdaptorFunc = previousFactory })

	require.NoError(t, updateVideoTasks(context.Background(), task.Platform, channelID, taskIDs, taskM))
	assert.Equal(t, []string{task.PrivateData.UpstreamTaskID}, adaptor.fetchedTaskIDs())

	var persisted model.Task
	require.NoError(t, model.DB.First(&persisted, task.ID).Error)
	assert.EqualValues(t, model.TaskStatusInProgress, persisted.Status)
	assert.Equal(t, model.TaskBillingStateAccepted, persisted.PrivateData.BillingState)
	assert.Equal(t, chargedQuota, persisted.Quota)
	assert.EqualValues(t, 4_300, getUserQuota(t, userID))

	var auditCount int64
	require.NoError(t, model.DB.Model(&model.KKAIOutboxEvent{}).
		Where("topic = ?", model.KKAIOutboxTopicTaskBillingAudit).
		Count(&auditCount).Error)
	assert.Zero(t, auditCount)
}

func TestRedactVideoResponseBodyDropsInteractionInlineVideo(t *testing.T) {
	body := []byte(`{"id":"int_1","status":"completed","steps":[{"type":"model_output","content":[{"type":"video","mime_type":"video/mp4","data":"` + strings.Repeat("a", 1024) + `"},{"type":"text","text":"done"}]}]}`)

	var stored map[string]any
	require.NoError(t, common.Unmarshal(redactVideoResponseBody(body), &stored))
	content := stored["steps"].([]any)[0].(map[string]any)["content"].([]any)
	assert.Equal(t, map[string]any{"type": "video", "mime_type": "video/mp4"}, content[0])
	assert.Equal(t, "done", content[1].(map[string]any)["text"])
}

func TestRedactVideoResponseBodyKeepsUntouchedBytes(t *testing.T) {
	body := []byte(`{"name":"op","response":{"videos":[{"uri":"u","bytesBase64Encoded":"x"}],"durationSeconds":8.0,"bytesBase64Encoded":"y"},"done":true}`)

	assert.Equal(t, `{"name":"op","response":{"videos":[{"uri":"u"}],"durationSeconds":8.0},"done":true}`, string(redactVideoResponseBody(body)))
}

func TestSweepTimedOutTasksAtTheDefaultDeadline(t *testing.T) {
	truncate(t)

	const userID, initialQuota, taskQuota = 404, 10_000, 1_500
	seedUser(t, userID, initialQuota)
	running := makeTask(userID, 0, taskQuota, 0, BillingSourceWallet, 0)
	running.TaskID = "running_for_60_hours"
	running.Progress = "50%"
	running.SubmitTime = time.Now().Add(-60 * time.Hour).Unix()
	require.NoError(t, model.DB.Create(running).Error)
	stuck := makeTask(userID, 0, taskQuota, 0, BillingSourceWallet, 0)
	stuck.TaskID = "running_for_73_hours"
	stuck.Progress = "100%"
	stuck.SubmitTime = time.Now().Add(-73 * time.Hour).Unix()
	require.NoError(t, model.DB.Create(stuck).Error)

	previousTimeout := constant.TaskTimeoutMinutes
	constant.TaskTimeoutMinutes = 4320
	t.Cleanup(func() { constant.TaskTimeoutMinutes = previousTimeout })

	sweepTimedOutTasks(context.Background())

	var reloadedRunning, reloadedStuck model.Task
	require.NoError(t, model.DB.First(&reloadedRunning, running.ID).Error)
	require.NoError(t, model.DB.First(&reloadedStuck, stuck.ID).Error)
	assert.NotEqualValues(t, model.TaskStatusFailure, reloadedRunning.Status)
	assert.Equal(t, taskQuota, reloadedRunning.Quota)
	assert.EqualValues(t, model.TaskStatusFailure, reloadedStuck.Status)
	assert.Equal(t, "Task timed out", reloadedStuck.FailReason)
	assert.EqualValues(t, initialQuota+taskQuota, getUserQuota(t, userID))
}

// A task reports once, when it reaches its final state: not per poll, not
// when another poller lost the race, never when no instance may report it.
func TestTaskReportsOnceAtTheFinalState(t *testing.T) {
	truncate(t)
	const userID, tokenID, channelID = 520, 520, 520
	seedUser(t, userID, 10_000)
	seedToken(t, tokenID, userID, "sk-poll-report", 7_000)
	ch := &model.Channel{Id: channelID, Type: constant.ChannelTypeKling, Name: "poll", Key: "sk-test", Status: common.ChannelStatusEnabled}

	var reported []string
	previous := ReportTaskFunc
	ReportTaskFunc = func(task *model.Task) { reported = append(reported, task.TaskID+":"+string(task.Status)) }
	t.Cleanup(func() { ReportTaskFunc = previous })

	newTask := func(id string, plugins bool) *model.Task {
		task := makeTask(userID, channelID, 1_000, tokenID, BillingSourceWallet, 0)
		task.TaskID = id
		task.PrivateData.UpstreamTaskID = "upstream_" + id
		if plugins {
			task.PrivateData.RequestPlugins = &model.TaskRequestPlugins{Instances: []string{"audit"}}
		}
		require.NoError(t, model.DB.Create(task).Error)
		return task
	}
	reload := func(task *model.Task) *model.Task {
		var stored model.Task
		require.NoError(t, model.DB.First(&stored, task.ID).Error)
		return &stored
	}
	poll := func(task *model.Task, status model.TaskStatus) {
		adaptor := &taskPollingResponseAdaptor{statusCode: http.StatusOK, body: "{}", result: &relaycommon.TaskInfo{Status: string(status), Url: "https://cdn.example.com/v.mp4"}}
		require.NoError(t, updateVideoSingleTask(context.Background(), adaptor, ch, task.GetUpstreamTaskID(), map[string]*model.Task{
			task.GetUpstreamTaskID(): task,
		}))
	}

	task := newTask("report_once", true)
	stale := reload(task)
	poll(task, model.TaskStatusInProgress)
	poll(reload(task), model.TaskStatusInProgress)
	assert.Empty(t, reported)

	poll(reload(task), model.TaskStatusSuccess)
	assert.Equal(t, []string{"report_once:SUCCESS"}, reported)
	// Another poller that read the row before it finished loses the update.
	poll(stale, model.TaskStatusSuccess)
	assert.Len(t, reported, 1)

	plain := newTask("no_plugins", false)
	poll(plain, model.TaskStatusSuccess)
	assert.Len(t, reported, 1)

	failed := newTask("fails", true)
	poll(failed, model.TaskStatusFailure)
	assert.Equal(t, "fails:FAILURE", reported[1])

	previousTimeout := constant.TaskTimeoutMinutes
	constant.TaskTimeoutMinutes = 1
	t.Cleanup(func() { constant.TaskTimeoutMinutes = previousTimeout })
	timedOut := newTask("times_out", true)
	require.NoError(t, model.DB.Model(&model.Task{}).Where("id = ?", timedOut.ID).Update("submit_time", time.Now().Add(-time.Hour).Unix()).Error)
	sweepTimedOutTasks(context.Background())
	sweepTimedOutTasks(context.Background())
	assert.Equal(t, []string{"report_once:SUCCESS", "fails:FAILURE", "times_out:FAILURE"}, reported)
}
