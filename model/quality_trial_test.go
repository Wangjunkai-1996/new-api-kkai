package model

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func trialFixture(t *testing.T, count int) (*gorm.DB, MembershipRecoveryLeaderFence, int64) {
	t.Helper()
	db, _ := ledgerFixture(t)
	return seedWorkerDay(t, db, count, QualityDay(time.Now().Add(-72*time.Hour).UnixMilli()))
}

func TestQualityTrialScopedRestart(t *testing.T) {
	db, fence, due := trialFixture(t, 13)
	ctx := t.Context()
	setQualityPaused(t, 1, true, "freeze")
	require.NoError(t, RunQualitySettlement(ctx, fence, due))
	checkWorkerAccounting(t, db, 0, 0)
	cmd := QualityCommand{ExpectedVersion: 2, Reason: "reviewed original charges"}
	for _, invalid := range [][]string{nil, {"bill-00001", "bill-00001"}, make([]string, 11)} {
		cmd.ChargeIDs = invalid
		_, err := ExecuteQualityCommand(ctx, 7, "trial", "", "bad", cmd)
		require.ErrorIs(t, err, ErrQualityInvalid)
	}
	cmd.ChargeIDs = []string{"bill-00012", "bill-00002"}
	result, err := ExecuteQualityCommand(ctx, 7, "trial", "", "limited", cmd)
	require.NoError(t, err)
	// A normal due item and a stale selection from another page must not
	// be paid while the trial owns the settings version.
	require.NoError(t, db.Model(&QualityCharge{}).Where("charge_id=?", "bill-00003").UpdateColumn("next_check_ms", 0).Error)
	require.NoError(t, processQualityTx(ctx, fence, "bill-00003", due, false, false))
	checkWorkerAccounting(t, db, 0, 0)
	resume := false
	_, err = ExecuteQualityCommand(ctx, 7, "settings", "", "bypass", QualityCommand{ExpectedVersion: 3, Paused: &resume, Reason: "full"})
	require.ErrorIs(t, err, ErrQualityConflict)
	stale := fence
	stale.Fence++
	require.ErrorIs(t, RunQualitySettlement(ctx, stale, due), ErrMembershipRecoveryFenceLost)
	require.NoError(t, processQualityTx(ctx, fence, "bill-00012", due, false, true))
	checkWorkerAccounting(t, db, 0, 0)
	require.NoError(t, processQualityDebitTx(ctx, fence, "bill-00012", due, false, true, 3))
	checkWorkerAccounting(t, db, 1, 0)
	require.NoError(t, InitQuality(db))
	for range 3 {
		require.NoError(t, RunQualitySettlement(ctx, fence, due))
	}
	checkWorkerAccounting(t, db, 2, 2)
	var ids []string
	require.NoError(t, db.Model(&QualityCredit{}).Pluck("charge_id", &ids).Error)
	assert.ElementsMatch(t, cmd.ChargeIDs, ids)
	replay, err := ExecuteQualityCommand(ctx, 7, "trial", "", "limited", cmd)
	require.NoError(t, err)
	assert.Equal(t, result, replay)
	var cfg QualitySettings
	require.NoError(t, db.Take(&cfg).Error)
	assert.True(t, cfg.Paused)
	assert.EqualValues(t, 4, cfg.Version)
	cmd.ChargeIDs = []string{"bill-00003"}
	_, err = ExecuteQualityCommand(ctx, 7, "trial", "", "limited", cmd)
	require.ErrorIs(t, err, ErrQualityConflict)
}

func TestQualityTrialStopsOnDriftOrExpiry(t *testing.T) {
	for _, scenario := range []string{"expiry", "pause", "quota", "event", "closed"} {
		t.Run(scenario, func(t *testing.T) {
			db, fence, due := trialFixture(t, 3)
			ctx := t.Context()
			setQualityPaused(t, 1, true, "freeze")
			require.NoError(t, RunQualitySettlement(ctx, fence, due))
			cmd := QualityCommand{ExpectedVersion: 2, Reason: "approved", ChargeIDs: []string{"bill-00000", "bill-00001"}}
			_, err := ExecuteQualityCommand(ctx, 7, "trial", "", "limited", cmd)
			require.NoError(t, err)
			switch scenario {
			case "expiry":
				due = time.Now().Add(15 * time.Minute).UnixMilli()
			case "pause":
				setQualityPaused(t, 3, true, "abort")
			case "quota":
				require.NoError(t, db.Model(&QualityCharge{}).Where("charge_id=?", cmd.ChargeIDs[0]).UpdateColumn("other_refunded_quota", 1).Error)
			case "event":
				require.NoError(t, db.Model(&QualityRefundItem{}).Where("charge_id=?", cmd.ChargeIDs[0]).UpdateColumn("event_id", "another").Error)
			case "closed":
				require.NoError(t, db.Model(&QualityEvent{}).Where("event_id=?", "worker-event").UpdateColumn("end_at_ms", 0).Error)
			}
			err = RunQualitySettlement(ctx, fence, due)
			if scenario == "pause" || scenario == "expiry" {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
			var cfg QualitySettings
			require.NoError(t, db.Take(&cfg).Error)
			assert.True(t, cfg.Paused)
			checkWorkerAccounting(t, db, 0, 0)
		})
	}
}

func TestQualityTrialTenMixedFunding(t *testing.T) {
	db, fence, due := trialFixture(t, 12)
	ctx := t.Context()
	require.NoError(t, db.Create(&MembershipUserState{UserID: 17, CurrentAccountID: 11}).Error)
	require.NoError(t, db.Create(&MembershipAccount{ID: 11, UserID: 17, Status: MembershipActive, AmountTotal: 70, AmountUsed: 7, ExpiresAt: time.Now().Unix() + 600}).Error)
	r := MembershipBillingRecord{GroupKey: "g1", RequestID: "trial-member", UserID: 17, AccountID: 11, Source: MembershipSource, ChargedQuota: 7, State: "settled"}
	require.NoError(t, db.Create(&r).Error)
	sent := due - 2*time.Hour.Milliseconds()
	member := QualityCharge{ChargeID: "member-1", UserID: 17, RequestID: r.RequestID, BusinessKey: "membership:" + r.RequestID, Attempt: 1,
		AssessedQuota: 7, SettledAtMS: sent + 1, GroupUID: "uid1", GroupKey: "g1", Model: "gpt-5.5", GPT: true, SentAtMS: sent, Source: MembershipSource, State: "settled", ChargedQuota: 7, AccountID: 11}
	require.NoError(t, db.Create(&member).Error)
	setQualityPaused(t, 1, true, "pause")
	require.NoError(t, RunQualitySettlement(ctx, fence, due))
	ids := []string{"member-1"}
	for i := range 9 {
		ids = append(ids, fmt.Sprintf("bill-%05d", i))
	}
	_, err := ExecuteQualityCommand(ctx, 7, "trial", "", "ten", QualityCommand{ExpectedVersion: 2, ChargeIDs: ids, Reason: "approved ten"})
	require.NoError(t, err)
	require.NoError(t, RunQualitySettlement(ctx, fence, due))
	require.NoError(t, RunQualitySettlement(ctx, fence, due))
	var credits []QualityCredit
	require.NoError(t, db.Find(&credits).Error)
	require.Len(t, credits, 10)
	var posted []string
	for _, credit := range credits {
		posted = append(posted, credit.ChargeID)
	}
	assert.ElementsMatch(t, ids, posted)
	var account MembershipAccount
	require.NoError(t, db.First(&account, 11).Error)
	assert.Zero(t, account.AmountUsed)
	ledgerAmounts(t, db, 127, 100, 0)
	var notice QualityNotification
	require.NoError(t, db.Take(&notice).Error)
	assert.EqualValues(t, 34, notice.CreditedQuota)
	var cfg QualitySettings
	require.NoError(t, db.Take(&cfg).Error)
	assert.True(t, cfg.Paused)
}

// A known conflict on the second debit must reject the entire scope before
// a worker can post the first one, even if its pending snapshot looks valid.
func TestQualityTrialPreflightAfterRecheck(t *testing.T) {
	for _, scenario := range []string{"late_recheck", "open_review", "changed_debit", "prior_delivery"} {
		t.Run(scenario, func(t *testing.T) {
			db, fence, due := trialFixture(t, 2)
			setQualityPaused(t, 1, true, "freeze")
			require.NoError(t, RunQualitySettlement(t.Context(), fence, due))
			cmd := QualityCommand{ExpectedVersion: 2, Reason: "bounded", ChargeIDs: []string{"bill-00000", "bill-00001"}}
			var c QualityCharge
			require.NoError(t, db.Take(&c, "charge_id=?", cmd.ChargeIDs[1]).Error)
			switch scenario {
			case "late_recheck", "open_review":
				r := QualityReview{ID: "r2", GroupUID: c.GroupUID, ChargeID: c.ChargeID, State: "open", StartAtMS: c.SentAtMS, Reason: "funding_conflict", Version: 1}
				if scenario == "late_recheck" {
					r.State, r.Evidence, r.ResolvedAtMS = "recheck", qualityAutoDebit, due+1
				}
				require.NoError(t, db.Create(&r).Error)
			case "changed_debit":
				require.NoError(t, db.Model(&QualityBillingReceipt{}).Where("request_id=?", c.RequestID).UpdateColumn("charged_quota", 4).Error)
			case "prior_delivery":
				require.NoError(t, db.Create(&QualityOutbox{ChargeID: c.ChargeID, UserID: c.UserID, Quota: 3}).Error)
			}
			err := db.Transaction(func(tx *gorm.DB) error {
				var cfg QualitySettings
				if err := lockForUpdate(tx).Take(&cfg, "tenant_id=0").Error; err != nil {
					return err
				}
				_, err := startQualityTrial(tx, &cfg, cmd, due+2)
				return err
			})
			require.ErrorIs(t, err, ErrQualityConflict)
			var cfg QualitySettings
			require.NoError(t, db.Take(&cfg).Error)
			assert.True(t, cfg.Paused)
			assert.EqualValues(t, 2, cfg.Version)
			var scopes int64
			require.NoError(t, db.Model(&QualityOperation{}).Where("action=?", "trial_scope").Count(&scopes).Error)
			assert.Zero(t, scopes)
			var credits int64
			require.NoError(t, db.Model(&QualityCredit{}).Count(&credits).Error)
			assert.Zero(t, credits)
		})
	}
}
