package service

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// This suite runs the actual worker against a private on-disk WAL database.
// The parent kills an independent process at a database callback barrier.
// None of the child cleanup handlers or application shutdown hooks run.
func TestQualityWorkerProcessRecovery(t *testing.T) {
	if testing.Short() {
		t.Skip("process recovery integration")
	}
	n := 32
	if os.Getenv("KKAI_TEST_QUALITY_PROCESS_LOAD") == "1" {
		n = 5000
	}
	dir := t.TempDir()
	nonce := common.GetUUID()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "fixture"), []byte(nonce), 0600))
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Second)
	defer cancel()
	exe, err := os.Executable()
	require.NoError(t, err)
	var run func(string, bool)
	run = func(stage string, crash bool) {
		t.Helper()
		cmd := exec.CommandContext(ctx, exe, "-test.run=^TestQualityWorkerProcessChild$", "-test.v", "-test.timeout=140s")
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "KKAI_TEST_QUALITY_STAGE="+stage, "KKAI_TEST_QUALITY_NONCE="+nonce)
		out, err := cmd.StdoutPipe()
		require.NoError(t, err)
		cmd.Stderr = cmd.Stdout
		require.NoError(t, cmd.Start())
		var logs strings.Builder
		var killed bool
		scanner := bufio.NewScanner(out)
		for scanner.Scan() {
			line := scanner.Text()
			fmt.Fprintln(&logs, line)
			if strings.HasPrefix(line, "STAGE ") {
				t.Logf("pid=%d %s", cmd.Process.Pid, line)
			}
			if line == "STAGE recover fence=4" {
				// Attempt takeover from the old instance while the new
				// leader drains the committed backlog.
				run("stale", false)
			}
			if crash && line == "BARRIER "+stage {
				require.NoError(t, cmd.Process.Kill())
				killed = true
			}
		}
		err = cmd.Wait()
		require.NoError(t, scanner.Err())
		if crash {
			require.True(t, killed, logs.String())
			require.Equal(t, -1, cmd.ProcessState.ExitCode())
		} else {
			require.NoError(t, err, logs.String())
		}
	}
	run("seed", false)
	db := qualityProcessDB(t, filepath.Join(dir, "worker.sqlite"))
	checkQualityProcess(t, db, n, 0, false)
	for i, stage := range []string{"precommit", "postcommit", "notification"} {
		run(stage, true)
		checkQualityProcess(t, db, n, min(100*i, n), false)
	}
	run("recover", false)
	checkQualityProcess(t, db, n, n, true)
	run("stale", false)
	checkQualityProcess(t, db, n, n, true)
}

func qualityProcessDB(t *testing.T, path string) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { pool.Close() })
	return db
}

func TestQualityWorkerProcessChild(t *testing.T) {
	stage := os.Getenv("KKAI_TEST_QUALITY_STAGE")
	if stage == "" {
		t.Skip("subprocess helper")
	}
	marker, err := os.ReadFile("fixture")
	require.NoError(t, err)
	require.NotEmpty(t, marker)
	require.Equal(t, string(marker), os.Getenv("KKAI_TEST_QUALITY_NONCE"))
	if stage == "seed" {
		_, err := os.Stat("worker.sqlite")
		require.ErrorIs(t, err, os.ErrNotExist)
	} else {
		_, err := os.Stat("worker.sqlite")
		require.NoError(t, err)
	}
	db := qualityProcessDB(t, "worker.sqlite")
	model.DB = db
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	common.BatchUpdateEnabled, common.RedisEnabled = false, false
	t.Setenv("KKAI_QUALITY_ENABLED", "1")
	t.Setenv("WALLET_REFUND_TRACKING_ENABLED", "false")
	t.Setenv("KKAI_QUALITY_MODEL_ALIASES", "")
	if stage == "seed" {
		n := 32
		if os.Getenv("KKAI_TEST_QUALITY_PROCESS_LOAD") == "1" {
			n = 5000
		}
		seedQualityProcess(t, db, n)
		return
	}
	require.NoError(t, model.InitQuality(db))
	ctx := t.Context()
	leases := NewKKAILeaderLeaseStore(db, ImageWorkerLeaderLeaseName)
	if stage == "stale" {
		ok, err := leases.TryAcquire(ctx, "precommit", time.Second)
		require.NoError(t, err)
		require.False(t, ok)
		require.ErrorIs(t, QualityWorker("precommit").Run(ctx), model.ErrMembershipRecoveryFenceLost)
		require.ErrorIs(t, model.RunQualitySettlement(ctx, model.MembershipRecoveryLeaderFence{Name: ImageWorkerLeaderLeaseName, Holder: "precommit", Fence: 1}, time.Now().UnixMilli()), model.ErrMembershipRecoveryFenceLost)
		fmt.Println("STAGE stale rejected")
		return
	}
	ttl := 3 * time.Second
	if stage == "recover" {
		ttl = 60 * time.Second
	}
	// Wait on the database clock. Never rewrite, backdate or release a lease.
	deadline := time.Now().Add(10 * time.Second)
	for {
		ok, err := leases.TryAcquire(ctx, stage, ttl)
		require.NoError(t, err)
		if ok {
			break
		}
		require.True(t, time.Now().Before(deadline))
		time.Sleep(50 * time.Millisecond)
	}
	lease, err := leases.Current(ctx)
	require.NoError(t, err)
	fmt.Printf("STAGE %s fence=%d\n", stage, lease.Fence)
	job := QualityWorker(stage)
	if stage != "recover" {
		block := func(tx *gorm.DB) {
			// The v2 duplicate-credit check also reads the outbox inside
			// the payment transaction. Only delivery discovery runs outside
			// it, after the page of payments has durably committed.
			if _, inTx := tx.Statement.ConnPool.(gorm.TxCommitter); stage == "postcommit" && inTx {
				return
			}
			if tx.Error == nil && tx.Statement.Table == "quality_outboxes" {
				fmt.Println("BARRIER " + stage)
				<-ctx.Done()
			}
		}
		switch stage {
		case "precommit":
			require.NoError(t, db.Callback().Create().After("gorm:create").Register("test:precommit", block))
		case "postcommit":
			require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:postcommit", block))
		case "notification":
			require.NoError(t, db.Callback().Update().After("gorm:update").Register("test:notification", block))
		default:
			t.Fatal("unknown stage")
		}
		t.Fatal("missed crash barrier", job.Run(ctx))
	}
	require.EqualValues(t, 4, lease.Fence)
	started := time.Now()
	for round := 1; round <= 30; round++ {
		ok, err := leases.Renew(ctx, stage, ttl)
		require.NoError(t, err)
		require.True(t, ok)
		start := time.Now()
		require.NoError(t, job.Run(ctx))
		var remaining, pending int64
		require.NoError(t, db.Model(&model.QualityCharge{}).Where("refunded_quota=0").Count(&remaining).Error)
		require.NoError(t, db.Model(&model.QualityOutbox{}).Where("pending=?", true).Count(&pending).Error)
		fmt.Printf("STAGE round=%d remaining=%d pending=%d duration=%s\n", round, remaining, pending, time.Since(start))
		if remaining+pending == 0 {
			require.NoError(t, job.Run(ctx)) // idempotent extra pass
			fmt.Printf("STAGE complete elapsed=%s\n", time.Since(started))
			return
		}
	}
	t.Fatal("backlog did not drain")
}

func seedQualityProcess(t *testing.T, db *gorm.DB, n int) {
	t.Helper()
	started := time.Now()
	for _, v := range append(model.QualityModels(), &model.User{}, &model.Token{}, &model.KKAIJobLease{}, &model.Option{}) {
		require.NoError(t, db.Migrator().CreateTable(v))
	}
	require.NoError(t, db.Create(&model.QualitySettings{SettlementTime: "01:00", Version: 1}).Error)
	require.NoError(t, model.InitQuality(db))
	sent := time.Now().AddDate(0, 0, -4).UnixMilli()
	require.NoError(t, db.Create(&model.QualityPolicy{GroupUID: "week", GroupKey: "grp", Mode: "off", PolicyVersion: 2, EffectiveAtMS: sent + 200000000}).Error)
	require.NoError(t, db.Create(&model.QualityEvent{GroupUID: "week", EventID: "incident", StartAtMS: sent, EndAtMS: sent + 100000000, ConfirmedUntilMS: sent + 100000000, PolicyVersion: 1}).Error)
	for i := 1; i <= 8; i++ {
		require.NoError(t, db.Create(&model.User{Id: i, Username: fmt.Sprintf("acct%d", i), AffCode: fmt.Sprintf("test%d", i), Quota: 100000}).Error)
		require.NoError(t, db.Create(&model.Token{Id: i, UserId: i, Key: fmt.Sprintf("fixture-key-%d", i), RemainQuota: 100000}).Error)
	}
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("req-%05d", i)
		origin := model.QualityOrigin{UserID: i%8 + 1, TokenID: i%8 + 1, GroupKey: "grp", Model: "gpt-5.5", BusinessKey: "relay:" + id, RequestID: id}
		c, _, err := model.StartQualityReservation(origin, "wallet", 1)
		require.NoError(t, err)
		a, err := model.BeginQualityAttempt(origin, "wallet", 0)
		require.NoError(t, err)
		sentAt := sent + int64((i/8)%2)*86400000
		a.UpdatedAtMS = sentAt - 1
		require.NoError(t, model.FinishQualityAttempt(a, sentAt, false))
		_, err = model.SettleQualityReservation(c.ChargeID, 3, origin)
		require.NoError(t, err)
	}
	// Advance only the fixture's billing age, preserving the real wallet and
	// Key mutations, original dispatch times and debit receipts.
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		for _, v := range []any{&model.QualityCharge{}, &model.QualityBillingReceipt{}} {
			if err := tx.Model(v).Where("tenant_id=0").UpdateColumn("settled_at_ms", gorm.Expr("sent_at_ms + 1")).Error; err != nil {
				return err
			}
		}
		return tx.Model(&model.QualityCharge{}).Where("user_id<=4").UpdateColumn("next_check_ms", sent+200000000).Error
	}))
	fmt.Printf("STAGE seed n=%d actual wallet and key debits duration=%s\n", n, time.Since(started))
}

func checkQualityProcess(t *testing.T, db *gorm.DB, n, paid int, done bool) {
	t.Helper()
	var wallet, key, used, credits, pending, notices int64
	for _, q := range []struct {
		table any
		col   string
		out   *int64
	}{
		{&model.User{}, "quota", &wallet}, {&model.Token{}, "remain_quota", &key}, {&model.Token{}, "used_quota", &used},
		{&model.QualityCredit{}, "quota", &credits}, {&model.QualityNotification{}, "credited_quota", &notices},
	} {
		require.NoError(t, db.Model(q.table).Select("COALESCE(SUM("+q.col+"),0)").Scan(q.out).Error)
	}
	require.NoError(t, db.Model(&model.QualityOutbox{}).Where("pending=?", true).Count(&pending).Error)
	require.EqualValues(t, 800000-3*(n-paid), wallet)
	require.Equal(t, wallet, key)
	require.EqualValues(t, 3*(n-paid), used)
	require.EqualValues(t, paid*3, credits)
	if !done {
		require.Zero(t, notices)
		require.EqualValues(t, paid, pending)
	} else {
		require.Equal(t, credits, notices)
		require.Zero(t, pending)
		var mismatch int64
		for _, sql := range []string{
			"SELECT COUNT(*) FROM users WHERE quota<>100000",
			"SELECT COUNT(*) FROM tokens WHERE remain_quota<>100000 OR used_quota<>0",
			"SELECT COUNT(*) FROM quality_charges WHERE refunded_quota<>3 OR key_restored_quota<>3",
			"SELECT COUNT(*) FROM quality_batches WHERE state<>'completed'",
			"SELECT COUNT(*) FROM quality_statements WHERE state<>'credited'",
			"SELECT COUNT(*) FROM quality_outboxes o WHERE NOT EXISTS (SELECT 1 FROM quality_notifications n WHERE o.notification_id=n.id AND n.user_id=o.user_id AND n.delivery_day=o.delivery_day)",
			"SELECT COUNT(*) FROM quality_refund_items WHERE state<>'credited' OR key_restored_quota<>3",
			"SELECT COUNT(*) FROM quality_notifications n WHERE n.credited_quota<>(SELECT SUM(o.quota) FROM quality_outboxes o WHERE o.notification_id=n.id AND o.user_id=n.user_id)",
		} {
			require.NoError(t, db.Raw(sql).Scan(&mismatch).Error)
			require.Zero(t, mismatch, sql)
		}
		for _, table := range []any{&model.QualityCredit{}, &model.QualityRefundItem{}, &model.QualityOutbox{}} {
			require.NoError(t, db.Model(table).Count(&mismatch).Error)
			require.EqualValues(t, n, mismatch)
		}
		var statements, notifications, batchCount int64
		require.NoError(t, db.Model(&model.QualityStatement{}).Count(&statements).Error)
		require.EqualValues(t, 16, statements)
		require.NoError(t, db.Model(&model.QualityNotification{}).Count(&notifications).Error)
		require.NoError(t, db.Model(&model.QualityBatch{}).Count(&batchCount).Error)
		// A real run may cross midnight and split the delivery day.
		require.GreaterOrEqual(t, notifications, int64(8))
		require.GreaterOrEqual(t, batchCount, int64(2))
		t.Logf("statements=%d notifications=%d batches=%d", statements, notifications, batchCount)
		var batches struct{ Total, Rows int64 }
		require.NoError(t, db.Model(&model.QualityBatch{}).Select("SUM(refunded_quota) AS total,SUM(credited_count) AS rows").Scan(&batches).Error)
		require.Equal(t, credits, batches.Total)
		require.EqualValues(t, n, batches.Rows)
	}
	t.Logf("n=%d paid=%d wallet=%d key=%d used=%d credits=%d pending=%d notices=%d", n, paid, wallet, key, used, credits, pending, notices)
}
