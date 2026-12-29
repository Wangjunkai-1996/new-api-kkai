package main

import (
	"bytes"
	"path/filepath"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/kkaimigrate"
	"github.com/stretchr/testify/require"
)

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
	require.NoError(t, raw.Close())
	require.NoError(t, run("check", ""))
	old := status.PlanChecksum
	status.State, status.PlanChecksum = "", ""
	require.NoError(t, common.Unmarshal(out.Bytes(), &status))
	require.Equal(t, old, status.PlanChecksum)
	require.Equal(t, "ready", status.State)
}
