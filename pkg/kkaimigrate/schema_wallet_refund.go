package kkaimigrate

import (
	"context"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

const WalletRefundExpansion = "wallet-refund-v1"

func walletRefundSchemaSteps(db *gorm.DB) ([]tenantOnlineStep, error) {
	if db == nil {
		return nil, ErrSchemaNotReady
	}
	var steps []tenantOnlineStep
	for _, value := range model.WalletRefundSchemaModels() {
		s := &gorm.Statement{DB: db}
		if err := s.Parse(value); err != nil {
			return nil, err
		}
		steps = append(steps, tenantOnlineStep{key: s.Schema.Table, table: s.Schema.Table, model: value})
	}
	return steps, nil
}
func PlanWalletRefundExpansion(db *gorm.DB) (string, error) {
	steps, err := walletRefundSchemaSteps(db)
	if err != nil {
		return "", err
	}
	state, err := planOptionalTables(db, steps)
	if err != nil {
		return "", err
	}
	installed, err := model.WalletRefundTriggerInstalled(db)
	if err != nil {
		return "", err
	}
	if state == "ready" && !installed || state == "pristine" && installed {
		return "partial", nil
	}
	return state, nil
}

// CheckWalletRefundSchema verifies the installed expansion without running DDL.
func CheckWalletRefundSchema(ctx context.Context, db *gorm.DB) error {
	if ctx == nil || db == nil {
		return ErrSchemaNotReady
	}
	state, err := PlanWalletRefundExpansion(db.WithContext(ctx))
	if err != nil {
		return err
	}
	if state != "ready" {
		return fmt.Errorf("%w: %s expansion is %s", ErrSchemaNotReady, WalletRefundExpansion, state)
	}
	return nil
}

func WalletRefundPlanChecksum(db *gorm.DB) (string, error) {
	steps, err := walletRefundSchemaSteps(db)
	if err != nil {
		return "", err
	}
	ddl, err := model.WalletRefundTriggerDDL(db.Dialector.Name())
	if err != nil {
		return "", err
	}
	return optionalTablesChecksum(db, WalletRefundExpansion+"\n"+strings.Join(ddl, "\n"), steps)
}
func ApplyWalletRefundExpansion(ctx context.Context, db *gorm.DB, options Options) error {
	steps, err := walletRefundSchemaSteps(db)
	if err != nil {
		return err
	}
	if _, err := PlanWalletRefundExpansion(db); err != nil {
		return err
	}
	return applyOptionalTables(ctx, db, options, steps, model.InstallWalletRefundTrigger)
}
