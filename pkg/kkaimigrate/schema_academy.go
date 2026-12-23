package kkaimigrate

import (
	"context"

	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

const AcademyExpansion = "academy-v1"

func academySchemaSteps() []tenantOnlineStep {
	return []tenantOnlineStep{
		{key: "academy_catalogs", table: "academy_catalogs", model: &model.AcademyCatalog{}},
		{key: "academy_articles", table: "academy_articles", model: &model.AcademyArticle{}},
		{key: "academy_assets", table: "academy_assets", model: &model.AcademyAsset{}},
	}
}

func PlanAcademyExpansion(db *gorm.DB) (string, error) {
	return planOptionalTables(db, academySchemaSteps())
}

func AcademyPlanChecksum(db *gorm.DB) (string, error) {
	return optionalTablesChecksum(db, AcademyExpansion, academySchemaSteps())
}

func ApplyAcademyExpansion(ctx context.Context, db *gorm.DB, options Options) error {
	return applyOptionalTables(ctx, db, options, academySchemaSteps(), nil)
}
