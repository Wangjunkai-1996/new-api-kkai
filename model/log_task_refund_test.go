package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestTaskRefundProjectsOriginalChargeAcrossLogDatabases(t *testing.T) {
	mainDB := setupTopUpFinalizeTestDB(t)
	require.NoError(t, mainDB.AutoMigrate(&Task{}, &TenantConsumption{}))
	logDB, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, logDB.AutoMigrate(&Log{}))
	previousLogDB, previousType := LOG_DB, common.LogDatabaseType()
	LOG_DB = logDB
	common.SetLogDatabaseType(common.DatabaseTypeSQLite)
	t.Cleanup(func() {
		LOG_DB = previousLogDB
		common.SetLogDatabaseType(previousType)
		sqlDB, err := logDB.DB()
		require.NoError(t, err)
		require.NoError(t, sqlDB.Close())
	})
	setTestCreditEpoch(t, map[string]int64{"logs": 1})

	const owner = 7
	task := Task{TaskID: "task_failed", UserId: owner, Status: TaskStatusFailure, PrivateData: TaskPrivateData{BillingState: TaskBillingStateRefunded}}
	pending := Task{TaskID: "task_pending", UserId: owner, Status: TaskStatusFailure, Quota: 20, PrivateData: TaskPrivateData{BillingState: TaskBillingStateAccepted}}
	partial := Task{TaskID: "task_partial", UserId: owner, Status: TaskStatusSuccess, Quota: 5, PrivateData: TaskPrivateData{BillingState: TaskBillingStateCompleted}}
	require.NoError(t, mainDB.Create(&[]Task{task, pending, partial}).Error)

	original := Log{Id: 1, RequestId: task.TaskID, UserId: owner, Type: LogTypeConsume, Quota: 1000, TokenId: 9, CreatedAt: 20}
	refund := Log{Id: 2, RequestId: "tb:1:3", UserId: owner, Type: LogTypeRefund, Quota: 1000, TokenId: 9, CreatedAt: 120}
	require.NoError(t, logDB.Create(&[]Log{original, refund}).Error)
	// Scope both requests so the matching refund is outside the returned page.
	self, total, err := GetUserLogs(owner, LogTypeConsume, 0, 100, "", "", 0, 1, "", task.TaskID, "")
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	require.Len(t, self, 1)
	assert.Equal(t, 75, self[0].Quota)
	assert.Equal(t, 75, self[0].TaskRefundedQuota)
	admin, total, err := GetAllLogs(LogTypeConsume, 0, 100, "", "", "", 0, 1, 0, "", task.TaskID, "")
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	require.Len(t, admin, 1)
	assert.Equal(t, 75, admin[0].TaskRefundedQuota)
	stats, err := SumUsedQuota(LogTypeUnknown, 0, 100, "", "", "", 0, "", owner)
	require.NoError(t, err)
	assert.Equal(t, 75, stats.Quota)
	assert.Equal(t, 75, stats.TaskRefundedQuota)

	var stored Log
	require.NoError(t, logDB.First(&stored, original.Id).Error)
	assert.Equal(t, 1000, stored.Quota)
	assert.Zero(t, stored.TaskRefundedQuota)
	for _, row := range []Log{
		{RequestId: task.TaskID, UserId: owner + 1, Type: LogTypeConsume, Quota: 1000},
		{RequestId: task.TaskID, UserId: owner, TenantID: 8, Type: LogTypeConsume, Quota: 1000},
		{RequestId: pending.TaskID, UserId: owner, Type: LogTypeConsume, Quota: 20},
		{RequestId: partial.TaskID, UserId: owner, Type: LogTypeConsume, Quota: 20},
		{RequestId: "tb:1:2", UserId: owner, Type: LogTypeConsume, Quota: 10, Other: `{"task_id":"task_failed"}`},
		refund,
	} {
		require.NoError(t, projectTaskLogRefunds([]*Log{&row}))
		assert.Zero(t, row.TaskRefundedQuota, "unexpected refund on %+v", row)
	}
}
