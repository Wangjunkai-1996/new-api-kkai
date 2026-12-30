package model

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestQualitySimulationLargeDay(t *testing.T) {
	for _, engine := range []string{"sqlite", "postgres", "mysql"} {
		if engine != "sqlite" && os.Getenv("QUALITY_CAPACITY_"+engine) != "1" {
			continue
		}
		t.Run(engine, func(t *testing.T) {
			db := qualityTestDB(t, engine)
			t.Setenv("KKAI_QUALITY_MODEL_ALIASES", "")
			t.Setenv("WALLET_REFUND_TRACKING_ENABLED", "false")
			require.NoError(t, db.Migrator().CreateTable(&KKAIImageGeneration{}, &Task{}, &Log{}, &WalletRefundUsage{}, &WalletRefundFundingAccount{}, &SubscriptionPreConsumeRecord{}, &Ability{}, &User{}, &Token{}, &MembershipBillingRecord{}, &MembershipAccount{}, &MembershipUserState{}, &KKAIJobLease{}))
			base := time.Date(2025, 12, 26, 10, 0, 0, 0, QualityZone).UnixMilli()
			p := QualityPolicy{GroupUID: "g", GroupKey: "default", Mode: "off", Model: "gpt-5", PolicyVersion: 1, EffectiveAtMS: base - 60000, EvidenceState: "ok"}
			require.NoError(t, db.Create(&p).Error)
			require.NoError(t, db.Create(&Ability{Group: p.GroupKey, Model: p.Model, Enabled: true, ChannelId: 1}).Error)
			require.NoError(t, db.Create(&User{Id: 17, Username: "capacity", Quota: 500}).Error)
			require.NoError(t, db.Create(&Token{Id: 5, UserId: 17, Key: "fixture", RemainQuota: 99}).Error)
			require.NoError(t, db.Create(&MembershipAccount{ID: 31, UserID: 17, Status: MembershipActive, AmountUsed: 50000, ExpiresAt: base/1000 + 180000}).Error)
			require.NoError(t, db.Create(&MembershipUserState{UserID: 17, CurrentAccountID: 31}).Error)
			require.NoError(t, db.Create(&KKAIJobLease{LeaseName: "capacity", Holder: "writer", LeaseUntil: time.Now().Unix() + 600, Fence: 1}).Error)
			for i, status := range []string{"degraded", "passed"} {
				require.NoError(t, db.Create(&QualityProbe{GroupUID: "g", GroupKey: p.GroupKey, TaskID: status, ProbeID: status, PolicyVersion: 1, CheckedAtMS: base + int64(i)*300000, Status: status, State: "completed", Model: p.Model}).Error)
			}
			// Both sources independently exceed the former cutoff. Every charge in
			// each interval has the same timestamp, including the recovery boundary.
			const perSource = 10001
			var charges []QualityCharge
			var receipts []QualityBillingReceipt
			var proofs []QualityDispatchProof
			var members []MembershipBillingRecord
			for i := 0; i < perSource; i++ {
				id := fmt.Sprintf("r%05d", i)
				c := QualityCharge{ChargeID: id, RequestID: id, BusinessKey: "relay:" + id, GroupUID: "g", GroupKey: p.GroupKey, Model: p.Model, GPT: true, SentAtMS: base, SettledAtMS: base + 100, Attempt: 1, UserID: 17, TokenID: 5, KeyBudgetKnown: true, KeyUsedQuota: 2, KeyChargedQuota: 2, Source: "wallet", State: "settled", ChargedQuota: 2, AssessedQuota: 2}
				charges = append(charges, c)
				receipts = append(receipts, *qualityReceipt(&c))
				proofs = append(proofs, testQualityTransport(c))
				id = fmt.Sprintf("m%05d", i)
				c.ChargeID, c.RequestID, c.BusinessKey = id, id, "membership:"+id
				c.AccountID, c.Source, c.SentAtMS, c.SettledAtMS = 31, "membership", base+300000, base+300100
				charges = append(charges, c)
				members = append(members, MembershipBillingRecord{UserID: 17, RequestID: id, GroupKey: p.GroupKey, TokenID: 5, Source: "membership", AccountID: 31, DispatchedAt: c.SentAtMS / 1000, State: "settled", ChargedQuota: 2, Snapshot: `{"model_name":"gpt-5","group_key":"default"}`})
			}
			for _, rows := range []any{&charges, &receipts, &proofs, &members} {
				require.NoError(t, db.CreateInBatches(rows, 200).Error)
			}
			if engine == "postgres" {
				// Empty ephemeral databases do not yet have planner statistics.
				for _, table := range []string{"quality_charges", "quality_billing_receipts", "kkai_membership_billing", "users"} {
					require.NoError(t, db.Exec("ANALYZE "+table).Error)
				}
			}
			sim := QualitySimulation{ID: "day", Day: QualityDay(base), GroupUID: "g", PolicyVersion: 1, ProjectedAtMS: base + 86400000, State: "queued", Version: 1}
			require.NoError(t, db.Create(&sim).Error)
			fence := MembershipRecoveryLeaderFence{Name: "capacity", Holder: "writer", Fence: 1}
			// A second database connection commits a late correction after the
			// first page. No single preview may combine the two snapshots.
			if engine != "sqlite" {
				pool, err := db.DB()
				require.NoError(t, err)
				pool.SetMaxOpenConns(2)
				fired := false
				require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:late-correction", func(tx *gorm.DB) {
					if fired || tx.Statement.Table != "quality_charges" {
						return
					}
					fired = true
					tx.AddError(db.Model(&MembershipBillingRecord{}).Where("request_id=?", "m10000").UpdateColumn("charged_quota", 3).Error)
				}))
				require.NoError(t, RunQualitySimulation(t.Context(), fence))
				require.True(t, fired)
				require.NoError(t, db.Callback().Query().Remove("test:late-correction"))
			} else {
				require.NoError(t, RunQualitySimulation(t.Context(), fence))
			}
			require.NoError(t, db.First(&sim).Error)
			require.Equal(t, "completed", sim.State)
			assert.Equal(t, 2*perSource, sim.Count)
			assert.Equal(t, perSource, sim.Matched)
			assert.Equal(t, 2*perSource, sim.VerifiedCount)
			assert.EqualValues(t, 4*perSource, sim.ReplayQuota)
			assert.EqualValues(t, 2*perSource, sim.WalletQuota)
			assert.EqualValues(t, 2*perSource, sim.PendingQuota)
			assert.Zero(t, sim.ReviewCount)
			if engine != "sqlite" {
				_, err := ExecuteQualityCommand(t.Context(), 7, "verify", sim.ID, "late-correction", QualityCommand{ExpectedVersion: sim.Version, Reason: "check late change"})
				require.ErrorIs(t, err, ErrQualityConflict)
				require.NoError(t, db.Model(&MembershipBillingRecord{}).Where("request_id=?", "m10000").UpdateColumn("charged_quota", 2).Error)
				// Approval must not block a pause, or publish against the
				// stale configuration after the pause commits.
				var pauseErr error
				paused := false
				require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:pause", func(tx *gorm.DB) {
					if paused || tx.Statement.Table != "quality_charges" {
						return
					}
					paused = true
					ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
					defer cancel()
					pauseErr = db.WithContext(ctx).Model(&QualitySettings{}).Where("tenant_id=0").Updates(map[string]any{"paused": true, "version": gorm.Expr("version+1")}).Error
				}))
				_, err = ExecuteQualityCommand(t.Context(), 7, "verify", sim.ID, "pause", QualityCommand{ExpectedVersion: sim.Version, Reason: "concurrent pause"})
				require.True(t, paused)
				require.NoError(t, pauseErr)
				require.Error(t, err)
				require.NoError(t, db.Callback().Query().Remove("test:pause"))
				var unchanged QualitySimulation
				require.NoError(t, db.Take(&unchanged, "id=?", sim.ID).Error)
				require.Equal(t, "completed", unchanged.State)
				require.NoError(t, db.Model(&QualitySettings{}).Where("tenant_id=0").Updates(map[string]any{"paused": false, "version": gorm.Expr("version+1")}).Error)

			}
			_, verifyErr := ExecuteQualityCommand(t.Context(), 7, "verify", sim.ID, "verify", QualityCommand{ExpectedVersion: sim.Version, Reason: "complete day"})
			require.NoError(t, verifyErr)
			require.NoError(t, db.Model(&QualityCharge{}).Where("charge_id=?", "r10000").UpdateColumn("attempt", 2).Error)
			old := sim
			require.ErrorIs(t, qualityVerifyTx(db, &old, p), ErrQualityConflict)
			require.NoError(t, db.Where("charge_id IN ?", []string{"m10000", "r10000"}).Delete(&QualityCharge{}).Error)
			missing, err := QualityMissingCharges(db, p.GroupKey, base, base+3600000)
			require.NoError(t, err)
			assert.EqualValues(t, 2, missing)
			// Reverse sources also cover legacy wallets and completed tasks.
			oldLog, oldEnabled := LOG_DB, common.LogConsumeEnabled
			t.Cleanup(func() { LOG_DB, common.LogConsumeEnabled = oldLog, oldEnabled })
			LOG_DB, common.LogConsumeEnabled = db, true
			t.Setenv("WALLET_REFUND_TRACKING_ENABLED", "true")
			require.NoError(t, db.Create(&Task{ID: 51, UserId: 17, Group: p.GroupKey, Status: TaskStatusSuccess, Quota: 20, SubmitTime: base / 1000, Properties: Properties{OriginModelName: "gpt-image-2"}, PrivateData: TaskPrivateData{TokenId: 5, TokenQuota: 20, BillingSource: "wallet", BillingState: TaskBillingStateCompleted}}).Error)
			require.NoError(t, db.Create(&WalletRefundUsage{UserID: 17, RequestID: "legacy", State: "settle", FinalQuota: 13}).Error)
			require.NoError(t, db.Create(&Log{UserId: 17, RequestId: "legacy", Group: p.GroupKey, ModelName: p.Model, CreatedAt: base / 1000, Type: LogTypeConsume, Quota: 13}).Error)
			missing, err = QualityMissingCharges(db, p.GroupKey, base, base+3600000)
			require.NoError(t, err)
			assert.EqualValues(t, 4, missing)
			t.Setenv("WALLET_REFUND_TRACKING_ENABLED", "false")
			require.NoError(t, db.Create(&KKAIImageGeneration{ID: 52, UserID: 17, FinalQuota: 20, BillingSource: "wallet", BillingState: ImageGenerationBillingStateSettled, RequestID: "test"}).Error)
			task := charges[0]
			task.BusinessKey = "task:51"
			task.ChargedQuota, task.KeyChargedQuota = 20, 20
			image := task
			image.BusinessKey = "image:52"
			page, err := loadQualityEvidence(db, []QualityCharge{task, image}, true)
			require.NoError(t, err)
			require.NoError(t, page.check(task))
			require.NoError(t, page.check(image))
			task.KeyChargedQuota++
			image.ChargedQuota++
			require.ErrorIs(t, page.check(task), ErrQualityReview)
			require.ErrorIs(t, page.check(image), ErrQualityReview)
			ledgerAmounts(t, db, 500, 99, 0)
			var count int64
			require.NoError(t, db.Model(&QualityCredit{}).Count(&count).Error)
			assert.Zero(t, count)
		})
	}
}

func TestQualityNonGPTDispatch(t *testing.T) {
	db, o := ledgerFixture(t)
	o.Model = "claude"
	c, _, err := StartQualityReservation(o, "wallet", 9)
	require.NoError(t, err)
	require.Nil(t, c)
	first, err := BeginQualityAttempt(o, "wallet", 0)
	require.NoError(t, err)
	require.NotNil(t, first)
	first.UpdatedAtMS = 45000 - 1
	require.NoError(t, FinishQualityAttempt(first, 45000, false))
	next, err := FindQualityAttempt(o)
	require.NoError(t, err)
	require.Equal(t, "excluded", next.State)
	require.EqualValues(t, 45000, next.SentAtMS)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		policy, err := lockQualityPolicy(tx, next.TenantID, next.GroupUID)
		if err != nil {
			return err
		}
		return processQualityCharge(tx, next, policy, QualitySettings{SettlementTime: "01:00"}, 50000, false, nil)
	}))
	var item QualityRefundItem
	require.NoError(t, db.Take(&item).Error)
	assert.Equal(t, "non_gpt", item.Reason)
	assert.Equal(t, "excluded", item.State)
	o.RetryIndex++
	o.Model = "gpt-5"
	retry, err := BeginQualityAttempt(o, "wallet", 0)
	require.NoError(t, err)
	require.ErrorIs(t, FinishQualityAttempt(first, 46000, false), ErrQualityReview)
	retry.UpdatedAtMS = 47000 - 1
	require.NoError(t, FinishQualityAttempt(retry, 47000, false))
	settled, err := SettleQualityReservation(retry.ChargeID, 10, o)
	require.NoError(t, err)
	assert.Equal(t, "settled", settled.State)
	ledgerAmounts(t, db, 90, 90, 10)
}

func TestQualityNonGPTKeepsExistingFunding(t *testing.T) {
	db, o := ledgerFixture(t)
	c, _, err := StartQualityReservation(o, "wallet", 25)
	require.NoError(t, err)
	require.NotNil(t, c)
	o.Model = "claude"
	o.RetryIndex++
	a, err := BeginQualityAttempt(o, "wallet", 0)
	require.NoError(t, err)
	a.UpdatedAtMS = 45000 - 1
	require.NoError(t, FinishQualityAttempt(a, 45000, false))
	posted, err := SettleQualityReservation(c.ChargeID, 13, o)
	require.NoError(t, err)
	require.Equal(t, "settled", posted.State)
	require.False(t, posted.GPT)
	require.EqualValues(t, 13, posted.ChargedQuota)
	ledgerAmounts(t, db, 87, 87, 13)
	_, err = BeginQualityAttempt(o, "wallet", 0)
	require.ErrorIs(t, err, ErrQualityReview)
	ledgerAmounts(t, db, 87, 87, 13)

	// A durable member callback is still authoritative for a non-GPT debit.
	o.BusinessKey = "membership:member-test"
	o.RequestID = "member-test"
	a, err = BeginQualityAttempt(o, "membership", 32)
	require.NoError(t, err)
	a.UpdatedAtMS = 47000 - 1
	require.NoError(t, FinishQualityAttempt(a, 47000, false))
	r := MembershipBillingRecord{RequestID: o.RequestID, UserID: 17, TokenID: 5, AccountID: 32, State: "settled", Source: "membership", ChargedQuota: 16}
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return captureQualityMembershipTx(tx, &r) }))
	posted, err = FindQualityAttempt(o)
	require.NoError(t, err)
	assert.Equal(t, "settled", posted.State)
	assert.EqualValues(t, 16, posted.ChargedQuota)
	assert.False(t, posted.GPT)
}

func TestQualitySimulationInterruptedPage(t *testing.T) {
	base := time.Date(2025, 12, 26, 10, 5, 0, 0, QualityZone).UnixMilli()
	db, p, sim := qualitySimulationFixture(t, base, base+10000)
	applyDetection(t, db, p, "passed", base+300000)
	require.NoError(t, db.Migrator().CreateTable(&KKAIJobLease{}))
	require.NoError(t, db.Create(&KKAIJobLease{LeaseName: "test", Holder: "writer", LeaseUntil: time.Now().Unix() + 60, Fence: 2}).Error)
	sim.ID, sim.State, sim.Version = "interrupted", "queued", 1
	require.NoError(t, db.Create(&sim).Error)
	fence := MembershipRecoveryLeaderFence{Name: "test", Holder: "writer", Fence: 1}
	require.ErrorIs(t, RunQualitySimulation(t.Context(), fence), ErrMembershipRecoveryFenceLost)
	fence.Fence = 2
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:interrupt", func(tx *gorm.DB) {
		if tx.Statement.Table == "quality_billing_receipts" {
			tx.AddError(context.Canceled)
		}
	}))
	require.ErrorIs(t, RunQualitySimulation(t.Context(), fence), context.Canceled)
	require.NoError(t, db.Callback().Query().Remove("test:interrupt"))
	require.NoError(t, db.First(&sim).Error)
	require.Equal(t, "queued", sim.State)
	require.Empty(t, sim.InputDigest)
	require.Zero(t, sim.Count)
	require.NoError(t, RunQualitySimulation(t.Context(), fence))
	require.NoError(t, db.First(&sim).Error)
	require.Equal(t, "completed", sim.State)
	assert.Equal(t, 1, sim.VerifiedCount)
	assert.EqualValues(t, 30, sim.PendingQuota)
}
