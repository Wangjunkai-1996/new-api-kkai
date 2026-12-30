package model

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Keep the simulated dispatch clock consistent with the attempt start.
func testQualityTransport(c QualityCharge) QualityDispatchProof {
	c.UpdatedAtMS = c.SentAtMS - 1
	return transportQualityProof(&c, c.SentAtMS)
}

func workerFaultFixture(t *testing.T, count int) (*gorm.DB, MembershipRecoveryLeaderFence, int64) {
	t.Helper()
	db, _ := ledgerFixture(t)
	return seedWorkerFaults(t, db, count)
}
func seedWorkerFaults(t *testing.T, db *gorm.DB, count int) (*gorm.DB, MembershipRecoveryLeaderFence, int64) {
	t.Helper()
	return seedWorkerDay(t, db, count, "2026-12-26")
}

func seedWorkerDay(t *testing.T, db *gorm.DB, count int, day string) (*gorm.DB, MembershipRecoveryLeaderFence, int64) {
	t.Helper()
	require.NoError(t, db.Migrator().CreateTable(&KKAIJobLease{}))
	fence := MembershipRecoveryLeaderFence{Name: "fault-test", Holder: "one", Fence: 3}
	require.NoError(t, db.Create(&KKAIJobLease{LeaseName: fence.Name, Holder: fence.Holder, LeaseUntil: time.Now().Unix() + 120, Fence: fence.Fence}).Error)
	due, err := qualityDue(day, "01:00")
	require.NoError(t, err)
	sent := due - 2*time.Hour.Milliseconds()
	require.NoError(t, db.Create(&QualityEvent{GroupUID: "uid1", EventID: "worker-event", StartAtMS: sent, EndAtMS: sent + 1000, ConfirmedUntilMS: sent + 1000, PolicyVersion: 1}).Error)
	var bills []QualityCharge
	var receipts []QualityBillingReceipt
	var proofs []QualityDispatchProof
	for i := 0; i < count; i++ {
		id := fmt.Sprintf("bill-%05d", i)
		c := QualityCharge{ChargeID: id, UserID: 17, RequestID: id, BusinessKey: "relay:" + id, Attempt: 1, AssessedQuota: 3, SettledAtMS: sent + 1, GroupUID: "uid1", GroupKey: "g1", Model: "gpt-5.5", GPT: true, SentAtMS: sent, Source: "wallet", State: "settled", ChargedQuota: 3}
		bills = append(bills, c)
		receipts = append(receipts, *qualityReceipt(&c))
		proofs = append(proofs, testQualityTransport(c))
	}
	require.NoError(t, db.CreateInBatches(&bills, 20).Error)
	require.NoError(t, db.CreateInBatches(&receipts, 20).Error)
	require.NoError(t, db.CreateInBatches(&proofs, 20).Error)
	return db, fence, due
}

func checkWorkerAccounting(t *testing.T, db *gorm.DB, credited, notified int64) {
	t.Helper()
	ledgerAmounts(t, db, 100+3*credited, 100, 0)
	var actual int64
	require.NoError(t, db.Model(&QualityCredit{}).Count(&actual).Error)
	require.Equal(t, credited, actual)
	require.NoError(t, db.Model(&QualityOutbox{}).Where("pending=?", true).Count(&actual).Error)
	require.Equal(t, credited-notified, actual)
	var notices []QualityNotification
	require.NoError(t, db.Find(&notices).Error)
	if notified == 0 {
		require.Empty(t, notices)
		return
	}
	require.Len(t, notices, 1)
	require.Equal(t, 3*notified, notices[0].CreditedQuota)
	require.Equal(t, notified, notices[0].Revision)
}

// Inject faults inside the real settlement transaction. Inputs are fixed
// test clauses, and each fixture owns a disposable database or PG schema.
func installQualityOutboxFault(t *testing.T, db *gorm.DB, event, condition, failure string) func() {
	t.Helper()
	when := ""
	if condition != "" {
		when = " WHEN (" + condition + ")"
	}
	sql := "CREATE TRIGGER quality_fault " + event + " ON quality_outboxes"
	drop := "DROP TRIGGER quality_fault"
	body := "UPDATE kkai_job_leases SET fence=fence+1"
	if db.Dialector.Name() == "postgres" {
		if failure != "" {
			body = "RAISE EXCEPTION '" + failure + "'"
		}
		require.NoError(t, db.Exec("CREATE OR REPLACE FUNCTION quality_fault_fn() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN "+body+"; RETURN NEW; END; $$").Error)
		sql += " FOR EACH ROW" + when + " EXECUTE PROCEDURE quality_fault_fn()"
		drop += " ON quality_outboxes"
	} else {
		if failure != "" {
			body = "SELECT RAISE(ABORT,'" + failure + "')"
		}
		sql += when + " BEGIN " + body + "; END"
	}
	require.NoError(t, db.Exec(sql).Error)
	return func() { t.Helper(); require.NoError(t, db.Exec(drop).Error) }
}

func TestQualityWorkerFaultRecovery(t *testing.T) {
	db, fence, due := workerFaultFixture(t, 1)
	ctx := t.Context()
	// Triggers run inside the real business transaction, after the debit
	// was credited and the outbox inserted. Neither failure may leave a receipt.
	for _, fault := range []struct {
		failure   string
		lostFence bool
	}{
		{"injected outbox failure", false},
		{"", true},
	} {
		remove := installQualityOutboxFault(t, db, "AFTER INSERT", "", fault.failure)
		err := processQualityTx(ctx, fence, "bill-00000", due, false, false)
		if fault.lostFence {
			require.ErrorIs(t, err, ErrMembershipRecoveryFenceLost)
		} else {
			require.ErrorContains(t, err, "injected outbox failure")
		}
		checkWorkerAccounting(t, db, 0, 0)
		for _, table := range []any{&QualityStatement{}, &QualityRefundItem{}, &QualityBatch{}} {
			var rows int64
			require.NoError(t, db.Model(table).Count(&rows).Error)
			require.Zero(t, rows)
		}
		remove()
	}
	// Stop at a real commit boundary and transfer leadership before delivery.
	require.NoError(t, processQualityTx(ctx, fence, "bill-00000", due, false, false))
	checkWorkerAccounting(t, db, 1, 0)
	require.NoError(t, db.Model(&KKAIJobLease{}).Where("lease_name=?", fence.Name).UpdateColumn("fence", 4).Error)
	require.ErrorIs(t, RunQualitySettlement(ctx, fence, due), ErrMembershipRecoveryFenceLost)
	checkWorkerAccounting(t, db, 1, 0)
	fence.Fence++
	remove := installQualityOutboxFault(t, db, "AFTER UPDATE OF pending", "NOT NEW.pending", "injected notice failure")
	require.ErrorContains(t, RunQualitySettlement(ctx, fence, due), "injected notice failure")
	checkWorkerAccounting(t, db, 1, 0)
	remove()
	for range 2 {
		require.NoError(t, RunQualitySettlement(ctx, fence, due+61000))
	}
	checkWorkerAccounting(t, db, 1, 1)
}

func TestQualityWorkerFaultQueueProgress(t *testing.T) {
	db, fence, due := workerFaultFixture(t, 101)
	ctx := t.Context()
	remove := installQualityOutboxFault(t, db, "BEFORE INSERT", "NEW.charge_id<'bill-00100'", "injected first page failure")
	require.ErrorContains(t, RunQualitySettlement(ctx, fence, due), "injected first page failure")
	checkWorkerAccounting(t, db, 0, 0)
	require.NoError(t, RunQualitySettlement(ctx, fence, due+1000))
	checkWorkerAccounting(t, db, 1, 1)
	remove()
	require.NoError(t, RunQualitySettlement(ctx, fence, due+61000))
	checkWorkerAccounting(t, db, 101, 101)
	var batch QualityBatch
	require.NoError(t, db.Take(&batch).Error)
	require.Equal(t, "completed", batch.State)
}

func TestQualityWorkerFaultOutboxProgress(t *testing.T) {
	db, fence, due := workerFaultFixture(t, 2)
	ctx := t.Context()
	// A full page of orphaned deliveries must not block valid notifications.
	for i := 0; i < 100; i++ {
		row := QualityOutbox{ChargeID: fmt.Sprintf("bad-%03d", i), UserID: 17, Pending: true, Quota: 1, DeliveryDay: QualityDay(due)}
		require.NoError(t, db.Create(&row).Error)
	}
	require.Error(t, RunQualitySettlement(ctx, fence, due))
	require.NoError(t, RunQualitySettlement(ctx, fence, due+1000))
	var invalid int64
	require.NoError(t, db.Model(&QualityOutbox{}).Where("charge_id LIKE ? AND pending=?", "bad-%", true).Count(&invalid).Error)
	require.EqualValues(t, 100, invalid)
	require.NoError(t, db.Where("charge_id LIKE ?", "bad-%").Delete(&QualityOutbox{}).Error)
	checkWorkerAccounting(t, db, 2, 2)
}

func TestQualityWorkerFaultConcurrentBacklog(t *testing.T) {
	for _, engine := range []string{"sqlite", "mysql", "postgres"} {
		if engine != "sqlite" && os.Getenv("QUALITY_LOAD_"+engine+"_PORT") == "" {
			continue
		}
		t.Run(engine, func(t *testing.T) { testQualityConcurrentBacklog(t, engine) })
	}
}
func testQualityConcurrentBacklog(t *testing.T, engine string) {
	const n = 320
	t.Setenv("WALLET_REFUND_TRACKING_ENABLED", "false")
	oldBatch, oldRedis := common.BatchUpdateEnabled, common.RedisEnabled
	common.BatchUpdateEnabled, common.RedisEnabled = false, false
	t.Cleanup(func() { common.BatchUpdateEnabled, common.RedisEnabled = oldBatch, oldRedis })
	db := qualityIsolatedDB(t, engine, true)
	require.NoError(t, db.Migrator().CreateTable(&User{}, &Token{}))
	require.NoError(t, db.Create(&User{Id: 17, Username: "ledger", Quota: 100}).Error)
	require.NoError(t, db.Create(&Token{Id: 5, UserId: 17, Key: "test", RemainQuota: 100}).Error)
	require.NoError(t, db.Create(&QualityPolicy{GroupUID: "uid1", GroupKey: "g1", Mode: "covered"}).Error)
	db, fence, due := seedWorkerFaults(t, db, n)
	if engine != "sqlite" {
		pool, err := db.DB()
		require.NoError(t, err)
		pool.SetMaxOpenConns(6)
		pool.SetMaxIdleConns(6)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 80*time.Second)
	defer cancel()
	require.NoError(t, db.Model(&QualityCharge{}).Where("charge_id<?", "bill-00160").UpdateColumn("next_check_ms", due).Error)
	started := time.Now()
	require.NoError(t, RunQualitySettlement(ctx, fence, due))
	var scheduled int64
	require.NoError(t, db.Model(&QualityCredit{}).Where("charge_id<?", "bill-00160").Count(&scheduled).Error)
	require.EqualValues(t, 50, scheduled)
	checkWorkerAccounting(t, db, 100, 100)
	var active QualityBatch
	require.NoError(t, db.Take(&active).Error)
	require.Equal(t, "running", active.State)
	start := make(chan struct{})
	results := make(chan error, 6)
	for range 6 {
		go func() {
			<-start
			for range 4 {
				if err := RunQualitySettlement(ctx, fence, due); err != nil {
					results <- err
					return
				}
			}
			results <- nil
		}()
	}
	close(start)
	var workers []error
	for range 6 {
		workers = append(workers, <-results)
	}
	for _, err := range workers {
		require.NoError(t, err)
	}
	checkWorkerAccounting(t, db, n, n)
	var b QualityBatch
	require.NoError(t, db.Take(&b).Error)
	require.Equal(t, "completed", b.State)
	require.EqualValues(t, n, b.CreditedCount)
	require.EqualValues(t, n*3, b.RefundedQuota)
	t.Logf("%d charges, 6 workers x 4 passes, %s elapsed %s", n, engine, time.Since(started))
}

func TestQualityWorkerFaultDeliveryFairness(t *testing.T) {
	db, fence, due := workerFaultFixture(t, 200)
	ctx := t.Context()
	// Model a queue recovering from an outage while new credits keep coming.
	for i := 0; i < 200; i++ {
		require.NoError(t, processQualityTx(ctx, fence, fmt.Sprintf("bill-%05d", i), due, false, false))
	}
	require.NoError(t, db.Model(&QualityOutbox{}).Where("charge_id<?", "bill-00100").UpdateColumn("retry_at_ms", due).Error)
	more, err := drainQualityOutbox(ctx, fence, due)
	require.NoError(t, err)
	require.True(t, more)
	checkWorkerAccounting(t, db, 200, 100)
	var recovered int64
	require.NoError(t, db.Model(&QualityOutbox{}).Where("charge_id<? AND pending=?", "bill-00100", false).Count(&recovered).Error)
	require.EqualValues(t, 50, recovered)
	require.NoError(t, RunQualitySettlement(ctx, fence, due))
	checkWorkerAccounting(t, db, 200, 200)
}
