package kkaimigrate

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestSkydiveRehearsal(t *testing.T) {
	for _, dialect := range []string{DialectSQLite, DialectPostgres, DialectMySQL} {
		t.Run(dialect, func(t *testing.T) {
			if dialect != DialectSQLite && os.Getenv("SKY_LOCAL_DIALECT") != dialect {
				t.Skip("use the temporary container runner")
			}
			ctx := context.Background()
			var db *gorm.DB
			if dialect == DialectMySQL && os.Getenv("SKY_MYSQL_QUOTE_V18") == "1" {
				db = skyQuotedMySQLFixture(t)
			} else {
				db = newVideoMediaMetadataExpansionDB(t, dialect)
			}
			offline := Options{Offline: true}
			if dialect == DialectPostgres {
				_, err := ApplyRC49OnlineExpansion(ctx, db, offline)
				require.NoError(t, err)
			}
			_, err := ApplyVideoMediaMetadataExpand(ctx, db, offline)
			require.NoError(t, err)
			before, err := Observe(ctx, db)
			require.NoError(t, err)
			require.EqualValues(t, 21, before.CurrentVersion)
			require.Equal(t, VideoMediaMetadataExpansionDigest(), before.Expansions[VideoMediaMetadataExpansion])
			if dialect == DialectPostgres {
				require.Equal(t, RC49OnlineExpansionDigest(), before.Expansions[RC49OnlineExpansion])
				require.NoError(t, CheckRequired(ctx, db))
			}
			var ledger, final []AppliedMigration
			require.NoError(t, db.Order("version").Find(&ledger).Error)
			var old, afterUser tenantV12User
			require.NoError(t, db.First(&old, 101).Error)
			require.Equal(t, " Legacy ", old.Username)
			_, err = rehearseSkydive(ctx, db, Options{})
			require.ErrorIs(t, err, ErrUnsafeMigration)
			state, err := rehearseSkydive(ctx, db, Options{DryRun: true})
			require.NoError(t, err)
			require.Equal(t, "pristine", state)
			require.False(t, db.Migrator().HasTable(&skyReceiptV2{}))
			require.False(t, db.Migrator().HasTable(&skySessionV2{}))

			// Interrupt between the indexes, after a committed CREATE TABLE.
			denied := errors.New("fixture: stop before second index")
			_, err = rehearseSkydive(ctx, db, Options{Offline: true, AuthorizeMutation: func(_ context.Context, tx *gorm.DB) error {
				if tx.Migrator().HasTable(&skySessionV2{}) && tx.Migrator().HasIndex("skydive_sessions", "idx_sky_open") {
					return denied
				}
				return nil
			}})
			require.ErrorIs(t, err, denied)
			require.False(t, db.Migrator().HasIndex("skydive_sessions", "idx_skydive_sessions_expires"))
			var partial skyReceiptV2
			require.NoError(t, db.First(&partial).Error)
			require.Equal(t, "building", partial.State)
			require.Equal(t, before.MigrationSetDigest, partial.SourceDigest)
			require.Zero(t, partial.CompletedAt)
			state, err = rehearseSkydive(ctx, db, offline)
			require.NoError(t, err)
			require.Equal(t, "done", state)
			row := model.SkydiveSession{ID: "bfb70872-ab00-4397-a80d-000000000001", UserID: 101, TokenID: 9, PerMinute: 600, UsedMS: 1201, Charged: 20, Closed: true, Expires: 1888888888, SettledAt: 1888888800, UseGroup: "fixture", LogPending: true}
			require.NoError(t, db.Create(&row).Error)
			var saved model.SkydiveSession
			var receipt, repeated skyReceiptV2
			require.NoError(t, db.First(&receipt).Error)
			require.Equal(t, partial.CreatedAt, receipt.CreatedAt)
			require.Equal(t, "done", receipt.State)
			state, err = rehearseSkydive(ctx, db, Options{Offline: true, AuthorizeMutation: func(context.Context, *gorm.DB) error { return denied }})
			require.NoError(t, err)
			require.Equal(t, "done", state)
			require.NoError(t, db.First(&repeated).Error)
			require.Equal(t, receipt, repeated)
			require.NoError(t, db.Where("id = ?", row.ID).First(&saved).Error)
			require.Equal(t, row, saved)
			if dialect == DialectMySQL {
				// Use the candidate table on real MySQL with changed-row semantics.
				old := model.DB
				model.DB = db
				defer func() { model.DB = old }()
				live := model.SkydiveSession{ID: "bfb70872-ab00-4397-a80d-000000000002", UserID: 101, TokenID: 9, PerMinute: 600, UseGroup: "lab"}
				require.NoError(t, db.Create(&live).Error)
				require.NoError(t, model.MeterSkydive(ctx, live.ID, 5001))
				require.NoError(t, model.MeterSkydive(ctx, live.ID, 5001))
				require.ErrorIs(t, model.MeterSkydive(ctx, live.ID, 4999), model.ErrTaskBillingStateConflict)
				require.ErrorIs(t, model.MeterSkydive(ctx, row.ID, row.UsedMS), model.ErrTaskBillingStateConflict)
				require.NoError(t, db.Delete(&live).Error)
				t.Log("same checkpoint replay accepted, rollback and closed receipt refused")
			}
			require.NoError(t, db.First(&afterUser, 101).Error)
			require.Equal(t, old, afterUser)
			require.NoError(t, db.Order("version").Find(&final).Error)
			require.Equal(t, ledger, final)
			after, err := Observe(ctx, db)
			require.NoError(t, err)
			require.Equal(t, before, after)
			if dialect == DialectPostgres {
				require.NoError(t, CheckRequired(ctx, db))
			}
			t.Logf("preserved v%d, %d ledger rows, %d prior expansions, source %s, plan %s", before.CurrentVersion, len(ledger), len(before.Expansions), before.MigrationSetDigest, receipt.PlanChecksum)

			require.NoError(t, db.Model(&receipt).Update("plan_checksum", "tampered").Error)
			_, err = rehearseSkydive(ctx, db, offline)
			require.ErrorIs(t, err, ErrChecksumMismatch)
			require.NoError(t, db.Model(&receipt).Update("plan_checksum", partial.PlanChecksum).Error)
			require.NoError(t, db.Migrator().DropIndex(&skySessionV2{}, "idx_sky_open"))
			_, err = rehearseSkydive(ctx, db, offline)
			require.ErrorIs(t, err, ErrSchemaNotReady)
			require.False(t, db.Migrator().HasIndex("skydive_sessions", "idx_sky_open"))
			require.NoError(t, db.Delete(&receipt).Error)
			_, err = rehearseSkydive(ctx, db, offline)
			require.ErrorIs(t, err, ErrSchemaNotReady)
			var n int64
			require.NoError(t, db.Model(&skySessionV2{}).Count(&n).Error)
			require.EqualValues(t, 1, n)
			t.Log("refused altered checksum, missing index and unreceipted table")
		})
	}
}

// Only disposable fixtures may simulate a partially committed DDL sequence.
func rehearseSkydive(ctx context.Context, db *gorm.DB, opts Options) (string, error) {
	if ctx == nil || db == nil || (!opts.Offline && !opts.DryRun) {
		return "", ErrUnsafeMigration
	}
	dialect, err := dialectName(db)
	if err != nil {
		return "", err
	}
	var state string
	err = withMigrationLock(ctx, db, dialect, func(tx *gorm.DB) error {
		const v = MembershipBillingRecoverySchemaVersion
		if err := checkThroughVersion(ctx, tx, v, v, v); err != nil {
			return err
		}
		var e error
		state, e = applySkydiveSteps(ctx, tx, dialect, opts)
		return e
	})
	return state, err
}
