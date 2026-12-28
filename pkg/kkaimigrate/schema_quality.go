package kkaimigrate

import (
	"context"

	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

const QualityExpansion = "gpt-quality-v1"

func qualitySchemaSteps(db *gorm.DB) ([]tenantOnlineStep, error) {
	if db == nil {
		return nil, ErrSchemaNotReady
	}
	var steps []tenantOnlineStep
	for _, v := range model.QualityModels() {
		stmt := &gorm.Statement{DB: db}
		if err := stmt.Parse(v); err != nil {
			return nil, err
		}
		steps = append(steps, tenantOnlineStep{key: stmt.Schema.Table, table: stmt.Schema.Table, model: v})
	}
	return steps, nil
}

func PlanQualityExpansion(db *gorm.DB) (string, error) {
	steps, err := qualitySchemaSteps(db)
	if err != nil {
		return "", err
	}
	state, err := planOptionalTables(db, steps)
	if err != nil || state != "ready" {
		return state, err
	}
	if err = model.CheckQualitySchema(db); err != nil {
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
	steps, err := qualitySchemaSteps(db)
	if err != nil {
		return "", err
	}
	return optionalTablesChecksum(db, QualityExpansion, steps)
}
func ApplyQualityExpansion(ctx context.Context, db *gorm.DB, opts Options) error {
	steps, err := qualitySchemaSteps(db)
	if err != nil {
		return err
	}
	return applyOptionalTables(ctx, db, opts, steps, func(tx *gorm.DB) error {
		if err := model.CheckQualitySchema(tx); err != nil {
			return err
		}
		return tx.Where("tenant_id=0").FirstOrCreate(&model.QualitySettings{Version: 1, SettlementTime: "01:00"}).Error
	})
}
