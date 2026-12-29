package model

import (
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func qualityRecoveryFixture(t *testing.T, base int64, tracked bool) (*gorm.DB, *QualityPolicy, MembershipRecoveryLeaderFence) {
	t.Helper()
	db, p := qualityDetectionFixture(t, base-60000)
	t.Setenv("WALLET_REFUND_TRACKING_ENABLED", "false")
	t.Setenv("KKAI_QUALITY_MODEL_ALIASES", "")
	require.NoError(t, db.Migrator().CreateTable(&User{}, &KKAIJobLease{}, &MembershipBillingRecord{}))
	require.NoError(t, db.Create(&User{Id: 17, Username: "q", Quota: 100}).Error)
	if tracked {
		t.Setenv("WALLET_REFUND_TRACKING_ENABLED", "true")
		require.NoError(t, db.AutoMigrate(&Task{}, &KKAIImageGeneration{}, &Midjourney{}))
		require.NoError(t, db.AutoMigrate(WalletRefundSchemaModels()...))
		require.NoError(t, InstallWalletRefundTrigger(db))
		require.NoError(t, db.Create(&WalletRefundFundingAccount{UserID: 17, Ready: true}).Error)
		require.NoError(t, db.Create(&WalletRefundFundingLot{UserID: 17, SourceKind: "topup", SourceKey: "fund", TotalQuota: 100, AvailableQuota: 100}).Error)
	}
	require.NoError(t, db.Create(&KKAIJobLease{LeaseName: "quality", Holder: "writer", LeaseUntil: time.Now().Unix() + 180, Fence: 3}).Error)
	fence := MembershipRecoveryLeaderFence{Name: "quality", Holder: "writer", Fence: 3}
	p = changeDetection(t, db, p, "enable", base-1000)
	applyDetection(t, db, p, "degraded", base)
	return db, p, fence
}
func qualityRecoveryDebit(t *testing.T, id string, sent, n int64) *QualityCharge {
	t.Helper()
	o := QualityOrigin{UserID: 17, GroupKey: "default", Model: "gpt-5", BusinessKey: "relay:" + id, RequestID: id}
	c, _, err := StartQualityReservation(o, "wallet", 0)
	require.NoError(t, err)
	require.NotNil(t, c)
	a, err := BeginQualityAttempt(o, "wallet", 0)
	require.NoError(t, err)
	if sent > 0 {
		a.UpdatedAtMS = sent - 1
		require.NoError(t, FinishQualityAttempt(a, sent, false))
	}
	c, err = SettleQualityReservation(c.ChargeID, n, o)
	require.NoError(t, err)
	return c
}

func qualityRecoveryDue(t *testing.T, settled int64) int64 {
	t.Helper()
	due, err := qualityDue(QualityDay(settled), "01:00")
	require.NoError(t, err)
	return due
}

func TestQualityRecoveryWalletOrder(t *testing.T) {
	for _, first := range []string{"ordinary", "overrun", "unrelated_credit"} {
		t.Run(first, func(t *testing.T) {
			start := time.Now().Add(-time.Hour).UnixMilli()
			db, p, f := qualityRecoveryFixture(t, start, true)
			a := qualityRecoveryDebit(t, "a", start+1, 30)
			b := qualityRecoveryDebit(t, "b", start+2, 80)
			applyDetection(t, db, p, "passed", start+300000)
			due := qualityRecoveryDue(t, b.SettledAtMS)
			if first == "unrelated_credit" {
				require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return creditWalletGiftTx(tx, 17, 30, "gift", "other") }))
			}
			if first == "overrun" {
				a, b = b, a
			}
			require.NoError(t, processQualityTx(t.Context(), f, a.ChargeID, due, false, false))
			require.NoError(t, RunQualitySettlement(t.Context(), f, due))
			require.NoError(t, RunQualitySettlement(t.Context(), f, due+86400000))
			var u User
			require.NoError(t, db.First(&u, 17).Error)
			var lot WalletRefundFundingLot
			require.NoError(t, db.Take(&lot, "source_key=?", "fund").Error)
			var credits []QualityCredit
			require.NoError(t, db.Find(&credits).Error)
			want := int64(100)
			if first == "unrelated_credit" {
				want += 30
				var gift WalletRefundFundingLot
				require.NoError(t, db.Take(&gift, "source_key=?", "other").Error)
				assert.EqualValues(t, 30, gift.AvailableQuota)
			}
			assert.Equal(t, want, u.Quota)
			assert.EqualValues(t, 100, lot.AvailableQuota)
			assert.Zero(t, lot.ConsumedQuota)
			require.Len(t, credits, 3)
			amounts := map[string]int64{}
			for _, c := range credits {
				amounts[c.AllocationKey] += c.Quota
			}
			assert.EqualValues(t, 10, amounts["debt"])
			var deliveries []QualityOutbox
			require.NoError(t, db.Find(&deliveries).Error)
			assert.Len(t, deliveries, 2)
		})
	}
}

func TestQualityRecoveryModelIsolation(t *testing.T) {
	start := time.Now().Add(-4 * time.Minute).UnixMilli()
	db, p, f := qualityRecoveryFixture(t, start, false)
	t.Setenv("KKAI_QUALITY_MODEL_ALIASES", "{")
	broken := qualityRecoveryDebit(t, "broken", start+1, 30)
	require.Equal(t, "review", broken.State)
	var r QualityReview
	require.NoError(t, db.Take(&r, "charge_id=? AND reason=?", broken.ChargeID, "model_unresolved").Error)
	cmd := QualityCommand{ExpectedVersion: r.Version, Action: "recheck", Reason: "verify alias", Evidence: "model mapping"}
	_, err := ExecuteQualityCommand(t.Context(), 7, "resolve", r.ID, "resolve-model", cmd)
	require.ErrorIs(t, err, ErrQualityCoverage)
	t.Setenv("KKAI_QUALITY_MODEL_ALIASES", "")
	legacy := QualityReview{ID: "legacy", GroupUID: p.GroupUID, Reason: "model_unresolved", StartAtMS: start, State: "open", Version: 1}
	require.NoError(t, db.Create(&legacy).Error)
	later := qualityRecoveryDebit(t, "later", start+2, 40)
	applyDetection(t, db, p, "passed", start+300000)
	due := qualityRecoveryDue(t, later.SettledAtMS)
	require.NoError(t, RunQualitySettlement(t.Context(), f, due))
	var paid []QualityCredit
	require.NoError(t, db.Find(&paid).Error)
	require.Len(t, paid, 1)
	assert.Equal(t, later.ChargeID, paid[0].ChargeID)
	_, err = ExecuteQualityCommand(t.Context(), 7, "resolve", legacy.ID, "resolve-old", cmd)
	require.NoError(t, err)
	// Today's alias settings cannot repair a past classification.
	_, err = ExecuteQualityCommand(t.Context(), 7, "resolve", r.ID, "resolve-model", cmd)
	require.ErrorIs(t, err, ErrQualityCoverage)
	proof := transportQualityProof(broken, start+1)
	proof.Origin, proof.Reference, proof.ModelVersion = "archive", "attempt/17/broken/1", "historical-catalog"
	proof.StartedAtMS, proof.GPT = start, true
	require.NoError(t, db.Create(&proof).Error)
	t.Setenv("KKAI_QUALITY_MODEL_ALIASES", `{"gpt-5":false}`)
	_, err = ExecuteQualityCommand(t.Context(), 7, "resolve", r.ID, "resolve-model", cmd)
	require.NoError(t, err)
	require.NoError(t, RunQualitySettlement(t.Context(), f, due+86400000))
	require.NoError(t, db.Find(&paid).Error)
	assert.Len(t, paid, 2)
}

func TestQualityRecoveryDispatchReview(t *testing.T) {
	for _, scenario := range []string{"missing", "ambiguous", "no_attempt", "outside_event", "tampered", "wrong_attempt", "wrong_group", "before_intent", "wrong_model", "wrong_user", "after_settlement", "no_proof", "proof_changed"} {
		t.Run(scenario, func(t *testing.T) {
			// A slow request settles two days after dispatch. A second request
			// supplies a real paid batch on the provisional settlement day.
			start := time.Now().Add(-48 * time.Hour).UnixMilli()
			db, p, f := qualityRecoveryFixture(t, start, false)
			o := QualityOrigin{UserID: 17, GroupKey: "default", Model: "gpt-5", BusinessKey: "relay:lost", RequestID: "lost"}
			c, _, err := StartQualityReservation(o, "wallet", 10)
			require.NoError(t, err)
			var a *QualityCharge
			if scenario != "no_attempt" {
				a, err = BeginQualityAttempt(o, "wallet", 0)
				require.NoError(t, err)
				if scenario == "ambiguous" {
					require.NoError(t, FinishQualityAttempt(a, start+500, true))
				}
			}
			c, err = SettleQualityReservation(c.ChargeID, 30, o)
			require.NoError(t, err)
			require.Equal(t, "review", c.State)
			var original QualityBillingReceipt
			require.NoError(t, db.Take(&original, "business_key=?", o.BusinessKey).Error)
			var r QualityReview
			require.NoError(t, db.Take(&r, "charge_id=?", c.ChargeID).Error)
			applyDetection(t, db, p, "passed", start+300000)
			due := qualityRecoveryDue(t, c.SettledAtMS)
			if scenario == "missing" {
				// A legacy worker already parked this receipt with no item.
				require.NoError(t, db.Model(c).UpdateColumn("next_check_ms", int64(math.MaxInt64)).Error)
				// Settle another charge during an independently covered interval.
				current := c.SettledAtMS
				require.NoError(t, db.Create(&QualityEvent{GroupUID: p.GroupUID, StartAtMS: current, EndAtMS: current + 1000, EventID: "second", PolicyVersion: p.PolicyVersion}).Error)
				qualityRecoveryDebit(t, "ok", current, 10)
			}
			require.NoError(t, RunQualitySettlement(t.Context(), f, due))
			reader := QualityReader{DB: db, UserID: 17, Visible: map[string]string{"default": p.GroupUID}}
			rows, err := reader.Charges(QualityFilter{ChargeID: c.ChargeID}, &common.PageInfo{Page: 1, PageSize: 10})
			require.NoError(t, err)
			require.Len(t, rows, 1)
			item := rows[0]
			require.Equal(t, "review", item.State)
			assert.NotEmpty(t, item.StatementID)
			assert.Equal(t, c.SentAtMS, item.SentAtMS)
			assert.Zero(t, item.PendingQuota)
			assert.Zero(t, item.RefundedQuota)
			assert.Empty(t, item.Credits)
			if scenario == "missing" {
				var batch QualityBatch
				require.NoError(t, db.Take(&batch, "day=?", QualityDay(c.SettledAtMS)).Error)
				assert.Equal(t, "partial", batch.State)
				assert.EqualValues(t, 10, batch.RefundedQuota)
			}
			cmd := QualityCommand{ExpectedVersion: r.Version, Action: "recheck", Reason: "check dispatch", Evidence: "transport log"}
			resolve := func() error {
				_, err := ExecuteQualityCommand(t.Context(), 7, "resolve", r.ID, "dispatch", cmd)
				return err
			}
			require.ErrorIs(t, resolve(), ErrQualityCoverage)
			cmd.SentAtMS = start + 1
			require.ErrorIs(t, resolve(), ErrQualityInvalid)
			cmd.SentAtMS = 0
			if scenario == "no_attempt" || scenario == "ambiguous" || scenario == "no_proof" {
				require.ErrorIs(t, resolve(), ErrQualityCoverage)
				return
			}
			// The transport callback holds the original intent snapshot.
			// Simulate a delayed observation from before settlement, without
			// changing the immutable funding receipt or the original review.
			a.UpdatedAtMS = start
			at := start + 1
			if scenario == "outside_event" {
				at = start + 300000
			}
			require.ErrorIs(t, FinishQualityAttempt(a, at, false), ErrQualityReview)
			var proof QualityDispatchProof
			require.NoError(t, db.Take(&proof, "charge_id=?", c.ChargeID).Error)
			switch scenario {
			case "wrong_attempt", "wrong_group", "before_intent", "wrong_model", "wrong_user", "after_settlement":
				changes := map[string]map[string]any{
					"wrong_attempt":    {"attempt": 2},
					"wrong_group":      {"group_uid": "other"},
					"before_intent":    {"started_at_ms": at + 1},
					"wrong_model":      {"model": "other"},
					"wrong_user":       {"user_id": 18},
					"after_settlement": {"sent_at_ms": c.SettledAtMS + 1},
				}
				require.NoError(t, db.Model(&proof).Updates(changes[scenario]).Error)
				require.ErrorIs(t, resolve(), ErrQualityCoverage)
				return
			case "tampered":
				require.NoError(t, db.Model(&original).UpdateColumn("charged_quota", 31).Error)
				require.ErrorIs(t, resolve(), ErrQualityReview)
				require.NoError(t, db.Take(&r, "id=?", r.ID).Error)
				assert.Equal(t, "open", r.State)
				return
			}
			require.NoError(t, resolve())
			require.NoError(t, resolve())
			cmd.Evidence = "different request"
			require.ErrorIs(t, resolve(), ErrQualityConflict)
			if scenario == "proof_changed" {
				require.NoError(t, db.Model(&proof).UpdateColumn("sent_at_ms", at+1).Error)
				require.NoError(t, db.Take(c, "charge_id=?", c.ChargeID).Error)
				require.ErrorIs(t, CheckQualityChargeEvidence(db, *c), ErrQualityReview)
				missing, err := QualityMissingCharges(db, p.GroupKey, original.ObservedAtMS, original.ObservedAtMS+1)
				require.NoError(t, err)
				assert.EqualValues(t, 1, missing)
				require.NoError(t, RunQualitySettlement(t.Context(), f, due+86400000))
				var credits int64
				require.NoError(t, db.Model(&QualityCredit{}).Where("charge_id=?", c.ChargeID).Count(&credits).Error)
				assert.Zero(t, credits)
				return
			}
			var after QualityBillingReceipt
			require.NoError(t, db.Take(&after, "business_key=?", o.BusinessKey).Error)
			assert.Equal(t, original, after)
			missing, err := QualityMissingCharges(db, p.GroupKey, original.ObservedAtMS, original.ObservedAtMS+1)
			require.NoError(t, err)
			assert.Zero(t, missing)
			for i := int64(1); i <= 2; i++ {
				require.NoError(t, RunQualitySettlement(t.Context(), f, due+i*86400000))
			}
			rows, err = reader.Charges(QualityFilter{ChargeID: c.ChargeID}, &common.PageInfo{Page: 1, PageSize: 10})
			require.NoError(t, err)
			require.Len(t, rows, 1)
			assert.Equal(t, QualityDay(start), rows[0].Day)
			if scenario == "outside_event" {
				assert.Equal(t, "excluded", rows[0].State)
				assert.Empty(t, rows[0].Credits)
				return
			}
			assert.Equal(t, "credited", rows[0].State)
			assert.EqualValues(t, 30, rows[0].RefundedQuota)
			require.Len(t, rows[0].Credits, 1)
			assert.EqualValues(t, 30, rows[0].Credits[0].Quota)
			if scenario == "missing" {
				var batch QualityBatch
				require.NoError(t, db.Take(&batch, "day=?", QualityDay(c.SettledAtMS)).Error)
				assert.Equal(t, "completed", batch.State)
				assert.EqualValues(t, 10, batch.RefundedQuota)
			}
		})
	}
}

func TestQualityRecoveryAsyncReset(t *testing.T) {
	for _, scenario := range []string{"reset", "unknown_model", "legacy_unknown", "missing_dispatch"} {
		t.Run(scenario, func(t *testing.T) {
			start := time.Now().Add(-time.Hour).UnixMilli()
			db, p, f := qualityRecoveryFixture(t, start, false)
			require.NoError(t, db.AutoMigrate(&Task{}, &UserSubscription{}))
			sub := UserSubscription{Id: 33, UserId: 17, AmountUsed: 20, AmountTotal: 100, EndTime: time.Now().Add(7 * 24 * time.Hour).Unix(), Status: "active"}
			require.NoError(t, db.Create(&sub).Error)
			task := Task{ID: 221, UserId: 17, Group: "default", Status: TaskStatusSuccess, Quota: 20, PrivateData: TaskPrivateData{BillingSource: "subscription", SubscriptionId: 33, BillingState: TaskBillingStateCompleted}}
			require.NoError(t, db.Create(&task).Error)
			o := QualityOrigin{UserID: 17, GroupKey: "default", Model: "gpt-5", BusinessKey: "task:221", RequestID: "async"}
			if scenario == "unknown_model" {
				t.Setenv("KKAI_QUALITY_MODEL_ALIASES", "{")
			}
			a, err := BeginQualityAttempt(o, "subscription", 33)
			require.NoError(t, err)
			if scenario != "missing_dispatch" {
				require.NoError(t, FinishQualityAttempt(a, start+1, false))
			}
			t.Setenv("KKAI_QUALITY_MODEL_ALIASES", "")
			require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
				if _, err := qualityEpochTx(tx, 33, true); err != nil {
					return err
				}
				if err := tx.Model(&sub).UpdateColumn("amount_used", 7).Error; err != nil {
					return err
				}
				return captureQualityTaskTx(tx, &task, false)
			}))
			applyDetection(t, db, p, "passed", start+300000)
			var r QualityReview
			require.NoError(t, db.Take(&r, "charge_id=?", a.ChargeID).Error)
			switch scenario {
			case "unknown_model":
				require.Equal(t, "model_unresolved", r.Reason)
			case "missing_dispatch":
				require.Equal(t, "missing_dispatch", r.Reason)
			default:
				require.Equal(t, "async_reset", r.Reason)
			}
			if scenario == "legacy_unknown" {
				require.NoError(t, db.Model(&QualityCharge{}).Where("charge_id=?", a.ChargeID).UpdateColumn("gpt", false).Error)
			}
			cmd := QualityCommand{ExpectedVersion: r.Version, Action: "recheck", Reason: "verified previous cycle", Evidence: "billing record"}
			_, err = ExecuteQualityCommand(t.Context(), 7, "resolve", r.ID, "prior", cmd)
			require.ErrorIs(t, err, ErrQualityCoverage)
			cmd.PriorEpochOnly = true
			_, err = ExecuteQualityCommand(t.Context(), 7, "resolve", r.ID, "prior", cmd)
			require.ErrorIs(t, err, ErrQualityInvalid)
			due := qualityRecoveryDue(t, time.Now().UnixMilli())
			require.NoError(t, RunQualitySettlement(t.Context(), f, due))
			require.NoError(t, RunQualitySettlement(t.Context(), f, due+86400000))
			require.NoError(t, db.First(&sub, 33).Error)
			assert.EqualValues(t, 7, sub.AmountUsed)
			var u User
			require.NoError(t, db.First(&u, 17).Error)
			assert.EqualValues(t, 100, u.Quota)
			var credits []QualityCredit
			require.NoError(t, db.Find(&credits).Error)
			require.Empty(t, credits)
			require.NoError(t, db.Take(&r, "id=?", r.ID).Error)
			assert.Equal(t, "open", r.State)

			// A recovered dispatch alone cannot reconstruct current-period usage.
			c, err := FindQualityAttempt(o)
			require.NoError(t, err)
			proof := transportQualityProof(c, start+1)
			proof.GPT = true
			proof.Origin, proof.Reference, proof.ModelVersion, proof.StartedAtMS = "archive", "bill/async", "catalog", start
			require.NoError(t, db.Create(&proof).Error)
			cmd.PriorEpochOnly = false
			_, err = ExecuteQualityCommand(t.Context(), 7, "resolve", r.ID, "prior", cmd)
			require.ErrorIs(t, err, ErrQualityReview)
			// After expiry no part can return to the entitlement. The independent
			// business debit and archived dispatch are sufficient for compensation.
			require.NoError(t, db.Model(&sub).Updates(map[string]any{"status": "expired", "end_time": time.Now().Unix() - 1}).Error)
			_, err = ExecuteQualityCommand(t.Context(), 7, "resolve", r.ID, "prior", cmd)
			require.NoError(t, err)
			for range 2 {
				require.NoError(t, RunQualitySettlement(t.Context(), f, due+2*86400000))
			}
			require.NoError(t, db.First(&sub, 33).Error)
			assert.EqualValues(t, 7, sub.AmountUsed)
			require.NoError(t, db.First(&u, 17).Error)
			assert.EqualValues(t, 120, u.Quota)
			require.NoError(t, db.Find(&credits).Error)
			require.Len(t, credits, 1)
			assert.Equal(t, "wallet", credits[0].Destination)
		})
	}
}

func TestQualityRecoveryAsyncAllocation(t *testing.T) {
	for _, tc := range []struct {
		key   string
		final int
	}{{"task:123", 30}, {"image:123", 30}, {"task:123", 12}, {"image:123", 12}} {
		t.Run(fmt.Sprintf("%s/%d", tc.key, tc.final), func(t *testing.T) {
			start := time.Now().Add(-time.Hour).UnixMilli()
			db, p, f := qualityRecoveryFixture(t, start, false)
			require.NoError(t, db.AutoMigrate(&Task{}, &KKAIImageGeneration{}, &UserSubscription{}))
			sub := UserSubscription{Id: 33, UserId: 17, AmountUsed: 20, AmountTotal: 100, EndTime: time.Now().Add(7 * 24 * time.Hour).Unix(), Status: "active"}
			require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
				if err := tx.Create(&sub).Error; err != nil {
					return err
				}
				return reserveQualityAsyncFundingTx(tx, QualityAsyncFunding{
					BusinessKey: tc.key, UserID: sub.UserId, SubscriptionID: sub.Id, Quota: sub.AmountUsed,
				})
			}))
			o := QualityOrigin{UserID: 17, GroupKey: "default", Model: "gpt-5", BusinessKey: tc.key, RequestID: "async"}
			a, err := BeginQualityAttempt(o, "subscription", 33)
			require.NoError(t, err)
			require.NoError(t, FinishQualityAttempt(a, start+1, false))
			require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
				if _, err := qualityEpochTx(tx, 33, true); err != nil {
					return err
				}
				if err := tx.Model(&sub).UpdateColumn("amount_used", 7).Error; err != nil {
					return err
				}
				if tc.key == "task:123" {
					task := Task{ID: 123, UserId: 17, Group: "default", Status: TaskStatusSuccess, Quota: 20, PrivateData: TaskPrivateData{BillingSource: "subscription", SubscriptionId: 33, BillingState: TaskBillingStateAccepted}}
					if err := tx.Create(&task).Error; err != nil {
						return err
					}
					if err := adjustTaskFunding(tx, &task, tc.final-20, "adjust"); err != nil {
						return err
					}
					task.Quota = tc.final
					task.PrivateData.BillingState = TaskBillingStateCompleted
					if err := tx.Save(&task).Error; err != nil {
						return err
					}
					return captureQualityTaskTx(tx, &task, false)
				}
				g := KKAIImageGeneration{ID: 123, UserID: 17, Model: "gpt-5", ReservedQuota: 20, BillingSource: "subscription", SubscriptionID: 33, BillingState: ImageGenerationBillingStateReserved}
				if err := tx.Create(&g).Error; err != nil {
					return err
				}
				if err := adjustImageFunding(tx, &g, tc.final-20, "settle"); err != nil {
					return err
				}
				g.ReservedQuota, g.FinalQuota, g.BillingState = tc.final, tc.final, ImageGenerationBillingStateSettled
				if err := tx.Save(&g).Error; err != nil {
					return err
				}
				return captureQualityImageTx(tx, &g, false)
			}))
			require.NoError(t, db.First(&sub, 33).Error)
			assert.EqualValues(t, 7+max(0, tc.final-20), sub.AmountUsed)
			applyDetection(t, db, p, "passed", start+300000)
			due := qualityRecoveryDue(t, time.Now().UnixMilli())
			require.NoError(t, RunQualitySettlement(t.Context(), f, due))
			require.NoError(t, RunQualitySettlement(t.Context(), f, due+86400000))
			require.NoError(t, db.First(&sub, 33).Error)
			assert.EqualValues(t, 7, sub.AmountUsed)
			var u User
			require.NoError(t, db.First(&u, 17).Error)
			assert.EqualValues(t, 100+min(tc.final, 20), u.Quota)
			var credits []QualityCredit
			require.NoError(t, db.Find(&credits).Error)
			totals := map[string]int64{}
			for _, credit := range credits {
				totals[credit.Destination] += credit.Quota
			}
			assert.EqualValues(t, min(tc.final, 20), totals["wallet"])
			assert.EqualValues(t, max(0, tc.final-20), totals["subscription"])
		})
	}
}

func TestQualityRecoveryModelAndDispatchBothUnknown(t *testing.T) {
	start := time.Now().Add(-time.Hour).UnixMilli()
	db, p, f := qualityRecoveryFixture(t, start, false)
	t.Setenv("KKAI_QUALITY_MODEL_ALIASES", "{")
	o := QualityOrigin{UserID: 17, GroupKey: "default", Model: "another-model", BusinessKey: "relay:unknown", RequestID: "unknown"}
	c, _, err := StartQualityReservation(o, "wallet", 20)
	require.NoError(t, err)
	require.NotNil(t, c)
	a, err := BeginQualityAttempt(o, "wallet", 0)
	require.NoError(t, err)
	require.NoError(t, FinishQualityAttempt(a, start+1, true))
	require.ErrorIs(t, FinishQualityAttempt(a, start+2, false), ErrQualityReview)
	c, err = SettleQualityReservation(c.ChargeID, 20, o)
	require.NoError(t, err)
	require.Zero(t, c.SentAtMS)
	require.Equal(t, "review", c.State)
	t.Setenv("KKAI_QUALITY_MODEL_ALIASES", "")
	applyDetection(t, db, p, "passed", start+300000)
	var r QualityReview
	require.NoError(t, db.Take(&r, "charge_id=?", c.ChargeID).Error)
	cmd := QualityCommand{ExpectedVersion: r.Version, Action: "recheck", Reason: "check model", Evidence: "dispatch log"}
	_, err = ExecuteQualityCommand(t.Context(), 7, "resolve", r.ID, "recheck", cmd)
	require.ErrorIs(t, err, ErrQualityCoverage)
	cmd.SentAtMS = start + 1
	_, err = ExecuteQualityCommand(t.Context(), 7, "resolve", r.ID, "recheck", cmd)
	require.ErrorIs(t, err, ErrQualityInvalid)
	require.NoError(t, RunQualitySettlement(t.Context(), f, qualityRecoveryDue(t, c.SettledAtMS)))
	var item QualityRefundItem
	require.NoError(t, db.Take(&item, "charge_id=?", c.ChargeID).Error)
	assert.Equal(t, "review", item.State)
	assert.Equal(t, "missing_evidence", item.Reason)
	var u User
	require.NoError(t, db.First(&u, 17).Error)
	assert.EqualValues(t, 80, u.Quota)
}

func TestQualityReviewOnlyBlocksPossibleSimulationWindows(t *testing.T) {
	base := time.Date(2025, 12, 26, 10, 5, 0, 0, QualityZone).UnixMilli()
	db, p, sim := qualitySimulationFixture(t, base, base+10000)
	applyDetection(t, db, p, "passed", base+300000)
	review := QualityReview{ID: "old", ChargeID: "old", State: "open", GroupUID: p.GroupUID, Reason: "missing_dispatch", Version: 1}
	c := QualityCharge{ChargeID: "old", BusinessKey: "relay:old", UserID: 17, GroupUID: p.GroupUID, State: "review", ReviewReason: "missing_dispatch", ChargedQuota: 2, SettledAtMS: base - 86400000}
	require.NoError(t, db.Create(&c).Error)
	require.NoError(t, db.Create(&review).Error)
	require.NoError(t, simulateQuality(db, &sim, *p))
	assert.Zero(t, sim.ReviewCount)
	require.NoError(t, db.Model(&c).UpdateColumn("settled_at_ms", base+86400000).Error)
	require.NoError(t, simulateQuality(db, &sim, *p))
	assert.Positive(t, sim.ReviewCount)
	require.NoError(t, db.Take(&review, "id=?", "old").Error)
	assert.Equal(t, "open", review.State)
}

func TestQualityRecoveryFundingRecheckRequiresRepairedDebit(t *testing.T) {
	start := time.Now().Add(-time.Hour).UnixMilli()
	db, p, fence := qualityRecoveryFixture(t, start, false)
	c := qualityRecoveryDebit(t, "repair", start+1, 20)
	applyDetection(t, db, p, "passed", start+300000)
	receipt := func(amount int64) {
		t.Helper()
		require.NoError(t, db.Model(&QualityBillingReceipt{}).Where("business_key=?", c.BusinessKey).UpdateColumn("charged_quota", amount).Error)
	}
	receipt(21)
	due := qualityRecoveryDue(t, c.SettledAtMS)
	require.NoError(t, RunQualitySettlement(t.Context(), fence, due))
	var r QualityReview
	require.NoError(t, db.Take(&r, "charge_id=? AND state='open'", c.ChargeID).Error)
	require.Equal(t, "funding_conflict", r.Reason)
	cmd := QualityCommand{ExpectedVersion: r.Version, Action: "recheck", Reason: "funding audit", Evidence: "verify original receipt"}
	_, err := ExecuteQualityCommand(t.Context(), 7, "resolve", r.ID, "funding", cmd)
	require.ErrorIs(t, err, ErrQualityReview)
	var pending QualityReview
	require.NoError(t, db.Take(&pending, "id=?", r.ID).Error)
	assert.Equal(t, r, pending)
	receipt(20)
	_, err = ExecuteQualityCommand(t.Context(), 7, "resolve", r.ID, "funding", cmd)
	require.NoError(t, err)
	for i := int64(1); i <= 2; i++ {
		require.NoError(t, RunQualitySettlement(t.Context(), fence, due+i*86400000))
	}
	var credits []QualityCredit
	require.NoError(t, db.Find(&credits).Error)
	require.Len(t, credits, 1)
	assert.EqualValues(t, 20, credits[0].Quota)
}
