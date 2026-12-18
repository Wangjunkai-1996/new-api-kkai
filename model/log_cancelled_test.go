package model

import (
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestRequestLogsAlwaysRecordClientIP(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&User{}, &Log{}))

	previousDB, previousLogDB := DB, LOG_DB
	previousMainType, previousLogType := common.MainDatabaseType(), common.LogDatabaseType()
	previousConsume, previousExport, previousRedis := common.LogConsumeEnabled, common.DataExportEnabled, common.RedisEnabled
	DB, LOG_DB = db, db
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	common.LogConsumeEnabled, common.DataExportEnabled, common.RedisEnabled = true, false, false
	t.Cleanup(func() {
		DB, LOG_DB = previousDB, previousLogDB
		common.SetDatabaseTypes(previousMainType, previousLogType)
		common.LogConsumeEnabled, common.DataExportEnabled, common.RedisEnabled = previousConsume, previousExport, previousRedis
	})

	users := []User{
		{Username: "legacy-opt-out", AffCode: "old", Setting: `{"record_ip_log":false}`},
		{Username: "new-user", AffCode: "new", Setting: `{}`},
	}
	require.NoError(t, db.Create(&users).Error)
	for _, user := range users {
		t.Run(user.Username, func(t *testing.T) {
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx.Request = httptest.NewRequest("POST", "/v1/responses", nil)
			ctx.Request.RemoteAddr = "[2001:db8::123]:54321"
			RecordConsumeLog(ctx, user.Id, RecordConsumeLogParams{ModelName: "gpt-test"})
			RecordErrorLog(ctx, user.Id, 67, "gpt-test", "token-test", "request failed", 2, 1, false, "default", NewLogOther())
			RecordCancelledLog(ctx, user.Id, 67, "gpt-test", "token-test", "request cancelled", 2, 1, false, "default", NewLogOther())

			var stored []Log
			require.NoError(t, db.Where("user_id = ?", user.Id).Order("id").Find(&stored).Error)
			require.Len(t, stored, 3)
			assert.Equal(t, LogTypeConsume, stored[0].Type)
			assert.Equal(t, LogTypeError, stored[1].Type)
			assert.Equal(t, LogTypeCancelled, stored[2].Type)
			assert.Equal(t, "request cancelled", stored[2].Content)
			for _, log := range stored {
				assert.Equal(t, "2001:db8::123", log.Ip)
			}
		})
	}
}
