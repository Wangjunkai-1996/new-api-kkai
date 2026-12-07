package model

import (
	"context"
	"fmt"
	"net"
	"os"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/glebarez/sqlite"
	mysqldriver "github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func walletOverviewTestDB(t *testing.T, dialect string) *gorm.DB {
	t.Helper()
	var dialector gorm.Dialector
	loopbackHosts := []string{"127.0.0.1", "::1", "localhost"}
	switch dialect {
	case "sqlite":
		dialector = sqlite.Open("file:wallet_usage_overview?mode=memory&cache=shared")
	case "postgres":
		dsn := os.Getenv("KKAI_WALLET_OVERVIEW_POSTGRES_TEST_DSN")
		if dsn == "" {
			t.Skip("KKAI_WALLET_OVERVIEW_POSTGRES_TEST_DSN is unset")
		}
		config, err := pgx.ParseConfig(dsn)
		require.NoError(t, err)
		require.Contains(t, loopbackHosts, config.Host)
		for _, fallback := range config.Fallbacks {
			require.Contains(t, loopbackHosts, fallback.Host)
		}
		require.Equal(t, "wallet_fixture", config.Database)
		dialector = postgres.Open(dsn)
	case "mysql":
		dsn := os.Getenv("KKAI_WALLET_OVERVIEW_MYSQL_TEST_DSN")
		if dsn == "" {
			t.Skip("KKAI_WALLET_OVERVIEW_MYSQL_TEST_DSN is unset")
		}
		config, err := mysqldriver.ParseDSN(dsn)
		require.NoError(t, err)
		require.Equal(t, "tcp", config.Net)
		host, _, err := net.SplitHostPort(config.Addr)
		require.NoError(t, err)
		require.Contains(t, loopbackHosts, host)
		require.Equal(t, "wallet_fixture", config.DBName)
		dialector = mysql.Open(dsn)
	}
	db, err := gorm.Open(dialector, &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, sqlDB.Close()) })
	oldDB := DB
	DB = db
	t.Cleanup(func() { DB = oldDB })
	require.NoError(t, db.Exec(`CREATE TABLE users (
		id INTEGER PRIMARY KEY, tenant_id BIGINT NOT NULL, status INTEGER NOT NULL,
		deleted_at TIMESTAMP NULL, auth_version BIGINT NOT NULL, quota BIGINT NOT NULL)`).Error)
	t.Cleanup(func() { assert.NoError(t, db.Exec("DROP TABLE users").Error) })
	require.NoError(t, db.Exec(`CREATE TABLE kkai_membership_billing (
		request_id VARCHAR(128) PRIMARY KEY, user_id INTEGER NOT NULL, account_id BIGINT NOT NULL DEFAULT 0,
		billing_scope VARCHAR(16) NOT NULL, source VARCHAR(16) NOT NULL, state VARCHAR(24) NOT NULL,
		snapshot TEXT NOT NULL, reserved_quota BIGINT NOT NULL, charged_quota BIGINT NOT NULL, settled_at BIGINT NOT NULL)`).Error)
	t.Cleanup(func() { assert.NoError(t, db.Exec("DROP TABLE kkai_membership_billing").Error) })
	require.NoError(t, db.Exec("CREATE INDEX idx_membership_billing_user ON kkai_membership_billing (user_id)").Error)
	return db
}

func TestWalletUsageOverviewDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "postgres", "mysql"} {
		t.Run(dialect, func(t *testing.T) {
			db := walletOverviewTestDB(t, dialect)
			ctx := context.Background()
			// 16:00 UTC is midnight the next day in Beijing.
			midnight := time.Date(2026, 12, 6, 16, 0, 0, 0, time.UTC)
			identity := AuthSessionIdentity{UserID: 61, UserAuthVersion: 3}
			require.NoError(t, db.Exec(`INSERT INTO users (id, tenant_id, status, auth_version, quota)
				VALUES (61, 0, ?, 3, 41900000), (62, 0, ?, 1, 9999),
				(63, 8, ?, 1, 4444), (64, 0, ?, 1, 9999), (65, 0, ?, 1, -200)`,
				common.UserStatusEnabled, common.UserStatusDisabled, common.UserStatusEnabled,
				common.UserStatusEnabled, common.UserStatusEnabled).Error)
			require.NoError(t, db.Exec("UPDATE users SET deleted_at = CURRENT_TIMESTAMP WHERE id = 64").Error)

			insert := func(id string, userID int, scope, source, state, snapshot string, reserved, charged int64, settledAt time.Time) {
				t.Helper()
				require.NoError(t, db.Exec(`INSERT INTO kkai_membership_billing
					(request_id, user_id, billing_scope, source, state, snapshot, reserved_quota, charged_quota, settled_at)
					VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
					id, userID, scope, source, state, snapshot, reserved, charged, settledAt.Unix()).Error)
			}
			held := func(id, snapshot string, quota int64) {
				insert(id, 61, MembershipBillingScopeRelay, MembershipWalletSource, "reserved", snapshot, quota, 0, time.Unix(0, 0))
			}
			settled := func(id, snapshot string, quota int64, at time.Time) {
				insert(id, 61, MembershipBillingScopeRelay, MembershipWalletSource, "settled", snapshot, 0, quota, at)
			}
			const member = `{"account_id":9223372036854775807}`
			held("past-member", member, 9007199254740993)
			held("active-member", `{"account_id":7}`, 500000)
			held("old-ordinary", `{}`, 8800)
			held("new-ordinary", `{"account_id":0}`, 8800)
			held("integer-zero", `{"account_id":-0}`, 8800)
			held("no-amount", `broken`, 0)
			settled("previous-day", `{"account_id":12}`, 10, midnight.Add(-time.Second))
			settled("at-midnight", member, 800, midnight)
			settled("at-cutoff", `{"account_id":45}`, 123, midnight.Add(time.Second))
			settled("ordinary", `{}`, 777, midnight)
			settled("future-malformed", `broken`, 999, midnight.Add(2*time.Second))
			insert("other-user", 62, MembershipBillingScopeRelay, MembershipWalletSource, "reserved", `broken`, 9999, 0, midnight)
			insert("wrong-scope", 61, MembershipBillingScopeTask, MembershipWalletSource, "reserved", `broken`, 9999, 0, midnight)
			insert("wrong-source", 61, MembershipBillingScopeRelay, MembershipSource, "reserved", `broken`, 9999, 0, midnight)
			insert("released", 61, MembershipBillingScopeRelay, MembershipWalletSource, "released", `broken`, 9999, 0, midnight)

			previous, err := GetWalletUsageOverview(ctx, identity, midnight.Add(-time.Second))
			require.NoError(t, err)
			assert.Equal(t, "2026-12-06", previous.SettlementDay)
			assert.Equal(t, "10", previous.MemberWalletSettledTodayQuota)
			now := midnight.Add(time.Second)
			overview, err := GetWalletUsageOverview(ctx, identity, now)
			require.NoError(t, err)
			assert.Equal(t, dto.WalletUsageOverview{
				AsOf: now.Unix(), AvailableQuota: "41900000", MemberWalletReservedQuota: "9007199255240993",
				MemberWalletReservedCount: 2, MemberWalletSettledTodayQuota: "923",
				SettlementDay: "2026-12-07", SettlementTimezone: "Asia/Shanghai",
			}, overview)
			for _, user := range []AuthSessionIdentity{
				{UserID: 61, UserAuthVersion: 2}, {UserID: 62, UserAuthVersion: 1},
				{UserID: 63, UserAuthVersion: 1}, {UserID: 64, UserAuthVersion: 1}, {UserID: 66, UserAuthVersion: 1},
			} {
				_, err = GetWalletUsageOverview(ctx, user, now)
				assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
			}
			empty, err := GetWalletUsageOverview(ctx, AuthSessionIdentity{UserID: 65, UserAuthVersion: 1}, now)
			require.NoError(t, err)
			assert.Equal(t, "-200", empty.AvailableQuota)
			assert.Equal(t, "0", empty.MemberWalletReservedQuota)
			assert.Zero(t, empty.MemberWalletReservedCount)
			assert.Equal(t, "0", empty.MemberWalletSettledTodayQuota)

			invalidSnapshots := []string{`broken`, `null`, `[]`, `{"account_id":null}`, `{"account_id":-1}`,
				`{"account_id":0.0}`, `{"account_id":1.0}`, `{"account_id":1e0}`, `{"account_id":"1"}`,
				`{"account_id":true}`, `{"account_id":9223372036854775808}`}
			for index, snapshot := range invalidSnapshots {
				id := fmt.Sprintf("invalid-%d", index)
				held(id, snapshot, 100)
				result, readErr := GetWalletUsageOverview(ctx, identity, now)
				assert.Error(t, readErr, "invalid snapshot case %d", index)
				assert.Empty(t, result)
				require.NoError(t, db.Exec("DELETE FROM kkai_membership_billing WHERE request_id = ?", id).Error)
			}
			settled("negative-settlement", member, -1, now)
			_, err = GetWalletUsageOverview(ctx, identity, now)
			assert.Error(t, err)
			require.NoError(t, db.Exec("DELETE FROM kkai_membership_billing WHERE request_id = ?", "negative-settlement").Error)

			require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
				if err := tx.Exec("UPDATE users SET quota = quota + 499500 WHERE id = 61").Error; err != nil {
					return err
				}
				return tx.Exec("UPDATE kkai_membership_billing SET state = 'settled', settled_at = ?, charged_quota = 500 WHERE request_id = ?", now.Unix(), "active-member").Error
			}))
			afterSettlement, err := GetWalletUsageOverview(ctx, identity, now)
			require.NoError(t, err)
			assert.Equal(t, "42399500", afterSettlement.AvailableQuota)
			assert.Equal(t, "9007199254740993", afterSettlement.MemberWalletReservedQuota)
			assert.EqualValues(t, 1, afterSettlement.MemberWalletReservedCount)
			assert.Equal(t, "1423", afterSettlement.MemberWalletSettledTodayQuota)

			cancelled, cancel := context.WithCancel(ctx)
			cancel()
			_, err = GetWalletUsageOverview(cancelled, identity, now)
			assert.ErrorIs(t, err, context.Canceled)
		})
	}
}
