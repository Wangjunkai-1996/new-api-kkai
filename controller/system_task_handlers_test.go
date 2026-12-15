package controller

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestSystemTaskCleanupRequiresExplicitRetentionAtExecution(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	setting := operation_setting.GetSystemTaskSetting()
	previousDB, previousDays := model.DB, setting.RetentionDays
	t.Cleanup(func() {
		model.DB, setting.RetentionDays = previousDB, previousDays
		require.NoError(t, sqlDB.Close())
	})
	model.DB = db
	require.NoError(t, db.AutoMigrate(&model.SystemTask{}, &model.SystemTaskLock{}, &model.Option{}))
	old := common.GetTimestamp() - 60*86400
	require.NoError(t, db.Create(&[]model.SystemTask{
		{TaskID: "older", Type: model.SystemTaskTypeChannelTest, Status: model.SystemTaskStatusSucceeded, UpdatedAt: old},
		{TaskID: "latest", Type: model.SystemTaskTypeChannelTest, Status: model.SystemTaskStatusSucceeded, UpdatedAt: old + 1},
	}).Error)

	handler := systemTaskCleanupHandler{}
	require.False(t, handler.Enabled())
	for _, tc := range []struct {
		name      string
		localDays int
		stored    string
		status    model.SystemTaskStatus
		deleted   bool
	}{
		{"missing option", 30, "", model.SystemTaskStatusSucceeded, false},
		{"disabled after queueing", 30, "0", model.SystemTaskStatusSucceeded, false},
		{"invalid persisted setting", 30, "36501", model.SystemTaskStatusFailed, false},
		{"disabled locally", 0, "30", model.SystemTaskStatusSucceeded, false},
		{"increased retention", 30, "90", model.SystemTaskStatusSucceeded, false},
		{"explicitly enabled", 30, "30", model.SystemTaskStatusSucceeded, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task, err := model.CreateSystemTask(handler.Type(), nil, nil)
			require.NoError(t, err)
			setting.RetentionDays = tc.localDays
			assert.Equal(t, tc.localDays > 0, handler.Enabled())
			if tc.stored != "" {
				require.NoError(t, db.Save(&model.Option{Key: operation_setting.SystemTaskRetentionDaysOptionKey, Value: tc.stored}).Error)
			}
			claimed, ok, err := model.ClaimSystemTask(task.ID, task.Type, "worker", common.GetTimestamp()+60)
			require.NoError(t, err)
			require.True(t, ok)
			handler.Run(context.Background(), claimed, "worker")
			finished, err := model.GetSystemTaskByTaskID(task.TaskID)
			require.NoError(t, err)
			require.NotNil(t, finished)
			assert.Equal(t, tc.status, finished.Status)
			older, err := model.GetSystemTaskByTaskID("older")
			require.NoError(t, err)
			assert.Equal(t, tc.deleted, older == nil)
			latest, err := model.GetSystemTaskByTaskID("latest")
			require.NoError(t, err)
			assert.NotNil(t, latest)
		})
	}
}
