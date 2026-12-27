package main

import (
	"context"
	"io"

	"github.com/QuantumNous/new-api/pkg/kkaimigrate"
)

const cashoutProofPath = "/run/invitation-cashout-expansion/proof.json"

func runCashoutExpansion(ctx context.Context, dsn, operation, proofPath string, output io.Writer) error {
	return runOptionalExpansion(ctx, dsn, operation, proofPath, output, cashoutProofPath, kkaimigrate.CashoutExpansion, "kkai_invitation_cashout_expansion_proof_v1", kkaimigrate.PlanCashoutExpansion, kkaimigrate.CashoutPlanChecksum, kkaimigrate.ApplyCashoutExpansion)
}
