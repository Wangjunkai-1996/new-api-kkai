package model

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// QualityAsyncFunding records subscription reservations and pre-dispatch
// Key holds. A reservation can precede dispatch or never be dispatched.
// All revisions are appended with the business row locked. Delta changes the
// order's reservation, Applied changes this subscription's current-period use.
type QualityAsyncFunding struct {
	TenantID        int64  `gorm:"primaryKey;autoIncrement:false"`
	BusinessKey     string `gorm:"primaryKey;size:160"`
	Revision        int64  `gorm:"primaryKey;autoIncrement:false"`
	UserID          int
	SubscriptionID  int
	Epoch           int64
	PriorEpochQuota int64
	Quota           int64
	Delta           int64
	Applied         int64
	TokenID         int
	KeyChargedQuota int64
	KeyUsedQuota    int64
	KeyDelta        int64
	KeyUnlimited    bool
	KeyBudget       int64
	KeyBudgetKnown  bool
	KeyReviewReason string `gorm:"size:32"`
	State           string `gorm:"size:16"`
	ChargeID        string `gorm:"size:64"`
	RecordedAtMS    int64  `gorm:"column:recorded_at_ms"`
}

func latestQualityAsyncFundingTx(tx *gorm.DB, tenantID int64, key string) (*QualityAsyncFunding, error) {
	f, err := qualityFundingSnapshot(tx, tenantID, key, true)
	if err != nil || f == nil {
		return nil, err
	}
	if f.Revision <= 0 || f.Quota < 0 || f.Quota > math.MaxInt32 || f.PriorEpochQuota < 0 || f.PriorEpochQuota > f.Quota ||
		f.Epoch < 0 || f.KeyChargedQuota < 0 || f.KeyChargedQuota > math.MaxInt32 || f.KeyUsedQuota != f.KeyChargedQuota {
		return nil, ErrQualityReview
	}
	return f, nil
}

func (f *QualityAsyncFunding) appendTx(tx *gorm.DB, delta, applied, keyDelta int64) error {
	if f.Revision == math.MaxInt64 {
		return ErrQualityReview
	}
	f.Revision++
	f.Delta, f.Applied, f.KeyDelta = delta, applied, keyDelta
	f.RecordedAtMS = time.Now().UnixMilli()
	v2, err := qualityV2Tx(tx)
	if err != nil {
		return err
	}
	if !v2 {
		return f.journalBridgeTx(tx)
	}
	return tx.Create(f).Error
}

// The caller owns the subscription and, if applicable, the original token.
// Freeze its budget before a retry, reset or change of routing can intervene.
func reserveQualityAsyncFundingTx(tx *gorm.DB, f QualityAsyncFunding) error {
	if !qualityFundingReady(tx) {
		return nil
	}
	if f.UserID <= 0 || f.SubscriptionID <= 0 || f.Quota <= 0 || f.Quota > math.MaxInt32 ||
		f.KeyChargedQuota != 0 && (f.TokenID <= 0 || f.KeyChargedQuota != f.Quota) {
		return ErrQualityReview
	}
	epoch, err := qualityEpochTx(tx, f.SubscriptionID, false)
	if err != nil {
		return err
	}
	f.Epoch, f.State = epoch, "reserved"
	if f.KeyChargedQuota > 0 {
		var token Token
		if err := tx.Where("id=? AND user_id=? AND tenant_id=?", f.TokenID, f.UserID, f.TenantID).Take(&token).Error; err != nil {
			return err
		}
		f.KeyUnlimited = token.UnlimitedQuota
		f.KeyBudget, f.KeyBudgetKnown = qualityTokenBudget(&token)
		if !f.KeyBudgetKnown {
			return ErrQualityReview
		}
		f.KeyUsedQuota = f.KeyChargedQuota
	}
	return f.appendTx(tx, f.Quota, f.Quota, f.KeyChargedQuota)
}

// A pre-upgrade image had one immutable reservation until settlement. The
// matching reserve outbox was written with the debit, before the first send.
// A strictly later reset proves that all of this hold is old. A task can have
// intermediate debits, so its dispatch epoch cannot establish that fact.
func qualityAsyncReservationTx(tx *gorm.DB, tenantID int64, key string, userID, subscriptionID int, quota, epoch int64) (*QualityAsyncFunding, error) {
	f, err := latestQualityAsyncFundingTx(tx, tenantID, key)
	if err != nil || f != nil || tenantID != 0 || epoch <= 0 || quota <= 0 || quota > math.MaxInt32 {
		return f, err
	}
	id, image := strings.CutPrefix(key, "image:")
	if !image {
		return nil, nil
	}
	generationID, err := strconv.ParseInt(id, 10, 64)
	if err != nil || generationID <= 0 {
		return nil, ErrQualityReview
	}
	// The enclosing image transaction holds this row. Re-read the stored
	// reservation before it gets overwritten with the final amount.
	var g KKAIImageGeneration
	err = tx.Where("id=? AND user_id=? AND subscription_id=? AND billing_source=? AND reserved_quota=? AND billing_state IN ?",
		generationID, userID, subscriptionID, TaskBillingSourceSubscription, quota,
		[]string{ImageGenerationBillingStateReserved, ImageGenerationBillingStateProcessing}).Take(&g).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var c QualityCharge
	err = lockForUpdate(tx).Where("tenant_id=0 AND business_key=?", key).Take(&c).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if c.State != "awaiting_charge" || c.UserID != userID || c.TokenID != 0 || c.AccountID != int64(subscriptionID) ||
		c.Source != TaskBillingSourceSubscription || c.Attempt != 1 || c.SentAtMS <= 0 || c.Epoch < 0 || c.Epoch >= epoch ||
		c.PriorEpochQuota != 0 || c.ReviewReason != "" {
		return nil, nil
	}
	var count int64
	eventKey := fmt.Sprintf("image-billing-cache:%d:%s:%d", generationID, ImageGenerationBillingStateReserved, quota)
	if err := tx.Model(&KKAIOutboxEvent{}).Where("event_key=? AND topic=? AND aggregate_id=?", eventKey, KKAIOutboxTopicImageBillingCacheReconcile, id).Count(&count).Error; err != nil {
		return nil, err
	}
	if count != 1 {
		return nil, nil
	}
	f = &QualityAsyncFunding{
		BusinessKey: key, UserID: userID, SubscriptionID: subscriptionID, ChargeID: c.ChargeID,
		State: "reserved", Epoch: epoch, PriorEpochQuota: quota, Quota: quota,
	}
	// Imported opening balance. There is no new subscription movement.
	return f, f.appendTx(tx, 0, 0, 0)
}

// A retry may be the first operation after a scheduled reset. Advance the
// period under the original subscription lock before checking capacity.
func advanceAsyncSubscriptionTx(tx *gorm.DB, sub *UserSubscription) error {
	now := common.GetTimestamp()
	if sub.NextResetTime <= 0 || sub.NextResetTime > now || sub.Status != "active" || sub.EndTime <= now {
		return nil
	}
	plan, err := getSubscriptionPlanByIdTx(tx, sub.PlanId)
	if err != nil {
		return err
	}
	return maybeResetUserSubscriptionWithPlanTx(tx, sub, plan, now)
}

// The caller owns the business row and subscription. Only this reservation's
// current-period portion can be released. Older holds have already expired.
func qualityAsyncSubscriptionDeltaTx(tx *gorm.DB, sub *UserSubscription, tenantID int64, key string, userID int, previous, delta int64) (int64, error) {
	if !qualityFundingReady(tx) {
		return delta, nil
	}
	if err := advanceAsyncSubscriptionTx(tx, sub); err != nil {
		return 0, err
	}
	epoch, err := qualityEpochTx(tx, sub.Id, false)
	if err != nil {
		return 0, err
	}
	f, err := qualityAsyncReservationTx(tx, tenantID, key, userID, sub.Id, previous, epoch)
	if err != nil {
		return 0, err
	}
	if f == nil && qualityBridgeActive() && epoch == 0 && sub.UserId == userID && previous >= 0 && sub.AmountUsed >= previous {
		// Only an unchanged original period can use the v1 path. Never
		// release another request's usage after a subscription reset.
		return delta, nil
	}
	if f == nil || f.State != "reserved" || f.UserID != userID || sub.UserId != userID || f.SubscriptionID != sub.Id ||
		f.Quota != previous || delta < -previous || delta > math.MaxInt32-previous || epoch < f.Epoch {
		return 0, ErrQualityReview
	}
	if epoch != f.Epoch {
		f.Epoch, f.PriorEpochQuota = epoch, previous
	}
	applied := max(delta, f.PriorEpochQuota-previous)
	if sub.AmountUsed < previous-f.PriorEpochQuota || applied > math.MaxInt64-sub.AmountUsed {
		return 0, ErrQualityReview
	}
	f.PriorEpochQuota += delta - applied
	f.Quota += delta
	return applied, f.appendTx(tx, delta, applied, 0)
}

// Hard deletion has already removed every unit of the outstanding hold.
// Permit a decrease only against the exact reservation, without recreating
// the subscription or paying a wallet credit. The Key is handled separately.
func decreaseDeletedAsyncHoldTx(tx *gorm.DB, tenantID int64, key string, userID, subscriptionID, tokenID int, previous, delta int64) error {
	if previous <= 0 || delta >= 0 || delta < -previous {
		return ErrQualityReview
	}
	f, err := latestQualityAsyncFundingTx(tx, tenantID, key)
	if err != nil {
		return err
	}
	if f == nil || f.State != "reserved" || f.UserID != userID || f.SubscriptionID != subscriptionID || f.TokenID != tokenID || f.Quota != previous {
		return ErrQualityReview
	}
	epoch, err := qualityEpochTx(tx, subscriptionID, false)
	if err != nil {
		return err
	}
	if epoch < f.Epoch {
		return ErrQualityReview
	}
	f.Epoch, f.Quota, f.PriorEpochQuota = epoch, previous+delta, previous+delta
	return f.appendTx(tx, delta, 0, 0)
}

// Key changes have their own receipts. A deleted or reset key must not
// manufacture a restoration, nor prevent the subscription release.
func qualityAsyncTaskKeyTx(tx *gorm.DB, task *Task, token *Token, delta int64) (bool, error) {
	f, err := latestQualityAsyncFundingTx(tx, task.TenantID, fmt.Sprintf("task:%d", task.ID))
	if err != nil {
		return false, err
	}
	if f == nil && qualityBridgeActive() && task.PrivateData.TokenQuota > 0 {
		return true, nil
	}
	wallet := task.PrivateData.BillingSource == TaskBillingSourceWallet
	state := "reserved"
	if wallet {
		state = "key_hold"
		if f == nil {
			// A free estimate can acquire its first real authorization on
			// retry or final pricing. Never replace an earlier budget.
			key := fmt.Sprintf("task:%d", task.ID)
			if task.PrivateData.TokenQuota == 0 && delta > 0 && token != nil {
				return true, recordQualityKeyHold(tx, key, token, delta)
			}
			// An old task has no trustworthy budget. Record the rejected
			// restoration without withholding the wallet refund.
			f = &QualityAsyncFunding{BusinessKey: key, UserID: task.UserId, TokenID: task.PrivateData.TokenId, State: state,
				Quota: int64(task.PrivateData.TokenQuota), KeyReviewReason: "missing_key_budget"}
		}
		if delta < -f.Quota || delta > math.MaxInt32-f.Quota {
			return false, ErrQualityReview
		}
		f.Quota += delta
	}
	if f == nil || f.State != state || f.UserID != task.UserId || f.SubscriptionID != task.PrivateData.SubscriptionId ||
		f.TokenID != task.PrivateData.TokenId || f.KeyChargedQuota != int64(task.PrivateData.TokenQuota) && f.KeyReviewReason == "" {
		return false, ErrQualityReview
	}
	if token == nil {
		f.KeyReviewReason = "deleted"
	} else if f.KeyReviewReason == "" {
		budget, valid := qualityTokenBudget(token)
		if !valid || token.UnlimitedQuota != f.KeyUnlimited || !token.UnlimitedQuota && budget != f.KeyBudget ||
			delta < 0 && (int64(token.UsedQuota) < f.KeyUsedQuota || int64(token.RemainQuota) > math.MaxInt64+delta) {
			f.KeyReviewReason = "limit_changed"
		}
	}
	var requested int64
	if wallet {
		requested = delta
	}
	if f.KeyReviewReason != "" && (token == nil || delta < 0) {
		return false, f.appendTx(tx, requested, 0, 0)
	}
	if delta < -f.KeyChargedQuota || delta > math.MaxInt32-f.KeyChargedQuota {
		return false, ErrQualityReview
	}
	f.KeyChargedQuota += delta
	f.KeyUsedQuota += delta
	return true, f.appendTx(tx, requested, 0, delta)
}

// Even a zero-difference settlement needs the final allocation. Lock the
// original subscription before the period, then the receipt, before taking
// any guarantee charge lock. Missing historical evidence cannot authorize a
// current-period credit.
func qualityAsyncSettlementTx(tx *gorm.DB, tenantID int64, key string, userID, subscriptionID int, quota int64) (*QualityAsyncFunding, error) {
	var sub UserSubscription
	err := lockForUpdate(tx).Where("id=?", subscriptionID).Take(&sub).Error
	missing := errors.Is(err, gorm.ErrRecordNotFound)
	if err != nil && !missing {
		return nil, err
	}
	if !missing {
		if sub.UserId != userID {
			return nil, ErrQualityReview
		}
		if err := advanceAsyncSubscriptionTx(tx, &sub); err != nil {
			return nil, err
		}
	}
	epoch, err := qualityEpochTx(tx, subscriptionID, false)
	if err != nil {
		return nil, err
	}
	f, err := qualityAsyncReservationTx(tx, tenantID, key, userID, subscriptionID, quota, epoch)
	if err != nil {
		return nil, err
	}
	if f == nil {
		if missing {
			return nil, ErrQualityReview
		}
		return nil, nil
	}
	if f.UserID != userID || f.SubscriptionID != subscriptionID || f.Quota != quota || epoch < f.Epoch {
		return nil, ErrQualityReview
	}
	if f.State == "reserved" && (epoch != f.Epoch || missing) {
		f.Epoch, f.PriorEpochQuota = epoch, quota
	}
	return f, nil
}

func (f *QualityAsyncFunding) closeTx(tx *gorm.DB, chargeID string, release bool) error {
	state := "settled"
	if release || f.Quota == 0 {
		state = "released"
	}
	if f.State == state && f.ChargeID == chargeID {
		return nil
	}
	if f.State != "reserved" || release && f.Quota != 0 || f.ChargeID != "" && f.ChargeID != chargeID {
		return ErrQualityReview
	}
	f.State, f.ChargeID = state, chargeID
	return f.appendTx(tx, 0, 0, 0)
}
