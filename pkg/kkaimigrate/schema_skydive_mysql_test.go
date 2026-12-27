package kkaimigrate

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Explicit, fixture-only alternative for MySQL 5.7. Quote one reserved word
// in the v18 test setup before the driver parses it. No catalog changes, no
// receipt edits. Remove the callback before any Skydive statements execute.
func skyQuotedMySQLFixture(t *testing.T) *gorm.DB {
	t.Helper()
	db := newImageAsyncDatabaseFixture(t, DialectMySQL)
	ctx := context.Background()
	offline := prepareRequestTicketExpandFixture(t, db)
	_, err := ApplyRequestTicketExpand(ctx, db, offline)
	require.NoError(t, err)
	_, err = ApplyInvoiceExpand(ctx, db, offline)
	require.NoError(t, err)
	require.NoError(t, db.Exec("ALTER TABLE top_ups ADD COLUMN user_id BIGINT NULL, ADD COLUMN create_time BIGINT NULL").Error)
	var original string
	for _, s := range walletPaymentSchemaStatements[DialectMySQL] {
		if strings.HasPrefix(s.SQL, "CREATE TABLE IF NOT EXISTS wallet_topup_runs (") {
			original = s.SQL
		}
	}
	require.Contains(t, original, "\ncursor BIGINT,")
	quoted := strings.Replace(original, "\ncursor BIGINT,", "\n`cursor` BIGINT,", 1)
	calls := 0
	const name = "test:sky_mysql57_quote_v18"
	require.NoError(t, db.Callback().Raw().Before("gorm:raw").Register(name, func(tx *gorm.DB) {
		if tx.Statement.SQL.String() == original {
			tx.Statement.SQL.Reset()
			tx.Statement.SQL.WriteString(quoted)
			calls++
		}
	}))
	_, err = ApplyWalletPaymentExpand(ctx, db, offline)
	require.NoError(t, db.Callback().Raw().Remove(name))
	require.NoError(t, err)
	require.Equal(t, 1, calls)
	t.Log("MySQL fixture only: quoted wallet_topup_runs.cursor once during v18 setup")
	_, err = ApplyShopExpand(ctx, db, offline)
	require.NoError(t, err)
	_, err = ApplyMembershipPaymentExpand(ctx, db, offline)
	require.NoError(t, err)
	_, err = ApplyMembershipBillingRecoveryExpand(ctx, db, offline)
	require.NoError(t, err)
	return db
}
