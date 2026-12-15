package model

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTaskPluginGatewayIDConvergesUnderConcurrentCreation(t *testing.T) {
	db := useFrontendOptionMigrationDB(t)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })

	const callers = 8
	var ids [callers]string
	var errs [callers]error
	var done sync.WaitGroup
	start := make(chan struct{})
	for i := range callers {
		done.Go(func() {
			<-start
			ids[i], errs[i] = GetTaskPluginGatewayID()
		})
	}
	close(start)
	done.Wait()
	for i := range callers {
		require.NoError(t, errs[i])
		assert.Equal(t, ids[0], ids[i])
	}
	assert.Regexp(t, `^[0-9a-f]{64}$`, ids[0])
	var saved []Option
	require.NoError(t, db.Where(&Option{Key: TaskPluginGatewayIDKey}).Find(&saved).Error)
	require.Len(t, saved, 1)
	assert.Equal(t, ids[0], saved[0].Value)
	again, err := GetTaskPluginGatewayID()
	require.NoError(t, err)
	assert.Equal(t, ids[0], again)
}
