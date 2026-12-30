package kkaimigrate

import (
	"context"
	"errors"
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

// Verify the published controller contract without opening a connection.
func TestQualityV2PostgresContract(t *testing.T) {
	db, err := gorm.Open(postgres.Open("host=127.0.0.1 port=1 user=fixture dbname=fixture sslmode=disable"), &gorm.Config{DisableAutomaticPing: true})
	require.NoError(t, err)
	raw, err := db.DB()
	require.NoError(t, err)
	defer raw.Close()
	v1, err := QualityPlanChecksum(db)
	require.NoError(t, err)
	assert.Equal(t, "d458b2bc91c17855927723a9beddfc8d5946f7bff0de8d7f23c5463f5b11c883", v1)
	v2, err := QualityV2PlanChecksum(db)
	require.NoError(t, err)
	assert.Equal(t, "b8e57cdce836bf9e40bd2b5c7284ad79e870c35ec95e84d138e7b8207fdffe9e", v2)
	assert.ErrorIs(t, RequireQualityV2Source(db, "pristine"), ErrUnsafeMigration)
	steps, err := qualitySchemaSteps(db, model.QualityModels())
	require.NoError(t, err)
	var names []string
	for _, step := range steps {
		names = append(names, step.table)
	}
	base := names[:len(model.QualityV1Models())]
	require.ElementsMatch(t, []string{"quality_async_fundings", "quality_business_refunds", "quality_dispatch_proofs"}, names[len(base):])
	for _, tc := range []struct {
		name      string
		relations []string
		want      string
	}{
		{"fresh", nil, "pristine"},
		{"all_v1", base, "v1"},
		{"missing_v1", base[1:], "partial"},
		{"same_count_wrong_set", names[1 : len(base)+1], "partial"},
		{"unfinished_v2", names[:len(names)-1], "partial"},
		{"all_v2", names, "v2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, classifyQualityLayout(base, names, tc.relations))
		})
	}
	assert.Zero(t, raw.Stats().OpenConnections)
}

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
	if db.Dialector.Name() == DialectPostgres {
		tx := db.Begin()
		require.NoError(t, tx.Error)
		require.NoError(t, RequireQualityV2Source(tx, "pristine"))
		require.ErrorIs(t, RequireQualityV2Source(tx, "v1_ready"), ErrUnsafeMigration)
		require.NoError(t, tx.Rollback().Error)
	}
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
	require.NoError(t, model.CheckQualityV1Schema(db))
	require.Error(t, model.CheckQualitySchema(db))
	v2, err := QualityV2PlanChecksum(db)
	require.NoError(t, err)
	require.NotEqual(t, digest, v2)
	if db.Dialector.Name() == DialectPostgres {
		// Compare against the published v1 contract, not only the current
		// model list before and after applying the new expansion.
		require.Equal(t, "d458b2bc91c17855927723a9beddfc8d5946f7bff0de8d7f23c5463f5b11c883", digest)
	}
	state, err := PlanQualityV2Expansion(db)
	require.NoError(t, err)
	if db.Dialector.Name() == DialectPostgres {
		require.Equal(t, "v1_ready", state)
		tx := db.Begin()
		require.NoError(t, tx.Error)
		require.NoError(t, RequireQualityV2Source(tx, "v1_ready"))
		require.ErrorIs(t, RequireQualityV2Source(tx, "pristine"), ErrUnsafeMigration)
		require.NoError(t, tx.Model(&model.QualitySettings{}).Where("tenant_id=0").Update("paused", false).Error)
		active, err := PlanQualityV2Expansion(tx)
		require.NoError(t, err)
		require.Equal(t, "v1_active", active)
		require.ErrorIs(t, RequireQualityV2Source(tx, "v1_ready"), ErrUnsafeMigration)
		require.NoError(t, tx.Where("tenant_id=0").Delete(&model.QualitySettings{}).Error)
		missing, err := PlanQualityV2Expansion(tx)
		require.NoError(t, err)
		require.Equal(t, "partial", missing)
		require.Error(t, RequireQualityV2Source(tx, "v1_ready"))
		require.NoError(t, tx.Rollback().Error)

		// Lose authorization after the first new table is visible inside
		// the transaction. No partial v2 objects may survive the rollback.
		expired := errors.New("controller proof expired during expansion")
		err = ApplyQualityV2Expansion(ctx, db, Options{Offline: true, AuthorizeMutation: func(_ context.Context, tx *gorm.DB) error {
			layout, err := qualityV2Layout(tx)
			if err != nil {
				return err
			}
			if layout == "partial" {
				return expired
			}
			return RequireQualityV2Source(tx, "v1_ready")
		}})
		require.ErrorIs(t, err, expired)
		afterFailure, err := PlanQualityV2Expansion(db)
		require.NoError(t, err)
		require.Equal(t, "v1_ready", afterFailure)
		// A second process owns the cutover key. The actual migration must
		// abandon even a fully validated expansion rather than block traffic.
		sqlDB.SetMaxOpenConns(2)
		busy := db.Begin()
		require.NoError(t, busy.Error)
		defer busy.Rollback()
		require.NoError(t, model.TryQualityCutover(busy))
		err = ApplyQualityV2Expansion(ctx, db, Options{Offline: true})
		require.ErrorContains(t, err, "billing transaction in progress")
		require.NoError(t, busy.Rollback().Error)
		afterBusy, err := PlanQualityV2Expansion(db)
		require.NoError(t, err)
		require.Equal(t, "v1_ready", afterBusy)
	} else {
		require.Equal(t, "partial", state)
	}
	require.ErrorIs(t, ApplyQualityV2Expansion(ctx, db, Options{}), ErrUnsafeMigration)
	require.NoError(t, ApplyQualityV2Expansion(ctx, db, Options{DryRun: true}))
	require.False(t, db.Migrator().HasTable(&model.QualityBusinessRefund{}))
	require.NoError(t, ApplyQualityV2Expansion(ctx, db, Options{Offline: true}))
	require.NoError(t, ApplyQualityV2Expansion(ctx, db, Options{Offline: true}))
	require.NoError(t, model.CheckQualitySchema(db))
	state, err = PlanQualityV2Expansion(db)
	require.NoError(t, err)
	require.Equal(t, "ready", state)
	require.NoError(t, db.Take(&model.QualitySettings{}, "tenant_id=0 AND paused=?", true).Error)
	require.NoError(t, db.Take(&model.QualityOutbox{}, "charge_id='pending' AND retry_at_ms=60001").Error)
	old, err := QualityPlanChecksum(db)
	require.NoError(t, err)
	require.Equal(t, digest, old)
	require.NoError(t, db.Migrator().DropIndex(&model.QualityBusinessRefund{}, "uq_quality_correction"))
	require.ErrorContains(t, model.CheckQualitySchema(db), "uq_quality_correction")
	require.Error(t, ApplyQualityV2Expansion(ctx, db, Options{Offline: true}))
	require.NoError(t, db.Migrator().CreateIndex(&model.QualityBusinessRefund{}, "uq_quality_correction"))
	require.NoError(t, model.CheckQualitySchema(db))
	if db.Dialector.Name() == DialectPostgres {
		t.Setenv("KKAI_QUALITY_ENABLED", "0")
		for _, table := range []string{"quality_dispatch_proofs", "quality_async_fundings"} {
			tx := db.Begin()
			require.NoError(t, tx.Error)
			require.NoError(t, tx.Exec("ALTER TABLE "+table+" DROP CONSTRAINT "+table+"_pkey").Error)
			require.ErrorContains(t, model.InitQuality(tx), "primary key missing or mismatched: "+table)
			require.NoError(t, tx.Rollback().Error)
		}
		tx := db.Begin()
		require.NoError(t, tx.Exec("DROP TABLE quality_async_fundings").Error)
		incomplete, err := PlanQualityV2Expansion(tx)
		require.NoError(t, err)
		require.Equal(t, "partial", incomplete)
		require.ErrorIs(t, RequireQualityV2Source(tx, "v1_ready"), ErrUnsafeMigration)
		require.Error(t, model.InitQuality(tx))
		require.NoError(t, tx.Rollback().Error)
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
