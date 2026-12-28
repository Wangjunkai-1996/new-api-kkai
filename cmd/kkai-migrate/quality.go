package main

import (
	"context"
	"io"

	"github.com/QuantumNous/new-api/pkg/kkaimigrate"
)

const qualityProofPath = "/run/quality-expansion/proof.json"

func runQualityExpansion(ctx context.Context, dsn, operation, proofPath string, output io.Writer) error {
	return runOptionalExpansion(ctx, dsn, operation, proofPath, output, qualityProofPath, kkaimigrate.QualityExpansion, "kkai_quality_expansion_proof_v1", kkaimigrate.PlanQualityExpansion, kkaimigrate.QualityPlanChecksum, kkaimigrate.ApplyQualityExpansion)
}
