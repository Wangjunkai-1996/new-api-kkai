package model

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestQualityLedgerCoverageReverseLookup(t *testing.T) {
	db, _ := ledgerFixture(t)
	require.NoError(t, db.AutoMigrate(&Task{}, &Log{}, &WalletRefundUsage{}))
	oldLog, oldEnabled := LOG_DB, common.LogConsumeEnabled
	t.Cleanup(func() { LOG_DB, common.LogConsumeEnabled = oldLog, oldEnabled })
	LOG_DB, common.LogConsumeEnabled = db, true
	t.Setenv("WALLET_REFUND_TRACKING_ENABLED", "true")
	for i, g := range []string{"g1", "g2"} {
		r := MembershipBillingRecord{RequestID: "m" + g, GroupKey: g, UserID: 17, DispatchedAt: 45, SettledAt: 100, ChargedQuota: 100, State: "settled", Source: "wallet", Snapshot: `{"model_name":"gpt-5.5"}`}
		require.NoError(t, db.Create(&r).Error)
		task := Task{ID: int64(i + 1), UserId: 17, Group: g, Status: TaskStatusSuccess, Quota: 20, SubmitTime: 45, Properties: Properties{OriginModelName: "gpt-image-2"}}
		require.NoError(t, db.Create(&task).Error)
	}
	require.NoError(t, db.Create(&WalletRefundUsage{UserID: 17, RequestID: "wallet", State: "settle", FinalQuota: 40}).Error)
	require.NoError(t, db.Create(&SubscriptionPreConsumeRecord{UserId: 17, RequestId: "sub", Status: "settled", PreConsumed: 20}).Error)
	for _, key := range []string{"wallet", "sub", "diagnostic"} {
		require.NoError(t, db.Create(&Log{UserId: 17, RequestId: key, Group: "g1", Type: LogTypeConsume, CreatedAt: 45, ModelName: "gpt-5.4", Quota: 10}).Error)
	}
	missing, err := QualityMissingCharges(db, "g1", 45000, 46000)
	require.NoError(t, err)
	require.EqualValues(t, 4, missing)
	for _, key := range []string{"membership:mg1", "task:1", "relay:sub", "relay:wallet"} {
		require.NoError(t, db.Create(&QualityCharge{ChargeID: common.GetUUID(), UserID: 17, GroupKey: "g1", BusinessKey: key, State: "settled", GPT: true, SentAtMS: 45999, ChargedQuota: 20}).Error)
	}
	missing, err = QualityMissingCharges(db, "g1", 45000, 46000)
	require.NoError(t, err)
	require.Zero(t, missing)
	common.LogConsumeEnabled = false
	missing, err = QualityMissingCharges(db, "g2", 45000, 46000)
	require.NoError(t, err)
	require.EqualValues(t, 2, missing)
	missing, err = QualityMissingCharges(db, "g2", 44000, 45000)
	require.NoError(t, err)
	require.Zero(t, missing)
}

func TestQualityLedgerReceiptWithoutLogs(t *testing.T) {
	db, o := ledgerFixture(t)
	old := common.LogConsumeEnabled
	common.LogConsumeEnabled = false
	t.Cleanup(func() { common.LogConsumeEnabled = old })
	c, _, err := StartQualityReservation(o, "wallet", 20)
	require.NoError(t, err)
	a, err := BeginQualityAttempt(o, "wallet", 0)
	require.NoError(t, err)
	a.UpdatedAtMS = 55000 - 1
	require.NoError(t, FinishQualityAttempt(a, 55000, false))
	require.NoError(t, db.Model(c).UpdateColumn("next_check_ms", 99999).Error)
	c, err = SettleQualityReservation(c.ChargeID, 50, o)
	require.NoError(t, err)
	require.Zero(t, c.NextCheckMS)
	var witness QualityBillingReceipt
	require.NoError(t, db.First(&witness).Error)
	require.True(t, witness.Atomic)
	require.EqualValues(t, 50, witness.ChargedQuota)
	missing, err := QualityMissingCharges(db, o.GroupKey, 55000, 56000)
	require.NoError(t, err)
	require.Zero(t, missing)
	require.NoError(t, db.Model(&QualityCharge{}).Where("charge_id=?", c.ChargeID).UpdateColumn("charged_quota", 49).Error)
	var conflict QualityCharge
	require.NoError(t, db.Take(&conflict, "charge_id=?", c.ChargeID).Error)
	require.ErrorIs(t, CheckQualityChargeEvidence(db, conflict), ErrQualityReview)
	require.NoError(t, db.Delete(c).Error)
	// A missing historical debit cannot be hidden by today's alias map.
	t.Setenv("KKAI_QUALITY_MODEL_ALIASES", `{"gpt-5.5":false}`)
	missing, err = QualityMissingCharges(db, o.GroupKey, 55000, 56000)
	require.NoError(t, err)
	require.EqualValues(t, 1, missing)
	missing, err = QualityMissingCharges(db, "g2", 55000, 56000)
	require.NoError(t, err)
	require.Zero(t, missing)
}

func TestQualityLedgerFinalRouteCannotReuseStaleDispatch(t *testing.T) {
	db, o := ledgerFixture(t)
	c, _, err := StartQualityReservation(o, "wallet", 30)
	require.NoError(t, err)
	a, err := BeginQualityAttempt(o, "wallet", 0)
	require.NoError(t, err)
	a.UpdatedAtMS = 40000 - 1
	require.NoError(t, FinishQualityAttempt(a, 40000, false))
	o.GroupKey = "g2"
	c, err = SettleQualityReservation(c.ChargeID, 20, o)
	require.NoError(t, err)
	require.Equal(t, "review", c.State)
	require.Equal(t, "uid2", c.GroupUID)
	require.Zero(t, c.SentAtMS)
	ledgerAmounts(t, db, 80, 80, 20)
	missing, err := QualityMissingCharges(db, "g2", c.SettledAtMS, c.SettledAtMS+1)
	require.NoError(t, err)
	require.EqualValues(t, 1, missing)
}

func TestQualityLedgerSameGroupRetryCannotReuseDispatch(t *testing.T) {
	db, o := ledgerFixture(t)
	c, _, err := StartQualityReservation(o, "wallet", 30)
	require.NoError(t, err)
	a, err := BeginQualityAttempt(o, "wallet", 0)
	require.NoError(t, err)
	a.UpdatedAtMS = 40000 - 1
	require.NoError(t, FinishQualityAttempt(a, 40000, false))
	o.RetryIndex = 1
	c, err = SettleQualityReservation(c.ChargeID, 20, o)
	require.NoError(t, err)
	require.Equal(t, "review", c.State)
	require.Zero(t, c.SentAtMS)
	ledgerAmounts(t, db, 80, 80, 20)
}

func TestQualityLedgerRejectedMembershipDispatchInvalidatesLateCallback(t *testing.T) {
	db, o := ledgerFixture(t)
	o.BusinessKey = "membership:" + o.RequestID
	r := MembershipBillingRecord{Scope: MembershipBillingScopeRelay, GroupKey: o.GroupKey, RequestID: o.RequestID, UserID: o.UserID, AccountID: 11, Source: MembershipSource, State: "reserved", DispatchedAt: 40, ReviewChannelID: 3}
	require.NoError(t, db.Create(&r).Error)
	a, err := BeginQualityAttempt(o, "membership", 11)
	require.NoError(t, err)
	a.UpdatedAtMS = 40000 - 1
	require.NoError(t, FinishQualityAttempt(a, 40000, false))
	require.NoError(t, ClearMembershipBillingRejectedAttempt(o.RequestID, 3))
	require.ErrorIs(t, FinishQualityAttempt(a, 41000, false), ErrQualityReview)
	next, err := FindQualityAttempt(o)
	require.NoError(t, err)
	require.Zero(t, next.SentAtMS)
	require.Equal(t, "rejected_dispatch", next.ReviewReason)
	retry, err := BeginQualityAttempt(o, "membership", 11)
	require.NoError(t, err)
	retry.UpdatedAtMS = 42000 - 1
	require.NoError(t, FinishQualityAttempt(retry, 42000, false))
	next, err = FindQualityAttempt(o)
	require.NoError(t, err)
	require.EqualValues(t, 42000, next.SentAtMS)
	require.Empty(t, next.ReviewReason)
}
