package kkaimigrate

import (
	"context"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
)

type skyReceiptV2 struct {
	Step         string `gorm:"type:varchar(32);primaryKey;not null"`
	PlanChecksum string `gorm:"type:char(64);not null"`
	SourceDigest string `gorm:"type:varchar(71);not null"`
	State        string `gorm:"type:varchar(16);not null"`
	CreatedAt    int64  `gorm:"not null"`
	CompletedAt  int64  `gorm:"not null"`
}

func (skyReceiptV2) TableName() string { return "kkai_skydive_steps" }

// Frozen separately from the application model. Indexes are checked in DDL order.
type skySessionV2 struct {
	ID         string `gorm:"type:varchar(36);primaryKey;not null"`
	UserID     int64  `gorm:"not null"`
	TokenID    int64  `gorm:"not null"`
	PerMinute  int64  `gorm:"not null"`
	UsedMS     int64  `gorm:"not null"`
	Charged    int64  `gorm:"not null"`
	Closed     bool   `gorm:"not null"`
	Expires    int64  `gorm:"not null"`
	UseGroup   string `gorm:"type:varchar(64);not null"`
	LogPending bool   `gorm:"not null"`
	SettledAt  int64  `gorm:"not null"`
}

func (skySessionV2) TableName() string { return "skydive_sessions" }

var skyIndexes = []indexSpec{
	{Name: "idx_sky_open", Table: "skydive_sessions", Columns: []string{"user_id", "closed"}},
	{Name: "idx_skydive_sessions_expires", Table: "skydive_sessions", Columns: []string{"expires"}},
	{Name: "idx_sky_pending", Table: "skydive_sessions", Columns: []string{"log_pending", "settled_at"}},
}

func skyDDL(dialect string) []string {
	integer, flag, suffix := "BIGINT", "BOOLEAN", ""
	if dialect == DialectSQLite {
		integer, flag = "INTEGER", "NUMERIC"
	}
	if dialect == DialectMySQL {
		suffix = " ENGINE=InnoDB DEFAULT CHARSET=utf8mb4"
	}
	ddl := []string{
		fmt.Sprintf(`CREATE TABLE kkai_skydive_steps (
step VARCHAR(32) NOT NULL PRIMARY KEY,
plan_checksum CHAR(64) NOT NULL,
source_digest VARCHAR(71) NOT NULL,
state VARCHAR(16) NOT NULL,
created_at %[1]s NOT NULL,
completed_at %[1]s NOT NULL
)%[2]s`, integer, suffix),
		fmt.Sprintf(`CREATE TABLE skydive_sessions (
id VARCHAR(36) NOT NULL PRIMARY KEY,
user_id %[1]s NOT NULL,
token_id %[1]s NOT NULL,
per_minute %[1]s NOT NULL,
used_ms %[1]s NOT NULL,
charged %[1]s NOT NULL,
closed %[2]s NOT NULL,
expires %[1]s NOT NULL,
use_group VARCHAR(64) NOT NULL,
log_pending %[2]s NOT NULL,
settled_at %[1]s NOT NULL
)%[3]s`, integer, flag, suffix),
	}
	for _, idx := range skyIndexes {
		ddl = append(ddl, "CREATE INDEX "+idx.Name+" ON "+idx.Table+" ("+strings.Join(idx.Columns, ", ")+")")
	}
	return ddl
}

func checkSkyTable(db *gorm.DB, table interface{ TableName() string }, pk string, count int) error {
	name := table.TableName()
	if err := (tenantOnlineStep{key: name, table: name, model: table}).validate(db); err != nil {
		return err
	}
	cols, err := db.Migrator().ColumnTypes(table)
	if err != nil {
		return err
	}
	if len(cols) != count {
		return fmt.Errorf("%w: unexpected columns in %s", ErrSchemaNotReady, name)
	}
	for _, c := range cols {
		if nullable, known := c.Nullable(); !known || nullable {
			return fmt.Errorf("%w: nullable column in %s", ErrSchemaNotReady, name)
		}
		if db.Dialector.Name() != DialectPostgres {
			if primary, known := c.PrimaryKey(); !known || primary != (c.Name() == pk) {
				return fmt.Errorf("%w: wrong primary key in %s", ErrSchemaNotReady, name)
			}
		}
	}
	return nil
}

// Return only the missing suffix of an owned plan. A done receipt is immutable.
func skyPending(db *gorm.DB, expected skyReceiptV2, ddl []string) (string, []string, error) {
	sessions := db.Migrator().HasTable(&skySessionV2{})
	var rows []skyReceiptV2
	receipts := db.Migrator().HasTable(&skyReceiptV2{})
	if receipts {
		if err := checkSkyTable(db, &skyReceiptV2{}, "step", 6); err != nil {
			return "", nil, err
		}
		if err := db.Limit(2).Find(&rows).Error; err != nil {
			return "", nil, err
		}
	}
	if len(rows) == 0 {
		if sessions {
			return "", nil, fmt.Errorf("%w: unreceipted skydive table", ErrSchemaNotReady)
		}
		if receipts {
			return "empty", ddl[1:], nil
		}
		return "pristine", ddl, nil
	}
	r := rows[0]
	if len(rows) != 1 || r.Step != expected.Step || r.PlanChecksum != expected.PlanChecksum || r.SourceDigest != expected.SourceDigest ||
		r.CreatedAt <= 0 || (r.State != "building" && r.State != "done") ||
		(r.State == "done" && r.CompletedAt < r.CreatedAt) || (r.State == "building" && r.CompletedAt != 0) {
		return "", nil, ErrChecksumMismatch
	}
	if !sessions {
		if r.State == "done" {
			return "", nil, ErrSchemaNotReady
		}
		return "building", ddl[1:], nil
	}
	if err := checkSkyTable(db, &skySessionV2{}, "id", 11); err != nil {
		return "", nil, err
	}
	next := 2
	for i, idx := range skyIndexes {
		if !db.Migrator().HasIndex(idx.Table, idx.Name) {
			continue
		}
		if next != 2+i {
			return "", nil, ErrSchemaNotReady
		}
		if err := validateTenantOnlineIndex(db, idx.Table, idx.Name, idx.Columns, false); err != nil {
			return "", nil, err
		}
		next++
	}
	if r.State == "done" && next != len(ddl) {
		return "", nil, ErrSchemaNotReady
	}
	return r.State, ddl[next:], nil
}

// The controller protocol is v1. The frozen DDL uses the v2 session layout
// with durable usage-log recovery. Neither changes the canonical v21 ledger.
const SkydiveExpansion = "skydive-v1"

func skyPlan(dialect string) (skyReceiptV2, []string) {
	ddl := skyDDL(dialect)
	return skyReceiptV2{Step: "sessions", State: "building", CreatedAt: time.Now().Unix(),
		PlanChecksum: tenantOnlineHash("skydive-v2\n" + dialect + "\n" + strings.Join(ddl, "\n")),
		SourceDigest: migrationSetDigest(dialect, planItemsForDialect(dialect, MembershipBillingRecoverySchemaVersion))}, ddl
}

func SkydivePlanChecksum(db *gorm.DB) (string, error) {
	if db == nil {
		return "", ErrSchemaNotReady
	}
	dialect, err := dialectName(db)
	if err != nil {
		return "", err
	}
	r, _ := skyPlan(dialect)
	return r.PlanChecksum, nil
}

func PlanSkydiveExpansion(db *gorm.DB) (string, error) {
	if db == nil {
		return "", ErrSchemaNotReady
	}
	dialect, err := dialectName(db)
	if err != nil {
		return "", err
	}
	r, ddl := skyPlan(dialect)
	state, _, err := skyPending(db, r, ddl)
	if err != nil {
		return "", err
	}
	if state == "done" {
		return "ready", nil
	}
	return state, nil
}

// The production controller accepts only pristine or fully verified tables.
// On PostgreSQL all DDL and the independent receipt commit atomically.
func ApplySkydiveExpansion(ctx context.Context, db *gorm.DB, opts Options) error {
	if ctx == nil || db == nil || opts.AuthorizeMutation == nil || opts.Offline || opts.DryRun || db.Dialector.Name() != DialectPostgres {
		return ErrUnsafeMigration
	}
	return withMigrationLock(ctx, db, DialectPostgres, func(locked *gorm.DB) error {
		if err := CheckRequired(ctx, locked); err != nil {
			return err
		}
		return locked.Transaction(func(tx *gorm.DB) error {
			state, err := PlanSkydiveExpansion(tx)
			if err != nil {
				return err
			}
			if state == "ready" {
				return nil
			}
			if state != "pristine" {
				return ErrSchemaNotReady
			}
			_, err = applySkydiveSteps(ctx, tx, DialectPostgres, opts)
			return err
		})
	})
}

func applySkydiveSteps(ctx context.Context, tx *gorm.DB, dialect string, opts Options) (string, error) {
	var state string
	err := func() error {
		receipt, ddl := skyPlan(dialect)
		var pending []string
		var err error
		state, pending, err = skyPending(tx, receipt, ddl)
		if err != nil || opts.DryRun || state == "done" {
			return err
		}
		authorize := func() error {
			if opts.AuthorizeMutation != nil {
				return opts.AuthorizeMutation(ctx, tx)
			}
			return ctx.Err()
		}
		if state == "pristine" {
			if err := authorize(); err != nil {
				return err
			}
			if err := tx.Exec(pending[0]).Error; err != nil {
				return err
			}
			pending = pending[1:]
			if err := checkSkyTable(tx, &skyReceiptV2{}, "step", 6); err != nil {
				return err
			}
		}
		if state != "building" {
			if err := authorize(); err != nil {
				return err
			}
			if err := tx.Create(&receipt).Error; err != nil {
				return err
			}
		}
		for _, sql := range pending {
			if err := authorize(); err != nil {
				return err
			}
			if err := tx.Exec(sql).Error; err != nil {
				return err
			}
		}
		if err := authorize(); err != nil {
			return err
		}
		current, remaining, err := skyPending(tx, receipt, ddl)
		if err != nil {
			return err
		}
		if current != "building" || len(remaining) != 0 {
			return ErrSchemaNotReady
		}
		result := tx.Model(&skyReceiptV2{}).Where("step = ? AND state = ? AND source_digest = ? AND plan_checksum = ? AND created_at <= ?", receipt.Step, "building", receipt.SourceDigest, receipt.PlanChecksum, time.Now().Unix()).Updates(map[string]any{"state": "done", "completed_at": time.Now().Unix()})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrSchemaNotReady
		}
		state, _, err = skyPending(tx, receipt, ddl)
		if err == nil && state != "done" {
			return ErrSchemaNotReady
		}
		return err
	}()
	return state, err
}
