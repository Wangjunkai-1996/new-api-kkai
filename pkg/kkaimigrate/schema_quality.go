package kkaimigrate

import (
	"context"
	"slices"

	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const QualityExpansion = "gpt-quality-v1"
const QualityV2Expansion = "gpt-quality-v2"

func qualitySchemaSteps(db *gorm.DB, models []any) ([]tenantOnlineStep, error) {
	if db == nil {
		return nil, ErrSchemaNotReady
	}
	var steps []tenantOnlineStep
	for _, v := range models {
		stmt := &gorm.Statement{DB: db}
		if err := stmt.Parse(v); err != nil {
			return nil, err
		}
		steps = append(steps, tenantOnlineStep{key: stmt.Schema.Table, table: stmt.Schema.Table, model: v})
	}
	return steps, nil
}

func PlanQualityExpansion(db *gorm.DB) (string, error) {
	return planQualityTables(db, model.QualityV1Models(), model.CheckQualityV1Schema)
}

// V2 includes the full v1 contract, so both a fresh install and an upgrade
// validate existing tables and create only the missing tables.
func PlanQualityV2Expansion(db *gorm.DB) (string, error) {
	if db == nil || db.Dialector.Name() != DialectPostgres {
		return planQualityTables(db, model.QualityModels(), model.CheckQualitySchema)
	}
	layout, err := qualityV2Layout(db)
	if err != nil {
		return "", err
	}
	switch layout {
	case "pristine", "partial":
		return layout, nil
	case "v1":
		// A generic partial schema is not an approved upgrade source.
		// Validate every v1 table, constraint, index and the settings row.
		state, err := PlanQualityExpansion(db)
		if err != nil || state != "ready" {
			return "partial", err
		}
		var settings model.QualitySettings
		if err := db.Where("tenant_id=0").Take(&settings).Error; err != nil {
			return "", err
		}
		if !settings.Paused {
			return "v1_active", nil
		}
		return "v1_ready", nil
	case "v2":
		state, err := planQualityTables(db, model.QualityModels(), model.CheckQualitySchema)
		if state != "ready" {
			return "partial", err
		}
		return state, err
	default:
		return "", ErrSchemaNotReady
	}
}

// Check the exact relation set in one catalog snapshot. HasTable alone
// cannot distinguish an absent object from a failed catalog lookup.
func qualityV2Layout(db *gorm.DB) (string, error) {
	steps, err := qualitySchemaSteps(db, model.QualityModels())
	if err != nil {
		return "", err
	}
	names := make([]string, len(steps))
	for i, s := range steps {
		names[i] = s.table
	}
	var existing []string
	if err := db.Raw(`SELECT c.relname FROM pg_catalog.pg_class c
		JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
		WHERE n.nspname=current_schema() AND c.relname IN ?`, names).Scan(&existing).Error; err != nil {
		return "", err
	}
	return classifyQualityLayout(names[:len(model.QualityV1Models())], names, existing), nil
}

func classifyQualityLayout(v1, all, existing []string) string {
	if len(existing) == 0 {
		return "pristine"
	}
	want := v1
	state := "v1"
	if len(existing) == len(all) {
		want, state = all, "v2"
	}
	if len(existing) != len(want) {
		return "partial"
	}
	for _, name := range want {
		if !slices.Contains(existing, name) {
			return "partial"
		}
	}
	return state
}

// Called from the first mutation authorization inside the DDL transaction.
// Keep the v1 pause locked through commit. Rechecking every subsequent
// table against the old layout would reject our own in-transaction DDL.
func RequireQualityV2Source(tx *gorm.DB, source string) error {
	if tx == nil || tx.Dialector.Name() != DialectPostgres {
		return ErrUnsafeMigration
	}
	if _, ok := tx.Statement.ConnPool.(gorm.TxCommitter); !ok {
		return ErrUnsafeMigration
	}
	layout, err := qualityV2Layout(tx)
	if err != nil {
		return err
	}
	if layout == "pristine" && source == "pristine" {
		return nil
	}
	if layout != "v1" || source != "v1_ready" {
		return ErrUnsafeMigration
	}
	var settings model.QualitySettings
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("tenant_id=0").Take(&settings).Error; err != nil {
		return err
	}
	if !settings.Paused {
		return ErrUnsafeMigration
	}
	return nil
}

func planQualityTables(db *gorm.DB, models []any, check func(*gorm.DB) error) (string, error) {
	steps, err := qualitySchemaSteps(db, models)
	if err != nil {
		return "", err
	}
	state, err := planOptionalTables(db, steps)
	if err != nil || state != "ready" {
		return state, err
	}
	if err = check(db); err != nil {
		return "", err
	}
	var count int64
	if err = db.Model(&model.QualitySettings{}).Where("tenant_id=0").Count(&count).Error; err != nil {
		return "", err
	}
	if count != 1 {
		return "partial", nil
	}
	return "ready", nil
}

func QualityPlanChecksum(db *gorm.DB) (string, error) {
	steps, err := qualitySchemaSteps(db, model.QualityV1Models())
	if err != nil {
		return "", err
	}
	return optionalTablesChecksum(db, QualityExpansion, steps)
}

func ApplyQualityExpansion(ctx context.Context, db *gorm.DB, opts Options) error {
	return applyQualityTables(ctx, db, opts, model.QualityV1Models(), model.CheckQualityV1Schema, false)
}

func QualityV2PlanChecksum(db *gorm.DB) (string, error) {
	steps, err := qualitySchemaSteps(db, model.QualityModels())
	if err != nil {
		return "", err
	}
	return optionalTablesChecksum(db, QualityV2Expansion, steps)
}

func ApplyQualityV2Expansion(ctx context.Context, db *gorm.DB, opts Options) error {
	// An isolated rehearsal must start with the same pause as production.
	// FirstOrCreate leaves the existing v1 settings intact.
	return applyQualityTables(ctx, db, opts, model.QualityModels(), model.CheckQualitySchema, true)
}

func applyQualityTables(ctx context.Context, db *gorm.DB, opts Options, models []any, check func(*gorm.DB) error, initiallyPaused bool) error {
	steps, err := qualitySchemaSteps(db, models)
	if err != nil {
		return err
	}
	return applyOptionalTables(ctx, db, opts, steps, func(tx *gorm.DB) error {
		if err := check(tx); err != nil {
			return err
		}
		if err := tx.Where("tenant_id=0").FirstOrCreate(&model.QualitySettings{Version: 1, SettlementTime: "01:00", Paused: initiallyPaused}).Error; err != nil {
			return err
		}
		if initiallyPaused && tx.Dialector.Name() == DialectPostgres {
			return model.TryQualityCutover(tx)
		}
		return nil
	})
}
