package kkaimigrate

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestWalletRefundSchemaCaptureAndCheck(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, db.AutoMigrate(&model.User{}))
	state, err := PlanWalletRefundExpansion(db)
	require.NoError(t, err)
	require.Equal(t, "pristine", state)
	require.ErrorIs(t, CheckWalletRefundSchema(t.Context(), db), ErrSchemaNotReady)
	require.False(t, db.Migrator().HasTable(&model.WalletRefundCase{}))
	require.ErrorIs(t, ApplyWalletRefundExpansion(t.Context(), db, Options{}), ErrUnsafeMigration)
	digest, err := WalletRefundPlanChecksum(db)
	require.NoError(t, err)
	assert.Len(t, digest, 64)
	require.NoError(t, ApplyWalletRefundExpansion(t.Context(), db, Options{Offline: true}))
	state, err = PlanWalletRefundExpansion(db)
	require.NoError(t, err)
	require.Equal(t, "ready", state)
	require.NoError(t, CheckWalletRefundSchema(t.Context(), db))
	require.NoError(t, db.Exec("DROP TRIGGER kkai_wallet_refund_quota_change_v1").Error)
	state, err = PlanWalletRefundExpansion(db)
	require.NoError(t, err)
	assert.Equal(t, "partial", state)
	require.ErrorIs(t, CheckWalletRefundSchema(t.Context(), db), ErrSchemaNotReady)
	require.NoError(t, model.InstallWalletRefundTrigger(db))
	require.NoError(t, db.Migrator().DropIndex(&model.WalletRefundEvidence{}, "idx_wallet_refund_evidences_event_key"))
	require.ErrorIs(t, CheckWalletRefundSchema(t.Context(), db), ErrSchemaNotReady)
}

func TestWalletRefundSchemaPostgresRuntimeRoles(t *testing.T) {
	dsn := os.Getenv("KKAI_WALLET_REFUND_POSTGRES_TEST_DSN")
	if dsn == "" {
		t.Skip("KKAI_WALLET_REFUND_POSTGRES_TEST_DSN is not set")
	}
	admin, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	adminSQL, err := admin.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, adminSQL.Close()) })

	schema := fmt.Sprintf("kkai_refund_test_%d", time.Now().UnixNano())
	owner, writer, standby := schema+"_ddl", schema+"_rw", schema+"_ro"
	const testPassword = "wallet-refund-local-fixture"
	for _, role := range []string{owner, writer, standby} {
		require.NoError(t, admin.Exec("CREATE ROLE "+role+" LOGIN PASSWORD '"+testPassword+"' NOSUPERUSER").Error)
		t.Cleanup(func() { require.NoError(t, admin.Exec("DROP ROLE "+role).Error) })
	}
	require.NoError(t, admin.Exec("CREATE SCHEMA "+schema+" AUTHORIZATION "+owner).Error)
	t.Cleanup(func() { require.NoError(t, admin.Exec("DROP SCHEMA "+schema+" CASCADE").Error) })
	for _, statement := range []string{
		"GRANT USAGE ON SCHEMA " + schema + " TO " + writer + "," + standby,
		"ALTER DEFAULT PRIVILEGES FOR ROLE " + owner + " IN SCHEMA " + schema + " GRANT SELECT,INSERT,UPDATE,DELETE ON TABLES TO " + writer,
		"ALTER DEFAULT PRIVILEGES FOR ROLE " + owner + " IN SCHEMA " + schema + " GRANT USAGE,SELECT,UPDATE ON SEQUENCES TO " + writer,
		"ALTER DEFAULT PRIVILEGES FOR ROLE " + owner + " IN SCHEMA " + schema + " GRANT SELECT ON TABLES TO " + standby,
		"ALTER ROLE " + standby + " SET default_transaction_read_only=on",
	} {
		require.NoError(t, admin.Exec(statement).Error)
	}
	connections := map[string]*gorm.DB{}
	for _, role := range []string{owner, writer, standby} {
		connection, err := gorm.Open(postgres.Open(postgresDSNForRole(t, dsn, role, testPassword, schema)), &gorm.Config{})
		require.NoError(t, err)
		sqlDB, err := connection.DB()
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
		connections[role] = connection
	}

	migrator := connections[owner]
	require.NoError(t, migrator.Exec("CREATE TABLE users (id BIGINT PRIMARY KEY, quota BIGINT NOT NULL)").Error)
	state, err := PlanWalletRefundExpansion(connections[standby])
	require.NoError(t, err)
	require.Equal(t, "pristine", state)
	require.NoError(t, ApplyWalletRefundExpansion(t.Context(), migrator, Options{Offline: true}))
	state, err = PlanWalletRefundExpansion(connections[standby])
	require.NoError(t, err)
	require.Equal(t, "ready", state)
	require.NoError(t, CheckWalletRefundSchema(t.Context(), connections[standby]))
	db := connections[writer]
	require.NoError(t, db.Exec("INSERT INTO users(id, quota) VALUES (1, 500)").Error)
	require.NoError(t, db.Create(&model.WalletRefundFundingAccount{UserID: 1, Version: 1, Ready: true}).Error)
	require.NoError(t, db.Exec("UPDATE users SET quota = 300 WHERE id = 1").Error)
	var change model.WalletRefundFundingChange
	require.NoError(t, connections[standby].Where("user_id = ?", 1).Take(&change).Error)
	assert.EqualValues(t, 500, change.BeforeQuota)
	assert.EqualValues(t, 300, change.AfterQuota)
	assert.Empty(t, change.Kind)
	assert.Error(t, connections[standby].Exec("INSERT INTO users(id, quota) VALUES (2, 100)").Error)
}
