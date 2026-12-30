package service

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestQualityPostgresLockedPolicyAllowsOtherGroups(t *testing.T) {
	raw := os.Getenv("QUALITY_REGRESSION_postgres_PORT")
	if raw == "" {
		t.Skip("requires isolated PostgreSQL fixture")
	}
	port, err := strconv.Atoi(raw)
	require.NoError(t, err)
	require.True(t, port > 1024 && port < 65536)
	schema := "q_worker_" + strings.ReplaceAll(common.GetUUID(), "-", "")
	db, err := gorm.Open(postgres.Open(fmt.Sprintf("host=127.0.0.1 port=%d dbname=quality_regression_test user=postgres sslmode=disable connect_timeout=3 search_path=%s", port, schema)), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	defer pool.Close()
	require.NoError(t, db.Exec("CREATE SCHEMA "+schema).Error)
	defer func() { assert.NoError(t, db.Exec("DROP SCHEMA "+schema+" CASCADE").Error) }()
	old, main, batch, redis := model.DB, common.MainDatabaseType(), common.BatchUpdateEnabled, common.RedisEnabled
	defer func() {
		model.DB, common.BatchUpdateEnabled, common.RedisEnabled = old, batch, redis
		common.SetMainDatabaseType(main)
		_ = model.InitQuality(nil)
	}()
	model.DB = db
	common.SetMainDatabaseType(common.DatabaseTypePostgreSQL)
	common.BatchUpdateEnabled, common.RedisEnabled = false, false
	t.Setenv("KKAI_QUALITY_ENABLED", "1")
	t.Setenv("WALLET_REFUND_TRACKING_ENABLED", "false")
	t.Setenv("KKAI_QUALITY_MODEL_ALIASES", "")
	seedQualityProcess(t, db, 2)
	fence := model.MembershipRecoveryLeaderFence{Name: "locked-group", Holder: "worker", Fence: 3}
	require.NoError(t, db.Create(&model.KKAIJobLease{LeaseName: fence.Name, Holder: fence.Holder, Fence: fence.Fence, LeaseUntil: time.Now().Unix() + 60}).Error)
	require.NoError(t, db.Create(&model.QualityPolicy{GroupUID: "unrelated", GroupKey: "other", Mode: "off"}).Error)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	lock := db.WithContext(ctx).Begin()
	require.NoError(t, lock.Error)
	defer lock.Rollback()
	require.NoError(t, lock.Exec("UPDATE quality_policies SET revision=revision+1 WHERE group_uid='unrelated'").Error)
	var state interface{ SQLState() string }
	require.ErrorAs(t, runQualitySettlement(ctx, fence), &state)
	assert.Equal(t, "55P03", state.SQLState())
	require.NoError(t, ctx.Err())
	var notices []model.QualityNotification
	require.NoError(t, db.Find(&notices).Error)
	require.Len(t, notices, 2)
	for _, n := range notices {
		assert.EqualValues(t, 3, n.CreditedQuota)
		assert.EqualValues(t, 1, n.Revision)
	}
	require.NoError(t, lock.Rollback().Error)
	require.NoError(t, runQualitySettlement(ctx, fence))
	var total int64
	require.NoError(t, db.Model(&model.QualityCredit{}).Select("SUM(quota)").Scan(&total).Error)
	assert.EqualValues(t, 6, total)

}
