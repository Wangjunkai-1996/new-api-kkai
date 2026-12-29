package main

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/kkaimigrate"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestQualityV2SourceProof(t *testing.T) {
	expired := errors.New("proof expired before mutation")
	authorize := func(context.Context, *gorm.DB) error { return expired }
	for _, tc := range []struct {
		observed, confirmed string
		allowed             bool
	}{
		{"pristine", "pristine", true}, {"v1_ready", "v1_ready", true},
		{"pristine", "v1_ready", false}, {"v1_ready", "pristine", false},
		{"pristine", "", false}, {"v1_ready", "", false},
		{"v1_active", "v1_active", false}, {"partial", "partial", false},
		{"ready", "ready", false}, {"", "", false},
	} {
		t.Run(tc.observed+"_with_"+tc.confirmed, func(t *testing.T) {
			check, err := qualityV2Authorization(tc.observed, tc.confirmed, authorize)
			if !tc.allowed {
				require.ErrorIs(t, err, kkaimigrate.ErrUnsafeMigration)
				require.Nil(t, check)
				return
			}
			require.NoError(t, err)
			require.ErrorIs(t, check(t.Context(), nil), expired)
		})
	}
}

func TestQualityExpansionCommand(t *testing.T) {
	dsn := "sqlite://" + filepath.Join(t.TempDir(), "schema.db")
	var out bytes.Buffer
	run := func(op, proof string) error {
		out.Reset()
		return runQualityExpansion(t.Context(), dsn, op, proof, &out)
	}
	require.NoError(t, run("plan", ""))
	var status struct {
		Schema       string
		State        string
		PlanChecksum string `json:"plan_checksum"`
	}
	require.NoError(t, common.Unmarshal(out.Bytes(), &status))
	require.Equal(t, kkaimigrate.QualityExpansion, status.Schema)
	require.Equal(t, "pristine", status.State)
	require.Len(t, status.PlanChecksum, 64)
	require.Error(t, run("check", ""))
	require.Error(t, run("apply", ""))
	require.Error(t, run("apply", videoWebhookProofPath))
	require.Error(t, run("plan", qualityProofPath))
	db, err := openDatabase(dsn)
	require.NoError(t, err)
	raw, err := db.DB()
	require.NoError(t, err)
	tables, err := db.Migrator().GetTables()
	require.NoError(t, err)
	require.Empty(t, tables)
	require.NoError(t, kkaimigrate.ApplyQualityExpansion(t.Context(), db, kkaimigrate.Options{Offline: true}))
	defer raw.Close()
	require.NoError(t, run("check", ""))
	old := status.PlanChecksum
	status.State, status.PlanChecksum = "", ""
	require.NoError(t, common.Unmarshal(out.Bytes(), &status))
	require.Equal(t, old, status.PlanChecksum)
	require.Equal(t, "ready", status.State)

	runV2 := func(op, proof string) error {
		out.Reset()
		return runQualityV2Expansion(t.Context(), dsn, op, proof, &out)
	}
	require.NoError(t, runV2("plan", ""))
	require.NoError(t, common.Unmarshal(out.Bytes(), &status))
	require.Equal(t, kkaimigrate.QualityV2Expansion, status.Schema)
	require.Equal(t, "partial", status.State)
	require.NotEqual(t, old, status.PlanChecksum)
	require.Error(t, runV2("check", ""))
	require.Error(t, runV2("apply", ""))
	require.Error(t, runV2("apply", videoWebhookProofPath))
	require.NoError(t, kkaimigrate.ApplyQualityV2Expansion(t.Context(), db, kkaimigrate.Options{Offline: true}))
	require.NoError(t, runV2("check", ""))
	require.NoError(t, common.Unmarshal(out.Bytes(), &status))
	require.Equal(t, "ready", status.State)
	require.NoError(t, run("check", ""))
}
