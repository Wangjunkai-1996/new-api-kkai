package model

import (
	"context"
	"encoding/json"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

func TestMain(m *testing.M) {
	var db *gorm.DB
	var err error
	cleanup := func() {}
	databaseType := common.DatabaseTypeSQLite
	if dsn := os.Getenv("TEST_AUTH_CACHE_POSTGRES_DSN"); dsn != "" {
		db, cleanup, err = openAuthCacheTestPostgres(dsn)
		databaseType = common.DatabaseTypePostgreSQL
	} else {
		db, err = gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	}
	if err != nil {
		panic("failed to open test db: " + err.Error())
	}
	DB = db
	LOG_DB = db

	common.SetDatabaseTypes(databaseType, databaseType)
	common.RedisEnabled = false
	common.BatchUpdateEnabled = false
	common.LogConsumeEnabled = true
	initCol()

	sqlDB, err := db.DB()
	if err != nil {
		panic("failed to get sql.DB: " + err.Error())
	}
	sqlDB.SetMaxOpenConns(1)

	if err := db.AutoMigrate(
		&Task{},
		&User{},
		&Token{},
		&Log{},
		&Channel{},
		&QuotaData{},
		&Ability{},
		&TopUp{},
		&SubscriptionPlan{},
		&SubscriptionOrder{},
		&UserSubscription{},
		&UserOAuthBinding{},
		&PerfMetric{},
		&SystemInstance{},
		&SystemTask{},
		&SystemTaskLock{},
		&KKAIOutboxEvent{},
	); err != nil {
		panic("failed to migrate: " + err.Error())
	}

	code := m.Run()
	cleanup()
	os.Exit(code)
}

func truncateTables(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		DB.Exec("DELETE FROM tasks")
		DB.Exec("DELETE FROM users")
		DB.Exec("DELETE FROM tokens")
		DB.Exec("DELETE FROM logs")
		DB.Exec("DELETE FROM channels")
		DB.Exec("DELETE FROM quota_data")
		DB.Exec("DELETE FROM abilities")
		DB.Exec("DELETE FROM top_ups")
		DB.Exec("DELETE FROM subscription_orders")
		DB.Exec("DELETE FROM subscription_plans")
		DB.Exec("DELETE FROM user_subscriptions")
		DB.Exec("DELETE FROM user_oauth_bindings")
		DB.Exec("DELETE FROM perf_metrics")
		DB.Exec("DELETE FROM system_instances")
		DB.Exec("DELETE FROM system_task_locks")
		DB.Exec("DELETE FROM system_tasks")
		DB.Exec("DELETE FROM kkai_outbox")
	})
}

func insertTask(t *testing.T, task *Task) {
	t.Helper()
	task.CreatedAt = time.Now().Unix()
	task.UpdatedAt = time.Now().Unix()
	require.NoError(t, DB.Create(task).Error)
}

func TestUnfinishedTaskQueriesDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			var driver gorm.Dialector
			switch dialect {
			case "sqlite":
				driver = sqlite.Open(":memory:")
			case "mysql":
				dsn := os.Getenv("TEST_MYSQL_DSN")
				if dsn == "" {
					t.Skip("TEST_MYSQL_DSN is not configured")
				}
				driver = mysql.Open(dsn)
			case "postgres":
				dsn := os.Getenv("TEST_POSTGRES_DSN")
				if dsn == "" {
					t.Skip("TEST_POSTGRES_DSN is not configured")
				}
				driver = postgres.Open(dsn)
			}
			db, err := gorm.Open(driver, &gorm.Config{NamingStrategy: schema.NamingStrategy{TablePrefix: "task_polling_test_"}})
			require.NoError(t, err)
			sqlDB, err := db.DB()
			require.NoError(t, err)
			sqlDB.SetMaxOpenConns(1)
			previousDB := DB
			DB = db
			t.Cleanup(func() {
				DB = previousDB
				assert.NoError(t, db.Migrator().DropTable(&Task{}))
				assert.NoError(t, sqlDB.Close())
			})
			require.NoError(t, db.AutoMigrate(&Task{}))
			var version string
			versionQuery := "SELECT version()"
			if dialect == "sqlite" {
				versionQuery = "SELECT sqlite_version()"
			}
			require.NoError(t, db.Raw(versionQuery).Scan(&version).Error)
			t.Logf("database version: %s", version)
			assert.False(t, HasUnfinishedSyncTasks())

			const cutoff int64 = 1_800_000_000
			for _, status := range []TaskStatus{"", TaskStatusNotStart, TaskStatusSubmitted, TaskStatusQueued, TaskStatusInProgress, TaskStatusUnknown, TaskStatusSuccess, TaskStatusFailure} {
				for _, progress := range []string{"99%", "100%"} {
					t.Run(string(status)+"/"+progress, func(t *testing.T) {
						task := &Task{TaskID: "query_candidate", Status: status, Progress: progress, SubmitTime: cutoff - 1}
						insertTask(t, task)
						t.Cleanup(func() { assert.NoError(t, db.Delete(task).Error) })
						unfinished := status != TaskStatusSuccess && status != TaskStatusFailure
						pollable := unfinished && !(status == TaskStatusUnknown && progress == "100%")
						assert.Equal(t, pollable, HasUnfinishedSyncTasks())
						if pollable {
							require.Len(t, GetAllUnFinishSyncTasks(1), 1)
							assert.Equal(t, task.ID, GetAllUnFinishSyncTasks(1)[0].ID)
						} else {
							assert.Empty(t, GetAllUnFinishSyncTasks(1))
						}
						if unfinished && status != TaskStatusUnknown {
							require.Len(t, GetTimedOutUnfinishedTasks(cutoff, 1), 1)
							assert.Equal(t, task.ID, GetTimedOutUnfinishedTasks(cutoff, 1)[0].ID)
						} else {
							assert.Empty(t, GetTimedOutUnfinishedTasks(cutoff, 1))
						}
						require.NoError(t, db.Model(task).Update("submit_time", cutoff).Error)
						assert.Empty(t, GetTimedOutUnfinishedTasks(cutoff, 1), "the timeout cutoff is exclusive")
						assert.Equal(t, pollable, HasUnfinishedSyncTasks())
					})
				}
			}
		})
	}
}

func TestGetTaskForProtocolObservationScopesOwnerAndPlatform(t *testing.T) {
	truncateTables(t)
	task := &Task{
		TaskID:   "task_protocol_scope",
		UserId:   7,
		Platform: "plugin-a",
		Status:   TaskStatusInProgress,
	}
	insertTask(t, task)

	got, exists, err := GetTaskForProtocolObservation(context.Background(), 7, "plugin-a", task.TaskID)
	require.NoError(t, err)
	require.True(t, exists)
	assert.Equal(t, task.ID, got.ID)

	for _, query := range []struct {
		userID   int
		platform string
	}{
		{userID: 8, platform: "plugin-a"},
		{userID: 7, platform: "plugin-b"},
	} {
		got, exists, err = GetTaskForProtocolObservation(context.Background(), query.userID, constant.TaskPlatform(query.platform), task.TaskID)
		require.NoError(t, err)
		assert.False(t, exists)
		assert.Nil(t, got)
	}

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, err = GetTaskForProtocolObservation(cancelled, 7, "plugin-a", task.TaskID)
	require.ErrorIs(t, err, context.Canceled)
}

// ---------------------------------------------------------------------------
// Snapshot / Equal — pure logic tests (no DB)
// ---------------------------------------------------------------------------

func TestSnapshotEqual_Same(t *testing.T) {
	s := taskSnapshot{
		Status:     TaskStatusInProgress,
		Progress:   "50%",
		StartTime:  1000,
		FinishTime: 0,
		FailReason: "",
		ResultURL:  "",
		Data:       json.RawMessage(`{"key":"value"}`),
	}
	assert.True(t, s.Equal(s))
}

func TestSnapshotEqual_DifferentStatus(t *testing.T) {
	a := taskSnapshot{Status: TaskStatusInProgress, Data: json.RawMessage(`{}`)}
	b := taskSnapshot{Status: TaskStatusSuccess, Data: json.RawMessage(`{}`)}
	assert.False(t, a.Equal(b))
}

func TestSnapshotEqual_DifferentProgress(t *testing.T) {
	a := taskSnapshot{Status: TaskStatusInProgress, Progress: "30%", Data: json.RawMessage(`{}`)}
	b := taskSnapshot{Status: TaskStatusInProgress, Progress: "60%", Data: json.RawMessage(`{}`)}
	assert.False(t, a.Equal(b))
}

func TestSnapshotEqual_DifferentData(t *testing.T) {
	a := taskSnapshot{Status: TaskStatusInProgress, Data: json.RawMessage(`{"a":1}`)}
	b := taskSnapshot{Status: TaskStatusInProgress, Data: json.RawMessage(`{"a":2}`)}
	assert.False(t, a.Equal(b))
}

func TestSnapshotEqual_NilVsEmpty(t *testing.T) {
	a := taskSnapshot{Status: TaskStatusInProgress, Data: nil}
	b := taskSnapshot{Status: TaskStatusInProgress, Data: json.RawMessage{}}
	// bytes.Equal(nil, []byte{}) == true
	assert.True(t, a.Equal(b))
}

func TestSnapshot_Roundtrip(t *testing.T) {
	task := &Task{
		Status:     TaskStatusInProgress,
		Progress:   "42%",
		StartTime:  1234,
		FinishTime: 5678,
		FailReason: "timeout",
		PrivateData: TaskPrivateData{
			ResultURL: "https://example.com/result.mp4",
		},
		Data: json.RawMessage(`{"model":"test-model"}`),
	}
	snap := task.Snapshot()
	assert.Equal(t, task.Status, snap.Status)
	assert.Equal(t, task.Progress, snap.Progress)
	assert.Equal(t, task.StartTime, snap.StartTime)
	assert.Equal(t, task.FinishTime, snap.FinishTime)
	assert.Equal(t, task.FailReason, snap.FailReason)
	assert.Equal(t, task.PrivateData.ResultURL, snap.ResultURL)
	assert.JSONEq(t, string(task.Data), string(snap.Data))
}

// ---------------------------------------------------------------------------
// UpdateWithStatus CAS — DB integration tests
// ---------------------------------------------------------------------------

func TestUpdateWithStatus_Win(t *testing.T) {
	truncateTables(t)

	task := &Task{
		TaskID:   "task_cas_win",
		Status:   TaskStatusInProgress,
		Progress: "50%",
		Data:     json.RawMessage(`{}`),
	}
	insertTask(t, task)

	task.Status = TaskStatusSuccess
	task.Progress = "100%"
	won, err := task.UpdateWithStatus(TaskStatusInProgress)
	require.NoError(t, err)
	assert.True(t, won)

	var reloaded Task
	require.NoError(t, DB.First(&reloaded, task.ID).Error)
	assert.EqualValues(t, TaskStatusSuccess, reloaded.Status)
	assert.Equal(t, "100%", reloaded.Progress)
}

func TestUpdateWithStatus_Lose(t *testing.T) {
	truncateTables(t)

	task := &Task{
		TaskID: "task_cas_lose",
		Status: TaskStatusFailure,
		Data:   json.RawMessage(`{}`),
	}
	insertTask(t, task)

	task.Status = TaskStatusSuccess
	won, err := task.UpdateWithStatus(TaskStatusInProgress) // wrong fromStatus
	require.NoError(t, err)
	assert.False(t, won)

	var reloaded Task
	require.NoError(t, DB.First(&reloaded, task.ID).Error)
	assert.EqualValues(t, TaskStatusFailure, reloaded.Status) // unchanged
}

func TestUpdateWithStatus_ConcurrentWinner(t *testing.T) {
	truncateTables(t)

	task := &Task{
		TaskID: "task_cas_race",
		Status: TaskStatusInProgress,
		Quota:  1000,
		Data:   json.RawMessage(`{}`),
	}
	insertTask(t, task)

	const goroutines = 5
	wins := make([]bool, goroutines)
	var wg sync.WaitGroup
	wg.Add(goroutines)

	for i := 0; i < goroutines; i++ {
		go func(idx int) {
			defer wg.Done()
			t := &Task{}
			*t = Task{
				ID:       task.ID,
				TaskID:   task.TaskID,
				Status:   TaskStatusSuccess,
				Progress: "100%",
				Quota:    task.Quota,
				Data:     json.RawMessage(`{}`),
			}
			t.CreatedAt = task.CreatedAt
			t.UpdatedAt = time.Now().Unix()
			won, err := t.UpdateWithStatus(TaskStatusInProgress)
			if err == nil {
				wins[idx] = won
			}
		}(i)
	}
	wg.Wait()

	winCount := 0
	for _, w := range wins {
		if w {
			winCount++
		}
	}
	assert.Equal(t, 1, winCount, "exactly one goroutine should win the CAS")
}

func TestUpdateWithStatusPreservingBillingDoesNotOverwriteConcurrentSettlement(t *testing.T) {
	truncateTables(t)

	targetQuota := 150
	task := &Task{
		TaskID:   "task_billing_cas",
		Status:   TaskStatusSubmitted,
		Progress: "10%",
		Quota:    100,
		PrivateData: TaskPrivateData{
			ResultURL:    "",
			BillingState: TaskBillingStateAccepted,
			TokenQuota:   100,
			TokenBilling: true,
			TargetQuota:  &targetQuota,
			BillingContext: &TaskBillingContext{
				OriginModelName: "frozen-model",
				MaxQuota:        &targetQuota,
			},
		},
		Data: json.RawMessage(`{"id":"upstream"}`),
	}
	insertTask(t, task)
	stalePollerTask := *task
	staleSnapshot := stalePollerTask.Snapshot()

	settledTask := *task
	settledTask.Quota = targetQuota
	settledTask.PrivateData.TokenQuota = targetQuota
	settledTask.PrivateData.TargetQuota = nil
	require.NoError(t, DB.Save(&settledTask).Error)

	stalePollerTask.Status = TaskStatusSuccess
	stalePollerTask.Progress = "100%"
	stalePollerTask.PrivateData.ResultURL = "https://example.com/result.mp4"
	stalePollerTask.PrivateData.ArchiveSource = "data:video/mp4;base64,dmlkZW8="
	won, err := stalePollerTask.UpdateWithStatusPreservingBilling(staleSnapshot)
	require.NoError(t, err)
	require.True(t, won)

	var reloaded Task
	require.NoError(t, DB.First(&reloaded, task.ID).Error)
	assert.EqualValues(t, TaskStatusSuccess, reloaded.Status)
	assert.Equal(t, "100%", reloaded.Progress)
	assert.Equal(t, targetQuota, reloaded.Quota)
	assert.Equal(t, targetQuota, reloaded.PrivateData.TokenQuota)
	assert.Nil(t, reloaded.PrivateData.TargetQuota)
	assert.Equal(t, TaskBillingStateAccepted, reloaded.PrivateData.BillingState)
	assert.Equal(t, "https://example.com/result.mp4", reloaded.PrivateData.ResultURL)
	assert.Equal(t, "data:video/mp4;base64,dmlkZW8=", reloaded.PrivateData.ArchiveSource)
}

func TestUpdateWithStatusPreservingBillingRejectsStaleSameStatusPoller(t *testing.T) {
	truncateTables(t)

	task := &Task{
		TaskID:   "task_same_status_stale",
		Status:   TaskStatusInProgress,
		Progress: "10%",
		Data:     json.RawMessage(`{"frame":"initial"}`),
	}
	insertTask(t, task)
	initialSnapshot := task.Snapshot()
	newerPoller := *task
	stalePoller := *task

	newerPoller.Progress = "60%"
	newerPoller.PrivateData.ResultURL = "https://example.com/new.mp4"
	newerPoller.Data = json.RawMessage(`{"frame":"new"}`)
	won, err := newerPoller.UpdateWithStatusPreservingBilling(initialSnapshot)
	require.NoError(t, err)
	require.True(t, won)

	stalePoller.Progress = "30%"
	stalePoller.PrivateData.ResultURL = "https://example.com/stale.mp4"
	stalePoller.Data = json.RawMessage(`{"frame":"stale"}`)
	won, err = stalePoller.UpdateWithStatusPreservingBilling(initialSnapshot)
	require.NoError(t, err)
	assert.False(t, won)

	var reloaded Task
	require.NoError(t, DB.First(&reloaded, task.ID).Error)
	assert.Equal(t, "60%", reloaded.Progress)
	assert.Equal(t, "https://example.com/new.mp4", reloaded.PrivateData.ResultURL)
	assert.JSONEq(t, `{"frame":"new"}`, string(reloaded.Data))

	currentSnapshot := reloaded.Snapshot()
	reloaded.Progress = "40%"
	won, err = reloaded.UpdateWithStatusPreservingBilling(currentSnapshot)
	require.NoError(t, err)
	assert.False(t, won, "a fresh same-status poll must not move percentage backwards")
}

func TestFailTaskBeforeSubmissionRefusesLiveDispatcher(t *testing.T) {
	truncateTables(t)

	task := &Task{
		TaskID:   "task_live_dispatcher",
		Status:   TaskStatusNotStart,
		Progress: "0%",
		Quota:    100,
		PrivateData: TaskPrivateData{
			BillingState: TaskBillingStateDispatching,
			TokenQuota:   100,
			TokenBilling: true,
		},
		Data: json.RawMessage(`{}`),
	}
	insertTask(t, task)

	updated, failed, err := FailTaskBeforeSubmission(nil, task.ID, "task submission failed")
	require.NoError(t, err)
	require.NotNil(t, updated)
	assert.False(t, failed)
	assert.Equal(t, TaskBillingStateDispatching, updated.PrivateData.BillingState)
	assert.EqualValues(t, TaskStatusNotStart, updated.Status)

	var reloaded Task
	require.NoError(t, DB.First(&reloaded, task.ID).Error)
	assert.Equal(t, TaskBillingStateDispatching, reloaded.PrivateData.BillingState)
	assert.EqualValues(t, TaskStatusNotStart, reloaded.Status)
}

func TestMarkTaskSubmissionAmbiguousPreservesBillingSnapshot(t *testing.T) {
	truncateTables(t)

	targetQuota := 120
	maxQuota := 150
	task := &Task{
		TaskID:   "task_ambiguous_submission",
		Status:   TaskStatusNotStart,
		Progress: "0%",
		Quota:    100,
		PrivateData: TaskPrivateData{
			BillingState: TaskBillingStateDispatching,
			TokenQuota:   100,
			TokenBilling: true,
			BillingContext: &TaskBillingContext{
				OriginModelName: "frozen-model",
				MaxQuota:        &maxQuota,
				OtherRatios:     map[string]float64{"duration": 2},
			},
		},
		Data: json.RawMessage(`{"request":"snapshot"}`),
	}
	insertTask(t, task)

	markedTask, marked, err := MarkTaskSubmissionAmbiguous(nil, task.ID, TaskSubmissionAmbiguity{
		Reason:      "upstream response was lost",
		TargetQuota: &targetQuota,
	})
	require.NoError(t, err)
	require.True(t, marked)
	require.NotNil(t, markedTask)
	assert.EqualValues(t, TaskStatusUnknown, markedTask.Status)
	assert.Equal(t, "100%", markedTask.Progress)
	assert.Equal(t, "upstream response was lost", markedTask.FailReason)
	assert.NotZero(t, markedTask.FinishTime)
	assert.Equal(t, TaskBillingStateAmbiguous, markedTask.PrivateData.BillingState)
	assert.True(t, markedTask.PrivateData.AccountingRequired)
	assert.Equal(t, TaskAccountingStatePending, markedTask.PrivateData.AccountingState)
	require.NotNil(t, markedTask.PrivateData.TargetQuota)
	assert.Equal(t, targetQuota, *markedTask.PrivateData.TargetQuota)
	assert.Equal(t, 100, markedTask.Quota)
	assert.Equal(t, 100, markedTask.PrivateData.TokenQuota)
	assert.True(t, markedTask.PrivateData.TokenBilling)
	require.NotNil(t, markedTask.PrivateData.BillingContext)
	assert.Equal(t, maxQuota, *markedTask.PrivateData.BillingContext.MaxQuota)
	assert.Equal(t, 2.0, markedTask.PrivateData.BillingContext.OtherRatios["duration"])
	assert.JSONEq(t, `{"request":"snapshot"}`, string(markedTask.Data))

	firstFinishTime := markedTask.FinishTime
	markedTask, marked, err = MarkTaskSubmissionAmbiguous(nil, task.ID, TaskSubmissionAmbiguity{
		Reason: "retry must not replace the original reason",
	})
	require.NoError(t, err)
	require.True(t, marked)
	assert.Equal(t, firstFinishTime, markedTask.FinishTime)
	assert.Equal(t, "upstream response was lost", markedTask.FailReason)
	require.NotNil(t, markedTask.PrivateData.TargetQuota)
	assert.Equal(t, targetQuota, *markedTask.PrivateData.TargetQuota)
}

func TestMarkTaskSubmissionAmbiguousRefusesAcceptedTask(t *testing.T) {
	truncateTables(t)

	task := &Task{
		TaskID:   "task_already_accepted",
		Status:   TaskStatusSubmitted,
		Progress: "10%",
		Quota:    100,
		PrivateData: TaskPrivateData{
			BillingState:       TaskBillingStateAccepted,
			UpstreamTaskID:     "upstream-task",
			AccountingRequired: true,
			AccountingState:    TaskAccountingStatePending,
		},
		Data: json.RawMessage(`{"id":"upstream-task"}`),
	}
	insertTask(t, task)

	markedTask, marked, err := MarkTaskSubmissionAmbiguous(nil, task.ID, TaskSubmissionAmbiguity{
		Reason: "stale dispatcher",
	})
	require.NoError(t, err)
	require.NotNil(t, markedTask)
	assert.False(t, marked)
	assert.Equal(t, TaskBillingStateAccepted, markedTask.PrivateData.BillingState)
	assert.EqualValues(t, TaskStatusSubmitted, markedTask.Status)
	assert.Equal(t, "upstream-task", markedTask.PrivateData.UpstreamTaskID)
}

func TestPersistTaskSubmissionAcceptanceRefusesRecoveredTask(t *testing.T) {
	truncateTables(t)

	task := &Task{
		TaskID:   "task_recovered_before_acceptance",
		Status:   TaskStatusUnknown,
		Progress: "100%",
		Quota:    100,
		PrivateData: TaskPrivateData{
			BillingState: TaskBillingStateCompleted,
			TokenQuota:   100,
			TokenBilling: true,
			BillingContext: &TaskBillingContext{
				OriginModelName: "frozen-model",
			},
		},
		Data: json.RawMessage(`{}`),
	}
	insertTask(t, task)

	updated, accepted, err := PersistTaskSubmissionAcceptance(nil, task.ID, TaskSubmissionAcceptance{
		UpstreamTaskID: "late-upstream-id",
		TaskData:       json.RawMessage(`{"id":"late-upstream-id"}`),
		Status:         TaskStatusSubmitted,
		Progress:       "10%",
		TargetQuota:    100,
	})
	require.NoError(t, err)
	require.NotNil(t, updated)
	assert.False(t, accepted)
	assert.Equal(t, TaskBillingStateCompleted, updated.PrivateData.BillingState)
	assert.Empty(t, updated.PrivateData.UpstreamTaskID)
	assert.EqualValues(t, TaskStatusUnknown, updated.Status)

	var reloaded Task
	require.NoError(t, DB.First(&reloaded, task.ID).Error)
	assert.Equal(t, TaskBillingStateCompleted, reloaded.PrivateData.BillingState)
	assert.Empty(t, reloaded.PrivateData.UpstreamTaskID)
	assert.EqualValues(t, TaskStatusUnknown, reloaded.Status)
}

func TestPersistTaskSubmissionAcceptanceKeepsRequestPolicy(t *testing.T) {
	truncateTables(t)
	task := &Task{TaskID: "task_policy_acceptance", Status: TaskStatusNotStart, Quota: 100,
		PrivateData: TaskPrivateData{BillingState: TaskBillingStateDispatching}, Data: json.RawMessage(`{}`)}
	insertTask(t, task)
	audit := json.RawMessage(`[{"attempt":1,"channel_id":2,"decision":{"action":"success","reason":"request_completed","source":"upstream"}}]`)
	updated, accepted, err := PersistTaskSubmissionAcceptance(nil, task.ID, TaskSubmissionAcceptance{
		UpstreamTaskID: "upstream-policy", TaskData: json.RawMessage(`{"id":"upstream-policy"}`),
		Status: TaskStatusSubmitted, Progress: "10%", TargetQuota: 100, RequestPolicy: audit,
	})
	require.NoError(t, err)
	require.True(t, accepted)
	require.NotNil(t, updated)
	var reloaded Task
	require.NoError(t, DB.First(&reloaded, task.ID).Error)
	assert.JSONEq(t, string(audit), string(reloaded.PrivateData.RequestPolicy))
	assert.Equal(t, 100, reloaded.Quota, "audit persistence does not change the accepted charge")
	assert.Equal(t, TaskBillingStateAccepted, reloaded.PrivateData.BillingState)
}

func TestPersistTaskSubmissionAcceptanceRejectsDispatchingCredentialMismatch(t *testing.T) {
	truncateTables(t)
	task := &Task{
		TaskID:    "task_dispatching_credential_guard",
		Status:    TaskStatusSubmitted,
		ChannelId: 2,
		Quota:     100,
		PrivateData: TaskPrivateData{
			BillingState:     TaskBillingStateDispatching,
			UpstreamTaskID:   "upstream-dispatching",
			CredentialDigest: CredentialDigest("old-credential"),
		},
		Data: json.RawMessage(`{}`),
	}
	insertTask(t, task)

	updated, accepted, err := PersistTaskSubmissionAcceptance(nil, task.ID, TaskSubmissionAcceptance{
		UpstreamTaskID:   "upstream-dispatching",
		ChannelID:        2,
		CredentialDigest: CredentialDigest("new-credential"),
		Status:           TaskStatusSubmitted,
		TargetQuota:      100,
	})
	require.ErrorIs(t, err, ErrTaskBillingStateConflict)
	require.False(t, accepted)
	require.NotNil(t, updated)
	assert.Equal(t, TaskBillingStateDispatching, updated.PrivateData.BillingState)
	assert.Equal(t, CredentialDigest("old-credential"), updated.PrivateData.CredentialDigest)
}

func TestTaskAcceptanceBindsUnconfirmedReceiptToClaim(t *testing.T) {
	digest := CredentialDigest("winning-key")
	for _, path := range []struct {
		name, state string
		recover     bool
	}{
		{"direct", TaskBillingStateDispatching, false},
		{"recover dispatching", TaskBillingStateDispatching, true},
		{"recover ambiguous", TaskBillingStateAmbiguous, true},
		{"recover closed unknown", TaskBillingStateCompleted, true},
	} {
		t.Run(path.name, func(t *testing.T) {
			truncateTables(t)
			task := &Task{TaskID: "local", Status: TaskStatusUnknown, ChannelId: 7, Quota: 80,
				PrivateData: TaskPrivateData{BillingState: path.state, CredentialDigest: digest}}
			insertTask(t, task)
			accept := PersistTaskSubmissionAcceptance
			if path.recover {
				accept = RecoverTaskSubmissionAcceptance
			}
			for _, bad := range []TaskSubmissionAcceptance{
				{ChannelID: 8, CredentialDigest: digest}, {ChannelID: 7, CredentialDigest: CredentialDigest("other-key")},
				{ChannelID: 7}, {CredentialDigest: digest},
			} {
				bad.UpstreamTaskID, bad.Status = "shared-id", TaskStatusFailure
				_, applied, err := accept(t.Context(), task.ID, bad)
				require.ErrorIs(t, err, ErrTaskBillingStateConflict)
				require.False(t, applied)
			}
			var stored Task
			require.NoError(t, DB.First(&stored, task.ID).Error)
			assert.Equal(t, 7, stored.ChannelId)
			assert.Equal(t, path.state, stored.PrivateData.BillingState)
			assert.Equal(t, 80, stored.Quota)
			assert.Empty(t, stored.PrivateData.UpstreamTaskID)
			assert.Equal(t, digest, stored.PrivateData.CredentialDigest)
			good := TaskSubmissionAcceptance{ChannelID: 7, CredentialDigest: digest, UpstreamTaskID: "shared-id", Status: TaskStatusSubmitted, TargetQuota: 80}
			row, applied, err := accept(t.Context(), task.ID, good)
			require.NoError(t, err)
			require.True(t, applied)
			assert.EqualValues(t, TaskStatusSubmitted, row.Status)
			// A pre-digest replay may acknowledge the accepted row, but must
			// not replace the committed status, result or target.
			good.CredentialDigest, good.Status, good.TargetQuota = "", TaskStatusUnknown, 0
			row, applied, err = accept(t.Context(), task.ID, good)
			require.NoError(t, err)
			require.True(t, applied)
			assert.EqualValues(t, TaskStatusSubmitted, row.Status)
			require.NotNil(t, row.PrivateData.TargetQuota)
			assert.Equal(t, 80, *row.PrivateData.TargetQuota)
		})
	}
}

func TestTaskAcceptanceRecoversLegacyReceiptWithoutDigest(t *testing.T) {
	truncateTables(t)
	task := &Task{TaskID: "legacy", Status: TaskStatusUnknown, ChannelId: 7,
		PrivateData: TaskPrivateData{BillingState: TaskBillingStateAmbiguous, Key: "legacy-key"}}
	insertTask(t, task)
	receipt := TaskSubmissionAcceptance{ChannelID: 7, UpstreamTaskID: "job", Status: TaskStatusSubmitted, CredentialDigest: CredentialDigest("other-key")}
	_, applied, err := RecoverTaskSubmissionAcceptance(t.Context(), task.ID, receipt)
	require.ErrorIs(t, err, ErrTaskBillingStateConflict)
	require.False(t, applied)
	receipt.CredentialDigest = ""
	row, applied, err := RecoverTaskSubmissionAcceptance(t.Context(), task.ID, receipt)
	require.NoError(t, err)
	require.True(t, applied)
	assert.Equal(t, "legacy-key", row.PrivateData.Key)
	assert.Equal(t, "job", row.PrivateData.UpstreamTaskID)
}

func TestTaskClaimReplacesCredentialsAcrossRetries(t *testing.T) {
	truncateTables(t)
	task := &Task{TaskID: "retry", PrivateData: TaskPrivateData{BillingState: TaskBillingStateReserved}}
	insertTask(t, task)
	for _, attempt := range []TaskSubmissionAttempt{
		{ChannelID: 7, ChannelType: constant.ChannelTypeGemini, Credential: "original"},
		{ChannelID: 8, ChannelType: constant.ChannelTypeOpenAI, Credential: "next"},
		{ChannelID: 8, ChannelType: constant.ChannelTypeOpenAI},
	} {
		row, applied, err := ClaimTaskSubmission(t.Context(), task.ID, &attempt)
		require.NoError(t, err)
		require.True(t, applied)
		assert.Equal(t, CredentialDigest(attempt.Credential), row.PrivateData.CredentialDigest)
		if attempt.ChannelType == constant.ChannelTypeGemini {
			assert.Equal(t, attempt.Credential, row.PrivateData.Key)
		} else {
			assert.Empty(t, row.PrivateData.Key)
		}
		require.NoError(t, ResetTaskSubmissionClaim(t.Context(), row))
	}
}

func TestTaskSubmissionInlineFactSurvivesPersistenceWithoutPollingInference(t *testing.T) {
	if DB.Dialector.Name() != "postgres" {
		t.Skip("rc49 persistence regression uses PostgreSQL")
	}
	truncateTables(t)
	for _, inline := range []bool{false, true} {
		task := &Task{TaskID: map[bool]string{false: "async-result", true: "inline-result"}[inline], Status: TaskStatusNotStart, PrivateData: TaskPrivateData{BillingState: TaskBillingStateDispatching}}
		insertTask(t, task)
		status := TaskStatus(TaskStatusSubmitted)
		if inline {
			status = TaskStatusSuccess
		}
		accepted, won, err := PersistTaskSubmissionAcceptance(nil, task.ID, TaskSubmissionAcceptance{UpstreamTaskID: task.TaskID, Status: status, SubmissionInline: inline})
		require.NoError(t, err)
		require.True(t, won)
		if !inline {
			accepted.Status = TaskStatusSuccess
			won, err = accepted.UpdateWithStatus(TaskStatusSubmitted)
			require.NoError(t, err)
			require.True(t, won)
		}
		var stored Task
		require.NoError(t, DB.First(&stored, task.ID).Error)
		assert.EqualValues(t, TaskStatusSuccess, stored.Status)
		assert.Equal(t, inline, stored.PrivateData.SubmissionInline, "later successful polling cannot turn an async submission into an inline delivery")
	}
}
