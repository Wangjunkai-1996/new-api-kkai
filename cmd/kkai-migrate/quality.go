package main

import (
	"context"
	"io"

	"github.com/QuantumNous/new-api/pkg/kkaimigrate"
	"gorm.io/gorm"
)

const qualityProofPath = "/run/quality-expansion/proof.json"

func runQualityExpansion(ctx context.Context, dsn, operation, proofPath string, output io.Writer) error {
	return runOptionalExpansion(ctx, dsn, operation, proofPath, output, qualityProofPath, kkaimigrate.QualityExpansion, "kkai_quality_expansion_proof_v1", kkaimigrate.PlanQualityExpansion, kkaimigrate.QualityPlanChecksum, kkaimigrate.ApplyQualityExpansion)
}

func runQualityV2Expansion(ctx context.Context, dsn, operation, proofPath string, output io.Writer) error {
	return runOptionalExpansion(ctx, dsn, operation, proofPath, output, qualityProofPath, kkaimigrate.QualityV2Expansion, "kkai_quality_expansion_proof_v2", kkaimigrate.PlanQualityV2Expansion, kkaimigrate.QualityV2PlanChecksum, kkaimigrate.ApplyQualityV2Expansion)
}

// The controller binds its confirmed source state to the short-lived proof.
// Revalidate it once under the migration lock and keep checking runtime
// evidence and proof expiry before each individual mutation.
func qualityV2Authorization(state, source string, authorize func(context.Context, *gorm.DB) error) (func(context.Context, *gorm.DB) error, error) {
	if state != source || (state != "pristine" && state != "v1_ready") {
		return nil, kkaimigrate.ErrUnsafeMigration
	}
	checked := false
	return func(ctx context.Context, tx *gorm.DB) error {
		if err := authorize(ctx, tx); err != nil {
			return err
		}
		if !checked {
			if err := kkaimigrate.RequireQualityV2Source(tx, source); err != nil {
				return err
			}
			checked = true
		}
		return nil
	}, nil
}
