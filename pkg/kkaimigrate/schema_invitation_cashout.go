package kkaimigrate

import (
	"context"

	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

const CashoutExpansion = "invitation-cashout-v1"

func cashoutSchemaSteps() []tenantOnlineStep {
	return []tenantOnlineStep{{key: "invitation_cashout_feedback", table: "invitation_cashout_feedback", model: &model.CashoutFeedback{}}}
}

func PlanCashoutExpansion(db *gorm.DB) (string, error) {
	return planOptionalTables(db, cashoutSchemaSteps())
}

func CashoutPlanChecksum(db *gorm.DB) (string, error) {
	return optionalTablesChecksum(db, CashoutExpansion, cashoutSchemaSteps())
}

func ApplyCashoutExpansion(ctx context.Context, db *gorm.DB, options Options) error {
	return applyOptionalTables(ctx, db, options, cashoutSchemaSteps(), nil)
}
