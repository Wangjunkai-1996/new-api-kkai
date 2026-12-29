package model

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Optional engines use fresh loopback-only disposable databases. Refuse to
// change an existing database even if an unrelated service reused the port.
func qualityTestDB(t *testing.T, name string) *gorm.DB {
	t.Helper()
	return qualityIsolatedDB(t, name, false)
}

// A separate schema per fixture allows the same real billing flows to run
// on PostgreSQL, including concurrent transactions on independent connections.
func qualityRegressionDB(t *testing.T) *gorm.DB {
	t.Helper()
	if os.Getenv("QUALITY_REGRESSION_postgres_PORT") == "" {
		return qualityTestDB(t, "sqlite")
	}
	return qualityIsolatedDB(t, "regression", false)
}

func qualityIsolatedDB(t *testing.T, name string, loadTest bool) *gorm.DB {
	t.Helper()
	database, prefix := "quality_test", "QUALITY_TEST_"
	if loadTest {
		database, prefix = "quality_load_test", "QUALITY_LOAD_"
	}
	schema := ""
	if name == "regression" {
		name, database, prefix = "postgres", "quality_regression_test", "QUALITY_REGRESSION_"
		schema = "q_" + strings.ReplaceAll(common.GetUUID(), "-", "")
	}
	var driver gorm.Dialector = sqlite.Open(":memory:")
	if name != "sqlite" {
		port, err := strconv.Atoi(os.Getenv(prefix + name + "_PORT"))
		require.NoError(t, err)
		require.True(t, port > 1024 && port < 65536)
		switch name {
		case "mysql":
			driver = mysql.New(mysql.Config{DefaultStringSize: 191, DSN: fmt.Sprintf("root@tcp(127.0.0.1:%d)/%s?parseTime=true&timeout=3s", port, database)})
		case "postgres":
			dsn := fmt.Sprintf("host=127.0.0.1 port=%d user=postgres dbname=%s sslmode=disable connect_timeout=3", port, database)
			if schema != "" {
				dsn += " search_path=" + schema
			}
			driver = postgres.Open(dsn)
		}
	}
	db, err := gorm.Open(driver, &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	old, main, prior, funding := DB, common.MainDatabaseType(), qualityDB.Load(), qualityFundingDB.Load()
	t.Cleanup(func() {
		DB = old
		common.SetMainDatabaseType(main)
		initCol()
		qualityDB.Store(prior)
		qualityFundingDB.Store(funding)
		sqlDB.Close()
	})
	if schema != "" {
		require.NoError(t, db.Exec("CREATE SCHEMA "+schema).Error)
		t.Cleanup(func() { assert.NoError(t, db.Exec("DROP SCHEMA "+schema+" CASCADE").Error) })
	}
	DB = db
	common.SetMainDatabaseType(common.DatabaseType(name))
	initCol()
	tables, err := db.Migrator().GetTables()
	require.NoError(t, err)
	require.Empty(t, tables)
	t.Setenv("KKAI_QUALITY_ENABLED", "1")
	require.Error(t, InitQuality(db))
	require.False(t, QualityReady())
	require.NoError(t, prepareQualityTestSchema(db))
	require.NoError(t, prepareQualityTestSchema(db))
	require.NoError(t, InitQuality(db))
	require.True(t, QualityReady())
	return db
}

func TestQualityGuaranteeSettlement(t *testing.T) {
	for _, engine := range []string{"sqlite", "mysql", "postgres"} {
		if engine != "sqlite" && os.Getenv("QUALITY_TEST_"+engine+"_PORT") == "" {
			continue
		}
		t.Run(engine, func(t *testing.T) {
			db := qualityTestDB(t, engine)
			require.NoError(t, db.Migrator().CreateTable(&KKAIJobLease{}, &User{}))
			require.NoError(t, db.Create(&KKAIJobLease{LeaseName: "test", Holder: "owner", LeaseUntil: time.Now().Unix() + 60, Fence: 2}).Error)
			fence := MembershipRecoveryLeaderFence{Name: "test", Holder: "owner", Fence: 2}
			ctx := context.Background()
			var fixture struct {
				Probes []struct {
					Checked int64 `json:"checked_at_ms"`
				} `json:"probes"`
				Charges []struct {
					ID      string `json:"charge_id"`
					Request string `json:"request_id"`
					Sent    int64  `json:"sent_at_ms"`
					Model   string `json:"model"`
					Quota   int64  `json:"charged_quota"`
				} `json:"charges"`
			}
			raw, err := os.ReadFile("../docs/kkai/gpt-quality-guarantee/development/fixtures/case-328.json")
			require.NoError(t, err)
			require.NoError(t, common.Unmarshal(raw, &fixture))
			start, end := fixture.Probes[2].Checked, fixture.Probes[4].Checked
			p := QualityPolicy{GroupUID: "g", GroupKey: "fast", PolicyVersion: 3, Mode: "covered", EffectiveAtMS: start - 3600000}
			require.NoError(t, db.Create(&p).Error)
			p.ID = 0
			p.VersionSlot = 3
			require.NoError(t, db.Create(&p).Error)
			require.NoError(t, db.Create(&QualityEvent{GroupUID: "g", EventID: "e", StartAtMS: start, EndAtMS: end, ConfirmedUntilMS: end, PolicyVersion: 3}).Error)
			require.NoError(t, db.Create(&User{Id: 501, Username: "quality-test", Quota: 100}).Error)
			// Exercise the same group and boundaries with a single wallet. Source
			// adapters have separate tests for membership and subscription resets.
			for _, row := range fixture.Charges {
				uid, gpt, err := QualityAttributionTx(db, 0, "fast", row.Model)
				require.NoError(t, err)
				c := QualityCharge{ChargeID: row.ID, UserID: 501, RequestID: row.Request, BusinessKey: "relay:" + row.Request, Attempt: 1, AssessedQuota: row.Quota, SettledAtMS: row.Sent, GroupUID: uid, GroupKey: "fast", Model: row.Model, GPT: gpt, SentAtMS: row.Sent, Source: "wallet", State: "settled", ChargedQuota: row.Quota}
				require.NoError(t, db.Create(&c).Error)
				require.NoError(t, db.Create(qualityReceipt(&c)).Error)
				proofc := testQualityTransport(c)
				require.NoError(t, db.Create(&proofc).Error)
			}
			due, err := qualityDue("2026-12-26", "01:00")
			require.NoError(t, err)
			require.NoError(t, RunQualitySettlement(ctx, fence, due-1))
			var pending int64
			require.NoError(t, db.Model(&QualityRefundItem{}).Select("SUM(pending_quota)").Scan(&pending).Error)
			assert.Equal(t, int64(1640000), pending)
			stale := fence
			stale.Fence--
			require.ErrorIs(t, RunQualitySettlement(ctx, stale, due), ErrMembershipRecoveryFenceLost)
			var user User
			require.NoError(t, db.First(&user, 501).Error)
			assert.Equal(t, int64(100), user.Quota)
			// Simulate two contenders seeing the same page before either commits.
			if engine != "sqlite" {
				pool, err := db.DB()
				require.NoError(t, err)
				pool.SetMaxOpenConns(3)
			}
			startRun := make(chan struct{})
			finished := make(chan error, 2)
			for i := 0; i < 2; i++ {
				go func() { <-startRun; finished <- RunQualitySettlement(ctx, fence, due) }()
			}
			close(startRun)
			first, second := <-finished, <-finished
			require.NoError(t, first)
			require.NoError(t, second)
			require.NoError(t, RunQualitySettlement(ctx, fence, due+86400000))
			require.NoError(t, db.First(&user, 501).Error)
			assert.Equal(t, int64(1640100), user.Quota)
			var notices []QualityNotification
			require.NoError(t, db.Find(&notices).Error)
			require.Len(t, notices, 1)
			assert.Equal(t, pending, notices[0].CreditedQuota)
			var credits []QualityCredit
			require.NoError(t, db.Find(&credits).Error)
			require.Len(t, credits, 3)
			reader := QualityReader{DB: db, UserID: 501, Visible: map[string]string{"fast": "Fast"}}
			page := &common.PageInfo{Page: 1, PageSize: 10}
			rows, err := reader.Charges(QualityFilter{}, page)
			require.NoError(t, err)
			require.Len(t, rows, 6)
			require.Equal(t, 6, page.Total)
			assert.Equal(t, "at_or_after_end", rows[0].Reason)
			assert.Equal(t, "non_gpt", rows[1].Reason)
			assert.Equal(t, "before_start", rows[5].Reason)
			bills, err := reader.Statements(QualityFilter{}, page)
			require.NoError(t, err)
			require.Len(t, bills, 1)
			bill := bills[0]
			assert.Equal(t, int64(1640000), bill.RefundedQuota)
			assert.Equal(t, "1640000", bill.Destinations["wallet"])
			assert.Equal(t, "credited", bill.State)
			selected, err := reader.Statements(QualityFilter{StatementID: bill.StatementID}, page)
			require.NoError(t, err)
			require.Len(t, selected, 1)
			assert.Equal(t, []string{"e"}, selected[0].EventIDs)
			unread, err := reader.Notifications(page)
			require.NoError(t, err)
			assert.Equal(t, int64(1), unread)
			require.NoError(t, reader.MarkRead(notices[0].ID, notices[0].Revision))
			require.NoError(t, reader.MarkRead(notices[0].ID, notices[0].Revision))
			require.ErrorIs(t, reader.MarkRead(notices[0].ID, notices[0].Revision-1), ErrQualityConflict)
			reader.UserID++
			hidden, err := reader.Charges(QualityFilter{StatementID: bill.StatementID}, page)
			require.NoError(t, err)
			assert.Empty(t, hidden)
			require.ErrorIs(t, reader.MarkRead(notices[0].ID, notices[0].Revision), gorm.ErrRecordNotFound)
			// Settlement past the cutoff must amend the original statement at the
			// next daily run. It must not pay immediately or mutate an old notice.
			late := QualityCharge{ChargeID: "late", UserID: 501, RequestID: "late", BusinessKey: "relay:late", Attempt: 1, AssessedQuota: 1700, SettledAtMS: due + 86400000 + 180000, GroupUID: "g", GroupKey: "fast", Model: "gpt-test", GPT: true, SentAtMS: start, Source: "wallet", State: "settled", ChargedQuota: 1700}
			require.NoError(t, db.Create(&late).Error)
			require.NoError(t, db.Create(qualityReceipt(&late)).Error)
			prooflate := testQualityTransport(late)
			require.NoError(t, db.Create(&prooflate).Error)
			next := due + 2*86400000
			require.NoError(t, RunQualitySettlement(ctx, fence, late.SettledAtMS))
			require.NoError(t, RunQualitySettlement(ctx, fence, next-1))
			require.NoError(t, db.First(&user, 501).Error)
			require.Equal(t, int64(1640100), user.Quota)
			require.NoError(t, RunQualitySettlement(ctx, fence, next))
			require.NoError(t, RunQualitySettlement(ctx, fence, next))
			require.NoError(t, db.First(&user, 501).Error)
			require.Equal(t, int64(1641800), user.Quota)
			require.NoError(t, db.Order("delivery_day").Find(&notices).Error)
			require.Len(t, notices, 2)
			assert.Equal(t, pending, notices[0].CreditedQuota)
			assert.Equal(t, int64(1700), notices[1].CreditedQuota)
			reader.UserID--
			bills, err = reader.Statements(QualityFilter{}, page)
			require.NoError(t, err)
			require.Len(t, bills, 1)
			require.Equal(t, bill.StatementID, bills[0].StatementID)
			require.Equal(t, int64(1641700), bills[0].RefundedQuota)
			adminPage := &common.PageInfo{Page: 1, PageSize: 10}
			_, err = QualityAdminRead(db, "batches", "", "", "", adminPage)
			require.NoError(t, err)
			batches := adminPage.Items.([]QualityBatchView)
			require.Len(t, batches, 2)
			for _, b := range batches {
				require.EqualValues(t, 1, b.CreditedUsers)
				require.Zero(t, b.DayPendingQuota)
				require.Zero(t, b.DayReviewCount)
			}
			var row QualityOutbox
			require.NoError(t, db.Take(&row, "charge_id=?", "late").Error)
			require.NoError(t, checkQualityDelivery(db, row))
			row.Quota++
			require.ErrorIs(t, checkQualityDelivery(db, row), ErrQualityConflict)
			duplicate := credits[0]
			duplicate.CreditID = "second"
			require.Error(t, db.Create(&duplicate).Error)
			require.NoError(t, db.Migrator().DropIndex(&QualityCredit{}, "uq_quality_credit"))
			require.Error(t, InitQuality(db))
			require.False(t, QualityReady())
		})
	}
}

func prepareQualityTestSchema(db *gorm.DB) error {
	for _, v := range QualityModels() {
		if !db.Migrator().HasTable(v) {
			if err := db.Migrator().CreateTable(v); err != nil {
				return err
			}
		}
	}
	if err := CheckQualitySchema(db); err != nil {
		return err
	}
	return db.Where("tenant_id = ?", 0).FirstOrCreate(&QualitySettings{SettlementTime: "01:00", Version: 1}).Error
}
