package kkaimigrate

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestQualityExpansion(t *testing.T) {
	for _, engine := range []string{"sqlite", "mysql", "postgres"} {
		var driver gorm.Dialector = sqlite.Open(":memory:")
		if engine != "sqlite" {
			raw := os.Getenv("QUALITY_SCHEMA_" + engine + "_PORT")
			if raw == "" {
				continue
			}
			port, err := strconv.Atoi(raw)
			require.NoError(t, err)
			require.True(t, port > 1024 && port < 65536)
			if engine == "mysql" {
				driver = mysql.New(mysql.Config{DefaultStringSize: 191, DSN: fmt.Sprintf("root@tcp(127.0.0.1:%d)/quality_schema_test?parseTime=true&timeout=3s", port)})
			} else {
				driver = postgres.Open(fmt.Sprintf("host=127.0.0.1 port=%d user=postgres dbname=quality_schema_test sslmode=disable connect_timeout=3", port))
			}
		}
		t.Run(engine, func(t *testing.T) { testQualityExpansion(t, driver) })
	}
}
func testQualityExpansion(t *testing.T, driver gorm.Dialector) {
	db, err := gorm.Open(driver, &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	defer sqlDB.Close()
	sqlDB.SetMaxOpenConns(1)
	tables, err := db.Migrator().GetTables()
	require.NoError(t, err)
	require.Empty(t, tables)
	ctx := context.Background()
	digest, err := QualityPlanChecksum(db)
	require.NoError(t, err)
	require.ErrorIs(t, ApplyQualityExpansion(ctx, db, Options{}), ErrUnsafeMigration)
	require.NoError(t, ApplyQualityExpansion(ctx, db, Options{DryRun: true}))
	plan, err := PlanQualityExpansion(db)
	require.NoError(t, err)
	assert.Equal(t, "pristine", plan)
	require.NoError(t, ApplyQualityExpansion(ctx, db, Options{Offline: true}))
	require.NoError(t, db.Model(&model.QualitySettings{}).Where("tenant_id=0").Update("paused", true).Error)
	require.NoError(t, ApplyQualityExpansion(ctx, db, Options{Offline: true}))
	var cfg model.QualitySettings
	require.NoError(t, db.Take(&cfg).Error)
	assert.True(t, cfg.Paused)
	assert.False(t, cfg.PromotionEnabled)
	plan, err = PlanQualityExpansion(db)
	require.NoError(t, err)
	assert.Equal(t, "ready", plan)
	got, err := QualityPlanChecksum(db)
	require.NoError(t, err)
	require.Equal(t, digest, got)
	// A prior interrupted expansion can have a missing table. Recovery must
	// preserve customer receipts, opt-outs, retry times and admin choices.
	require.NoError(t, db.Create(&model.QualityOutbox{ChargeID: "pending", Pending: true, RetryAtMS: 60001}).Error)
	require.NoError(t, db.Create(&model.QualityMailDelivery{UserID: 1, AddressHash: "frozen", Unsubscribed: true}).Error)
	require.NoError(t, db.Migrator().DropTable(&model.QualitySimulation{}))
	plan, err = PlanQualityExpansion(db)
	require.NoError(t, err)
	require.Equal(t, "partial", plan)
	require.NoError(t, ApplyQualityExpansion(ctx, db, Options{DryRun: true}))
	require.False(t, db.Migrator().HasTable(&model.QualitySimulation{}))
	require.NoError(t, ApplyQualityExpansion(ctx, db, Options{Offline: true}))
	plan, err = PlanQualityExpansion(db)
	require.NoError(t, err)
	require.Equal(t, "ready", plan)
	var delivery model.QualityMailDelivery
	var outbox model.QualityOutbox
	require.NoError(t, db.Take(&delivery).Error)
	require.True(t, delivery.Unsubscribed)
	require.NoError(t, db.Take(&outbox).Error)
	require.EqualValues(t, 60001, outbox.RetryAtMS)
	require.True(t, outbox.Pending)
	// Incompatible pre-existing objects must never be silently repaired.
	require.NoError(t, db.Migrator().DropIndex(&model.QualityMailAttempt{}, "uq_qmail_attempt"))
	_, err = PlanQualityExpansion(db)
	require.Error(t, err)
	require.Error(t, ApplyQualityExpansion(ctx, db, Options{Offline: true}))
	require.False(t, db.Migrator().HasIndex(&model.QualityMailAttempt{}, "uq_qmail_attempt"))
	require.NoError(t, db.Migrator().CreateIndex(&model.QualityMailAttempt{}, "uq_qmail_attempt"))
	require.NoError(t, model.CheckQualitySchema(db))
	if db.Dialector.Name() == DialectPostgres {
		// A catalogue scan can return table order even for a reversed index.
		// Neither the wrong order nor an incomplete uniqueness guarantee is valid.
		badIndexes := []string{
			"CREATE UNIQUE INDEX uq_qp_group ON quality_policies (version_slot, group_uid, tenant_id)",
			"CREATE INDEX uq_qp_group ON quality_policies (tenant_id, group_uid, version_slot)",
			"CREATE UNIQUE INDEX uq_qp_group ON quality_policies (tenant_id, group_uid, version_slot) WHERE tenant_id=0",
		}
		var version int
		require.NoError(t, db.Raw("SELECT current_setting('server_version_num')::int").Scan(&version).Error)
		if version >= 110000 {
			badIndexes = append(badIndexes, "CREATE UNIQUE INDEX uq_qp_group ON quality_policies (tenant_id, group_uid) INCLUDE (version_slot)")
		}
		for _, ddl := range badIndexes {
			require.NoError(t, db.Exec("DROP INDEX uq_qp_group").Error)
			require.NoError(t, db.Exec(ddl).Error)
			require.ErrorContains(t, model.CheckQualitySchema(db), "uq_qp_group")
		}
		require.NoError(t, db.Exec("DROP INDEX uq_qp_group").Error)
		require.NoError(t, db.Migrator().CreateIndex(&model.QualityPolicy{}, "uq_qp_group"))
		require.NoError(t, model.CheckQualitySchema(db))
	}
	t.Logf("quality expansion ready, partial recovery and drift rejection verified, digest=%s", digest)
}
