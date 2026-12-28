package kkaimigrate

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// The migration owner keeps the disposable schema alive while a separately
// compiled router test opens a fresh connection pool to exactly that schema.
func TestSkydiveMigratedGateways(t *testing.T) {
	exe := os.Getenv("SKY_ROUTER_BIN")
	if os.Getenv("SKY_LOCAL_DIALECT") != DialectPostgres || exe == "" {
		t.Skip("use rehearse.py postgres --gateway")
	}
	require.True(t, filepath.IsAbs(exe))
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	db := newSkyWalletFixture(t, ctx)
	// Authorization reads more profile fields than the wallet-only test.
	for _, field := range []string{"Email", "Role", "Setting", "AuthVersion"} {
		if !db.Migrator().HasColumn(&model.User{}, field) {
			require.NoError(t, db.Migrator().AddColumn(&model.User{}, field))
		}
	}
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", 101).Updates(map[string]any{"status": common.UserStatusEnabled, "quota": 2000, "group": "default", "role": common.RoleCommonUser, "auth_version": 1}).Error)
	token := model.Token{Id: 303, UserId: 101, Key: "skyLoopback", Status: common.TokenStatusEnabled, RemainQuota: 1500, ExpiredTime: time.Now().Add(time.Hour).Unix(), ModelLimitsEnabled: true, ModelLimits: "skydive"}
	require.NoError(t, db.Create(&token).Error)
	before, err := Observe(ctx, db)
	require.NoError(t, err)
	require.ErrorIs(t, ApplySkydiveExpansion(ctx, db, Options{}), ErrUnsafeMigration)
	state, err := PlanSkydiveExpansion(db)
	require.NoError(t, err)
	require.Equal(t, "pristine", state)
	hash, err := SkydivePlanChecksum(db)
	require.NoError(t, err)
	require.Equal(t, "099b0d83293a342e4acd217b6ac3ab902071a4c591192198abd2e0da87e6ea5e", hash)
	t.Logf("PostgreSQL Skydive checksum %s", hash)
	calls := 0
	authorize := func(context.Context, *gorm.DB) error {
		calls++
		if calls == 4 {
			return ErrUnsafeMigration
		}
		return nil
	}
	require.ErrorIs(t, ApplySkydiveExpansion(ctx, db, Options{AuthorizeMutation: authorize}), ErrUnsafeMigration)
	require.Equal(t, 4, calls)
	state, err = PlanSkydiveExpansion(db)
	require.NoError(t, err)
	require.Equal(t, "pristine", state)
	require.NoError(t, ApplySkydiveExpansion(ctx, db, Options{AuthorizeMutation: authorize}))
	state, err = PlanSkydiveExpansion(db)
	require.NoError(t, err)
	require.Equal(t, "ready", state)
	var schema string
	require.NoError(t, db.Raw("SELECT current_schema()").Scan(&schema).Error)
	dsn := postgresDSNForRole(t, os.Getenv("KKAI_IMAGE_ASYNC_POSTGRES_TEST_DSN"), "", "", schema)
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestSkydiveMigratedLoop$", "-test.timeout=43s", "-test.v")
	cmd.Env = []string{"PATH=/usr/bin:/bin", "SKY_MIGRATED_DSN=" + dsn, "WALLET_REFUND_TRACKING_ENABLED=false"}
	for _, k := range []string{"SKY_WINDOWS_CLIENT", "SKY_TEST_ROOT", "SKY_TEST_PYTHON", "SKY_SUB2_FIXTURE", "SKY_TEST_OAUTH", "SKY_REDIS_ADDR", "SKY_REDIS_PASS"} {
		cmd.Env = append(cmd.Env, k+"="+os.Getenv(k))
	}
	out, err := cmd.CombinedOutput()
	t.Log(string(out))
	require.NoError(t, err)
	require.Contains(t, string(out), "--- PASS: TestSkydiveMigratedLoop ")
	var bill model.SkydiveSession
	require.NoError(t, db.Where("user_id = ? AND closed = ? AND log_pending = ?", 101, true, false).First(&bill).Error)
	require.Positive(t, bill.Charged)
	var log model.Log
	require.NoError(t, db.Where("request_id = ?", "skydive:"+bill.ID).First(&log).Error)
	require.Equal(t, bill.Charged, log.Quota)
	require.NoError(t, ApplySkydiveExpansion(ctx, db, Options{AuthorizeMutation: func(context.Context, *gorm.DB) error { return ErrUnsafeMigration }}))
	state, err = PlanSkydiveExpansion(db)
	require.NoError(t, err)
	require.Equal(t, "ready", state)
	after, err := Observe(ctx, db)
	require.NoError(t, err)
	require.Equal(t, before, after)
	t.Log("new pool consumed candidate v2 schema, persisted one reconciled bill; v21 and prior expansions unchanged")
}
