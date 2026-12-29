package model

import (
	"errors"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func ledgerFixture(t *testing.T) (*gorm.DB, QualityOrigin) {
	t.Helper()
	db := qualityRegressionDB(t)
	t.Setenv("WALLET_REFUND_TRACKING_ENABLED", "false")
	t.Setenv("KKAI_QUALITY_MODEL_ALIASES", "")
	oldBatch, oldRedis := common.BatchUpdateEnabled, common.RedisEnabled
	common.BatchUpdateEnabled, common.RedisEnabled = false, false
	t.Cleanup(func() { common.BatchUpdateEnabled, common.RedisEnabled = oldBatch, oldRedis })
	require.NoError(t, db.AutoMigrate(&User{}, &Token{}, &MembershipUserState{}, &MembershipAccount{}, &MembershipBillingRecord{}, &UserSubscription{}, &SubscriptionPlan{}, &SubscriptionPreConsumeRecord{}))
	require.NoError(t, db.Create(&User{Id: 17, Username: "ledger", Quota: 100}).Error)
	require.NoError(t, db.Create(&Token{Id: 5, UserId: 17, Key: "test", RemainQuota: 100}).Error)
	require.NoError(t, db.Create(&QualityPolicy{GroupUID: "uid1", GroupKey: "g1", Mode: "covered"}).Error)
	require.NoError(t, db.Create(&QualityPolicy{GroupUID: "uid2", GroupKey: "g2", Mode: "covered"}).Error)
	return db, QualityOrigin{UserID: 17, TokenID: 5, RequestID: "request", BusinessKey: "relay:request", GroupKey: "g1", Model: "gpt-5.5"}
}

// Ledger fixtures supply an eligible item. Exercise the worker's complete
// posting transaction, including the final item, batch and outbox.
func ledgerRefundTx(tx *gorm.DB, c *QualityCharge, now int64) error {
	if err := lockQualityOriginTx(tx, c); err != nil {
		return err
	}
	var charge QualityCharge
	if err := lockForUpdate(tx).Take(&charge, "charge_id=? AND tenant_id=? AND user_id=? AND business_key=?", c.ChargeID, c.TenantID, c.UserID, c.BusinessKey).Error; err != nil {
		return err
	}
	var item QualityRefundItem
	if err := lockForUpdate(tx).Take(&item, "tenant_id=? AND charge_id=?", charge.TenantID, charge.ChargeID).Error; err != nil {
		return err
	}
	*c = charge
	if item.hasPosting() {
		return checkQualityCreditHistory(tx, c, &item)
	}
	return postQualityRefundTx(tx, c, &item, now)
}

func ledgerRefund(t *testing.T, db *gorm.DB, c *QualityCharge) (int64, error) {
	t.Helper()
	err := db.Transaction(func(tx *gorm.DB) error {
		return ledgerRefundTx(tx, c, time.Now().UnixMilli())
	})
	return c.KeyRestoredQuota, err
}

func ledgerItem(t *testing.T, db *gorm.DB, c *QualityCharge) {
	t.Helper()
	require.NoError(t, db.Create(&QualityRefundItem{ItemID: common.GetUUID(), ChargeID: c.ChargeID, UserID: c.UserID, State: "pending", PendingQuota: c.ChargedQuota - c.OtherRefundedQuota}).Error)
}

func ledgerAmounts(t *testing.T, db *gorm.DB, wallet int64, remaining, used int) {
	t.Helper()
	var u User
	var token Token
	require.NoError(t, db.First(&u, 17).Error)
	require.NoError(t, db.First(&token, 5).Error)
	require.Equal(t, wallet, u.Quota)
	require.Equal(t, remaining, token.RemainQuota)
	require.Equal(t, used, token.UsedQuota)
}

func TestQualityLedgerAtomicWalletReplay(t *testing.T) {
	db, o := ledgerFixture(t)
	// An invalid Key rolls back both funding and the receipt.
	o.TokenID = 999
	_, _, err := StartQualityReservation(o, "wallet", 40)
	require.Error(t, err)
	ledgerAmounts(t, db, 100, 100, 0)
	o.TokenID = 5
	c, _, err := StartQualityReservation(o, "wallet", 40)
	require.NoError(t, err)
	a, err := BeginQualityAttempt(o, "wallet", 0)
	require.NoError(t, err)
	a.UpdatedAtMS = 999 - 1
	require.NoError(t, FinishQualityAttempt(a, 999, false))
	o.GroupKey = "g2"
	b, err := BeginQualityAttempt(o, "wallet", 0)
	require.NoError(t, err)
	require.ErrorIs(t, FinishQualityAttempt(a, 1001, false), ErrQualityReview)
	b.UpdatedAtMS = 1000 - 1
	require.NoError(t, FinishQualityAttempt(b, 1000, false))
	for _, amount := range []int64{50, 50} {
		_, err = ChangeQualityReservation(c.ChargeID, amount, "reserve", false)
		require.NoError(t, err)
	}
	ledgerAmounts(t, db, 50, 50, 50)
	c, err = ChangeQualityReservation(c.ChargeID, 50, "settle", true)
	require.NoError(t, err)
	require.Equal(t, "uid2", c.GroupUID)
	require.EqualValues(t, 1000, c.SentAtMS)
	require.EqualValues(t, 50, c.ChargedQuota)
	require.Equal(t, "settled", c.State)
	_, err = ChangeQualityReservation(c.ChargeID, 50, "settle", true)
	require.NoError(t, err)
	_, err = ChangeQualityReservation(c.ChargeID, 0, "release", false)
	require.ErrorIs(t, err, ErrQualityReview)
	ledgerItem(t, db, c)
	crash := errors.New("outbox write failed")
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := ledgerRefundTx(tx, c, time.Now().UnixMilli()); err != nil {
			return err
		}
		return crash
	})
	require.ErrorIs(t, err, crash)
	ledgerAmounts(t, db, 50, 50, 50)
	for range 2 {
		restored, err := ledgerRefund(t, db, c)
		require.NoError(t, err)
		require.EqualValues(t, 50, restored)
		ledgerAmounts(t, db, 100, 100, 0)
	}
	var count int64
	require.NoError(t, db.Model(&QualityCredit{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
}

func TestQualityLedgerSubscriptionActualAndReset(t *testing.T) {
	for _, reset := range []bool{false, true} {
		db, o := ledgerFixture(t)
		now := time.Now().Unix()
		plan := SubscriptionPlan{Id: 31152, Title: "Ledger", QuotaResetPeriod: SubscriptionResetNever}
		require.NoError(t, db.Create(&plan).Error)
		sub := UserSubscription{Id: 11, UserId: 17, PlanId: plan.Id, StartTime: now - 200, EndTime: now + 3600, AmountTotal: 60, Status: "active"}
		require.NoError(t, db.Create(&sub).Error)
		c, _, err := StartQualityReservation(o, "subscription", 40)
		require.NoError(t, err)
		_, err = ChangeQualityReservation(c.ChargeID, 50, "reserve", false)
		require.NoError(t, err)
		a, err := BeginQualityAttempt(o, "subscription", 11)
		require.NoError(t, err)
		a.UpdatedAtMS = 1000 - 1
		require.NoError(t, FinishQualityAttempt(a, 1000, false))
		c, err = ChangeQualityReservation(c.ChargeID, 70, "settle", true)
		require.NoError(t, err)
		require.EqualValues(t, 60, c.ChargedQuota)
		require.EqualValues(t, 70, c.KeyChargedQuota)
		require.ErrorIs(t, RefundSubscriptionPreConsume(o.RequestID), ErrQualityReview)
		missing, err := QualityMissingCharges(db, o.GroupKey, 1000, 1001)
		require.NoError(t, err)
		require.Zero(t, missing)
		require.NoError(t, db.Model(&SubscriptionPreConsumeRecord{}).Where("request_id=?", o.RequestID).UpdateColumn("updated_at", 1).Error)
		removed, err := CleanupSubscriptionPreConsumeRecords(1)
		require.NoError(t, err)
		require.Zero(t, removed)
		ledgerItem(t, db, c)
		if reset {
			require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return resetUserSubscriptionTx(tx, &sub, &plan, now, false) }))
		}
		restored, err := ledgerRefund(t, db, c)
		require.NoError(t, err)
		require.EqualValues(t, 70, restored)
		require.NoError(t, db.First(&sub, 11).Error)
		require.Zero(t, sub.AmountUsed)
		if reset {
			ledgerAmounts(t, db, 160, 100, 0)
		} else {
			ledgerAmounts(t, db, 100, 100, 0)
		}
		require.NoError(t, db.Delete(c).Error)
		missing, err = QualityMissingCharges(db, o.GroupKey, 1000, 1001)
		require.NoError(t, err)
		require.EqualValues(t, 1, missing)
	}
}

func TestQualityLedgerMembershipRecoveryAndOtherRefund(t *testing.T) {
	db, o := ledgerFixture(t)
	o.BusinessKey = "membership:" + o.RequestID
	o.TokenID = 0
	require.NoError(t, db.Create(&MembershipUserState{UserID: 17, CurrentAccountID: 11}).Error)
	account := MembershipAccount{ID: 11, UserID: 17, Status: MembershipActive, AmountTotal: 70, AmountReserved: 70, ExpiresAt: time.Now().Unix() + 600}
	require.NoError(t, db.Create(&account).Error)
	r := MembershipBillingRecord{GroupKey: "g1", RequestID: o.RequestID, UserID: 17, AccountID: 11, Source: MembershipSource, ReservedQuota: 70, State: "reserved"}
	require.NoError(t, db.Create(&r).Error)
	a, err := BeginQualityAttempt(o, "membership", 11)
	require.NoError(t, err)
	a.UpdatedAtMS = 1000 - 1
	require.NoError(t, FinishQualityAttempt(a, 1000, false))
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, err := completeMembershipBillingTx(tx, o.RequestID, 90, false)
		return err
	}))
	c, err := FindQualityAttempt(o)
	require.NoError(t, err)
	require.EqualValues(t, 70, c.ChargedQuota)
	require.NoError(t, db.Model(c).Update("other_refunded_quota", 20).Error)
	require.NoError(t, db.Model(&account).Update("amount_used", 50).Error)
	ledgerItem(t, db, c)
	_, err = ledgerRefund(t, db, c)
	require.NoError(t, err)
	require.EqualValues(t, 50, c.RefundedQuota)
	require.NoError(t, db.First(&account, 11).Error)
	require.Zero(t, account.AmountUsed)
	require.Equal(t, MembershipActive, account.Status)
	ledgerAmounts(t, db, 100, 100, 0)
}

func TestQualityLedgerWalletLotsAndDebt(t *testing.T) {
	db, o := ledgerFixture(t)
	t.Setenv("WALLET_REFUND_TRACKING_ENABLED", "true")
	require.NoError(t, db.AutoMigrate(&Task{}, &KKAIImageGeneration{}, &Midjourney{}))
	require.NoError(t, db.AutoMigrate(WalletRefundSchemaModels()...))
	require.NoError(t, db.Model(&User{}).Where("id = ?", 17).UpdateColumn("quota", 55).Error)
	require.NoError(t, InstallWalletRefundTrigger(db))
	require.NoError(t, db.Create(&WalletRefundFundingAccount{UserID: 17, Ready: true}).Error)
	for kind, n := range map[string]int64{"topup": 40, "signup": 15} {
		require.NoError(t, db.Create(&WalletRefundFundingLot{UserID: 17, SourceKind: kind, SourceKey: kind, TotalQuota: n, AvailableQuota: n}).Error)
	}
	c, _, err := StartQualityReservation(o, "wallet", 0)
	require.NoError(t, err)
	a, err := BeginQualityAttempt(o, "wallet", 0)
	require.NoError(t, err)
	a.UpdatedAtMS = 1000 - 1
	require.NoError(t, FinishQualityAttempt(a, 1000, false))
	c, err = ChangeQualityReservation(c.ChargeID, 60, "settle", true)
	require.NoError(t, err)
	ledgerAmounts(t, db, -5, 40, 60)
	ledgerItem(t, db, c)
	_, err = ledgerRefund(t, db, c)
	require.NoError(t, err)
	ledgerAmounts(t, db, 55, 100, 0)
	var lots []WalletRefundFundingLot
	require.NoError(t, db.Find(&lots).Error)
	require.Len(t, lots, 2)
	for _, lot := range lots {
		require.Equal(t, lot.TotalQuota, lot.AvailableQuota)
		require.Zero(t, lot.ConsumedQuota)
	}
	pending, err := walletRefundBillingInFlightTx(db, 17)
	require.NoError(t, err)
	require.False(t, pending)
	var parts []QualityCredit
	require.NoError(t, db.Find(&parts).Error)
	require.Len(t, parts, 3)
}

func TestQualityLedgerMembershipWalletAndKeyLifecycle(t *testing.T) {
	for _, kind := range []string{"deleted", "reset", "normal", "legacy", "before_dispatch"} {
		t.Run(kind, func(t *testing.T) {
			db, o := ledgerFixture(t)
			o.BusinessKey = "membership:" + o.RequestID
			r := MembershipBillingRecord{GroupKey: "g1", RequestID: o.RequestID, UserID: 17, Source: MembershipWalletSource, ReservedQuota: 70, TokenID: 5, TokenReserved: 70, TokenQuotaDebited: true, State: "reserved"}
			require.NoError(t, db.Create(&r).Error)
			require.NoError(t, db.Model(&User{}).Where("id=17").Update("quota", 30).Error)
			require.NoError(t, db.Model(&Token{}).Where("id=5").Updates(map[string]any{"remain_quota": 30, "used_quota": 70}).Error)
			if kind != "legacy" {
				var key Token
				require.NoError(t, db.First(&key, 5).Error)
				require.NoError(t, recordQualityKeyHold(db, o.BusinessKey, &key, 70))
			}
			if kind == "before_dispatch" {
				require.NoError(t, db.Model(&Token{}).Where("id=5").Update("remain_quota", 500).Error)
			}
			a, err := BeginQualityAttempt(o, "wallet", 0)
			require.NoError(t, err)
			a.UpdatedAtMS = 1000 - 1
			require.NoError(t, FinishQualityAttempt(a, 1000, false))
			require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
				_, err := completeMembershipBillingTx(tx, o.RequestID, 60, false)
				return err
			}))
			c, err := FindQualityAttempt(o)
			require.NoError(t, err)
			require.Equal(t, "wallet", c.Source)
			require.Equal(t, walletRefundUsageKey("membership", o.RequestID), c.WalletUsageID)
			switch kind {
			case "before_dispatch":
				ledgerAmounts(t, db, 40, 500, 70)
			case "legacy":
				ledgerAmounts(t, db, 40, 30, 70)
			default:
				ledgerAmounts(t, db, 40, 40, 60)
			}
			ledgerItem(t, db, c)
			switch kind {
			case "deleted":
				require.NoError(t, db.Delete(&Token{}, 5).Error)
			case "reset":
				require.NoError(t, db.Model(&Token{}).Where("id=5").Update("remain_quota", 500).Error)
			}
			restored, err := ledgerRefund(t, db, c)
			require.NoError(t, err)
			if kind == "normal" {
				require.EqualValues(t, 60, restored)
				ledgerAmounts(t, db, 100, 100, 0)
			} else {
				require.Zero(t, restored)
				require.NotEmpty(t, c.KeyReviewReason)
				if kind == "before_dispatch" {
					ledgerAmounts(t, db, 100, 500, 70)
				}
				var u User
				require.NoError(t, db.First(&u, 17).Error)
				require.EqualValues(t, 100, u.Quota)
			}
		})
	}
}

func TestQualityLedgerRejectsUnsafeAttribution(t *testing.T) {
	db, o := ledgerFixture(t)
	o.Model = "claude-example"
	c, _, err := StartQualityReservation(o, "wallet", 40)
	require.NoError(t, err)
	require.Nil(t, c)
	c, err = BeginQualityAttempt(o, "wallet", 0)
	require.NoError(t, err)
	require.NotNil(t, c)
	require.False(t, c.GPT)
	ledgerAmounts(t, db, 100, 100, 0)
	o.RequestID, o.BusinessKey, o.Model = "other", "relay:other", "gpt-5.5"
	c, _, err = StartQualityReservation(o, "wallet", 40)
	require.NoError(t, err)
	c, err = ChangeQualityReservation(c.ChargeID, 40, "settle", false)
	require.NoError(t, err)
	require.Equal(t, "review", c.State)
	require.ErrorIs(t, CheckQualityChargeEvidence(db, *c), ErrQualityReview)
	var gap QualityReview
	require.NoError(t, db.Where("charge_id=?", c.ChargeID).Take(&gap).Error)
	require.Equal(t, "missing_dispatch", gap.Reason)
	o.TenantID = 200
	capture, err := BeginQualityAttempt(o, "wallet", 0)
	require.NoError(t, err)
	require.Nil(t, capture)
}

func TestQualityLedgerCrossGroup(t *testing.T) {
	db, o := ledgerFixture(t)
	o.GroupKey = "uncovered"
	o.CrossGroup = true
	c, _, err := StartQualityReservation(o, "wallet", 20)
	require.NoError(t, err)
	require.Empty(t, c.GroupUID)
	for _, group := range []string{"g1", "uncovered", "g2"} {
		o.GroupKey = group
		a, err := BeginQualityAttempt(o, "wallet", 0)
		require.NoError(t, err)
		a.UpdatedAtMS = 1234 - 1
		require.NoError(t, FinishQualityAttempt(a, 1234, false))
		if group == "uncovered" {
			require.Empty(t, a.GroupUID)
		}
	}
	c, err = ChangeQualityReservation(c.ChargeID, 15, "settle", true)
	require.NoError(t, err)
	require.Equal(t, "uid2", c.GroupUID)
	require.NoError(t, CheckQualityChargeEvidence(db, *c))
	ledgerAmounts(t, db, 85, 85, 15)
}

func TestQualityLedgerRealtimeUnitAndAmbiguousAggregate(t *testing.T) {
	db, o := ledgerFixture(t)
	receipt, _, err := StartQualityReservation(o, "wallet", 10)
	require.NoError(t, err)
	s, err := BeginQualityAttempt(o, "wallet", 0)
	require.NoError(t, err)
	require.NoError(t, ChargeQualityTurn(s, "first", 7000, 12))
	require.Error(t, ChargeQualityTurn(s, "first", 7000, 12))
	require.NoError(t, ChargeQualityTurn(s, "second", 9000, 15))
	require.NoError(t, FinishQualityAttempt(s, 7000, true))
	close, err := ChangeQualityReservation(receipt.ChargeID, 20, "settle", true)
	require.NoError(t, err)
	require.Equal(t, "review", close.State)
	ledgerAmounts(t, db, 53, 53, 47)
	var first QualityCharge
	require.NoError(t, db.Take(&first, "business_key=?", "realtime:first").Error)
	require.EqualValues(t, 7000, first.SentAtMS)
	ledgerItem(t, db, &first)
	_, err = ledgerRefund(t, db, &first)
	require.NoError(t, err)
	ledgerAmounts(t, db, 65, 65, 35)
}

func TestQualityLedgerTaskCorrectionUsesRemainingOnly(t *testing.T) {
	db, o := ledgerFixture(t)
	require.NoError(t, db.AutoMigrate(&Task{}, &KKAIOutboxEvent{}))
	task := Task{ID: 221, TenantID: 0, UserId: 17, Group: "g1", Status: TaskStatusSuccess}
	require.NoError(t, db.Create(&task).Error)
	_, err := ReserveTaskBilling(t.Context(), task.ID, TaskBillingReservationRequest{Quota: 40, TokenID: 5, Source: "wallet"})
	require.NoError(t, err)
	ledgerAmounts(t, db, 60, 60, 40)
	o.BusinessKey = "task:221"
	a, err := BeginQualityAttempt(o, "wallet", 0)
	require.NoError(t, err)
	a.UpdatedAtMS = 1000 - 1
	require.NoError(t, FinishQualityAttempt(a, 1000, false))
	require.NoError(t, CompleteTaskBillingRecovery(t.Context(), task.ID))
	_, err = AdjustTaskBilling(t.Context(), 221, 25)
	require.NoError(t, err)
	ledgerAmounts(t, db, 75, 75, 25)
	c, err := FindQualityAttempt(o)
	require.NoError(t, err)
	require.EqualValues(t, 15, c.OtherRefundedQuota)
	require.NoError(t, db.Migrator().CreateTable(&KKAIJobLease{}))
	f := MembershipRecoveryLeaderFence{Name: "task", Holder: "worker", Fence: 1}
	require.NoError(t, db.Create(&KKAIJobLease{LeaseName: f.Name, Holder: f.Holder, LeaseUntil: time.Now().Unix() + 60, Fence: f.Fence}).Error)
	require.NoError(t, db.Create(&QualityEvent{GroupUID: c.GroupUID, EventID: "task-event", StartAtMS: 999, EndAtMS: 2000, PolicyVersion: 1}).Error)
	due := qualityRecoveryDue(t, c.SettledAtMS)
	require.NoError(t, RunQualitySettlement(t.Context(), f, due))
	c, err = FindQualityAttempt(o)
	require.NoError(t, err)
	require.EqualValues(t, 25, c.RefundedQuota)
	require.EqualValues(t, 25, c.KeyRestoredQuota)
	ledgerAmounts(t, db, 100, 100, 0)
	for range 2 {
		_, err = AdjustTaskBilling(t.Context(), 221, 15)
		require.NoError(t, err)
	}
	ledgerAmounts(t, db, 100, 100, 0)
	var rows []QualityBusinessRefund
	require.NoError(t, db.Order("id").Find(&rows).Error)
	require.Len(t, rows, 2)
	require.EqualValues(t, 15, rows[0].Quota)
	require.EqualValues(t, 15, rows[0].KeyQuota)
	require.EqualValues(t, 10, rows[1].CoveredQuota)
	require.Zero(t, rows[1].Quota)
	require.Zero(t, rows[1].KeyQuota)
	// Replaying the older target cannot undo the covered correction or
	// publish another refund in the task audit.
	replay, err := AdjustTaskBilling(t.Context(), 221, 25)
	require.NoError(t, err)
	require.False(t, replay.Applied)
	require.Equal(t, 15, replay.CurrentQuota)
	var events []KKAIOutboxEvent
	require.NoError(t, db.Where("topic=?", KKAIOutboxTopicTaskBillingAudit).Find(&events).Error)
	require.Len(t, events, 1)
	var audit TaskBillingAuditPayload
	require.NoError(t, common.UnmarshalJsonStr(events[0].Payload, &audit))
	require.Equal(t, LogTypeRefund, audit.LogType)
	require.Equal(t, 15, audit.Quota)
	ledgerAmounts(t, db, 100, 100, 0)
}
