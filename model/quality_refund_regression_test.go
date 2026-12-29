package model

import (
	"errors"
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestQualityParkedPostingConflictDoesNotBlockNextPage(t *testing.T) {
	db, fence, due := workerFaultFixture(t, 11)
	require.NoError(t, db.Model(&QualityCharge{}).Where("tenant_id=0").Updates(map[string]any{
		"state": "review", "sent_at_ms": 0, "next_check_ms": int64(math.MaxInt64),
	}).Error)
	for i := 0; i < 10; i++ {
		id := fmt.Sprintf("bill-%05d", i)
		require.NoError(t, db.Create(&QualityRefundItem{ItemID: id, ChargeID: id, UserID: 17,
			State: "review", Reason: "funding_conflict", BatchID: "historic"}).Error)
	}
	more, err := RunQualitySettlementPage(t.Context(), fence, due)
	require.NoError(t, err)
	require.True(t, more)
	var conflicts int64
	require.NoError(t, db.Model(&QualityReview{}).Where("state='open' AND reason='funding_conflict'").Count(&conflicts).Error)
	require.EqualValues(t, 10, conflicts)
	var scheduled int64
	require.NoError(t, db.Model(&QualityCharge{}).Where("next_check_ms=?", due+5*time.Minute.Milliseconds()).Count(&scheduled).Error)
	assert.EqualValues(t, 10, scheduled)
	more, err = RunQualitySettlementPage(t.Context(), fence, due+15000)
	require.NoError(t, err)
	assert.False(t, more)
	var last QualityRefundItem
	require.NoError(t, db.Take(&last, "charge_id=?", "bill-00010").Error)
	assert.Equal(t, "review", last.State)
	checkWorkerAccounting(t, db, 0, 0)
}

func TestQualityParkedReviewFailureDoesNotBlockNextPage(t *testing.T) {
	start := time.Now().Add(-time.Hour).UnixMilli()
	db, p, f := qualityRecoveryFixture(t, start, false)
	var last string
	for i := 0; i < 11; i++ {
		c := qualityRecoveryDebit(t, fmt.Sprintf("later%d", i), 0, 1)
		last = c.ChargeID
		require.NoError(t, db.Model(c).Updates(map[string]any{"updated_at_ms": start + int64(i), "next_check_ms": int64(math.MaxInt64)}).Error)
	}
	applyDetection(t, db, p, "passed", start+300000)
	injected := errors.New("unavailable review storage")
	require.NoError(t, db.Callback().Create().Before("gorm:create").Register("test:review_error", func(tx *gorm.DB) {
		if item, ok := tx.Statement.Dest.(*QualityRefundItem); ok && item.ChargeID != last {
			tx.AddError(injected)
		}
	}))
	defer db.Callback().Create().Remove("test:review_error")
	due := qualityRecoveryDue(t, time.Now().UnixMilli())
	_, err := RunQualitySettlementPage(t.Context(), f, due)
	require.ErrorIs(t, err, injected)
	_, err = RunQualitySettlementPage(t.Context(), f, due+15000)
	require.NoError(t, err)
	var item QualityRefundItem
	require.NoError(t, db.Take(&item, "charge_id=?", last).Error)
	assert.Equal(t, "review", item.State)
	var delayed int64
	require.NoError(t, db.Model(&QualityCharge{}).Where("next_check_ms=?", due+60000).Count(&delayed).Error)
	assert.EqualValues(t, 10, delayed)
}

// Use the real hold, reset, billing correction, worker, token and outbox paths.
// The seven units belong to another request and must survive every order.
func TestQualityMixedEpochCorrections(t *testing.T) {
	for _, tc := range []struct {
		name     string
		business int
	}{{"current_only", 5}, {"mixed", 15}, {"full", 30}, {"guarantee_first", 15}, {"concurrent", 15}, {"rollback", 15}, {"missing_split", 15}, {"wrong_key_snapshot", 15}, {"key_changed", 15}, {"multiple", 18}} {
		t.Run(tc.name, func(t *testing.T) {
			start := time.Now().Add(-time.Hour).UnixMilli()
			db, p, f := qualityRecoveryFixture(t, start, false)
			require.NoError(t, db.AutoMigrate(&Task{}, &KKAIOutboxEvent{}, &UserSubscription{}, &SubscriptionPlan{}, &Token{}))
			plan := SubscriptionPlan{Id: 3365, Title: "async", QuotaResetPeriod: SubscriptionResetNever}
			require.NoError(t, db.Create(&plan).Error)
			sub := UserSubscription{Id: 33, UserId: 17, PlanId: plan.Id, AmountTotal: 100, EndTime: time.Now().Add(7 * 24 * time.Hour).Unix(), Status: "active"}
			require.NoError(t, db.Create(&sub).Error)
			require.NoError(t, db.Create(&Token{Id: 5, UserId: 17, Key: "mixed", RemainQuota: 100}).Error)
			ctx := t.Context()
			for i, n := range []int{20, 7} {
				if i > 0 {
					_, err := AdminResetUserSubscriptionsByPlan(17, plan.Id, false)
					require.NoError(t, err)
				}
				task := Task{ID: 221 + int64(i), UserId: 17, Group: "default", Status: TaskStatusSuccess}
				require.NoError(t, db.Create(&task).Error)
				_, err := ReserveTaskBilling(ctx, task.ID, TaskBillingReservationRequest{Quota: n, TokenID: 5, SkipToken: i != 0, Source: "subscription"})
				require.NoError(t, err)
			}
			o := QualityOrigin{UserID: 17, TokenID: 5, GroupKey: "default", Model: "gpt-5", BusinessKey: "task:221", RequestID: "mixed"}
			a, err := BeginQualityAttempt(o, "subscription", 33)
			require.NoError(t, err)
			require.NoError(t, FinishQualityAttempt(a, start+1, false))
			_, err = AdjustTaskBilling(ctx, 221, 30)
			require.NoError(t, err)
			require.NoError(t, CompleteTaskBillingRecovery(ctx, 221))
			applyDetection(t, db, p, "passed", start+300000)
			due := qualityRecoveryDue(t, time.Now().UnixMilli())
			correct := func() error { _, err := AdjustTaskBilling(ctx, 221, 30-tc.business); return err }
			settle := func() error { return RunQualitySettlement(ctx, f, due) }
			if tc.name == "missing_split" || tc.name == "wrong_key_snapshot" {
				column := "prior_epoch_quota"
				if tc.name == "wrong_key_snapshot" {
					column = "key_budget"
				}
				require.NoError(t, db.Model(&QualityAsyncFunding{}).Where("charge_id=?", a.ChargeID).UpdateColumn(column, 0).Error)
				require.ErrorIs(t, correct(), ErrQualityReview)
				require.NoError(t, settle())
				var item QualityRefundItem
				require.NoError(t, db.Take(&item, "charge_id=?", a.ChargeID).Error)
				assert.Equal(t, "review", item.State)
				ledgerAmounts(t, db, 100, 70, 30)
				return
			}
			if tc.name == "rollback" {
				fault := errors.New("business allocation rejected")
				require.NoError(t, db.Callback().Create().Before("gorm:create").Register("test:partial", func(tx *gorm.DB) {
					if r, ok := tx.Statement.Dest.(*QualityBusinessRefund); ok && r.Destination == "subscription" {
						tx.AddError(fault)
					}
				}))
				require.ErrorIs(t, correct(), fault)
				require.NoError(t, db.Callback().Create().Remove("test:partial"))
				ledgerAmounts(t, db, 100, 70, 30)
				require.NoError(t, db.First(&sub, 33).Error)
				require.EqualValues(t, 17, sub.AmountUsed)
			}
			if tc.name == "key_changed" {
				require.NoError(t, db.Model(&Token{}).Where("id=5").Update("remain_quota", 120).Error)
			}
			if tc.name == "multiple" {
				_, err = AdjustTaskBilling(ctx, 221, 15)
				require.NoError(t, err)
			}
			switch tc.name {
			case "guarantee_first":
				require.NoError(t, settle())
			case "concurrent":
				if db.Dialector.Name() == "postgres" {
					sqlDB, err := db.DB()
					require.NoError(t, err)
					sqlDB.SetMaxOpenConns(5)
				}
				gate := make(chan struct{})
				done := make(chan error, 4)
				for _, fn := range []func() error{settle, correct, settle, correct} {
					go func() { <-gate; done <- fn() }()
				}
				close(gate)
				for range 4 {
					assert.NoError(t, <-done)
				}
			default:
				require.NoError(t, correct())
				charge, err := FindQualityAttempt(o)
				require.NoError(t, err)
				page, err := loadQualityEvidence(db, []QualityCharge{*charge}, true)
				require.NoError(t, err)
				remaining, wallet, err := page.replay(*charge, due/1000)
				require.NoError(t, err)
				assert.EqualValues(t, 30-tc.business, remaining)
				assert.EqualValues(t, min(20, 30-tc.business), wallet)
			}
			require.NoError(t, correct())
			if tc.name == "multiple" {
				replayed, err := AdjustTaskBilling(ctx, 221, 15)
				require.NoError(t, err)
				assert.False(t, replayed.Applied)
				assert.Equal(t, 12, replayed.CurrentQuota)
				_, err = AdjustTaskBilling(ctx, 221, 16)
				require.ErrorIs(t, err, ErrQualityReview)
			}
			require.NoError(t, settle())
			require.NoError(t, RunQualitySettlement(ctx, f, due+86400000))
			c, err := FindQualityAttempt(o)
			require.NoError(t, err)
			if tc.name != "concurrent" {
				if tc.name == "guarantee_first" {
					assert.Zero(t, c.OtherRefundedQuota)
				} else {
					assert.EqualValues(t, tc.business, c.OtherRefundedQuota)
				}
			}
			assert.EqualValues(t, 30, c.ChargedQuota)
			assert.EqualValues(t, 30, c.RefundedQuota+c.OtherRefundedQuota)
			require.NoError(t, db.First(&sub, 33).Error)
			assert.EqualValues(t, 7, sub.AmountUsed)
			if tc.name == "key_changed" {
				assert.Equal(t, "limit_changed", c.KeyReviewReason)
				ledgerAmounts(t, db, 120, 120, 30)
			} else {
				ledgerAmounts(t, db, 120, 100, 0)
			}
			var credits []QualityCredit
			var business []QualityBusinessRefund
			require.NoError(t, db.Find(&credits).Error)
			require.NoError(t, db.Find(&business).Error)
			totals := map[string]int64{}
			var covered int64
			for _, row := range credits {
				totals[row.Destination] += row.Quota
			}
			for _, row := range business {
				totals[row.Destination] += row.Quota
				covered += row.CoveredQuota
			}
			assert.EqualValues(t, 10, totals["subscription"])
			assert.EqualValues(t, 20, totals["wallet"])
			assert.EqualValues(t, tc.business, covered+c.OtherRefundedQuota)
			var outs []QualityOutbox
			require.NoError(t, db.Find(&outs).Error)
			if c.RefundedQuota == 0 {
				assert.Empty(t, outs)
			} else {
				require.Len(t, outs, 1)
				assert.False(t, outs[0].Pending)
				assert.Equal(t, c.RefundedQuota, outs[0].Quota)
				var notice QualityNotification
				require.NoError(t, db.Take(&notice).Error)
				assert.Equal(t, c.RefundedQuota, notice.CreditedQuota)
			}
		})
	}
}

func TestQualityRecoveryModelAfterTaskCorrection(t *testing.T) {
	start := time.Now().Add(-time.Hour).UnixMilli()
	db, p, f := qualityRecoveryFixture(t, start, false)
	require.NoError(t, db.AutoMigrate(&Task{}, &KKAIOutboxEvent{}))
	task := Task{ID: 221, UserId: 17, Group: "default", Status: TaskStatusSuccess}
	require.NoError(t, db.Create(&task).Error)
	ctx := t.Context()
	_, err := ReserveTaskBilling(ctx, task.ID, TaskBillingReservationRequest{Quota: 20, Source: "wallet", SkipToken: true})
	require.NoError(t, err)
	t.Setenv("KKAI_QUALITY_MODEL_ALIASES", "{")
	o := QualityOrigin{UserID: 17, GroupKey: "default", Model: "gpt-5", BusinessKey: "task:221", RequestID: "unresolved"}
	a, err := BeginQualityAttempt(o, "wallet", 0)
	require.NoError(t, err)
	require.NoError(t, FinishQualityAttempt(a, start+1, false))
	require.NoError(t, CompleteTaskBillingRecovery(ctx, task.ID))
	_, err = AdjustTaskBilling(ctx, task.ID, 15)
	require.NoError(t, err)
	c, err := FindQualityAttempt(o)
	require.NoError(t, err)
	require.Equal(t, "review", c.State)
	require.EqualValues(t, 5, c.OtherRefundedQuota)
	var u User
	require.NoError(t, db.First(&u, 17).Error)
	require.EqualValues(t, 85, u.Quota)
	t.Setenv("KKAI_QUALITY_MODEL_ALIASES", "")
	var r QualityReview
	require.NoError(t, db.Take(&r, "charge_id=?", c.ChargeID).Error)
	require.Equal(t, "model_unresolved", r.Reason)
	cmd := QualityCommand{ExpectedVersion: r.Version, Action: "recheck", Reason: "check archive", Evidence: "archived model mapping"}
	_, err = ExecuteQualityCommand(ctx, 7, "resolve", r.ID, "resolve-task", cmd)
	require.ErrorIs(t, err, ErrQualityCoverage)
	proof := transportQualityProof(c, start+1)
	proof.StartedAtMS, proof.GPT, proof.Origin, proof.Reference, proof.ModelVersion = start, true, "archive", "billing/221", "catalog"
	require.NoError(t, db.Create(&proof).Error)
	_, err = ExecuteQualityCommand(ctx, 7, "resolve", r.ID, "resolve-task", cmd)
	require.NoError(t, err)
	applyDetection(t, db, p, "passed", start+300000)
	due := qualityRecoveryDue(t, c.SettledAtMS)
	for range 2 {
		require.NoError(t, RunQualitySettlement(ctx, f, due))
	}
	require.NoError(t, db.First(&u, 17).Error)
	assert.EqualValues(t, 100, u.Quota)
	var credits []QualityCredit
	require.NoError(t, db.Find(&credits).Error)
	require.Len(t, credits, 1)
	assert.EqualValues(t, 15, credits[0].Quota)
}

func TestQualityRecoveryDispatchCannotPredateSubscription(t *testing.T) {
	db, o := ledgerFixture(t)
	plan := SubscriptionPlan{Id: 551, Title: "proof", QuotaResetPeriod: SubscriptionResetNever}
	require.NoError(t, db.Create(&plan).Error)
	sub := UserSubscription{Id: 33, UserId: 17, PlanId: plan.Id, AmountTotal: 100, EndTime: time.Now().Unix() + 3600, Status: "active"}
	require.NoError(t, db.Create(&sub).Error)
	c, _, err := StartQualityReservation(o, "subscription", 20)
	require.NoError(t, err)
	_, err = BeginQualityAttempt(o, "subscription", 33)
	require.NoError(t, err)
	c, err = SettleQualityReservation(c.ChargeID, 20, o)
	require.NoError(t, err)
	var r QualityReview
	require.NoError(t, db.Take(&r, "charge_id=?", c.ChargeID).Error)
	proof := transportQualityProof(c, c.SettledAtMS-60000)
	proof.StartedAtMS, proof.Origin, proof.Reference, proof.ModelVersion = proof.SentAtMS-10, "archive", "before-payment", "catalog"
	require.NoError(t, db.Create(&proof).Error)
	cmd := QualityCommand{ExpectedVersion: r.Version, Action: "recheck", Reason: "check archive", Evidence: "archived dispatch"}
	_, err = ExecuteQualityCommand(t.Context(), 7, "resolve", r.ID, "resolve-sub", cmd)
	require.ErrorIs(t, err, ErrQualityReview)
	require.NoError(t, db.Take(&r, "charge_id=?", c.ChargeID).Error)
	assert.Equal(t, "open", r.State)
	require.NoError(t, db.First(&sub, 33).Error)
	assert.EqualValues(t, 20, sub.AmountUsed)
	ledgerAmounts(t, db, 100, 80, 20)
}

func TestQualitySubscriptionRollbackAndReplay(t *testing.T) {
	db, o := ledgerFixture(t)
	plan := SubscriptionPlan{Id: 552, Title: "rollback", QuotaResetPeriod: SubscriptionResetNever}
	require.NoError(t, db.Create(&plan).Error)
	sub := UserSubscription{Id: 33, UserId: 17, PlanId: plan.Id, AmountUsed: 7, AmountTotal: 100, EndTime: time.Now().Unix() + 3600, Status: "active"}
	require.NoError(t, db.Create(&sub).Error)
	c, _, err := StartQualityReservation(o, "subscription", 20)
	require.NoError(t, err)
	require.ErrorIs(t, RefundSubscriptionPreConsume(o.RequestID), ErrQualityReview)
	_, err = ChangeQualityReservation(c.ChargeID, 0, "release", false)
	require.NoError(t, err)
	require.NoError(t, RefundSubscriptionPreConsume(o.RequestID))
	ledgerAmounts(t, db, 100, 100, 0)

	_, err = PreConsumeUserSubscription("ordinary", 17, "gpt-5", 0, 20)
	require.NoError(t, err)
	fault := errors.New("refund marker write failed")
	require.NoError(t, db.Callback().Update().Before("gorm:update").Register("test:marker", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*SubscriptionPreConsumeRecord); ok {
			tx.AddError(fault)
		}
	}))
	require.ErrorIs(t, RefundSubscriptionPreConsume("ordinary"), fault)
	require.NoError(t, db.Callback().Update().Remove("test:marker"))
	require.NoError(t, db.First(&sub, 33).Error)
	assert.EqualValues(t, 27, sub.AmountUsed)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	if db.Dialector.Name() == "postgres" {
		sqlDB.SetMaxOpenConns(3)
	}
	start := make(chan struct{})
	done := make(chan error, 2)
	for range 2 {
		go func() { <-start; done <- RefundSubscriptionPreConsume("ordinary") }()
	}
	close(start)
	for range 2 {
		assert.NoError(t, <-done)
	}
	require.NoError(t, db.First(&sub, 33).Error)
	assert.EqualValues(t, 7, sub.AmountUsed)
}

func TestQualitySubscriptionPolicyChangeDuringReservation(t *testing.T) {
	for _, mode := range []string{"settle", "realtime", "release", "still_uncovered"} {
		t.Run(mode, func(t *testing.T) {
			db, o := ledgerFixture(t)
			o.GroupKey = "new-group"
			o.Realtime = mode == "realtime"
			plan := SubscriptionPlan{Id: 553, Title: "policy change", QuotaResetPeriod: SubscriptionResetNever}
			require.NoError(t, db.Create(&plan).Error)
			sub := UserSubscription{Id: 33, UserId: 17, PlanId: plan.Id, AmountTotal: 100, EndTime: time.Now().Unix() + 3600, Status: "active"}
			require.NoError(t, db.Create(&sub).Error)
			c, _, err := StartQualityReservation(o, "subscription", 10)
			require.NoError(t, err)
			require.NotNil(t, c)
			assert.Empty(t, c.GroupUID)
			if mode != "still_uncovered" {
				require.NoError(t, db.Create(&QualityPolicy{GroupUID: "new", GroupKey: o.GroupKey, Mode: "covered"}).Error)
			}
			a, err := BeginQualityAttempt(o, "subscription", int64(sub.Id))
			require.NoError(t, err)
			require.NoError(t, FinishQualityAttempt(a, time.Now().UnixMilli(), false))
			_, err = AdminResetUserSubscriptionsByPlan(17, plan.Id, false)
			require.NoError(t, err)
			_, err = PreConsumeUserSubscription("unrelated", 17, "gpt-5", 0, 8)
			require.NoError(t, err)
			if mode == "release" {
				_, err = ChangeQualityReservation(c.ChargeID, 0, "release", false)
				require.NoError(t, err)
				ledgerAmounts(t, db, 100, 100, 0)
			} else {
				if mode == "realtime" {
					require.NoError(t, ChargeQualityTurn(a, "test-turn", time.Now().UnixMilli(), 3))
				}
				for range 2 {
					c, err = SettleQualityReservation(c.ChargeID, 3, o)
					require.NoError(t, err)
				}
				ledgerAmounts(t, db, 100, 97, 3)
				if mode == "realtime" {
					c = &QualityCharge{}
					require.NoError(t, db.Take(c, "business_key=?", "realtime:test-turn").Error)
				}
				if mode == "still_uncovered" {
					require.Empty(t, c.GroupUID)
					require.ErrorIs(t, CheckQualityChargeEvidence(db, *c), ErrQualityReview)
				} else {
					require.Equal(t, "new", c.GroupUID)
					ledgerItem(t, db, c)
					_, err = ledgerRefund(t, db, c)
					require.NoError(t, err)
					if mode == "realtime" {
						ledgerAmounts(t, db, 100, 100, 0)
					} else {
						ledgerAmounts(t, db, 103, 100, 0)
					}
				}
			}
			require.NoError(t, db.First(&sub, 33).Error)
			assert.EqualValues(t, 8, sub.AmountUsed)
		})
	}
}

func TestQualitySubscriptionDeletedDuringRequest(t *testing.T) {
	for _, mode := range []string{"release", "settle", "increase", "missing_proof"} {
		t.Run(mode, func(t *testing.T) {
			db, o := ledgerFixture(t)
			plan := SubscriptionPlan{Id: 554, Title: "deleted", QuotaResetPeriod: SubscriptionResetNever}
			require.NoError(t, db.Create(&plan).Error)
			sub := UserSubscription{Id: 33, UserId: 17, PlanId: plan.Id, AmountTotal: 100, EndTime: time.Now().Unix() + 3600, Status: "active"}
			require.NoError(t, db.Create(&sub).Error)
			c, _, err := StartQualityReservation(o, "subscription", 10)
			require.NoError(t, err)
			a, err := BeginQualityAttempt(o, "subscription", 33)
			require.NoError(t, err)
			require.NoError(t, FinishQualityAttempt(a, time.Now().UnixMilli(), false))
			_, err = AdminDeleteUserSubscription(33)
			require.NoError(t, err)
			switch mode {
			case "increase", "missing_proof":
				target := int64(12)
				if mode == "missing_proof" {
					require.NoError(t, db.Where("request_id=?", o.RequestID).Delete(&SubscriptionPreConsumeRecord{}).Error)
					target = 3
				}
				_, err = SettleQualityReservation(c.ChargeID, target, o)
				require.ErrorIs(t, err, ErrQualityReview)
				ledgerAmounts(t, db, 100, 90, 10)
			case "release":
				for range 2 {
					c, err = ChangeQualityReservation(c.ChargeID, 0, "release", false)
					require.NoError(t, err)
					assert.Equal(t, "released", c.State)
				}
				ledgerAmounts(t, db, 100, 100, 0)
			case "settle":
				c, err = SettleQualityReservation(c.ChargeID, 3, o)
				require.NoError(t, err)
				assert.EqualValues(t, 3, c.PriorEpochQuota)
				ledgerAmounts(t, db, 100, 97, 3)
				ledgerItem(t, db, c)
				for range 2 {
					_, err = ledgerRefund(t, db, c)
					require.NoError(t, err)
				}
				ledgerAmounts(t, db, 103, 100, 0)
			}
			require.ErrorIs(t, db.First(&UserSubscription{}, 33).Error, gorm.ErrRecordNotFound)
		})
	}
}
