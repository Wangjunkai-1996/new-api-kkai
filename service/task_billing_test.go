package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestMain(m *testing.M) {
	var db *gorm.DB
	var err error
	databaseType := common.DatabaseTypeSQLite
	cleanup := func() error { return nil }
	if dsn := os.Getenv("TEST_AUTH_CACHE_POSTGRES_DSN"); dsn != "" {
		db, cleanup, err = openAuthCachePostgresTestDB(dsn)
		databaseType = common.DatabaseTypePostgreSQL
	} else {
		db, err = gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	}
	if err != nil {
		panic("failed to open test db: " + err.Error())
	}
	sqlDB, err := db.DB()
	if err != nil {
		_ = cleanup()
		panic("failed to get sql.DB: " + err.Error())
	}
	sqlDB.SetMaxOpenConns(1)

	model.DB = db
	model.LOG_DB = db

	common.SetDatabaseTypes(databaseType, databaseType)
	common.RedisEnabled = false
	common.BatchUpdateEnabled = false
	common.LogConsumeEnabled = true
	if err := i18n.Init(); err != nil {
		panic("failed to load locales: " + err.Error())
	}

	if err := db.AutoMigrate(
		&model.Task{},
		&model.User{},
		&model.Token{},
		&model.Log{},
		&model.Channel{},
		&model.Midjourney{},
		&model.TopUp{},
		&model.UserSubscription{},
		&model.SubscriptionPlan{},
		&model.KKAIOutboxEvent{},
		&model.SystemTask{},
		&model.SystemTaskLock{},
	); err != nil {
		_ = cleanup()
		panic("failed to migrate: " + err.Error())
	}

	// Match the runtime capability under test. The disposable task fixture
	// otherwise lacks the tables required even by wallet-only requests when
	// membership routing is enabled for this process.
	if model.MembershipEnabled() {
		if err := db.AutoMigrate(model.MembershipModels()...); err != nil {
			_ = cleanup()
			panic("failed to initialize membership test tables: " + err.Error())
		}
	}
	exitCode := m.Run()
	if err := cleanup(); err != nil {
		fmt.Fprintln(os.Stderr, "failed to clean up test database:", err)
		exitCode = 1
	}
	os.Exit(exitCode)
}

// ---------------------------------------------------------------------------
// Seed helpers
// ---------------------------------------------------------------------------

func truncate(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		model.DB.Exec("DELETE FROM tasks")
		model.DB.Exec("DELETE FROM users")
		model.DB.Exec("DELETE FROM tokens")
		model.DB.Exec("DELETE FROM logs")
		model.DB.Exec("DELETE FROM channels")
		model.DB.Exec("DELETE FROM midjourneys")
		model.DB.Exec("DELETE FROM top_ups")
		model.DB.Exec("DELETE FROM user_subscriptions")
		model.DB.Exec("DELETE FROM subscription_plans")
		model.DB.Exec("DELETE FROM kkai_outbox")
		model.DB.Exec("DELETE FROM system_task_locks")
		model.DB.Exec("DELETE FROM system_tasks")
	})
}

func newDurableTaskBillingContext(t *testing.T, task *model.Task, tokenKey string, preference string, isPlayground bool) (*gin.Context, *relaycommon.RelayInfo) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
	info := &relaycommon.RelayInfo{
		UserId:          task.UserId,
		TokenId:         task.PrivateData.TokenId,
		TokenKey:        tokenKey,
		OriginModelName: task.Properties.OriginModelName,
		UsingGroup:      task.Group,
		IsPlayground:    isPlayground,
		UserSetting: dto.UserSetting{
			BillingPreference: preference,
		},
	}
	return ctx, info
}

func persistPendingTaskBilling(t *testing.T, task *model.Task, maxQuota *int) {
	t.Helper()
	task.Status = model.TaskStatusNotStart
	task.Progress = "0%"
	task.Quota = 0
	task.PrivateData.BillingState = model.TaskBillingStatePending
	task.PrivateData.BillingContext.MaxQuota = maxQuota
	require.NoError(t, model.DB.Create(task).Error)
}

func seedDurableSubscription(t *testing.T, planID int, subscriptionID int, userID int, amountTotal int64, amountUsed int64) {
	t.Helper()
	allowOverflow := true
	plan := &model.SubscriptionPlan{
		Id:                  planID,
		Title:               "durable billing plan",
		DurationUnit:        model.SubscriptionDurationMonth,
		DurationValue:       1,
		Enabled:             true,
		AllowWalletOverflow: &allowOverflow,
		TotalAmount:         amountTotal,
		QuotaResetPeriod:    model.SubscriptionResetNever,
	}
	require.NoError(t, model.DB.Create(plan).Error)
	subscription := &model.UserSubscription{
		Id:                  subscriptionID,
		UserId:              userID,
		PlanId:              planID,
		AmountTotal:         amountTotal,
		AmountUsed:          amountUsed,
		Status:              "active",
		StartTime:           time.Now().Add(-time.Hour).Unix(),
		EndTime:             time.Now().Add(30 * 24 * time.Hour).Unix(),
		AllowWalletOverflow: true,
	}
	require.NoError(t, model.DB.Create(subscription).Error)
}

func seedUser(t *testing.T, id int, quota int64) {
	t.Helper()
	user := &model.User{Id: id, Username: "test_user", Quota: quota, Status: common.UserStatusEnabled}
	require.NoError(t, model.DB.Create(user).Error)
}

func seedToken(t *testing.T, id int, userId int, key string, remainQuota int) {
	t.Helper()
	token := &model.Token{
		Id:          id,
		UserId:      userId,
		Key:         key,
		Name:        "test_token",
		Status:      common.TokenStatusEnabled,
		RemainQuota: remainQuota,
		UsedQuota:   0,
	}
	require.NoError(t, model.DB.Create(token).Error)
}

func seedSubscription(t *testing.T, id int, userId int, amountTotal int64, amountUsed int64) {
	t.Helper()
	sub := &model.UserSubscription{
		Id:          id,
		UserId:      userId,
		AmountTotal: amountTotal,
		AmountUsed:  amountUsed,
		Status:      "active",
		StartTime:   time.Now().Unix(),
		EndTime:     time.Now().Add(30 * 24 * time.Hour).Unix(),
	}
	require.NoError(t, model.DB.Create(sub).Error)
}

func seedChannel(t *testing.T, id int) {
	t.Helper()
	ch := &model.Channel{Id: id, Name: "test_channel", Key: "sk-test", Status: common.ChannelStatusEnabled}
	require.NoError(t, model.DB.Create(ch).Error)
}

func seedChargedAccounting(t *testing.T, userID, channelID, tokenID, quota, requestCount int) {
	t.Helper()
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", userID).Updates(map[string]any{
		"used_quota":    quota,
		"request_count": requestCount,
	}).Error)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", channelID).
		Update("used_quota", quota).Error)
	if tokenID > 0 {
		require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", tokenID).
			Update("used_quota", quota).Error)
	}
}

func makeTask(userId, channelId, quota, tokenId int, billingSource string, subscriptionId int) *model.Task {
	return &model.Task{
		TaskID:    "task_" + time.Now().Format("150405.000"),
		UserId:    userId,
		ChannelId: channelId,
		Quota:     quota,
		Status:    model.TaskStatus(model.TaskStatusInProgress),
		Group:     "default",
		Data:      json.RawMessage(`{}`),
		CreatedAt: time.Now().Unix(),
		UpdatedAt: time.Now().Unix(),
		Properties: model.Properties{
			OriginModelName: "test-model",
		},
		PrivateData: model.TaskPrivateData{
			BillingSource:  billingSource,
			SubscriptionId: subscriptionId,
			TokenId:        tokenId,
			BillingContext: &model.TaskBillingContext{
				ModelPrice:      0.02,
				GroupRatio:      1.0,
				OriginModelName: "test-model",
			},
		},
	}
}

func TestPriceDataOtherRatiosFilterAndSnapshot(t *testing.T) {
	priceData := types.PriceData{}

	priceData.AddOtherRatio("zero", 0)
	priceData.AddOtherRatio("negative", -0.5)
	priceData.AddOtherRatio("nan", math.NaN())
	priceData.AddOtherRatio("inf", math.Inf(1))
	priceData.AddOtherRatio("one", 1)
	priceData.AddOtherRatio("positive", 2.5)

	ratios := priceData.OtherRatios()
	require.Len(t, ratios, 2)
	assert.Equal(t, 1.0, ratios["one"])
	assert.Equal(t, 2.5, ratios["positive"])
	assert.True(t, priceData.HasOtherRatio("one"))
	assert.False(t, priceData.HasOtherRatio("zero"))

	ratios["positive"] = 99
	ratios["new"] = 3
	nextSnapshot := priceData.OtherRatios()
	assert.Equal(t, 2.5, nextSnapshot["positive"])
	assert.NotContains(t, nextSnapshot, "new")
}

func TestPriceDataReplaceAndApplyOtherRatios(t *testing.T) {
	priceData := types.PriceData{}

	replaced := priceData.ReplaceOtherRatios(map[string]float64{
		"zero":     0,
		"negative": -3,
		"nan":      math.NaN(),
		"inf":      math.Inf(1),
		"one":      1,
		"duration": 2,
		"size":     1.5,
	})

	require.True(t, replaced)
	assert.Equal(t, 3.0, priceData.OtherRatioMultiplier())
	assert.Equal(t, 30.0, priceData.ApplyOtherRatiosToFloat(10))
	assert.Equal(t, 10.0, priceData.RemoveOtherRatiosFromFloat(30))
	assert.True(t, decimal.NewFromInt(30).Equal(priceData.ApplyOtherRatiosToDecimal(decimal.NewFromInt(10))))

	replaced = priceData.ReplaceOtherRatios(map[string]float64{
		"zero": 0,
		"nan":  math.NaN(),
	})

	require.False(t, replaced)
	assert.Nil(t, priceData.OtherRatios())
	assert.Equal(t, 1.0, priceData.OtherRatioMultiplier())
}

func TestTaskBillingPluginAuditKeepsStepsAdminOnly(t *testing.T) {
	task := makeTask(1, 1, 100, 0, BillingSourceWallet, 0)
	plugins := &model.TaskRequestPlugins{
		Record:  []relaycommon.RequestPluginRecord{{Plugin: "public-change", Stage: "ingress"}},
		Steps:   []relaycommon.RequestPluginStep{{Instance: "internal", RuleID: "private-rule"}},
		Request: json.RawMessage(`{"prompt":"private-prompt"}`),
	}
	task.PrivateData.RequestPlugins = plugins
	other, _ := taskBillingAuditLogDetails(task, model.TaskBillingAuditPayload{LogType: model.LogTypeConsume})
	snapshot := other.Snapshot()
	assert.Equal(t, plugins.Record, snapshot["request_plugins"])
	admin, ok := snapshot["admin_info"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, plugins.Steps, admin["request_plugins"])
	assert.NotContains(t, other.JSONString(), "private-prompt")
}

func TestTaskBillingOtherFiltersHistoricalOtherRatios(t *testing.T) {
	task := makeTask(1, 1, 100, 0, BillingSourceWallet, 0)
	task.PrivateData.BillingContext.OtherRatios = map[string]float64{
		"seconds":  2,
		"identity": 1,
		"zero":     0,
		"negative": -1,
		"nan":      math.NaN(),
		"inf":      math.Inf(1),
	}

	other := taskBillingOther(task)
	snapshot := other.Snapshot()

	assert.Equal(t, 2.0, snapshot["seconds"])
	assert.Equal(t, 1.0, snapshot["identity"])
	assert.NotContains(t, snapshot, "zero")
	assert.NotContains(t, snapshot, "negative")
	assert.NotContains(t, snapshot, "nan")
	assert.NotContains(t, snapshot, "inf")
	assert.NotContains(t, snapshot, "image_count", "video duration ratios do not imply an image count")
}

func TestTaskBillingContextPriceDataFiltersMultiplier(t *testing.T) {
	priceData := taskBillingContextPriceData(&model.TaskBillingContext{
		OtherRatios: map[string]float64{
			"seconds":  2,
			"size":     3,
			"identity": 1,
			"zero":     0,
			"negative": -1,
			"nan":      math.NaN(),
			"inf":      math.Inf(1),
		},
	})

	require.NotNil(t, priceData)
	assert.Equal(t, 6.0, priceData.OtherRatioMultiplier())
	assert.Equal(t, map[string]float64{
		"seconds":  2,
		"size":     3,
		"identity": 1,
	}, priceData.OtherRatios())
}

func TestPreConsumeTaskBillingWalletIsExactlyOnceAcrossRetryAndRefund(t *testing.T) {
	truncate(t)

	const userID, tokenID, channelID = 100, 100, 100
	const initialUserQuota, initialTokenQuota, requestedQuota = 10_000, 8_000, 1_200
	const tokenKey = "sk-durable-wallet"
	seedUser(t, userID, initialUserQuota)
	seedToken(t, tokenID, userID, tokenKey, initialTokenQuota)
	seedChannel(t, channelID)
	task := makeTask(userID, channelID, 0, tokenID, "", 0)
	persistPendingTaskBilling(t, task, common.GetPointer(2_000))
	ctx, info := newDurableTaskBillingContext(t, task, tokenKey, "wallet_only", false)

	require.Nil(t, PreConsumeTaskBilling(ctx, task, requestedQuota, info))
	assert.EqualValues(t, initialUserQuota-requestedQuota, getUserQuota(t, userID))
	assert.Equal(t, initialTokenQuota-requestedQuota, getTokenRemainQuota(t, tokenID))

	info.Billing = nil
	require.Nil(t, PreConsumeTaskBilling(ctx, task, requestedQuota, info))
	assert.EqualValues(t, initialUserQuota-requestedQuota, getUserQuota(t, userID))
	assert.Equal(t, initialTokenQuota-requestedQuota, getTokenRemainQuota(t, tokenID))

	require.NotNil(t, info.Billing)
	info.Billing.Refund(ctx)
	info.Billing.Refund(ctx)
	assert.EqualValues(t, initialUserQuota, getUserQuota(t, userID))
	assert.Equal(t, initialTokenQuota, getTokenRemainQuota(t, tokenID))

	var persisted model.Task
	require.NoError(t, model.DB.First(&persisted, task.ID).Error)
	assert.Equal(t, model.TaskBillingStateRefunded, persisted.PrivateData.BillingState)
	assert.Zero(t, persisted.Quota)
}

func TestPreConsumeTaskBillingSubscriptionIsExactlyOnce(t *testing.T) {
	truncate(t)

	const userID, tokenID, channelID, planID, subscriptionID = 101, 101, 101, 101, 101
	const initialSubscriptionUsed, initialTokenQuota, requestedQuota = 2_000, 8_000, 1_200
	const tokenKey = "sk-durable-subscription"
	seedUser(t, userID, 0)
	seedToken(t, tokenID, userID, tokenKey, initialTokenQuota)
	seedChannel(t, channelID)
	seedDurableSubscription(t, planID, subscriptionID, userID, 20_000, initialSubscriptionUsed)
	task := makeTask(userID, channelID, 0, tokenID, "", 0)
	persistPendingTaskBilling(t, task, common.GetPointer(2_000))
	ctx, info := newDurableTaskBillingContext(t, task, tokenKey, "subscription_only", false)

	require.Nil(t, PreConsumeTaskBilling(ctx, task, requestedQuota, info))
	assert.Equal(t, int64(initialSubscriptionUsed+requestedQuota), getSubscriptionUsed(t, subscriptionID))
	assert.Equal(t, initialTokenQuota-requestedQuota, getTokenRemainQuota(t, tokenID))
	assert.Equal(t, BillingSourceSubscription, info.BillingSource)
	assert.Equal(t, subscriptionID, info.SubscriptionId)

	info.Billing = nil
	require.Nil(t, PreConsumeTaskBilling(ctx, task, requestedQuota, info))
	assert.Equal(t, int64(initialSubscriptionUsed+requestedQuota), getSubscriptionUsed(t, subscriptionID))
	assert.Equal(t, initialTokenQuota-requestedQuota, getTokenRemainQuota(t, tokenID))
}

func TestPreConsumeTaskBillingSubscriptionReplaySurvivesDeletedPlan(t *testing.T) {
	truncate(t)

	const userID, tokenID, channelID, planID, subscriptionID = 110, 110, 110, 110, 110
	const initialSubscriptionUsed, initialTokenQuota, requestedQuota = 2_000, 8_000, 1_200
	const tokenKey = "sk-durable-subscription-replay"
	seedUser(t, userID, 0)
	seedToken(t, tokenID, userID, tokenKey, initialTokenQuota)
	seedChannel(t, channelID)
	seedDurableSubscription(t, planID, subscriptionID, userID, 20_000, initialSubscriptionUsed)
	task := makeTask(userID, channelID, 0, tokenID, "", 0)
	persistPendingTaskBilling(t, task, common.GetPointer(2_000))
	ctx, info := newDurableTaskBillingContext(t, task, tokenKey, "subscription_only", false)

	require.Nil(t, PreConsumeTaskBilling(ctx, task, requestedQuota, info))
	require.NoError(t, model.DB.Delete(&model.SubscriptionPlan{}, planID).Error)

	info.Billing = nil
	require.Nil(t, PreConsumeTaskBilling(ctx, task, requestedQuota, info))
	assert.Equal(t, int64(initialSubscriptionUsed+requestedQuota), getSubscriptionUsed(t, subscriptionID))
	assert.Equal(t, initialTokenQuota-requestedQuota, getTokenRemainQuota(t, tokenID))
	assert.Equal(t, BillingSourceSubscription, info.BillingSource)
	assert.Equal(t, subscriptionID, info.SubscriptionId)
}

func TestPreConsumeTaskBillingSubscriptionDoesNotExceedZeroAuthorization(t *testing.T) {
	truncate(t)

	const userID, tokenID, channelID, planID, subscriptionID = 111, 111, 111, 111, 111
	const initialSubscriptionUsed, initialTokenQuota = 2_000, 8_000
	const tokenKey = "sk-zero-authorization"
	seedUser(t, userID, 0)
	seedToken(t, tokenID, userID, tokenKey, initialTokenQuota)
	seedChannel(t, channelID)
	seedDurableSubscription(t, planID, subscriptionID, userID, 20_000, initialSubscriptionUsed)
	task := makeTask(userID, channelID, 0, tokenID, "", 0)
	persistPendingTaskBilling(t, task, common.GetPointer(0))
	ctx, info := newDurableTaskBillingContext(t, task, tokenKey, "subscription_only", false)

	apiErr := PreConsumeTaskBilling(ctx, task, 0, info)
	require.NotNil(t, apiErr)
	assert.Equal(t, int64(initialSubscriptionUsed), getSubscriptionUsed(t, subscriptionID))
	assert.Equal(t, initialTokenQuota, getTokenRemainQuota(t, tokenID))

	var persisted model.Task
	require.NoError(t, model.DB.First(&persisted, task.ID).Error)
	assert.Equal(t, model.TaskBillingStatePending, persisted.PrivateData.BillingState)
	assert.Zero(t, persisted.Quota)
}

func TestDurableWalletRefundAfterSubmissionFailureRestoresFundingAndToken(t *testing.T) {
	truncate(t)

	const userID, tokenID, channelID = 112, 112, 112
	const initialUserQuota, initialTokenQuota, requestedQuota = 10_000, 8_000, 1_200
	const tokenKey = "sk-wallet-failure-refund"
	seedUser(t, userID, initialUserQuota)
	seedToken(t, tokenID, userID, tokenKey, initialTokenQuota)
	seedChannel(t, channelID)
	task := makeTask(userID, channelID, 0, tokenID, "", 0)
	persistPendingTaskBilling(t, task, common.GetPointer(2_000))
	ctx, info := newDurableTaskBillingContext(t, task, tokenKey, "wallet_only", false)
	require.Nil(t, PreConsumeTaskBilling(ctx, task, requestedQuota, info))

	info.Billing.Refund(ctx)
	failedTask, failed, err := model.FailTaskBeforeSubmission(ctx, task.ID, "task submission failed")
	require.NoError(t, err)
	require.True(t, failed)
	require.NotNil(t, failedTask)

	assert.EqualValues(t, initialUserQuota, getUserQuota(t, userID))
	assert.Equal(t, initialTokenQuota, getTokenRemainQuota(t, tokenID))
	assert.EqualValues(t, model.TaskStatusFailure, failedTask.Status)
	assert.Equal(t, model.TaskBillingStateRefunded, failedTask.PrivateData.BillingState)
	assert.Zero(t, failedTask.Quota)
	deliverTaskBillingAuditEvents(t)
	assert.Equal(t, int64(1), countLogs(t))
}

func TestDurableSubscriptionRefundAfterSubmissionFailureRestoresFundingAndToken(t *testing.T) {
	truncate(t)

	const userID, tokenID, channelID, planID, subscriptionID = 113, 113, 113, 113, 113
	const initialSubscriptionUsed, initialTokenQuota, requestedQuota = 2_000, 8_000, 1_200
	const tokenKey = "sk-subscription-failure-refund"
	seedUser(t, userID, 0)
	seedToken(t, tokenID, userID, tokenKey, initialTokenQuota)
	seedChannel(t, channelID)
	seedDurableSubscription(t, planID, subscriptionID, userID, 20_000, initialSubscriptionUsed)
	task := makeTask(userID, channelID, 0, tokenID, "", 0)
	persistPendingTaskBilling(t, task, common.GetPointer(2_000))
	ctx, info := newDurableTaskBillingContext(t, task, tokenKey, "subscription_only", false)
	require.Nil(t, PreConsumeTaskBilling(ctx, task, requestedQuota, info))

	info.Billing.Refund(ctx)
	failedTask, failed, err := model.FailTaskBeforeSubmission(ctx, task.ID, "task submission failed")
	require.NoError(t, err)
	require.True(t, failed)
	require.NotNil(t, failedTask)

	assert.Equal(t, int64(initialSubscriptionUsed), getSubscriptionUsed(t, subscriptionID))
	assert.Equal(t, initialTokenQuota, getTokenRemainQuota(t, tokenID))
	assert.EqualValues(t, model.TaskStatusFailure, failedTask.Status)
	assert.Equal(t, model.TaskBillingStateRefunded, failedTask.PrivateData.BillingState)
	assert.Zero(t, failedTask.Quota)
	deliverTaskBillingAuditEvents(t)
	assert.Equal(t, int64(1), countLogs(t))
}

func TestDurableSettlementSurvivesStalePollerWriteExactlyOnce(t *testing.T) {
	truncate(t)

	const userID, tokenID, channelID = 114, 114, 114
	const initialUserQuota, initialTokenQuota, reservedQuota, settledQuota = 10_000, 8_000, 100, 150
	const tokenKey = "sk-stale-poller-settlement"
	seedUser(t, userID, initialUserQuota)
	seedToken(t, tokenID, userID, tokenKey, initialTokenQuota)
	seedChannel(t, channelID)
	task := makeTask(userID, channelID, 0, tokenID, "", 0)
	persistPendingTaskBilling(t, task, common.GetPointer(settledQuota))
	ctx, info := newDurableTaskBillingContext(t, task, tokenKey, "wallet_only", false)
	require.Nil(t, PreConsumeTaskBilling(ctx, task, reservedQuota, info))
	task.Status = model.TaskStatusSubmitted
	task.Progress = "10%"
	task.PrivateData.BillingState = model.TaskBillingStateAccepted
	task.PrivateData.TargetQuota = common.GetPointer(settledQuota)
	require.NoError(t, task.Update())
	stalePollerTask := *task
	staleSnapshot := stalePollerTask.Snapshot()

	RecalculateTaskQuota(context.Background(), task, settledQuota, "controller settlement")
	stalePollerTask.Status = model.TaskStatusSuccess
	stalePollerTask.Progress = "100%"
	won, err := stalePollerTask.UpdateWithStatusPreservingBilling(staleSnapshot)
	require.NoError(t, err)
	require.True(t, won)
	RecalculateTaskQuota(context.Background(), &stalePollerTask, settledQuota, "poller settlement replay")

	assert.EqualValues(t, initialUserQuota-settledQuota, getUserQuota(t, userID))
	assert.Equal(t, initialTokenQuota-settledQuota, getTokenRemainQuota(t, tokenID))
	var persisted model.Task
	require.NoError(t, model.DB.First(&persisted, task.ID).Error)
	assert.EqualValues(t, model.TaskStatusSuccess, persisted.Status)
	assert.Equal(t, settledQuota, persisted.Quota)
	assert.Equal(t, settledQuota, persisted.PrivateData.TokenQuota)
	assert.Nil(t, persisted.PrivateData.TargetQuota)
}

func TestPreConsumeTaskBillingPlaygroundSkipsTokenQuota(t *testing.T) {
	truncate(t)

	const userID, tokenID, channelID = 102, 102, 102
	const initialUserQuota, initialTokenQuota, requestedQuota = 10_000, 8_000, 1_200
	const tokenKey = "sk-durable-playground"
	seedUser(t, userID, initialUserQuota)
	seedToken(t, tokenID, userID, tokenKey, initialTokenQuota)
	seedChannel(t, channelID)
	task := makeTask(userID, channelID, 0, tokenID, "", 0)
	persistPendingTaskBilling(t, task, common.GetPointer(2_000))
	ctx, info := newDurableTaskBillingContext(t, task, tokenKey, "wallet_only", true)

	require.Nil(t, PreConsumeTaskBilling(ctx, task, requestedQuota, info))
	assert.EqualValues(t, initialUserQuota-requestedQuota, getUserQuota(t, userID))
	assert.Equal(t, initialTokenQuota, getTokenRemainQuota(t, tokenID))
}

func TestPreConsumeTaskBillingRollsBackFundingWhenTaskStateWriteFails(t *testing.T) {
	truncate(t)

	const userID, tokenID, channelID = 103, 103, 103
	const initialUserQuota, initialTokenQuota, requestedQuota = 10_000, 8_000, 1_200
	const tokenKey = "sk-durable-rollback"
	seedUser(t, userID, initialUserQuota)
	seedToken(t, tokenID, userID, tokenKey, initialTokenQuota)
	seedChannel(t, channelID)
	task := makeTask(userID, channelID, 0, tokenID, "", 0)
	persistPendingTaskBilling(t, task, common.GetPointer(2_000))
	ctx, info := newDurableTaskBillingContext(t, task, tokenKey, "wallet_only", false)

	callbackName := "test:fail_durable_task_billing_update"
	require.NoError(t, model.DB.Callback().Update().Before("gorm:update").Register(callbackName, func(tx *gorm.DB) {
		updatedTask, ok := tx.Statement.Dest.(*model.Task)
		if ok && updatedTask.PrivateData.BillingState == model.TaskBillingStateReserved {
			tx.AddError(errors.New("forced durable task state failure"))
		}
	}))
	t.Cleanup(func() { _ = model.DB.Callback().Update().Remove(callbackName) })

	apiErr := PreConsumeTaskBilling(ctx, task, requestedQuota, info)
	require.NotNil(t, apiErr)
	assert.EqualValues(t, initialUserQuota, getUserQuota(t, userID))
	assert.Equal(t, initialTokenQuota, getTokenRemainQuota(t, tokenID))

	var persisted model.Task
	require.NoError(t, model.DB.First(&persisted, task.ID).Error)
	assert.Equal(t, model.TaskBillingStatePending, persisted.PrivateData.BillingState)
	assert.Zero(t, persisted.Quota)
}

func TestTaskBillingRejectsStaleUnlimitedSnapshotForFiniteToken(t *testing.T) {
	truncate(t)

	const userID, tokenID, channelID = 126, 126, 126
	const initialUserQuota, initialTokenQuota, requestedQuota = 1_000, 50, 100
	const tokenKey = "sk-stale-unlimited-snapshot"
	seedUser(t, userID, initialUserQuota)
	seedToken(t, tokenID, userID, tokenKey, initialTokenQuota)
	seedChannel(t, channelID)
	task := makeTask(userID, channelID, 0, tokenID, "", 0)
	persistPendingTaskBilling(t, task, common.GetPointer(requestedQuota))
	ctx, info := newDurableTaskBillingContext(t, task, tokenKey, "wallet_only", false)
	info.TokenUnlimited = true

	apiErr := PreConsumeTaskBilling(ctx, task, requestedQuota, info)
	require.NotNil(t, apiErr)
	assert.EqualValues(t, initialUserQuota, getUserQuota(t, userID))
	assert.Equal(t, initialTokenQuota, getTokenRemainQuota(t, tokenID))
	var persisted model.Task
	require.NoError(t, model.DB.First(&persisted, task.ID).Error)
	assert.Equal(t, model.TaskBillingStatePending, persisted.PrivateData.BillingState)
	assert.Zero(t, persisted.Quota)
}

func TestRecalculateTaskQuotaHonorsFrozenAuthorizationCeilingExactlyOnce(t *testing.T) {
	truncate(t)

	const userID, tokenID, channelID = 104, 104, 104
	const initialUserQuota, initialTokenQuota, reservedQuota, maxQuota = 10_000, 8_000, 100, 150
	const tokenKey = "sk-durable-cap"
	seedUser(t, userID, initialUserQuota)
	seedToken(t, tokenID, userID, tokenKey, initialTokenQuota)
	seedChannel(t, channelID)
	task := makeTask(userID, channelID, 0, tokenID, "", 0)
	persistPendingTaskBilling(t, task, common.GetPointer(maxQuota))
	ctx, info := newDurableTaskBillingContext(t, task, tokenKey, "wallet_only", false)
	require.Nil(t, PreConsumeTaskBilling(ctx, task, reservedQuota, info))

	RecalculateTaskQuota(context.Background(), task, 500, "completion overrun")
	RecalculateTaskQuota(context.Background(), task, 500, "completion replay")

	assert.EqualValues(t, initialUserQuota-maxQuota, getUserQuota(t, userID))
	assert.Equal(t, initialTokenQuota-maxQuota, getTokenRemainQuota(t, tokenID))
	var persisted model.Task
	require.NoError(t, model.DB.First(&persisted, task.ID).Error)
	assert.Equal(t, maxQuota, persisted.Quota)
}

func TestAdjustTaskBillingRejectsInsufficientWalletWithoutPartialTokenCharge(t *testing.T) {
	truncate(t)

	const userID, tokenID, channelID = 118, 118, 118
	const initialUserQuota, initialTokenQuota, reservedQuota, targetQuota = 120, 1_000, 100, 150
	const tokenKey = "sk-wallet-settlement-limit"
	seedUser(t, userID, initialUserQuota)
	seedToken(t, tokenID, userID, tokenKey, initialTokenQuota)
	seedChannel(t, channelID)
	task := makeTask(userID, channelID, 0, tokenID, "", 0)
	persistPendingTaskBilling(t, task, common.GetPointer(targetQuota))
	ctx, info := newDurableTaskBillingContext(t, task, tokenKey, "wallet_only", false)
	require.Nil(t, PreConsumeTaskBilling(ctx, task, reservedQuota, info))

	_, err := model.AdjustTaskBilling(context.Background(), task.ID, targetQuota)
	require.ErrorIs(t, err, model.ErrTaskBillingInsufficientWallet)
	assert.EqualValues(t, initialUserQuota-reservedQuota, getUserQuota(t, userID))
	assert.Equal(t, initialTokenQuota-reservedQuota, getTokenRemainQuota(t, tokenID))

	var persisted model.Task
	require.NoError(t, model.DB.First(&persisted, task.ID).Error)
	assert.Equal(t, reservedQuota, persisted.Quota)
}

func TestAdjustTaskBillingRejectsInsufficientSubscriptionWithoutPartialTokenCharge(t *testing.T) {
	truncate(t)

	const userID, tokenID, channelID, planID, subscriptionID = 119, 119, 119, 119, 119
	const subscriptionTotal, initialTokenQuota, reservedQuota, targetQuota = 120, 1_000, 100, 150
	const tokenKey = "sk-subscription-settlement-limit"
	seedUser(t, userID, 10_000)
	seedToken(t, tokenID, userID, tokenKey, initialTokenQuota)
	seedChannel(t, channelID)
	seedDurableSubscription(t, planID, subscriptionID, userID, subscriptionTotal, 0)
	task := makeTask(userID, channelID, 0, tokenID, "", 0)
	persistPendingTaskBilling(t, task, common.GetPointer(targetQuota))
	ctx, info := newDurableTaskBillingContext(t, task, tokenKey, "subscription_only", false)
	require.Nil(t, PreConsumeTaskBilling(ctx, task, reservedQuota, info))

	_, err := model.AdjustTaskBilling(context.Background(), task.ID, targetQuota)
	require.ErrorIs(t, err, model.ErrTaskBillingInsufficientSubscription)
	assert.Equal(t, int64(reservedQuota), getSubscriptionUsed(t, subscriptionID))
	assert.Equal(t, initialTokenQuota-reservedQuota, getTokenRemainQuota(t, tokenID))

	var persisted model.Task
	require.NoError(t, model.DB.First(&persisted, task.ID).Error)
	assert.Equal(t, reservedQuota, persisted.Quota)
}

func TestAdjustTaskBillingBeforeDispatchRequiresAvailableTokenQuota(t *testing.T) {
	truncate(t)
	const userID, tokenID, channelID = 128, 128, 128
	const initialUserQuota, initialTokenQuota, reservedQuota, targetQuota = 1_000, 120, 100, 150
	const tokenKey = "sk-before-dispatch-token-limit"
	seedUser(t, userID, initialUserQuota)
	seedToken(t, tokenID, userID, tokenKey, initialTokenQuota)
	seedChannel(t, channelID)
	task := makeTask(userID, channelID, 0, tokenID, "", 0)
	persistPendingTaskBilling(t, task, common.GetPointer(targetQuota))
	ctx, info := newDurableTaskBillingContext(t, task, tokenKey, "wallet_only", false)
	require.Nil(t, PreConsumeTaskBilling(ctx, task, reservedQuota, info))

	_, err := model.AdjustTaskBilling(ctx, task.ID, targetQuota)
	require.ErrorIs(t, err, model.ErrTaskBillingInsufficientToken)
	assert.EqualValues(t, initialUserQuota-reservedQuota, getUserQuota(t, userID))
	assert.Equal(t, initialTokenQuota-reservedQuota, getTokenRemainQuota(t, tokenID))
	var persisted model.Task
	require.NoError(t, model.DB.First(&persisted, task.ID).Error)
	assert.Equal(t, reservedQuota, persisted.Quota)
}

func TestAdjustTaskBillingSettlesAcceptedUsageBeyondCurrentTokenLimit(t *testing.T) {
	for _, test := range []struct {
		name              string
		initialTokenQuota int
		lowerLimit        bool
		wantRemain        int
	}{
		{name: "finite token exhausted by actual usage", initialTokenQuota: 120, wantRemain: -30},
		{name: "owner lowers limit after acceptance", initialTokenQuota: 1_000, lowerLimit: true, wantRemain: -50},
	} {
		t.Run(test.name, func(t *testing.T) {
			truncate(t)
			const userID, tokenID, channelID = 120, 120, 120
			const initialUserQuota, reservedQuota, targetQuota = 1_000, 100, 150
			const tokenKey = "sk-finite-token-settlement-limit"
			seedUser(t, userID, initialUserQuota)
			seedToken(t, tokenID, userID, tokenKey, test.initialTokenQuota)
			seedChannel(t, channelID)
			task := makeTask(userID, channelID, 0, tokenID, "", 0)
			persistPendingTaskBilling(t, task, common.GetPointer(targetQuota))
			ctx, info := newDurableTaskBillingContext(t, task, tokenKey, "wallet_only", false)
			require.Nil(t, PreConsumeTaskBilling(ctx, task, reservedQuota, info))
			_, claimed, err := model.ClaimTaskSubmission(ctx, task.ID, nil)
			require.NoError(t, err)
			require.True(t, claimed)
			_, accepted, err := model.PersistTaskSubmissionAcceptance(ctx, task.ID, model.TaskSubmissionAcceptance{
				UpstreamTaskID: "accepted-token-limit", Status: model.TaskStatusSubmitted, TargetQuota: targetQuota,
			})
			require.NoError(t, err)
			require.True(t, accepted)
			if test.lowerLimit {
				token, err := model.GetTokenByIds(tokenID, userID)
				require.NoError(t, err)
				token.RemainQuota = 0
				require.NoError(t, token.Update())
			}

			mutation, err := model.AdjustTaskBilling(ctx, task.ID, targetQuota)
			require.NoError(t, err)
			require.True(t, mutation.Applied)
			replay, err := model.AdjustTaskBilling(ctx, task.ID, targetQuota)
			require.NoError(t, err)
			assert.False(t, replay.Applied)
			assert.EqualValues(t, initialUserQuota-targetQuota, getUserQuota(t, userID))
			assert.Equal(t, test.wantRemain, getTokenRemainQuota(t, tokenID))
			assert.Equal(t, targetQuota, getTokenUsedQuota(t, tokenID))
			assert.Equal(t, targetQuota, mutation.Task.Quota)
			assert.Equal(t, targetQuota, mutation.Task.PrivateData.TokenQuota)
			assert.Nil(t, mutation.Task.PrivateData.TargetQuota)
			deliverTaskBillingAuditEvents(t)
			var log model.Log
			require.NoError(t, model.LOG_DB.Where("token_id = ? AND type = ?", tokenID, model.LogTypeConsume).First(&log).Error)
			assert.Equal(t, targetQuota-reservedQuota, log.Quota)
			assert.Equal(t, int64(1), countLogs(t))
		})
	}
}

func TestDurableTaskBillingSurvivesDeletedToken(t *testing.T) {
	for _, hardDelete := range []bool{false, true} {
		for _, test := range []struct {
			name        string
			targetQuota int
			refund      bool
		}{
			{name: "supplement", targetQuota: 150},
			{name: "partial refund", targetQuota: 50},
			{name: "failed task refund", refund: true},
		} {
			t.Run(fmt.Sprintf("%s/hard_delete=%t", test.name, hardDelete), func(t *testing.T) {
				truncate(t)
				const userID, tokenID, channelID = 127, 127, 127
				const initialQuota, reservedQuota = 1_000, 100
				const tokenKey = "sk-deleted-durable-billing"
				seedUser(t, userID, initialQuota)
				seedToken(t, tokenID, userID, tokenKey, initialQuota)
				seedChannel(t, channelID)
				task := makeTask(userID, channelID, 0, tokenID, "", 0)
				persistPendingTaskBilling(t, task, common.GetPointer(150))
				ctx, info := newDurableTaskBillingContext(t, task, tokenKey, "wallet_only", false)
				require.Nil(t, PreConsumeTaskBilling(ctx, task, reservedQuota, info))
				_, claimed, err := model.ClaimTaskSubmission(ctx, task.ID, nil)
				require.NoError(t, err)
				require.True(t, claimed)
				status := model.TaskStatus(model.TaskStatusSubmitted)
				if test.refund {
					status = model.TaskStatusFailure
				}
				_, accepted, err := model.PersistTaskSubmissionAcceptance(ctx, task.ID, model.TaskSubmissionAcceptance{
					UpstreamTaskID: "accepted-deleted-token", Status: status, TargetQuota: test.targetQuota,
				})
				require.NoError(t, err)
				require.True(t, accepted)
				deleteDB := model.DB
				if hardDelete {
					deleteDB = deleteDB.Unscoped()
				}
				require.NoError(t, deleteDB.Delete(&model.Token{}, tokenID).Error)

				for attempt := 0; attempt < 2; attempt++ {
					if test.refund {
						_, err = model.RefundTaskBilling(ctx, task.ID)
					} else {
						_, err = model.AdjustTaskBilling(ctx, task.ID, test.targetQuota)
					}
					require.NoError(t, err)
				}
				assert.EqualValues(t, initialQuota-test.targetQuota, getUserQuota(t, userID))
				var persisted model.Task
				require.NoError(t, model.DB.First(&persisted, task.ID).Error)
				assert.Equal(t, test.targetQuota, persisted.Quota)
				assert.Equal(t, test.targetQuota, persisted.PrivateData.TokenQuota)
				assert.Nil(t, persisted.PrivateData.TargetQuota)
				deliverTaskBillingAuditEvents(t)
				assert.Equal(t, int64(1), countLogs(t))
			})
		}
	}
}

func TestTaskBillingUsesLockedUnlimitedTokenDespiteStaleFiniteSnapshot(t *testing.T) {
	truncate(t)

	const userID, tokenID, channelID = 121, 121, 121
	const initialUserQuota, reservedQuota, targetQuota = 1_000, 100, 150
	const tokenKey = "sk-unlimited-token-settlement"
	seedUser(t, userID, initialUserQuota)
	seedToken(t, tokenID, userID, tokenKey, 0)
	require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", tokenID).Update("unlimited_quota", true).Error)
	seedChannel(t, channelID)
	task := makeTask(userID, channelID, 0, tokenID, "", 0)
	persistPendingTaskBilling(t, task, common.GetPointer(targetQuota))
	ctx, info := newDurableTaskBillingContext(t, task, tokenKey, "wallet_only", false)
	info.TokenUnlimited = false
	require.Nil(t, PreConsumeTaskBilling(ctx, task, reservedQuota, info))

	mutation, err := model.AdjustTaskBilling(context.Background(), task.ID, targetQuota)
	require.NoError(t, err)
	require.NotNil(t, mutation)
	assert.Equal(t, targetQuota, mutation.CurrentQuota)
	assert.EqualValues(t, initialUserQuota-targetQuota, getUserQuota(t, userID))
	assert.Equal(t, -targetQuota, getTokenRemainQuota(t, tokenID))
}

func TestDurableTaskBillingAuditRecoversAfterLogWriteFailureExactlyOnce(t *testing.T) {
	testCases := []struct {
		name              string
		reservedQuota     int
		targetQuota       int
		refund            bool
		expectedLogType   int
		expectedLogQuota  int
		expectedTaskQuota int
	}{
		{name: "refund", reservedQuota: 100, refund: true, expectedLogType: model.LogTypeRefund, expectedLogQuota: 100},
		{name: "positive settlement", reservedQuota: 100, targetQuota: 150, expectedLogType: model.LogTypeConsume, expectedLogQuota: 50, expectedTaskQuota: 150},
		{name: "negative settlement", reservedQuota: 150, targetQuota: 100, expectedLogType: model.LogTypeRefund, expectedLogQuota: 50, expectedTaskQuota: 100},
	}

	for index, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			truncate(t)
			useSeparateTaskBillingLogDB(t)

			userID := 130 + index
			tokenID := 130 + index
			channelID := 130 + index
			const initialQuota = 1_000
			tokenKey := fmt.Sprintf("sk-task-billing-audit-%d", index)
			seedUser(t, userID, initialQuota)
			seedToken(t, tokenID, userID, tokenKey, initialQuota)
			seedChannel(t, channelID)
			task := makeTask(userID, channelID, 0, tokenID, "", 0)
			task.PrivateData.AccountingState = model.TaskAccountingStatePending
			persistPendingTaskBilling(t, task, common.GetPointer(200))
			ctx, info := newDurableTaskBillingContext(t, task, tokenKey, "wallet_only", false)
			require.Nil(t, PreConsumeTaskBilling(ctx, task, testCase.reservedQuota, info))

			if testCase.refund {
				require.NoError(t, refundDurableTaskQuota(context.Background(), task, "submission rejected"))
			} else {
				RecalculateTaskQuota(context.Background(), task, testCase.targetQuota, "polling settlement")
			}

			assert.Zero(t, countLogs(t), "billing commit must not depend on a synchronous log write")
			var event model.KKAIOutboxEvent
			require.NoError(t, model.DB.Where("topic = ?", model.KKAIOutboxTopicTaskBillingAudit).Order("id DESC").First(&event).Error)

			userQuotaAfterCommit := getUserQuota(t, userID)
			tokenQuotaAfterCommit := getTokenRemainQuota(t, tokenID)
			var persisted model.Task
			require.NoError(t, model.DB.First(&persisted, task.ID).Error)
			assert.Equal(t, testCase.expectedTaskQuota, persisted.Quota)

			failFirstLogWrite := true
			callbackName := fmt.Sprintf("test:fail_task_billing_audit_log_%d", index)
			require.NoError(t, model.LOG_DB.Callback().Create().Before("gorm:create").Register(callbackName, func(tx *gorm.DB) {
				log, ok := tx.Statement.Dest.(*model.Log)
				if ok && failFirstLogWrite && log.Type == testCase.expectedLogType && log.Quota == testCase.expectedLogQuota {
					failFirstLogWrite = false
					tx.AddError(errors.New("forced task billing audit log failure"))
				}
			}))
			t.Cleanup(func() { _ = model.LOG_DB.Callback().Create().Remove(callbackName) })

			handler := TaskBillingAuditHandler{}
			require.Error(t, handler.Handle(context.Background(), event))
			assert.Zero(t, countLogs(t))
			assert.EqualValues(t, userQuotaAfterCommit, getUserQuota(t, userID))
			assert.Equal(t, tokenQuotaAfterCommit, getTokenRemainQuota(t, tokenID))

			require.NoError(t, handler.Handle(context.Background(), event))
			require.NoError(t, handler.Handle(context.Background(), event))
			assert.Equal(t, int64(1), countLogs(t))
			log := getLastLog(t)
			require.NotNil(t, log)
			assert.Equal(t, testCase.expectedLogType, log.Type)
			assert.Equal(t, testCase.expectedLogQuota, log.Quota)
			assert.NotEmpty(t, log.RequestId)
			assert.EqualValues(t, userQuotaAfterCommit, getUserQuota(t, userID))
			assert.Equal(t, tokenQuotaAfterCommit, getTokenRemainQuota(t, tokenID))
		})
	}
}

func TestTaskBillingAuditEnqueueFailureRollsBackSettlement(t *testing.T) {
	truncate(t)

	const userID, tokenID, channelID = 133, 133, 133
	const initialQuota, reservedQuota, targetQuota = 1_000, 100, 150
	const tokenKey = "sk-task-billing-audit-enqueue-failure"
	seedUser(t, userID, initialQuota)
	seedToken(t, tokenID, userID, tokenKey, initialQuota)
	seedChannel(t, channelID)
	task := makeTask(userID, channelID, 0, tokenID, "", 0)
	persistPendingTaskBilling(t, task, common.GetPointer(targetQuota))
	ctx, info := newDurableTaskBillingContext(t, task, tokenKey, "wallet_only", false)
	require.Nil(t, PreConsumeTaskBilling(ctx, task, reservedQuota, info))

	callbackName := "test:fail_task_billing_audit_enqueue"
	require.NoError(t, model.DB.Callback().Create().Before("gorm:create").Register(callbackName, func(tx *gorm.DB) {
		event, ok := tx.Statement.Dest.(*model.KKAIOutboxEvent)
		if ok && event.Topic == model.KKAIOutboxTopicTaskBillingAudit {
			tx.AddError(errors.New("forced task billing audit enqueue failure"))
		}
	}))
	t.Cleanup(func() { _ = model.DB.Callback().Create().Remove(callbackName) })

	mutation, err := model.AdjustTaskBillingWithAudit(context.Background(), task.ID, targetQuota, model.TaskBillingAuditRequest{
		Reason: "polling settlement",
	})
	require.ErrorContains(t, err, "forced task billing audit enqueue failure")
	assert.Nil(t, mutation)
	assert.EqualValues(t, initialQuota-reservedQuota, getUserQuota(t, userID))
	assert.Equal(t, initialQuota-reservedQuota, getTokenRemainQuota(t, tokenID))

	var persisted model.Task
	require.NoError(t, model.DB.First(&persisted, task.ID).Error)
	assert.Equal(t, reservedQuota, persisted.Quota)
	assert.Equal(t, model.TaskBillingStateReserved, persisted.PrivateData.BillingState)
	assert.Equal(t, int64(1), persisted.PrivateData.BillingRevision)

	var auditEvents int64
	require.NoError(t, model.DB.Model(&model.KKAIOutboxEvent{}).
		Where("topic = ?", model.KKAIOutboxTopicTaskBillingAudit).
		Count(&auditEvents).Error)
	assert.Zero(t, auditEvents)
}

func TestConcurrentTaskSettlementAllowsOnlyOneConsumerOfRemainingQuota(t *testing.T) {
	truncate(t)

	const userID, tokenID, channelID = 122, 122, 122
	const initialQuota, reservedQuota, targetQuota = 250, 100, 150
	const tokenKey = "sk-concurrent-settlement-limit"
	seedUser(t, userID, initialQuota)
	seedToken(t, tokenID, userID, tokenKey, initialQuota)
	seedChannel(t, channelID)

	tasks := make([]*model.Task, 2)
	for index := range tasks {
		task := makeTask(userID, channelID, 0, tokenID, "", 0)
		task.TaskID = fmt.Sprintf("task_concurrent_settlement_%d", index)
		persistPendingTaskBilling(t, task, common.GetPointer(targetQuota))
		ctx, info := newDurableTaskBillingContext(t, task, tokenKey, "wallet_only", false)
		require.Nil(t, PreConsumeTaskBilling(ctx, task, reservedQuota, info))
		tasks[index] = task
	}

	results := make(chan error, len(tasks))
	for _, task := range tasks {
		go func(taskID int64) {
			_, err := model.AdjustTaskBilling(context.Background(), taskID, targetQuota)
			results <- err
		}(task.ID)
	}

	successes := 0
	failures := 0
	for range tasks {
		err := <-results
		if err == nil {
			successes++
			continue
		}
		require.ErrorIs(t, err, model.ErrTaskBillingInsufficientWallet)
		failures++
	}
	assert.Equal(t, 1, successes)
	assert.Equal(t, 1, failures)
	assert.Zero(t, getUserQuota(t, userID))
	assert.Zero(t, getTokenRemainQuota(t, tokenID))

	var persisted []model.Task
	require.NoError(t, model.DB.Where("id IN ?", []int64{tasks[0].ID, tasks[1].ID}).Find(&persisted).Error)
	require.Len(t, persisted, 2)
	assert.Equal(t, initialQuota, persisted[0].Quota+persisted[1].Quota)
}

func TestTaskBillingMutationsEnqueueMonotonicCacheReconcileEvents(t *testing.T) {
	truncate(t)

	const userID, tokenID, channelID = 123, 123, 123
	const initialQuota, reservedQuota, settledQuota = 1_000, 100, 150
	const tokenKey = "sk-cache-reconcile-revisions"
	seedUser(t, userID, initialQuota)
	seedToken(t, tokenID, userID, tokenKey, initialQuota)
	seedChannel(t, channelID)
	task := makeTask(userID, channelID, 0, tokenID, "", 0)
	persistPendingTaskBilling(t, task, common.GetPointer(settledQuota))
	ctx, info := newDurableTaskBillingContext(t, task, tokenKey, "wallet_only", false)
	require.Nil(t, PreConsumeTaskBilling(ctx, task, reservedQuota, info))
	task.Status = model.TaskStatusSubmitted
	task.PrivateData.BillingState = model.TaskBillingStateAccepted
	task.PrivateData.TargetQuota = common.GetPointer(settledQuota)
	require.NoError(t, task.Update())

	_, err := model.AdjustTaskBilling(context.Background(), task.ID, settledQuota)
	require.NoError(t, err)
	_, err = model.RefundTaskBilling(context.Background(), task.ID)
	require.ErrorIs(t, err, model.ErrTaskBillingRefundNotAllowed)

	var persisted model.Task
	require.NoError(t, model.DB.First(&persisted, task.ID).Error)
	persisted.Status = model.TaskStatusFailure
	require.NoError(t, persisted.Update())
	_, err = model.RefundTaskBilling(context.Background(), task.ID)
	require.NoError(t, err)
	require.NoError(t, model.DB.First(&persisted, task.ID).Error)

	var events []model.KKAIOutboxEvent
	require.NoError(t, model.DB.Where("topic = ?", model.KKAIOutboxTopicTaskBillingCacheReconcile).Order("id ASC").Find(&events).Error)
	require.Len(t, events, 3)
	assert.Equal(t, int64(3), persisted.PrivateData.BillingRevision)
	for index, event := range events {
		assert.Contains(t, event.EventKey, fmt.Sprintf(":%d", index+1))
		var payload model.TaskBillingCacheReconcilePayload
		require.NoError(t, common.UnmarshalJsonStr(event.Payload, &payload))
		assert.Equal(t, task.ID, payload.TaskID)
	}
}

func TestOldCacheReconcileEventReadsCurrentDBStateAfterRefund(t *testing.T) {
	truncate(t)

	const userID, tokenID, channelID = 124, 124, 124
	const initialQuota, reservedQuota = 1_000, 100
	const tokenKey = "sk-cache-reconcile-crash"
	seedUser(t, userID, initialQuota)
	seedToken(t, tokenID, userID, tokenKey, initialQuota)
	seedChannel(t, channelID)
	task := makeTask(userID, channelID, 0, tokenID, "", 0)
	persistPendingTaskBilling(t, task, common.GetPointer(reservedQuota))
	ctx, info := newDurableTaskBillingContext(t, task, tokenKey, "wallet_only", false)
	require.Nil(t, PreConsumeTaskBilling(ctx, task, reservedQuota, info))
	require.NoError(t, refundDurableTaskQuota(context.Background(), task, "submission rejected"))

	var oldest model.KKAIOutboxEvent
	require.NoError(t, model.DB.Where("topic = ?", model.KKAIOutboxTopicTaskBillingCacheReconcile).Order("id ASC").First(&oldest).Error)
	observedCalls := 0
	handler := TaskBillingCacheReconcileHandler{
		reconcile: func(_ context.Context, taskID int64) error {
			observedCalls++
			assert.Equal(t, task.ID, taskID)
			assert.EqualValues(t, initialQuota, getUserQuota(t, userID))
			assert.Equal(t, initialQuota, getTokenRemainQuota(t, tokenID))
			return nil
		},
	}
	require.NoError(t, handler.Handle(context.Background(), oldest))
	require.NoError(t, handler.Handle(context.Background(), oldest))
	assert.Equal(t, 2, observedCalls)
}

func TestAcceptedSettlementRecoveryAccountsSuccessfulRequestExactlyOnce(t *testing.T) {
	truncate(t)

	const userID, tokenID, channelID = 125, 125, 125
	const initialQuota, reservedQuota, targetQuota = 1_000, 100, 150
	const tokenKey = "sk-accounting-recovery"
	seedUser(t, userID, initialQuota)
	seedToken(t, tokenID, userID, tokenKey, initialQuota)
	seedChannel(t, channelID)
	task := makeTask(userID, channelID, 0, tokenID, "", 0)
	task.PrivateData.AccountingState = model.TaskAccountingStatePending
	task.PrivateData.AccountingContext = &model.TaskAccountingContext{RequestPath: "/v1/videos"}
	persistPendingTaskBilling(t, task, common.GetPointer(targetQuota))
	ctx, info := newDurableTaskBillingContext(t, task, tokenKey, "wallet_only", false)
	require.Nil(t, PreConsumeTaskBilling(ctx, task, reservedQuota, info))
	_, claimed, err := model.ClaimTaskSubmission(context.Background(), task.ID, nil)
	require.NoError(t, err)
	require.True(t, claimed)
	_, accepted, err := model.PersistTaskSubmissionAcceptance(context.Background(), task.ID, model.TaskSubmissionAcceptance{
		UpstreamTaskID: "upstream-accounting-recovery",
		TaskData:       json.RawMessage(`{"id":"upstream-accounting-recovery"}`),
		Status:         model.TaskStatusSubmitted,
		Progress:       "10%",
		TargetQuota:    targetQuota,
	})
	require.NoError(t, err)
	require.True(t, accepted)

	failFirstSettlement := true
	callbackName := "test:fail_first_accounting_settlement"
	require.NoError(t, model.DB.Callback().Update().Before("gorm:update").Register(callbackName, func(tx *gorm.DB) {
		updatedTask, ok := tx.Statement.Dest.(*model.Task)
		if ok && failFirstSettlement && updatedTask.PrivateData.BillingState == model.TaskBillingStateAccepted && updatedTask.PrivateData.TargetQuota == nil {
			failFirstSettlement = false
			tx.AddError(errors.New("forced first settlement failure"))
		}
	}))
	t.Cleanup(func() { _ = model.DB.Callback().Update().Remove(callbackName) })

	require.Error(t, info.Billing.Settle(targetQuota))
	assert.Zero(t, countLogs(t))

	recoveryPayload, err := common.Marshal(TaskBillingRecoveryPayload{TaskID: task.ID})
	require.NoError(t, err)
	err = (TaskBillingRecoveryHandler{}).Handle(context.Background(), model.KKAIOutboxEvent{Payload: string(recoveryPayload)})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "accepted task")

	accountingPayload, err := common.Marshal(TaskAccountingPayload{TaskID: task.ID})
	require.NoError(t, err)
	accountingEvent := model.KKAIOutboxEvent{Payload: string(accountingPayload)}
	handler := TaskAccountingHandler{}
	require.NoError(t, handler.Handle(context.Background(), accountingEvent))
	require.NoError(t, handler.Handle(context.Background(), accountingEvent))

	var user model.User
	require.NoError(t, model.DB.Select("used_quota", "request_count").First(&user, userID).Error)
	assert.EqualValues(t, targetQuota, user.UsedQuota)
	assert.Equal(t, 1, user.RequestCount)
	var channel model.Channel
	require.NoError(t, model.DB.Select("used_quota").First(&channel, channelID).Error)
	assert.EqualValues(t, targetQuota, channel.UsedQuota)
	assert.Equal(t, int64(1), countLogs(t))
}

func TestRecalculateTaskQuotaByTokensUsesFrozenRatios(t *testing.T) {
	truncate(t)

	const userID, tokenID, channelID = 105, 105, 105
	const initialUserQuota, initialTokenQuota, reservedQuota = 10_000, 8_000, 100
	const tokenKey = "sk-frozen-ratios"
	seedUser(t, userID, initialUserQuota)
	seedToken(t, tokenID, userID, tokenKey, initialTokenQuota)
	seedChannel(t, channelID)
	task := makeTask(userID, channelID, 0, tokenID, "", 0)
	task.PrivateData.BillingContext.ModelRatio = 2
	task.PrivateData.BillingContext.GroupRatio = 3
	task.PrivateData.BillingContext.OtherRatios = map[string]float64{"duration": 2}
	persistPendingTaskBilling(t, task, common.GetPointer(1_000))
	ctx, info := newDurableTaskBillingContext(t, task, tokenKey, "wallet_only", false)
	require.Nil(t, PreConsumeTaskBilling(ctx, task, reservedQuota, info))

	RecalculateTaskQuotaByTokens(context.Background(), task, 10)

	const expectedQuota = 120
	assert.EqualValues(t, initialUserQuota-expectedQuota, getUserQuota(t, userID))
	assert.Equal(t, initialTokenQuota-expectedQuota, getTokenRemainQuota(t, tokenID))
	assert.Equal(t, expectedQuota, task.Quota)
}

func TestTaskBillingRecoveryRefundsReservedCrashExactlyOnce(t *testing.T) {
	truncate(t)

	const userID, tokenID, channelID = 106, 106, 106
	const initialUserQuota, initialTokenQuota, reservedQuota = 10_000, 8_000, 900
	const tokenKey = "sk-recovery-reserved"
	seedUser(t, userID, initialUserQuota)
	seedToken(t, tokenID, userID, tokenKey, initialTokenQuota)
	seedChannel(t, channelID)
	task := makeTask(userID, channelID, 0, tokenID, "", 0)
	persistPendingTaskBilling(t, task, common.GetPointer(1_000))
	ctx, info := newDurableTaskBillingContext(t, task, tokenKey, "wallet_only", false)
	require.Nil(t, PreConsumeTaskBilling(ctx, task, reservedQuota, info))

	payload, err := common.Marshal(TaskBillingRecoveryPayload{TaskID: task.ID})
	require.NoError(t, err)
	event := model.KKAIOutboxEvent{Payload: string(payload)}
	handler := TaskBillingRecoveryHandler{}
	require.NoError(t, handler.Handle(context.Background(), event))
	require.NoError(t, handler.Handle(context.Background(), event))

	assert.EqualValues(t, initialUserQuota, getUserQuota(t, userID))
	assert.Equal(t, initialTokenQuota, getTokenRemainQuota(t, tokenID))
	var persisted model.Task
	require.NoError(t, model.DB.First(&persisted, task.ID).Error)
	assert.EqualValues(t, model.TaskStatusFailure, persisted.Status)
	assert.Equal(t, model.TaskBillingStateRefunded, persisted.PrivateData.BillingState)
	assert.Zero(t, persisted.Quota)
	deliverTaskBillingAuditEvents(t)
	assert.Equal(t, int64(1), countLogs(t))
}

func TestTaskBillingRecoveryCompletesPendingTaskWithoutRefund(t *testing.T) {
	truncate(t)

	const userID, tokenID, channelID = 115, 115, 115
	const initialUserQuota, initialTokenQuota = 10_000, 8_000
	seedUser(t, userID, initialUserQuota)
	seedToken(t, tokenID, userID, "sk-pending-recovery", initialTokenQuota)
	seedChannel(t, channelID)
	task := makeTask(userID, channelID, 0, tokenID, "", 0)
	persistPendingTaskBilling(t, task, common.GetPointer(1_000))

	payload, err := common.Marshal(TaskBillingRecoveryPayload{TaskID: task.ID})
	require.NoError(t, err)
	require.NoError(t, (TaskBillingRecoveryHandler{}).Handle(context.Background(), model.KKAIOutboxEvent{Payload: string(payload)}))

	assert.EqualValues(t, initialUserQuota, getUserQuota(t, userID))
	assert.Equal(t, initialTokenQuota, getTokenRemainQuota(t, tokenID))
	var persisted model.Task
	require.NoError(t, model.DB.First(&persisted, task.ID).Error)
	assert.EqualValues(t, model.TaskStatusFailure, persisted.Status)
	assert.Equal(t, model.TaskBillingStateCompleted, persisted.PrivateData.BillingState)
	assert.Zero(t, persisted.Quota)
	assert.Zero(t, countLogs(t))
}

func TestTaskBillingRecoveryDoesNotRefundDispatchingCrash(t *testing.T) {
	truncate(t)

	const userID, tokenID, channelID = 107, 107, 107
	const initialUserQuota, initialTokenQuota, reservedQuota = 10_000, 8_000, 900
	const tokenKey = "sk-recovery-dispatching"
	seedUser(t, userID, initialUserQuota)
	seedToken(t, tokenID, userID, tokenKey, initialTokenQuota)
	seedChannel(t, channelID)
	task := makeTask(userID, channelID, 0, tokenID, "", 0)
	task.PrivateData.AccountingState = model.TaskAccountingStatePending
	task.PrivateData.AccountingContext = &model.TaskAccountingContext{RequestPath: "/v1/videos"}
	persistPendingTaskBilling(t, task, common.GetPointer(1_000))
	ctx, info := newDurableTaskBillingContext(t, task, tokenKey, "wallet_only", false)
	require.Nil(t, PreConsumeTaskBilling(ctx, task, reservedQuota, info))
	claimedTask, claimed, err := model.ClaimTaskSubmission(context.Background(), task.ID, nil)
	require.NoError(t, err)
	require.True(t, claimed)
	require.NotNil(t, claimedTask)

	payload, err := common.Marshal(TaskBillingRecoveryPayload{TaskID: task.ID})
	require.NoError(t, err)
	require.NoError(t, (TaskBillingRecoveryHandler{}).Handle(context.Background(), model.KKAIOutboxEvent{Payload: string(payload)}))

	assert.EqualValues(t, initialUserQuota-reservedQuota, getUserQuota(t, userID))
	assert.Equal(t, initialTokenQuota-reservedQuota, getTokenRemainQuota(t, tokenID))
	var persisted model.Task
	require.NoError(t, model.DB.First(&persisted, task.ID).Error)
	assert.EqualValues(t, model.TaskStatusUnknown, persisted.Status)
	assert.Equal(t, model.TaskBillingStateCompleted, persisted.PrivateData.BillingState)
	assert.True(t, persisted.PrivateData.AccountingRequired)
	assert.Equal(t, reservedQuota, persisted.Quota)

	accountingPayload, err := common.Marshal(TaskAccountingPayload{TaskID: task.ID})
	require.NoError(t, err)
	accountingEvent := model.KKAIOutboxEvent{Payload: string(accountingPayload)}
	accountingHandler := TaskAccountingHandler{}
	require.NoError(t, accountingHandler.Handle(context.Background(), accountingEvent))
	require.NoError(t, accountingHandler.Handle(context.Background(), accountingEvent))

	var user model.User
	require.NoError(t, model.DB.Select("used_quota", "request_count").First(&user, userID).Error)
	assert.EqualValues(t, reservedQuota, user.UsedQuota)
	assert.Equal(t, 1, user.RequestCount)
	var channel model.Channel
	require.NoError(t, model.DB.Select("used_quota").First(&channel, channelID).Error)
	assert.EqualValues(t, reservedQuota, channel.UsedQuota)
	assert.Equal(t, int64(1), countLogs(t))
}

func TestTaskBillingRecoveryRetriesCompletionAfterAmbiguousStatusPersists(t *testing.T) {
	truncate(t)

	const userID, tokenID, channelID = 117, 117, 117
	const initialUserQuota, initialTokenQuota, reservedQuota = 10_000, 8_000, 900
	const tokenKey = "sk-ambiguous-recovery-retry"
	seedUser(t, userID, initialUserQuota)
	seedToken(t, tokenID, userID, tokenKey, initialTokenQuota)
	seedChannel(t, channelID)
	task := makeTask(userID, channelID, 0, tokenID, "", 0)
	persistPendingTaskBilling(t, task, common.GetPointer(1_000))
	ctx, info := newDurableTaskBillingContext(t, task, tokenKey, "wallet_only", false)
	require.Nil(t, PreConsumeTaskBilling(ctx, task, reservedQuota, info))
	_, claimed, err := model.ClaimTaskSubmission(context.Background(), task.ID, nil)
	require.NoError(t, err)
	require.True(t, claimed)

	failCompletion := true
	callbackName := "test:fail_first_ambiguous_billing_completion"
	require.NoError(t, model.DB.Callback().Update().Before("gorm:update").Register(callbackName, func(tx *gorm.DB) {
		updatedTask, ok := tx.Statement.Dest.(*model.Task)
		if ok && failCompletion && updatedTask.PrivateData.BillingState == model.TaskBillingStateCompleted {
			failCompletion = false
			tx.AddError(errors.New("forced billing completion failure"))
		}
	}))
	t.Cleanup(func() { _ = model.DB.Callback().Update().Remove(callbackName) })

	payload, err := common.Marshal(TaskBillingRecoveryPayload{TaskID: task.ID})
	require.NoError(t, err)
	handler := TaskBillingRecoveryHandler{}
	require.Error(t, handler.Handle(context.Background(), model.KKAIOutboxEvent{Payload: string(payload)}))
	require.NoError(t, handler.Handle(context.Background(), model.KKAIOutboxEvent{Payload: string(payload)}))

	assert.EqualValues(t, initialUserQuota-reservedQuota, getUserQuota(t, userID))
	assert.Equal(t, initialTokenQuota-reservedQuota, getTokenRemainQuota(t, tokenID))
	var persisted model.Task
	require.NoError(t, model.DB.First(&persisted, task.ID).Error)
	assert.EqualValues(t, model.TaskStatusUnknown, persisted.Status)
	assert.Equal(t, "100%", persisted.Progress)
	assert.Equal(t, model.TaskBillingStateCompleted, persisted.PrivateData.BillingState)
	assert.Equal(t, reservedQuota, persisted.Quota)
	assert.Zero(t, countLogs(t))
}

func TestTaskBillingRecoveryDefersAcceptedUnknownWithUpstreamID(t *testing.T) {
	truncate(t)

	const userID, tokenID, channelID = 108, 108, 108
	const initialUserQuota, initialTokenQuota, reservedQuota = 10_000, 8_000, 900
	const tokenKey = "sk-recovery-accepted"
	seedUser(t, userID, initialUserQuota)
	seedToken(t, tokenID, userID, tokenKey, initialTokenQuota)
	seedChannel(t, channelID)
	task := makeTask(userID, channelID, 0, tokenID, "", 0)
	persistPendingTaskBilling(t, task, common.GetPointer(1_000))
	ctx, info := newDurableTaskBillingContext(t, task, tokenKey, "wallet_only", false)
	require.Nil(t, PreConsumeTaskBilling(ctx, task, reservedQuota, info))
	claimedTask, claimed, err := model.ClaimTaskSubmission(context.Background(), task.ID, nil)
	require.NoError(t, err)
	require.True(t, claimed)
	claimedTask.Status = model.TaskStatusUnknown
	claimedTask.Progress = "10%"
	claimedTask.PrivateData.BillingState = model.TaskBillingStateAccepted
	claimedTask.PrivateData.UpstreamTaskID = "upstream-recoverable"
	require.NoError(t, claimedTask.Update())
	require.ErrorIs(t, model.CompleteTaskBillingRecovery(t.Context(), task.ID), model.ErrTaskAccountingNotReady)

	payload, err := common.Marshal(TaskBillingRecoveryPayload{TaskID: task.ID})
	require.NoError(t, err)
	err = (TaskBillingRecoveryHandler{}).Handle(context.Background(), model.KKAIOutboxEvent{Payload: string(payload)})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "accepted task")

	assert.EqualValues(t, initialUserQuota-reservedQuota, getUserQuota(t, userID))
	assert.Equal(t, initialTokenQuota-reservedQuota, getTokenRemainQuota(t, tokenID))
	var persisted model.Task
	require.NoError(t, model.DB.First(&persisted, task.ID).Error)
	assert.EqualValues(t, model.TaskStatusUnknown, persisted.Status)
	assert.Equal(t, model.TaskBillingStateAccepted, persisted.PrivateData.BillingState)
	assert.Equal(t, "10%", persisted.Progress)
	assert.Zero(t, countLogs(t))
}

func TestTaskBillingRecoveryRefundsAcceptedFailureBeforePendingSettlement(t *testing.T) {
	truncate(t)

	const userID, tokenID, channelID = 116, 116, 116
	const initialUserQuota, initialTokenQuota, reservedQuota, targetQuota = 10_000, 8_000, 100, 150
	const tokenKey = "sk-accepted-failure-recovery"
	seedUser(t, userID, initialUserQuota)
	seedToken(t, tokenID, userID, tokenKey, initialTokenQuota)
	seedChannel(t, channelID)
	task := makeTask(userID, channelID, 0, tokenID, "", 0)
	persistPendingTaskBilling(t, task, common.GetPointer(targetQuota))
	ctx, info := newDurableTaskBillingContext(t, task, tokenKey, "wallet_only", false)
	require.Nil(t, PreConsumeTaskBilling(ctx, task, reservedQuota, info))
	claimedTask, claimed, err := model.ClaimTaskSubmission(context.Background(), task.ID, nil)
	require.NoError(t, err)
	require.True(t, claimed)
	claimedTask.Status = model.TaskStatusFailure
	claimedTask.Progress = "100%"
	claimedTask.FailReason = "upstream rejected the task"
	claimedTask.PrivateData.BillingState = model.TaskBillingStateAccepted
	claimedTask.PrivateData.UpstreamTaskID = "upstream-failed"
	claimedTask.PrivateData.TargetQuota = common.GetPointer(targetQuota)
	require.NoError(t, claimedTask.Update())

	payload, err := common.Marshal(TaskBillingRecoveryPayload{TaskID: task.ID})
	require.NoError(t, err)
	require.NoError(t, (TaskBillingRecoveryHandler{}).Handle(context.Background(), model.KKAIOutboxEvent{Payload: string(payload)}))

	assert.EqualValues(t, initialUserQuota, getUserQuota(t, userID))
	assert.Equal(t, initialTokenQuota, getTokenRemainQuota(t, tokenID))
	var persisted model.Task
	require.NoError(t, model.DB.First(&persisted, task.ID).Error)
	assert.EqualValues(t, model.TaskStatusFailure, persisted.Status)
	assert.Equal(t, model.TaskBillingStateRefunded, persisted.PrivateData.BillingState)
	assert.Zero(t, persisted.Quota)
	assert.Nil(t, persisted.PrivateData.TargetQuota)
	deliverTaskBillingAuditEvents(t)
	assert.Equal(t, int64(1), countLogs(t))
}

func TestClaimTaskSubmissionAllowsOnlyOneConcurrentDispatcher(t *testing.T) {
	truncate(t)

	const userID, tokenID, channelID = 109, 109, 109
	const tokenKey = "sk-single-dispatcher"
	seedUser(t, userID, 10_000)
	seedToken(t, tokenID, userID, tokenKey, 8_000)
	seedChannel(t, channelID)
	task := makeTask(userID, channelID, 0, tokenID, "", 0)
	persistPendingTaskBilling(t, task, common.GetPointer(1_000))
	ctx, info := newDurableTaskBillingContext(t, task, tokenKey, "wallet_only", false)
	require.Nil(t, PreConsumeTaskBilling(ctx, task, 900, info))

	claims := make(chan bool, 2)
	errorsCh := make(chan error, 2)
	for range 2 {
		go func() {
			_, claimed, err := model.ClaimTaskSubmission(context.Background(), task.ID, nil)
			claims <- claimed
			errorsCh <- err
		}()
	}
	firstClaim := <-claims
	secondClaim := <-claims
	require.NoError(t, <-errorsCh)
	require.NoError(t, <-errorsCh)
	assert.NotEqual(t, firstClaim, secondClaim)

	require.NoError(t, model.ResetTaskSubmissionClaim(context.Background(), task))
	_, claimed, err := model.ClaimTaskSubmission(context.Background(), task.ID, nil)
	require.NoError(t, err)
	assert.True(t, claimed)
}

// ---------------------------------------------------------------------------
// Read-back helpers
// ---------------------------------------------------------------------------

func getUserQuota(t *testing.T, id int) int64 {
	t.Helper()
	var user model.User
	require.NoError(t, model.DB.Select("quota").Where("id = ?", id).First(&user).Error)
	return user.Quota
}

func getUserUsageAccounting(t *testing.T, id int) (int, int) {
	t.Helper()
	var user model.User
	require.NoError(t, model.DB.Select("used_quota", "request_count").Where("id = ?", id).First(&user).Error)
	return int(user.UsedQuota), user.RequestCount
}

func getChannelUsedQuota(t *testing.T, id int) int64 {
	t.Helper()
	var channel model.Channel
	require.NoError(t, model.DB.Select("used_quota").Where("id = ?", id).First(&channel).Error)
	return channel.UsedQuota
}

func getTokenRemainQuota(t *testing.T, id int) int {
	t.Helper()
	var token model.Token
	require.NoError(t, model.DB.Select("remain_quota").Where("id = ?", id).First(&token).Error)
	return token.RemainQuota
}

func getTokenUsedQuota(t *testing.T, id int) int {
	t.Helper()
	var token model.Token
	require.NoError(t, model.DB.Select("used_quota").Where("id = ?", id).First(&token).Error)
	return token.UsedQuota
}

func getSubscriptionUsed(t *testing.T, id int) int64 {
	t.Helper()
	var sub model.UserSubscription
	require.NoError(t, model.DB.Select("amount_used").Where("id = ?", id).First(&sub).Error)
	return sub.AmountUsed
}

func getTaskQuota(t *testing.T, id int64) int {
	t.Helper()
	var task model.Task
	require.NoError(t, model.DB.Select("quota").Where("id = ?", id).First(&task).Error)
	return task.Quota
}

func getMidjourneyTask(t *testing.T, id int) model.Midjourney {
	t.Helper()
	var task model.Midjourney
	require.NoError(t, model.DB.First(&task, id).Error)
	return task
}

func getLastLog(t *testing.T) *model.Log {
	t.Helper()
	var log model.Log
	err := model.LOG_DB.Order("id desc").First(&log).Error
	if err != nil {
		return nil
	}
	return &log
}

func countLogs(t *testing.T) int64 {
	t.Helper()
	var count int64
	model.LOG_DB.Model(&model.Log{}).Count(&count)
	return count
}

func deliverTaskBillingAuditEvents(t *testing.T) {
	t.Helper()
	var events []model.KKAIOutboxEvent
	require.NoError(t, model.DB.
		Where("topic = ?", model.KKAIOutboxTopicTaskBillingAudit).
		Order("id ASC").
		Find(&events).Error)

	handler := TaskBillingAuditHandler{}
	for _, event := range events {
		require.NoError(t, handler.Handle(context.Background(), event))
	}
}

func useSeparateTaskBillingLogDB(t *testing.T) {
	t.Helper()
	logDB, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := logDB.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, logDB.AutoMigrate(&model.Log{}))

	previousLogDB := model.LOG_DB
	model.LOG_DB = logDB
	t.Cleanup(func() {
		model.LOG_DB = previousLogDB
		require.NoError(t, sqlDB.Close())
	})
}

// ===========================================================================
// Legacy Midjourney billing tests
// ===========================================================================

func TestPrepareMidjourneyTaskBillingKeepsUnbilledMarkerClear(t *testing.T) {
	task := &model.Midjourney{Quota: 900, TokenId: 7, BillingChannelId: 8}

	prepared, err := PrepareMidjourneyTaskBilling(&relaycommon.RelayInfo{}, task, 900, false)

	require.NoError(t, err)
	assert.False(t, prepared)
	assert.Zero(t, task.Quota)
	assert.Zero(t, task.TokenId)
	assert.Zero(t, task.BillingChannelId)
}

func TestSettleMidjourneyTaskBillingRequiresPersistedTask(t *testing.T) {
	truncate(t)

	const userID, tokenID, channelID = 49, 49, 49
	const initialUserQuota, initialTokenQuota, chargedQuota = 10000, 5000, 3000
	seedUser(t, userID, initialUserQuota)
	seedToken(t, tokenID, userID, "sk-midjourney-unpersisted", initialTokenQuota)
	seedChannel(t, channelID)

	relayInfo := &relaycommon.RelayInfo{
		UserId:    userID,
		TokenId:   tokenID,
		TokenKey:  "sk-midjourney-unpersisted",
		UserQuota: initialUserQuota,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelId: channelID,
		},
	}
	task := &model.Midjourney{UserId: userID, ChannelId: channelID}
	prepared, err := PrepareMidjourneyTaskBilling(relayInfo, task, chargedQuota, true)
	require.NoError(t, err)
	require.True(t, prepared)

	billed, err := SettleMidjourneyTaskBilling(relayInfo, task, prepared)

	require.Error(t, err)
	assert.False(t, billed)
	assert.EqualValues(t, initialUserQuota, getUserQuota(t, userID))
	assert.Equal(t, initialTokenQuota, getTokenRemainQuota(t, tokenID))
}

func TestMidjourneyRefundRestoresEveryAccountingElementOnBillingChannel(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, tokenID, billingChannelID, executionChannelID = 50, 50, 50, 51
	const initialUserQuota, initialTokenQuota, chargedQuota = 10000, 5000, 3000
	seedUser(t, userID, initialUserQuota)
	seedToken(t, tokenID, userID, "sk-midjourney", initialTokenQuota)
	seedChannel(t, billingChannelID)
	seedChannel(t, executionChannelID)

	relayInfo := &relaycommon.RelayInfo{
		UserId:     userID,
		TokenId:    tokenID,
		TokenKey:   "sk-midjourney",
		UserQuota:  initialUserQuota,
		UsingGroup: "default",
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelId: billingChannelID,
		},
	}
	task := &model.Midjourney{
		UserId:    userID,
		Action:    "IMAGINE",
		MjId:      "mj-accounting-refund",
		ChannelId: executionChannelID,
		Progress:  "0%",
	}

	prepared, err := PrepareMidjourneyTaskBilling(relayInfo, task, chargedQuota, true)
	require.NoError(t, err)
	require.True(t, prepared)
	assert.Equal(t, chargedQuota, task.Quota)
	assert.Zero(t, task.TokenId)
	assert.Equal(t, billingChannelID, task.BillingChannelId)
	require.NoError(t, task.Insert())

	billed, err := SettleMidjourneyTaskBilling(relayInfo, task, prepared)
	require.NoError(t, err)
	require.True(t, billed)
	assert.EqualValues(t, initialUserQuota-chargedQuota, getUserQuota(t, userID))
	assert.Equal(t, initialTokenQuota-chargedQuota, getTokenRemainQuota(t, tokenID))
	persisted := getMidjourneyTask(t, task.Id)
	assert.Equal(t, chargedQuota, persisted.Quota)
	assert.Equal(t, tokenID, persisted.TokenId)
	assert.Equal(t, billingChannelID, persisted.BillingChannelId)

	seedChargedAccounting(t, userID, billingChannelID, tokenID, chargedQuota, 1)

	assert.True(t, RefundMidjourneyQuota(ctx, task, "Composition failed"))
	assert.EqualValues(t, initialUserQuota, getUserQuota(t, userID))
	assert.Equal(t, initialTokenQuota, getTokenRemainQuota(t, tokenID))
	assert.Zero(t, getTokenUsedQuota(t, tokenID))
	usedQuota, requestCount := getUserUsageAccounting(t, userID)
	assert.Zero(t, usedQuota)
	assert.Equal(t, 1, requestCount)
	assert.Zero(t, getChannelUsedQuota(t, billingChannelID))
	assert.Zero(t, getChannelUsedQuota(t, executionChannelID))

	persisted = getMidjourneyTask(t, task.Id)
	assert.Zero(t, persisted.Quota)
	assert.Equal(t, tokenID, persisted.TokenId)
	assert.Equal(t, billingChannelID, persisted.BillingChannelId)
	log := getLastLog(t)
	require.NotNil(t, log)
	assert.Equal(t, model.LogTypeRefund, log.Type)
	assert.Equal(t, chargedQuota, log.Quota)
	assert.Equal(t, tokenID, log.TokenId)
	assert.Equal(t, billingChannelID, log.ChannelId)

	assert.True(t, RefundMidjourneyQuota(ctx, task, "duplicate poll"))
	assert.Equal(t, int64(1), countLogs(t))
}

func TestSettleMidjourneyTaskBillingFundingFailureClearsMarkers(t *testing.T) {
	truncate(t)

	const userID, tokenID, channelID = 52, 52, 52
	const initialUserQuota, initialTokenQuota, chargedQuota = 10000, 5000, 3000
	seedUser(t, userID, initialUserQuota)
	seedToken(t, tokenID, userID, "sk-midjourney-funding-failure", initialTokenQuota)
	seedChannel(t, channelID)

	relayInfo := &relaycommon.RelayInfo{
		UserId:    userID,
		TokenId:   tokenID,
		TokenKey:  "sk-midjourney-funding-failure",
		UserQuota: initialUserQuota,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelId: channelID,
		},
	}
	task := &model.Midjourney{UserId: userID, MjId: "mj-funding-failure", ChannelId: channelID}
	prepared, err := PrepareMidjourneyTaskBilling(relayInfo, task, chargedQuota, true)
	require.NoError(t, err)
	require.True(t, prepared)
	require.NoError(t, task.Insert())

	callback := "test:fail_midjourney_user_update"
	require.NoError(t, model.DB.Callback().Update().Before("gorm:update").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table == "users" {
			tx.AddError(errors.New("forced user quota failure"))
		}
	}))
	t.Cleanup(func() { require.NoError(t, model.DB.Callback().Update().Remove(callback)) })

	billed, err := SettleMidjourneyTaskBilling(relayInfo, task, prepared)

	require.Error(t, err)
	assert.False(t, billed)
	assert.EqualValues(t, initialUserQuota, getUserQuota(t, userID))
	assert.Equal(t, initialTokenQuota, getTokenRemainQuota(t, tokenID))
	persisted := getMidjourneyTask(t, task.Id)
	assert.Zero(t, persisted.Quota)
	assert.Zero(t, persisted.TokenId)
	assert.Zero(t, persisted.BillingChannelId)
	usedQuota, requestCount := getUserUsageAccounting(t, userID)
	assert.Zero(t, usedQuota)
	assert.Zero(t, requestCount)
	assert.Zero(t, getChannelUsedQuota(t, channelID))
	assert.Zero(t, countLogs(t))
}

func TestSettleMidjourneyTaskBillingTokenFailureKeepsFundingRefundable(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, tokenID, channelID = 53, 53, 53
	const initialUserQuota, initialTokenQuota, chargedQuota = 10000, 5000, 3000
	seedUser(t, userID, initialUserQuota)
	seedToken(t, tokenID, userID, "sk-midjourney-token-failure", initialTokenQuota)
	seedChannel(t, channelID)

	relayInfo := &relaycommon.RelayInfo{
		UserId:    userID,
		TokenId:   tokenID,
		TokenKey:  "sk-midjourney-token-failure",
		UserQuota: initialUserQuota,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelId: channelID,
		},
	}
	task := &model.Midjourney{UserId: userID, MjId: "mj-token-failure", ChannelId: channelID}
	prepared, err := PrepareMidjourneyTaskBilling(relayInfo, task, chargedQuota, true)
	require.NoError(t, err)
	require.True(t, prepared)
	require.NoError(t, task.Insert())

	callback := "test:fail_midjourney_token_update"
	require.NoError(t, model.DB.Callback().Update().Before("gorm:update").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table == "tokens" {
			tx.AddError(errors.New("forced token quota failure"))
		}
	}))
	t.Cleanup(func() { require.NoError(t, model.DB.Callback().Update().Remove(callback)) })

	billed, err := SettleMidjourneyTaskBilling(relayInfo, task, prepared)

	require.Error(t, err)
	require.True(t, billed)
	assert.EqualValues(t, initialUserQuota-chargedQuota, getUserQuota(t, userID))
	assert.Equal(t, initialTokenQuota, getTokenRemainQuota(t, tokenID))
	assert.Zero(t, getTokenUsedQuota(t, tokenID))
	persisted := getMidjourneyTask(t, task.Id)
	assert.Equal(t, chargedQuota, persisted.Quota)
	assert.Zero(t, persisted.TokenId)
	assert.Equal(t, channelID, persisted.BillingChannelId)

	seedChargedAccounting(t, userID, channelID, 0, chargedQuota, 1)
	assert.True(t, RefundMidjourneyQuota(ctx, task, "token settlement failed"))
	assert.EqualValues(t, initialUserQuota, getUserQuota(t, userID))
	assert.Equal(t, initialTokenQuota, getTokenRemainQuota(t, tokenID))
	usedQuota, requestCount := getUserUsageAccounting(t, userID)
	assert.Zero(t, usedQuota)
	assert.Equal(t, 1, requestCount)
	assert.Zero(t, getChannelUsedQuota(t, channelID))
	log := getLastLog(t)
	require.NotNil(t, log)
	assert.Zero(t, log.TokenId)
}

func TestPrepareMidjourneyTaskBillingRejectsSubscriptionBeforeCharge(t *testing.T) {
	task := &model.Midjourney{Quota: 900, TokenId: 7, BillingChannelId: 8}
	relayInfo := &relaycommon.RelayInfo{BillingSource: BillingSourceSubscription, SubscriptionId: 1}

	prepared, err := PrepareMidjourneyTaskBilling(relayInfo, task, 900, true)

	require.Error(t, err)
	assert.False(t, prepared)
	assert.Zero(t, task.Quota)
	assert.Zero(t, task.TokenId)
	assert.Zero(t, task.BillingChannelId)
}

func TestRefundMidjourneyQuotaUsesLegacyChannelFallbackWithoutTokenAdjustment(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, tokenID, channelID = 54, 54, 54
	const walletAfterCharge, tokenQuota, chargedQuota = 7000, 5000, 3000
	seedUser(t, userID, walletAfterCharge)
	seedToken(t, tokenID, userID, "sk-midjourney-legacy", tokenQuota)
	seedChannel(t, channelID)
	seedChargedAccounting(t, userID, channelID, 0, chargedQuota, 1)
	task := &model.Midjourney{
		UserId:    userID,
		MjId:      "mj-legacy-fallback",
		Action:    "IMAGINE",
		ChannelId: channelID,
		Quota:     chargedQuota,
		TokenId:   0,
		Progress:  "0%",
	}
	require.NoError(t, task.Insert())

	assert.True(t, RefundMidjourneyQuota(ctx, task, "legacy failure"))

	assert.EqualValues(t, walletAfterCharge+chargedQuota, getUserQuota(t, userID))
	assert.Equal(t, tokenQuota, getTokenRemainQuota(t, tokenID))
	assert.Zero(t, getTokenUsedQuota(t, tokenID))
	usedQuota, requestCount := getUserUsageAccounting(t, userID)
	assert.Zero(t, usedQuota)
	assert.Equal(t, 1, requestCount)
	assert.Zero(t, getChannelUsedQuota(t, channelID))
	log := getLastLog(t)
	require.NotNil(t, log)
	assert.Equal(t, channelID, log.ChannelId)
	assert.Zero(t, log.TokenId)
}

// ===========================================================================
// RefundTaskQuota tests
// ===========================================================================

func TestRefundTaskQuota_Wallet(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, tokenID, channelID = 1, 1, 1
	const initQuota, preConsumed = 10000, 3000
	const tokenRemain = 5000

	seedUser(t, userID, initQuota)
	seedToken(t, tokenID, userID, "sk-test-key", tokenRemain)
	seedChannel(t, channelID)
	seedChargedAccounting(t, userID, channelID, tokenID, preConsumed, 1)

	task := makeTask(userID, channelID, preConsumed, tokenID, BillingSourceWallet, 0)
	require.NoError(t, model.DB.Create(task).Error)

	assert.True(t, RefundTaskQuota(ctx, task, "task failed: upstream error"))

	// User quota should increase by preConsumed
	assert.EqualValues(t, initQuota+preConsumed, getUserQuota(t, userID))

	// Token remain_quota should increase, used_quota should decrease
	assert.Equal(t, tokenRemain+preConsumed, getTokenRemainQuota(t, tokenID))
	assert.Zero(t, getTokenUsedQuota(t, tokenID))
	usedQuota, requestCount := getUserUsageAccounting(t, userID)
	assert.Zero(t, usedQuota)
	assert.Equal(t, 1, requestCount)
	assert.Zero(t, getChannelUsedQuota(t, channelID))

	// A refund log should be created
	log := getLastLog(t)
	require.NotNil(t, log)
	assert.Equal(t, model.LogTypeRefund, log.Type)
	assert.Equal(t, preConsumed, log.Quota)
	assert.Equal(t, "test-model", log.ModelName)
	assert.Zero(t, getTaskQuota(t, task.ID))
}

func TestRefundTaskQuota_Subscription(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, tokenID, channelID, subID = 2, 2, 2, 1
	const preConsumed = 2000
	const subTotal, subUsed int64 = 100000, 50000
	const tokenRemain = 8000

	seedUser(t, userID, 0)
	seedToken(t, tokenID, userID, "sk-sub-key", tokenRemain)
	seedChannel(t, channelID)
	seedSubscription(t, subID, userID, subTotal, subUsed)
	seedChargedAccounting(t, userID, channelID, tokenID, preConsumed, 1)

	task := makeTask(userID, channelID, preConsumed, tokenID, BillingSourceSubscription, subID)
	require.NoError(t, model.DB.Create(task).Error)

	assert.True(t, RefundTaskQuota(ctx, task, "subscription task failed"))

	// Subscription used should decrease by preConsumed
	assert.Equal(t, subUsed-int64(preConsumed), getSubscriptionUsed(t, subID))

	// Token should also be refunded
	assert.Equal(t, tokenRemain+preConsumed, getTokenRemainQuota(t, tokenID))
	assert.Zero(t, getTokenUsedQuota(t, tokenID))
	usedQuota, requestCount := getUserUsageAccounting(t, userID)
	assert.Zero(t, usedQuota)
	assert.Equal(t, 1, requestCount)
	assert.Zero(t, getChannelUsedQuota(t, channelID))

	log := getLastLog(t)
	require.NotNil(t, log)
	assert.Equal(t, model.LogTypeRefund, log.Type)
	assert.Zero(t, getTaskQuota(t, task.ID))
}

func TestRefundTaskQuota_ZeroQuota(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID = 3
	seedUser(t, userID, 5000)

	task := makeTask(userID, 0, 0, 0, BillingSourceWallet, 0)

	assert.True(t, RefundTaskQuota(ctx, task, "zero quota task"))

	// No change to user quota
	assert.EqualValues(t, 5000, getUserQuota(t, userID))

	// No log created
	assert.Equal(t, int64(0), countLogs(t))
}

func TestRefundTaskQuota_NoToken(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, channelID = 4, 4
	const initQuota, preConsumed = 10000, 1500

	seedUser(t, userID, initQuota)
	seedChannel(t, channelID)
	seedChargedAccounting(t, userID, channelID, 0, preConsumed, 1)

	task := makeTask(userID, channelID, preConsumed, 0, BillingSourceWallet, 0) // TokenId=0
	require.NoError(t, model.DB.Create(task).Error)

	assert.True(t, RefundTaskQuota(ctx, task, "no token task failed"))

	// User quota refunded
	assert.EqualValues(t, initQuota+preConsumed, getUserQuota(t, userID))
	usedQuota, requestCount := getUserUsageAccounting(t, userID)
	assert.Zero(t, usedQuota)
	assert.Equal(t, 1, requestCount)
	assert.Zero(t, getChannelUsedQuota(t, channelID))

	// Log created
	log := getLastLog(t)
	require.NotNil(t, log)
	assert.Equal(t, model.LogTypeRefund, log.Type)
	assert.Zero(t, getTaskQuota(t, task.ID))
}

func TestRefundTaskQuota_FundingFailureKeepsAccountingAndPendingMarker(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, channelID, preConsumed = 5, 5, 1200
	seedUser(t, userID, 5000)
	seedChannel(t, channelID)
	seedChargedAccounting(t, userID, channelID, 0, preConsumed, 1)
	task := makeTask(userID, channelID, preConsumed, 0, BillingSourceSubscription, 9999)
	task.Status = model.TaskStatusFailure
	require.NoError(t, model.DB.Create(task).Error)

	assert.False(t, RefundTaskQuota(ctx, task, "subscription missing"))
	assert.EqualValues(t, 5000, getUserQuota(t, userID))
	assert.Equal(t, preConsumed, task.Quota)
	assert.Equal(t, preConsumed, getTaskQuota(t, task.ID))
	usedQuota, requestCount := getUserUsageAccounting(t, userID)
	assert.Equal(t, preConsumed, usedQuota)
	assert.Equal(t, 1, requestCount)
	assert.Equal(t, int64(preConsumed), getChannelUsedQuota(t, channelID))
	assert.Equal(t, int64(0), countLogs(t))
}

// ===========================================================================
// RecalculateTaskQuota tests
// ===========================================================================

func TestRecalculate_PositiveDelta(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, tokenID, channelID = 10, 10, 10
	const initQuota, preConsumed = 10000, 2000
	const actualQuota = 3000 // under-charged by 1000
	const tokenRemain = 5000

	seedUser(t, userID, initQuota)
	seedToken(t, tokenID, userID, "sk-recalc-pos", tokenRemain)
	seedChannel(t, channelID)
	seedChargedAccounting(t, userID, channelID, tokenID, preConsumed, 1)

	task := makeTask(userID, channelID, preConsumed, tokenID, BillingSourceWallet, 0)

	RecalculateTaskQuota(ctx, task, actualQuota, common.NewMessage("adaptor adjustment"))

	// User quota should decrease by the delta (1000 additional charge)
	assert.EqualValues(t, initQuota-(actualQuota-preConsumed), getUserQuota(t, userID))

	// Token should also be charged the delta
	assert.Equal(t, tokenRemain-(actualQuota-preConsumed), getTokenRemainQuota(t, tokenID))
	assert.Equal(t, actualQuota, getTokenUsedQuota(t, tokenID))
	usedQuota, requestCount := getUserUsageAccounting(t, userID)
	assert.Equal(t, actualQuota, usedQuota)
	assert.Equal(t, 1, requestCount)
	assert.Equal(t, int64(actualQuota), getChannelUsedQuota(t, channelID))

	// task.Quota should be updated to actualQuota
	assert.Equal(t, actualQuota, task.Quota)

	// Log type should be Consume (additional charge)
	log := getLastLog(t)
	require.NotNil(t, log)
	assert.Equal(t, model.LogTypeConsume, log.Type)
	assert.Equal(t, actualQuota-preConsumed, log.Quota)
}

func TestRecalculate_NegativeDelta(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, tokenID, channelID = 11, 11, 11
	const initQuota, preConsumed = 10000, 5000
	const actualQuota = 3000 // over-charged by 2000
	const tokenRemain = 5000

	seedUser(t, userID, initQuota)
	seedToken(t, tokenID, userID, "sk-recalc-neg", tokenRemain)
	seedChannel(t, channelID)
	seedChargedAccounting(t, userID, channelID, tokenID, preConsumed, 1)

	task := makeTask(userID, channelID, preConsumed, tokenID, BillingSourceWallet, 0)

	RecalculateTaskQuota(ctx, task, actualQuota, common.NewMessage("adaptor adjustment"))

	// User quota should increase by abs(delta) = 2000 (refund overpayment)
	assert.EqualValues(t, initQuota+(preConsumed-actualQuota), getUserQuota(t, userID))

	// Token should be refunded the difference
	assert.Equal(t, tokenRemain+(preConsumed-actualQuota), getTokenRemainQuota(t, tokenID))
	assert.Equal(t, actualQuota, getTokenUsedQuota(t, tokenID))
	usedQuota, requestCount := getUserUsageAccounting(t, userID)
	assert.Equal(t, actualQuota, usedQuota)
	assert.Equal(t, 1, requestCount)
	assert.Equal(t, int64(actualQuota), getChannelUsedQuota(t, channelID))

	// task.Quota updated
	assert.Equal(t, actualQuota, task.Quota)

	// Log type should be Refund
	log := getLastLog(t)
	require.NotNil(t, log)
	assert.Equal(t, model.LogTypeRefund, log.Type)
	assert.Equal(t, preConsumed-actualQuota, log.Quota)
}

func TestRecalculate_ZeroDelta(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID = 12
	const initQuota, preConsumed = 10000, 3000

	seedUser(t, userID, initQuota)

	task := makeTask(userID, 0, preConsumed, 0, BillingSourceWallet, 0)

	RecalculateTaskQuota(ctx, task, preConsumed, common.NewMessage("exact match"))

	// No change to user quota
	assert.EqualValues(t, initQuota, getUserQuota(t, userID))

	// No log created (delta is zero)
	assert.Equal(t, int64(0), countLogs(t))
}

func TestRecalculate_ActualQuotaZero(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID = 13
	const initQuota = 10000

	seedUser(t, userID, initQuota)

	task := makeTask(userID, 0, 5000, 0, BillingSourceWallet, 0)

	RecalculateTaskQuota(ctx, task, 0, common.NewMessage("zero actual"))

	// No change (early return)
	assert.EqualValues(t, initQuota, getUserQuota(t, userID))
	assert.Equal(t, int64(0), countLogs(t))
}

func TestRecalculate_Subscription_NegativeDelta(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, tokenID, channelID, subID = 14, 14, 14, 2
	const preConsumed = 5000
	const actualQuota = 2000 // over-charged by 3000
	const subTotal, subUsed int64 = 100000, 50000
	const tokenRemain = 8000

	seedUser(t, userID, 0)
	seedToken(t, tokenID, userID, "sk-sub-recalc", tokenRemain)
	seedChannel(t, channelID)
	seedSubscription(t, subID, userID, subTotal, subUsed)
	seedChargedAccounting(t, userID, channelID, tokenID, preConsumed, 1)

	task := makeTask(userID, channelID, preConsumed, tokenID, BillingSourceSubscription, subID)

	RecalculateTaskQuota(ctx, task, actualQuota, common.NewMessage("subscription over-charge"))

	// Subscription used should decrease by delta (refund 3000)
	assert.Equal(t, subUsed-int64(preConsumed-actualQuota), getSubscriptionUsed(t, subID))

	// Token refunded
	assert.Equal(t, tokenRemain+(preConsumed-actualQuota), getTokenRemainQuota(t, tokenID))
	assert.Equal(t, actualQuota, getTokenUsedQuota(t, tokenID))
	usedQuota, requestCount := getUserUsageAccounting(t, userID)
	assert.Equal(t, actualQuota, usedQuota)
	assert.Equal(t, 1, requestCount)
	assert.Equal(t, int64(actualQuota), getChannelUsedQuota(t, channelID))

	assert.Equal(t, actualQuota, task.Quota)

	log := getLastLog(t)
	require.NotNil(t, log)
	assert.Equal(t, model.LogTypeRefund, log.Type)
}

// ===========================================================================
// CAS + Billing integration tests
// Simulates the flow in updateVideoSingleTask (service/task_polling.go)
// ===========================================================================

// simulatePollBilling reproduces the CAS + billing logic from updateVideoSingleTask.
// It takes a persisted task (already in DB), applies the new status, and performs
// the conditional update + billing exactly as the polling loop does.
func simulatePollBilling(ctx context.Context, task *model.Task, newStatus model.TaskStatus, actualQuota int) {
	snap := task.Snapshot()

	shouldRefund := false
	shouldSettle := false
	quota := task.Quota

	task.Status = newStatus
	switch string(newStatus) {
	case model.TaskStatusSuccess:
		task.Progress = "100%"
		task.FinishTime = 9999
		shouldSettle = true
	case model.TaskStatusFailure:
		task.Progress = "100%"
		task.FinishTime = 9999
		task.FailReason = "upstream error"
		if quota != 0 {
			shouldRefund = true
		}
	default:
		task.Progress = "50%"
	}

	isDone := task.Status == model.TaskStatus(model.TaskStatusSuccess) || task.Status == model.TaskStatus(model.TaskStatusFailure)
	if isDone && snap.Status != task.Status {
		won, err := task.UpdateWithStatus(snap.Status)
		if err != nil {
			shouldRefund = false
			shouldSettle = false
		} else if !won {
			shouldRefund = false
			shouldSettle = false
		}
	} else if !snap.Equal(task.Snapshot()) {
		_, _ = task.UpdateWithStatus(snap.Status)
	}

	if shouldSettle && actualQuota > 0 {
		RecalculateTaskQuota(ctx, task, actualQuota, common.NewMessage("test settle"))
	}
	if shouldRefund {
		RefundTaskQuota(ctx, task, task.FailReason)
	}
}

func TestCASGuardedRefund_Win(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, tokenID, channelID = 20, 20, 20
	const initQuota, preConsumed = 10000, 4000
	const tokenRemain = 6000

	seedUser(t, userID, initQuota)
	seedToken(t, tokenID, userID, "sk-cas-refund-win", tokenRemain)
	seedChannel(t, channelID)
	seedChargedAccounting(t, userID, channelID, tokenID, preConsumed, 1)

	task := makeTask(userID, channelID, preConsumed, tokenID, BillingSourceWallet, 0)
	task.Status = model.TaskStatus(model.TaskStatusInProgress)
	require.NoError(t, model.DB.Create(task).Error)

	simulatePollBilling(ctx, task, model.TaskStatus(model.TaskStatusFailure), 0)

	// CAS wins: task in DB should now be FAILURE
	var reloaded model.Task
	require.NoError(t, model.DB.First(&reloaded, task.ID).Error)
	assert.EqualValues(t, model.TaskStatusFailure, reloaded.Status)

	// Refund should have happened
	assert.EqualValues(t, initQuota+preConsumed, getUserQuota(t, userID))
	assert.Equal(t, tokenRemain+preConsumed, getTokenRemainQuota(t, tokenID))
	usedQuota, requestCount := getUserUsageAccounting(t, userID)
	assert.Zero(t, usedQuota)
	assert.Equal(t, 1, requestCount)
	assert.Zero(t, getChannelUsedQuota(t, channelID))

	log := getLastLog(t)
	require.NotNil(t, log)
	assert.Equal(t, model.LogTypeRefund, log.Type)
}

func TestCASGuardedRefund_Lose(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, tokenID, channelID = 21, 21, 21
	const initQuota, preConsumed = 10000, 4000
	const tokenRemain = 6000

	seedUser(t, userID, initQuota)
	seedToken(t, tokenID, userID, "sk-cas-refund-lose", tokenRemain)
	seedChannel(t, channelID)
	seedChargedAccounting(t, userID, channelID, tokenID, preConsumed, 1)

	// Create task with IN_PROGRESS in DB
	task := makeTask(userID, channelID, preConsumed, tokenID, BillingSourceWallet, 0)
	task.Status = model.TaskStatus(model.TaskStatusInProgress)
	require.NoError(t, model.DB.Create(task).Error)

	// Simulate another process already transitioning to FAILURE
	model.DB.Model(&model.Task{}).Where("id = ?", task.ID).Update("status", model.TaskStatusFailure)

	// Our process still has the old in-memory state (IN_PROGRESS) and tries to transition
	// task.Status is still IN_PROGRESS in the snapshot
	simulatePollBilling(ctx, task, model.TaskStatus(model.TaskStatusFailure), 0)

	// CAS lost: user quota should NOT change (no double refund)
	assert.EqualValues(t, initQuota, getUserQuota(t, userID))
	assert.Equal(t, tokenRemain, getTokenRemainQuota(t, tokenID))
	usedQuota, requestCount := getUserUsageAccounting(t, userID)
	assert.Equal(t, preConsumed, usedQuota)
	assert.Equal(t, 1, requestCount)
	assert.Equal(t, int64(preConsumed), getChannelUsedQuota(t, channelID))

	// No billing log should be created
	assert.Equal(t, int64(0), countLogs(t))
}

func TestCASGuardedSettle_Win(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, tokenID, channelID = 22, 22, 22
	const initQuota, preConsumed = 10000, 5000
	const actualQuota = 3000 // over-charged, should get partial refund
	const tokenRemain = 8000

	seedUser(t, userID, initQuota)
	seedToken(t, tokenID, userID, "sk-cas-settle-win", tokenRemain)
	seedChannel(t, channelID)
	seedChargedAccounting(t, userID, channelID, tokenID, preConsumed, 1)

	task := makeTask(userID, channelID, preConsumed, tokenID, BillingSourceWallet, 0)
	task.Status = model.TaskStatus(model.TaskStatusInProgress)
	require.NoError(t, model.DB.Create(task).Error)

	simulatePollBilling(ctx, task, model.TaskStatus(model.TaskStatusSuccess), actualQuota)

	// CAS wins: task should be SUCCESS
	var reloaded model.Task
	require.NoError(t, model.DB.First(&reloaded, task.ID).Error)
	assert.EqualValues(t, model.TaskStatusSuccess, reloaded.Status)

	// Settlement should refund the over-charge (5000 - 3000 = 2000 back to user)
	assert.EqualValues(t, initQuota+(preConsumed-actualQuota), getUserQuota(t, userID))
	assert.Equal(t, tokenRemain+(preConsumed-actualQuota), getTokenRemainQuota(t, tokenID))
	usedQuota, requestCount := getUserUsageAccounting(t, userID)
	assert.Equal(t, actualQuota, usedQuota)
	assert.Equal(t, 1, requestCount)
	assert.Equal(t, int64(actualQuota), getChannelUsedQuota(t, channelID))

	// task.Quota should be updated to actualQuota
	assert.Equal(t, actualQuota, task.Quota)
}

func TestNonTerminalUpdate_NoBilling(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, channelID = 23, 23
	const initQuota, preConsumed = 10000, 3000

	seedUser(t, userID, initQuota)
	seedChannel(t, channelID)

	task := makeTask(userID, channelID, preConsumed, 0, BillingSourceWallet, 0)
	task.Status = model.TaskStatus(model.TaskStatusInProgress)
	task.Progress = "20%"
	require.NoError(t, model.DB.Create(task).Error)

	// Simulate a non-terminal poll update (still IN_PROGRESS, progress changed)
	simulatePollBilling(ctx, task, model.TaskStatus(model.TaskStatusInProgress), 0)

	// User quota should NOT change
	assert.EqualValues(t, initQuota, getUserQuota(t, userID))

	// No billing log
	assert.Equal(t, int64(0), countLogs(t))

	// Task progress should be updated in DB
	var reloaded model.Task
	require.NoError(t, model.DB.First(&reloaded, task.ID).Error)
	assert.Equal(t, "50%", reloaded.Progress)
}

// ===========================================================================
// Mock adaptor for settleTaskBillingOnComplete tests
// ===========================================================================

type mockAdaptor struct {
	adjustReturn int
}

func (m *mockAdaptor) Init(_ *relaycommon.RelayInfo) {}
func (m *mockAdaptor) FetchTask(string, string, *model.Task, string) (*http.Response, error) {
	return nil, nil
}
func (m *mockAdaptor) ParseTaskResult(*model.Task, *http.Response, []byte) (*relaycommon.TaskInfo, error) {
	return nil, nil
}
func (m *mockAdaptor) AdjustBillingOnComplete(_ *model.Task, _ *relaycommon.TaskInfo) int {
	return m.adjustReturn
}

// ===========================================================================
// PerCallBilling tests — settleTaskBillingOnComplete
// ===========================================================================

func TestSettle_PerCallBilling_SkipsAdaptorAdjust(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, tokenID, channelID = 30, 30, 30
	const initQuota, preConsumed = 10000, 5000
	const tokenRemain = 8000

	seedUser(t, userID, initQuota)
	seedToken(t, tokenID, userID, "sk-percall-adaptor", tokenRemain)
	seedChannel(t, channelID)

	task := makeTask(userID, channelID, preConsumed, tokenID, BillingSourceWallet, 0)
	task.PrivateData.BillingContext.PerCallBilling = true

	adaptor := &mockAdaptor{adjustReturn: 2000}
	taskResult := &relaycommon.TaskInfo{Status: model.TaskStatusSuccess}

	settleTaskBillingOnComplete(ctx, adaptor, task, taskResult)

	// Per-call: no adjustment despite adaptor returning 2000
	assert.EqualValues(t, initQuota, getUserQuota(t, userID))
	assert.Equal(t, tokenRemain, getTokenRemainQuota(t, tokenID))
	assert.Equal(t, preConsumed, task.Quota)
	assert.Equal(t, int64(0), countLogs(t))
}

func TestSettle_PerCallBilling_RequiresSecondsPriceRatio(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, tokenID, channelID = 34, 34, 34
	const initQuota, preConsumed = 10000, 50
	const tokenRemain = 8000

	seedUser(t, userID, initQuota)
	seedToken(t, tokenID, userID, "sk-percall-no-seconds-ratio", tokenRemain)
	seedChannel(t, channelID)
	seedChargedAccounting(t, userID, channelID, tokenID, preConsumed, 1)

	task := makeTask(userID, channelID, preConsumed, tokenID, BillingSourceWallet, 0)
	task.PrivateData.BillingContext.PerCallBilling = true
	task.PrivateData.BillingContext.ModelPrice = 0.00002

	settleTaskBillingOnComplete(ctx, &mockAdaptor{}, task, &relaycommon.TaskInfo{
		Status:     model.TaskStatusSuccess,
		UsageFacts: map[string]any{"seconds": float64(10)},
	})

	assert.EqualValues(t, initQuota, getUserQuota(t, userID))
	assert.Equal(t, tokenRemain, getTokenRemainQuota(t, tokenID))
	assert.Equal(t, preConsumed, task.Quota)
}

func TestSettle_PerCallBilling_SkipsTotalTokens(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, tokenID, channelID = 31, 31, 31
	const initQuota, preConsumed = 10000, 4000
	const tokenRemain = 7000

	seedUser(t, userID, initQuota)
	seedToken(t, tokenID, userID, "sk-percall-tokens", tokenRemain)
	seedChannel(t, channelID)

	task := makeTask(userID, channelID, preConsumed, tokenID, BillingSourceWallet, 0)
	task.PrivateData.BillingContext.PerCallBilling = true

	adaptor := &mockAdaptor{adjustReturn: 0}
	taskResult := &relaycommon.TaskInfo{Status: model.TaskStatusSuccess, TotalTokens: 9999}

	settleTaskBillingOnComplete(ctx, adaptor, task, taskResult)

	// Per-call: no recalculation by tokens
	assert.EqualValues(t, initQuota, getUserQuota(t, userID))
	assert.Equal(t, tokenRemain, getTokenRemainQuota(t, tokenID))
	assert.Equal(t, preConsumed, task.Quota)
	assert.Equal(t, int64(0), countLogs(t))
}

func TestSettle_PerCallBilling_UsesCompletionSeconds(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, tokenID, channelID = 33, 33, 33
	const initQuota, preConsumed = 10000, 50
	const tokenRemain = 8000

	seedUser(t, userID, initQuota)
	seedToken(t, tokenID, userID, "sk-percall-seconds", tokenRemain)
	seedChannel(t, channelID)
	seedChargedAccounting(t, userID, channelID, tokenID, preConsumed, 1)

	task := makeTask(userID, channelID, preConsumed, tokenID, BillingSourceWallet, 0)
	task.PrivateData.BillingContext.PerCallBilling = true
	task.PrivateData.BillingContext.ModelPrice = 0.00002
	task.PrivateData.BillingContext.OtherRatios = map[string]float64{"seconds": 5}

	settleTaskBillingOnComplete(ctx, &mockAdaptor{}, task, &relaycommon.TaskInfo{
		Status:     model.TaskStatusSuccess,
		UsageFacts: map[string]any{"seconds": float64(10)},
	})

	assert.EqualValues(t, initQuota-50, getUserQuota(t, userID))
	assert.Equal(t, tokenRemain-50, getTokenRemainQuota(t, tokenID))
	assert.Equal(t, 100, task.Quota)
}

func TestSettle_NonPerCallBilling_AppliesAdaptorAdjustment(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, tokenID, channelID = 32, 32, 32
	const initQuota, preConsumed = 10000, 5000
	const adaptorQuota = 3000
	const tokenRemain = 8000

	seedUser(t, userID, initQuota)
	seedToken(t, tokenID, userID, "sk-nonpercall-adj", tokenRemain)
	seedChannel(t, channelID)

	task := makeTask(userID, channelID, preConsumed, tokenID, BillingSourceWallet, 0)
	// PerCallBilling defaults to false

	adaptor := &mockAdaptor{adjustReturn: adaptorQuota}
	taskResult := &relaycommon.TaskInfo{Status: model.TaskStatusSuccess}

	settleTaskBillingOnComplete(ctx, adaptor, task, taskResult)

	// Non-per-call: adaptor adjustment applies (refund 2000)
	assert.EqualValues(t, initQuota+(preConsumed-adaptorQuota), getUserQuota(t, userID))
	assert.Equal(t, tokenRemain+(preConsumed-adaptorQuota), getTokenRemainQuota(t, tokenID))
	assert.Equal(t, adaptorQuota, task.Quota)

	log := getLastLog(t)
	require.NotNil(t, log)
	assert.Equal(t, model.LogTypeRefund, log.Type)
}

func TestSettle_NonPerCallBilling_DoesNotMultiplySecondsInTokenSettlement(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, tokenID, channelID = 35, 35, 35
	const initQuota, preConsumed = 10000, 100
	const tokenRemain = 8000

	seedUser(t, userID, initQuota)
	seedToken(t, tokenID, userID, "sk-token-seconds", tokenRemain)
	seedChannel(t, channelID)

	task := makeTask(userID, channelID, preConsumed, tokenID, BillingSourceWallet, 0)
	task.PrivateData.BillingContext.ModelRatio = 2
	task.PrivateData.BillingContext.OtherRatios = map[string]float64{"seconds": 5, "video_input_ratio": 2}

	settleTaskBillingOnComplete(ctx, &mockAdaptor{}, task, &relaycommon.TaskInfo{
		Status:      model.TaskStatusSuccess,
		TotalTokens: 10,
	})

	// 10 tokens × model ratio 2 × input-video ratio 2 = 40;
	// seconds is only a pre-consume multiplier and must not be applied again.
	assert.EqualValues(t, initQuota+60, getUserQuota(t, userID))
	assert.Equal(t, tokenRemain+60, getTokenRemainQuota(t, tokenID))
	assert.Equal(t, 40, task.Quota)
}

func callTaskAccounting(t *testing.T, info *relaycommon.RelayInfo, task *model.Task) *model.Log {
	t.Helper()
	task.Action = info.Action
	task.PrivateData.AccountingRequired = true
	task.PrivateData.AccountingState = model.TaskAccountingStatePending
	if task.PrivateData.AccountingContext == nil {
		task.PrivateData.AccountingContext = &model.TaskAccountingContext{RequestPath: "/v1/videos", TokenName: "test_token"}
	}
	task.PrivateData.BillingContext = &model.TaskBillingContext{
		PerCallBilling: task.PrivateData.BillingContext.PerCallBilling,
		ModelPrice:     info.PriceData.ModelPrice, GroupRatio: info.PriceData.GroupRatioInfo.GroupRatio,
		OtherRatios: info.PriceData.OtherRatios(), TieredSnapshot: info.TieredBillingSnapshot,
	}
	require.NoError(t, model.DB.Create(task).Error)
	payload, err := common.Marshal(TaskAccountingPayload{TaskID: task.ID})
	require.NoError(t, err)
	event := model.KKAIOutboxEvent{Payload: string(payload)}
	handler := TaskAccountingHandler{}
	require.NoError(t, handler.Handle(context.Background(), event))
	require.NoError(t, handler.Handle(context.Background(), event))
	assert.EqualValues(t, 1, countLogs(t), "repeated accounting delivers one log")
	log := getLastLog(t)
	require.NotNil(t, log)
	return log
}

func TestLogTaskConsumptionIncludesTieredSnapshotUsageFacts(t *testing.T) {
	truncate(t)
	const userID, channelID = 40, 40
	seedUser(t, userID, 10_000)
	seedChannel(t, channelID)

	expression := `tier("720P", u("seconds") * 5)`
	task := makeTask(userID, channelID, 100, 0, BillingSourceWallet, 0)
	info := &relaycommon.RelayInfo{
		UserId:          userID,
		TokenId:         0,
		OriginModelName: "wan2.5-i2v-preview",
		UsingGroup:      "default",
		ChannelMeta:     &relaycommon.ChannelMeta{ChannelId: channelID},
		TaskRelayInfo:   &relaycommon.TaskRelayInfo{Action: "GENERATE"},
		PriceData: types.PriceData{
			ModelPrice:     0.02,
			Quota:          100,
			GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1},
		},
		TieredBillingSnapshot: &billingexpr.BillingSnapshot{
			ExprString:    expression,
			EstimatedTier: "720P",
			UsageFacts: map[string]any{
				"resolution": "720P",
				"seconds":    5,
			},
		},
	}

	log := callTaskAccounting(t, info, task)

	var other map[string]any
	require.NoError(t, common.UnmarshalJsonStr(log.Other, &other))
	assert.Equal(t, "tiered_expr", other["billing_mode"])
	assert.Equal(t, base64.StdEncoding.EncodeToString([]byte(expression)), other["expr_b64"])
	assert.Equal(t, "720P", other["matched_tier"])
	facts, ok := other["usage_facts"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "720P", facts["resolution"])
	assert.Equal(t, float64(5), facts["seconds"])
	assert.NotContains(t, other, "resolution")
	assert.NotContains(t, other, "seconds")
	assert.Contains(t, log.Content, "Billing parameters: ")
	assert.Contains(t, log.Content, "resolution: 720P")
	assert.Contains(t, log.Content, "seconds: 5")
}

func TestLogTaskConsumptionWithoutSnapshotKeepsRatioMode(t *testing.T) {
	truncate(t)
	const userID, channelID = 41, 41
	seedUser(t, userID, 10_000)
	seedChannel(t, channelID)

	priceData := types.PriceData{
		ModelPrice:     0.02,
		Quota:          100,
		GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1},
	}
	priceData.AddOtherRatio("size", 2)
	task := makeTask(userID, channelID, 100, 0, BillingSourceWallet, 0)
	info := &relaycommon.RelayInfo{
		UserId:          userID,
		TokenId:         0,
		OriginModelName: "test-model",
		UsingGroup:      "default",
		ChannelMeta:     &relaycommon.ChannelMeta{ChannelId: channelID},
		TaskRelayInfo:   &relaycommon.TaskRelayInfo{Action: "GENERATE"},
		PriceData:       priceData,
	}

	log := callTaskAccounting(t, info, task)

	var other map[string]any
	require.NoError(t, common.UnmarshalJsonStr(log.Other, &other))
	assert.Equal(t, true, other["is_task"])
	assert.Equal(t, "/v1/videos", other["request_path"])
	assert.NotContains(t, other, "billing_mode")
	assert.NotContains(t, other, "expr_b64")
	assert.NotContains(t, other, "matched_tier")
	assert.NotContains(t, other, "usage_facts")
	assert.Equal(t, "Action GENERATE, Billing parameters: size: 2.00", log.Content)
	// The web console renders content_parts in the viewer's language; content
	// keeps the English text.
	assert.Equal(t, []any{
		map[string]any{"key": "Action {{action}}", "params": map[string]any{"action": "GENERATE"}},
		map[string]any{"key": "Billing parameters: {{params}}", "params": map[string]any{"params": "size: 2.00"}},
	}, other["content_parts"])
}

func TestLogTaskConsumptionMarksInlineResultsAndDiscardedArtifacts(t *testing.T) {
	for _, tc := range []struct {
		name               string
		status             model.TaskStatus
		discarded          bool
		wantSync, wantKept bool
	}{
		{"asynchronous job", model.TaskStatusNotStart, false, false, true},
		{"immediate result on a discarding route", model.TaskStatusSuccess, true, true, false},
		{"openai image request waits for an asynchronous upstream task", model.TaskStatusNotStart, false, true, true},
		{"immediate failure", model.TaskStatusFailure, false, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			truncate(t)
			const userID, channelID = 43, 43
			seedUser(t, userID, 10_000)
			seedChannel(t, channelID)
			task := makeTask(userID, channelID, 100, 0, BillingSourceWallet, 0)
			task.Status = tc.status
			task.PrivateData.ResultDiscarded = tc.discarded
			info := &relaycommon.RelayInfo{
				UserId: userID, OriginModelName: "qwen-image-plus", UsingGroup: "default",
				ChannelMeta:   &relaycommon.ChannelMeta{ChannelId: channelID},
				TaskRelayInfo: &relaycommon.TaskRelayInfo{Action: "text_to_image"},
				PriceData:     types.PriceData{ModelPrice: 0.03, Quota: 100, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}},
			}
			task.PrivateData.AccountingContext = &model.TaskAccountingContext{RequestPath: "/v1/images/generations", TokenName: "test_token"}
			task.PrivateData.SubmissionInline = tc.wantSync
			log := callTaskAccounting(t, info, task)
			var other map[string]any
			require.NoError(t, common.UnmarshalJsonStr(log.Other, &other))
			assert.Equal(t, true, other["is_task"])
			if tc.wantSync {
				assert.Equal(t, true, other["task_sync"])
			} else {
				assert.NotContains(t, other, "task_sync")
			}
			if tc.wantKept {
				assert.NotContains(t, other, "result_discarded")
			} else {
				assert.Equal(t, true, other["result_discarded"])
			}
		})
	}
}

func TestRecalculate_RejectsNegativeActualQuota(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, preConsumed = 34, 5000
	const initQuota = 10000
	seedUser(t, userID, initQuota)
	task := makeTask(userID, 0, preConsumed, 0, BillingSourceWallet, 0)

	RecalculateTaskQuota(ctx, task, -1, common.NewMessage("invalid negative actual"))

	assert.EqualValues(t, initQuota, getUserQuota(t, userID))
	assert.Equal(t, preConsumed, task.Quota)
	assert.Equal(t, int64(0), countLogs(t))
}

func TestTaskAccountingPreservesPerCallBillingUnits(t *testing.T) {
	for _, tc := range []struct {
		name    string
		seconds float64
		want    string
	}{
		{"request", 0, "Billed per request"},
		{"second", 5, "Billed per second"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			truncate(t)
			seedUser(t, 45, 10_000)
			seedChannel(t, 45)
			task := makeTask(45, 45, 100, 0, BillingSourceWallet, 0)
			task.PrivateData.BillingContext.PerCallBilling = true
			price := types.PriceData{ModelPrice: 0.02, Quota: 100, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}}
			if tc.seconds > 0 {
				price.AddOtherRatio("seconds", tc.seconds)
			}
			info := &relaycommon.RelayInfo{TaskRelayInfo: &relaycommon.TaskRelayInfo{Action: "GENERATE"}, PriceData: price}
			log := callTaskAccounting(t, info, task)
			assert.Equal(t, "Action GENERATE, "+tc.want, log.Content)
			var other map[string]any
			require.NoError(t, common.UnmarshalJsonStr(log.Other, &other))
			assert.Contains(t, other["content_parts"], map[string]any{"key": tc.want})
			assert.Equal(t, tc.name, other["billing_unit"])
		})
	}
}
