package model

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// QualityOrigin deliberately cannot contain a secret, prompt or response.
type QualityOrigin struct {
	TenantID, UserID, TokenID, RetryIndex   int
	RequestID, BusinessKey, GroupKey, Model string
	CrossGroup, Realtime                    bool
}

func (o QualityOrigin) charge(tx *gorm.DB) (*QualityCharge, error) {
	if o.TenantID != 0 || o.UserID <= 0 || o.RequestID == "" || o.BusinessKey == "" {
		return nil, nil
	}
	uid, gpt, err := QualityAttributionTx(tx, o.TenantID, o.GroupKey, o.Model)
	// A classification failure belongs to this debit, never to an entire
	// group interval. Keep the atomic funding path and freeze the billed name.
	reason := ""
	if errors.Is(err, ErrQualityCoverage) {
		if uid == "" {
			return nil, nil
		}
		reason = "model_unresolved"
		err = nil
	}
	if err != nil {
		return nil, err
	}
	// Auto routing can move onto a protected group after pre-consumption.
	if uid == "" && o.CrossGroup {
		gpt, err = QualityModelClass(o.Model)
		if errors.Is(err, ErrQualityCoverage) {
			reason = "model_unresolved"
			err = nil
		}
	}
	if uid == "" && (!o.CrossGroup || !gpt && reason == "") {
		return nil, err
	}
	return &QualityCharge{ReviewReason: reason, TenantID: o.TenantID, UserID: o.UserID, TokenID: o.TokenID, RequestID: o.RequestID, BusinessKey: o.BusinessKey, GroupUID: uid, GroupKey: o.GroupKey, Model: o.Model, GPT: gpt, ChargeID: common.GetUUID(), State: "awaiting_charge", UpdatedAtMS: time.Now().UnixMilli()}, nil
}

// TracksQualityBilling keeps unresolved models on the same debit and
// per-turn deduplication path until the billed name can be classified.
func (c *QualityCharge) TracksQualityBilling() bool {
	return c != nil && (c.GPT || c.ReviewReason == "model_unresolved" || c.ReviewReason == "model_unresolved_dispatch" || c.ReviewReason == "missing_response_id")
}

// StartQualityReservation moves ordinary GPT billing to a transactional
// path before the first reservation. A nil receipt leaves the old path intact.
func StartQualityReservation(o QualityOrigin, source string, amount int64) (*QualityCharge, *SubscriptionPreConsumeResult, error) {
	if !QualityReady() || common.BatchUpdateEnabled {
		return nil, nil, nil
	}
	// Subscription ownership can outlive a policy change during dialing.
	// Keep the original reset epoch even for a fixed, as-yet unconfigured
	// group. Only a later physical dispatch can establish eligibility.
	if source == "subscription" && o.BusinessKey == "relay:"+o.RequestID {
		o.CrossGroup = true
	}
	c, err := o.charge(DB)
	if err != nil || !c.TracksQualityBilling() {
		return nil, nil, err
	}
	if amount < 0 || amount > math.MaxInt32 {
		return nil, nil, ErrQualityReview
	}
	c.Source = source
	var res SubscriptionPreConsumeResult
	var now int64
	if source == "subscription" {
		now = GetDBTimestamp()
	}
	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(c).Error; err != nil {
			return err
		}
		if source == "subscription" {
			if amount == 0 {
				return ErrQualityReview
			}
			if err := preConsumeUserSubscriptionTx(tx, o.RequestID, o.UserID, amount, now, &res, true); err != nil {
				return err
			}
			c.AccountID = int64(res.UserSubscriptionId)
			c.Epoch, err = qualityEpochTx(tx, res.UserSubscriptionId, false)
			if err != nil {
				return err
			}
		} else if source == "wallet" {
			if err := qualityDebitWalletTx(tx, c, amount, "reserve", false); err != nil {
				return err
			}
		} else {
			return ErrQualityReview
		}
		if err := qualityDebitTokenTx(tx, c, amount, true); err != nil {
			return err
		}
		c.ReservedQuota = amount
		if source == "subscription" {
			// An active v1 subscription can have been reset by a node
			// that did not maintain epochs. Record the v2 hold at origin.
			hold := QualityAsyncFunding{BusinessKey: c.BusinessKey, ChargeID: c.ChargeID, UserID: c.UserID, TokenID: c.TokenID, SubscriptionID: res.UserSubscriptionId, State: "relay_hold", Epoch: c.Epoch, Quota: amount}
			if err := hold.appendTx(tx, amount, amount, 0); err != nil {
				return err
			}
		}
		return tx.Save(c).Error
	})
	if err != nil {
		return nil, nil, err
	}
	refreshQualityDebitCache(c)
	return c, &res, nil
}

func qualityDebitWalletTx(tx *gorm.DB, c *QualityCharge, target int64, action string, debt bool) error {
	var user User
	if err := lockForUpdate(tx).Select("id", "tenant_id", "quota").Where("id = ? AND tenant_id = ?", c.UserID, c.TenantID).Take(&user).Error; err != nil {
		return err
	}
	if WalletRefundTrackingEnabled() {
		// A legacy no-preconsume request can acquire its zero authorization
		// here, inside the transaction that charges its actual cost.
		if c.WalletUsageID == "" && c.ReservedQuota == 0 && action == "settle" {
			if _, err := setWalletRefundUsageTx(tx, c.UserID, c.RequestID, 0, "reserve", walletRefundUsageOptions{synchronousRelay: true}); err != nil {
				return err
			}
		}
		applied, err := setWalletRefundUsageTx(tx, c.UserID, c.RequestID, target, action, walletRefundUsageOptions{synchronousRelay: true, allowDebt: debt})
		if err != nil {
			return err
		}
		if applied {
			c.WalletUsageID = c.RequestID
			c.Tracked, err = walletRefundAccountTracked(tx, c.UserID)
			return err
		}
	}
	if c.WalletUsageID != "" {
		return ErrQualityReview
	}
	delta := target - c.ReservedQuota
	if delta > 0 {
		if !debt && delta > user.Quota {
			return ErrTaskBillingInsufficientWallet
		}
		if user.Quota < math.MinInt64+delta {
			return ErrQualityReview
		}
		return qualityChanged(tx.Model(&user).Where("quota = ?", user.Quota).UpdateColumn("quota", user.Quota-delta))
	}
	if delta < 0 {
		return increaseUserQuotaWithDB(tx, user.Id, -delta)
	}
	return nil
}

func qualityDebitTokenTx(tx *gorm.DB, c *QualityCharge, delta int64, reserve bool) error {
	if c.TokenID == 0 {
		return nil
	}
	var token Token
	err := lockForUpdate(tx).Where("id = ? AND user_id = ? AND tenant_id = ?", c.TokenID, c.UserID, c.TenantID).Take(&token).Error
	if !reserve && errors.Is(err, gorm.ErrRecordNotFound) {
		c.KeyReviewReason = "deleted"
		return nil
	}
	if err != nil {
		return err
	}
	if reserve && !token.UnlimitedQuota && delta > 0 && int64(token.RemainQuota) < delta {
		return ErrTaskBillingInsufficientToken
	}
	c.recordToken(&token)
	// A key reset must neither enlarge its new allowance nor roll back
	// the independent wallet/subscription credit.
	if delta < 0 && (c.KeyReviewReason != "" || int64(token.UsedQuota) < max(c.KeyUsedQuota, -delta) || int64(token.RemainQuota) > math.MaxInt+delta) {
		c.KeyReviewReason = "limit_changed"
		return nil
	}
	if delta == 0 {
		return nil
	}
	// The per-request cap does not bound lifetime BIGINT counters. Unlimited
	// keys also accumulate a negative remaining balance. Check before adding.
	remain, used := int64(token.RemainQuota), int64(token.UsedQuota)
	if delta > 0 && (used > math.MaxInt-delta || remain < math.MinInt+delta) {
		return ErrQualityReview
	}
	if used < 0 || used+delta < 0 {
		return ErrQualityReview
	}
	token.RemainQuota = int(remain - delta)
	token.UsedQuota = int(used + delta)
	token.AccessedTime = common.GetTimestamp()
	c.KeyChargedQuota += delta
	c.KeyUsedQuota += delta
	return tx.Save(&token).Error
}

func qualityTokenBudget(token *Token) (int64, bool) {
	used, remain := int64(token.UsedQuota), int64(token.RemainQuota)
	if used < 0 || remain > math.MaxInt64-used {
		return 0, false
	}
	return used + remain, true
}

func (c *QualityCharge) recordToken(token *Token) {
	budget, ok := qualityTokenBudget(token)
	if !ok {
		c.KeyReviewReason = "limit_changed"
		return
	}
	if c.KeyBudgetKnown && (c.KeyUnlimited != token.UnlimitedQuota || !token.UnlimitedQuota && c.KeyBudget != budget) {
		c.KeyReviewReason = "limit_changed"
		return
	}
	c.KeyBudgetKnown = true
	c.KeyBudget = budget
	c.KeyUnlimited = token.UnlimitedQuota
}

func adjustQualitySubscriptionTx(tx *gorm.DB, c *QualityCharge, delta int64, decision string) (int64, error) {
	var sub UserSubscription
	err := lockForUpdate(tx).Where("id = ?", c.AccountID).Take(&sub).Error
	missing := errors.Is(err, gorm.ErrRecordNotFound)
	if err != nil && !missing {
		return 0, err
	}
	if missing {
		// A deleted subscription cannot fund new usage. Its remaining
		// reservation can be closed against the original receipt only.
		if delta > 0 || decision == "reserve" || c.ReservedQuota <= 0 || c.BusinessKey != "relay:"+c.RequestID {
			return 0, ErrQualityReview
		}
		var receipt SubscriptionPreConsumeRecord
		err := lockForUpdate(tx).Where("request_id=? AND user_id=? AND user_subscription_id=? AND status='consumed'", c.RequestID, c.UserID, c.AccountID).Take(&receipt).Error
		if err != nil {
			return 0, qualityEvidenceError(err)
		}
		if receipt.PreConsumed <= 0 || receipt.PreConsumed > c.ReservedQuota {
			return 0, ErrQualityReview
		}
	} else if sub.UserId != c.UserID {
		return 0, ErrQualityReview
	}
	epoch, err := qualityEpochTx(tx, int(c.AccountID), false)
	if err != nil {
		return 0, err
	}
	if epoch < c.Epoch || c.PriorEpochQuota < 0 || c.PriorEpochQuota > c.ReservedQuota {
		return 0, ErrQualityReview
	}
	if missing || epoch != c.Epoch {
		c.PriorEpochQuota = c.ReservedQuota
		c.Epoch = epoch
	}
	applied := delta
	if delta > 0 {
		limit := int64(math.MaxInt64)
		if sub.AmountTotal > 0 {
			limit = sub.AmountTotal
		}
		applied = min(delta, max(limit-max(sub.AmountUsed, 0), 0))
		if decision == "reserve" && applied < delta {
			return 0, ErrTaskBillingInsufficientSubscription
		}
	}
	// A reset clears old reservations from AmountUsed. Never release those
	// against unrelated usage in the new period.
	currentDelta := applied
	if delta < 0 {
		currentDelta = max(delta, c.PriorEpochQuota-c.ReservedQuota)
		c.PriorEpochQuota += delta - currentDelta
	}
	if sub.AmountUsed < 0 || sub.AmountUsed+currentDelta < 0 {
		return 0, ErrQualityReview
	}
	if currentDelta != 0 {
		sub.AmountUsed += currentDelta
		if err := tx.Save(&sub).Error; err != nil {
			return 0, err
		}
	}
	if decision != "reserve" {
		status := "settled"
		if decision == "release" {
			status = "refunded"
		}
		if err := qualityChanged(tx.Model(&SubscriptionPreConsumeRecord{}).Where("request_id = ? AND user_id = ? AND user_subscription_id = ? AND status = ?", c.RequestID, c.UserID, c.AccountID, "consumed").Update("status", status)); err != nil {
			return 0, err
		}
	}
	return applied, nil
}

// Targets are cumulative so a retry after a lost commit cannot debit twice.
func ChangeQualityReservation(chargeID string, target int64, decision string, allowDebt bool) (*QualityCharge, error) {
	return changeQualityReservation(chargeID, target, decision, allowDebt, nil)
}

// Persist the discrepancy outside the failed funding transaction. A lost
// commit response or concurrent retry may already have settled the debit.
// Recheck the locked original and never infer an amount from a usage log.
func reviewFailedQualityDebit(chargeID string, o QualityOrigin) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var c QualityCharge
		err := lockForUpdate(tx).Where("tenant_id=0 AND charge_id=? AND user_id=? AND request_id=? AND business_key=? AND state=? AND sent_at_ms>0",
			chargeID, o.UserID, o.RequestID, o.BusinessKey, "awaiting_charge").Take(&c).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		return upsertQualityReview(tx, QualityReview{
			ID: common.GetUUID(), TenantID: c.TenantID, GroupUID: c.GroupUID, ChargeID: c.ChargeID,
			Reason: "debit_settlement_failed", StartAtMS: c.SentAtMS, State: "open", Version: 1,
		})
	})
}

// SettleQualityReservation verifies the final billing route independently of
// transport hooks. If an SDK bypassed them after a retry, the debit stands,
// but its stale first-attempt timestamp cannot determine eligibility.
func SettleQualityReservation(chargeID string, target int64, o QualityOrigin) (*QualityCharge, error) {
	c, err := changeQualityReservation(chargeID, target, "settle", true, &o)
	if err != nil && target > 0 && chargeID != "" && o.TenantID == 0 && o.UserID > 0 && o.RequestID != "" && o.BusinessKey != "" && QualityReady() {
		if reviewErr := reviewFailedQualityDebit(chargeID, o); reviewErr != nil {
			common.SysError("quality debit review could not be recorded")
		}
	}
	return c, err
}

func changeQualityReservation(chargeID string, target int64, decision string, allowDebt bool, origin *QualityOrigin) (*QualityCharge, error) {
	if chargeID == "" || target < 0 || target > math.MaxInt32 || decision == "release" && target != 0 || decision != "release" && decision != "settle" && decision != "reserve" {
		return nil, ErrQualityReview
	}
	var c QualityCharge
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := lockForUpdate(tx).Where("charge_id = ?", chargeID).Take(&c).Error; err != nil {
			return err
		}
		if origin != nil {
			if origin.UserID != c.UserID || origin.TenantID != c.TenantID || origin.RequestID != c.RequestID || origin.BusinessKey != c.BusinessKey {
				return ErrQualityReview
			}
			if origin.Realtime {
				// The websocket's final cost includes all previously posted
				// turns. The parent lock serializes the sum with new debits.
				var posted int64
				if err := tx.Model(&QualityCharge{}).
					Where("tenant_id=? AND user_id=? AND request_id=? AND business_key LIKE ?", c.TenantID, c.UserID, c.RequestID, "realtime:%").
					Select("COALESCE(SUM(charged_quota), 0)").Scan(&posted).Error; err != nil {
					return err
				}
				if posted < 0 || posted > target {
					return ErrQualityReview
				}
				target -= posted
			}
		}
		if c.State != "awaiting_charge" {
			if decision == "release" && c.State == "released" || decision == "settle" && c.SettledAtMS > 0 && c.AssessedQuota == target && (c.State != "released" || target == 0) {
				return nil
			}
			return ErrQualityReview
		}
		if decision == "reserve" && target <= c.ReservedQuota {
			return nil
		}
		if origin != nil {
			if c.GroupKey != origin.GroupKey || c.Model != origin.Model || c.RetryIndex != origin.RetryIndex {
				uid, gpt, err := QualityAttributionTx(tx, c.TenantID, origin.GroupKey, origin.Model)
				if err != nil && !errors.Is(err, ErrQualityCoverage) {
					return err
				}
				c.GroupUID, c.GroupKey, c.GPT, c.Model = uid, origin.GroupKey, gpt, origin.Model
				c.RetryIndex = origin.RetryIndex
				c.SentAtMS, c.ReviewReason = 0, "missing_final_dispatch"
				if errors.Is(err, ErrQualityCoverage) && uid != "" {
					c.ReviewReason = "model_unresolved"
				}
			}
		}
		delta := target - c.ReservedQuota
		paid := delta
		if c.Source == "subscription" {
			var err error
			paid, err = adjustQualitySubscriptionTx(tx, &c, delta, decision)
			if err != nil {
				return err
			}
		} else if c.Source == "wallet" {
			if err := qualityDebitWalletTx(tx, &c, target, decision, allowDebt); err != nil {
				return err
			}
		} else {
			return ErrQualityReview
		}
		if err := qualityDebitTokenTx(tx, &c, delta, decision == "reserve"); err != nil {
			return err
		}
		if decision == "reserve" {
			c.ReservedQuota = target
			c.NextCheckMS = 0
			c.UpdatedAtMS = time.Now().UnixMilli()
			return tx.Save(&c).Error
		}
		c.AssessedQuota = target
		if err := closeQualityChargeTx(tx, &c, c.ReservedQuota+paid, decision == "release"); err != nil {
			return err
		}
		if c.ChargedQuota > 0 {
			return tx.Create(qualityReceipt(&c)).Error
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	refreshQualityDebitCache(&c)
	return &c, nil
}

func closeQualityChargeTx(tx *gorm.DB, c *QualityCharge, actual int64, release bool) error {
	if actual < 0 || c.State != "awaiting_charge" || release && actual != 0 {
		return ErrQualityReview
	}
	c.SettledAtMS = time.Now().UnixMilli()
	c.UpdatedAtMS = c.SettledAtMS
	c.NextCheckMS = 0
	c.ChargedQuota = actual
	c.State = "settled"
	if release || actual == 0 {
		c.State = "released"
	} else if c.GroupUID != "" && (c.SentAtMS <= 0 || c.ReviewReason != "") {
		c.State = "review"
		if c.ReviewReason == "model_unresolved_dispatch" {
			c.ReviewReason = "model_unresolved"
		}
		if c.ReviewReason == "" {
			c.ReviewReason = "missing_dispatch"
		}
		if err := upsertQualityReview(tx, QualityReview{ID: common.GetUUID(), TenantID: c.TenantID, GroupUID: c.GroupUID, ChargeID: c.ChargeID, Reason: c.ReviewReason, StartAtMS: c.SentAtMS, State: "open", Version: 1}); err != nil {
			return err
		}
	}
	return qualityChanged(tx.Model(c).Where("state = ?", "awaiting_charge").Select("*").Updates(c))
}

func refreshQualityDebitCache(c *QualityCharge) {
	if err := RefreshQualityRefundCache(c); err != nil {
		common.SysError(fmt.Sprintf("quality debit cache refresh failed, charge=%s", c.ChargeID))
	}
}

// ChargeQualityTurn owns exactly one response.done debit. The socket's
// separate closing adjustment retains its own original reservation.
func ChargeQualityTurn(session *QualityCharge, unitID string, sentAtMS, quota int64) error {
	if session == nil || unitID == "" || quota < 0 || quota > math.MaxInt32 {
		return ErrQualityReview
	}
	if quota == 0 {
		return nil
	}
	key := "realtime:" + unitID
	c := QualityCharge{TenantID: session.TenantID, UserID: session.UserID, TokenID: session.TokenID, RequestID: session.RequestID, BusinessKey: key, GroupUID: session.GroupUID, GroupKey: session.GroupKey, Model: session.Model, GPT: session.GPT, ChargeID: common.GetUUID(), State: "awaiting_charge", Attempt: session.Attempt, RetryIndex: session.RetryIndex, SentAtMS: sentAtMS, Source: session.Source, AccountID: session.AccountID, AssessedQuota: quota}
	c.ReviewReason = session.ReviewReason
	err := DB.Transaction(func(tx *gorm.DB) error {
		var parent QualityCharge
		if err := lockForUpdate(tx).Where("charge_id = ?", session.ChargeID).Take(&parent).Error; err != nil {
			return err
		}
		if parent.State != "awaiting_charge" || parent.Attempt != session.Attempt || parent.TenantID != c.TenantID || parent.RequestID != c.RequestID || parent.UserID != c.UserID || parent.TokenID != c.TokenID || parent.Source != c.Source || parent.AccountID != c.AccountID || parent.GroupUID != c.GroupUID {
			return ErrQualityReview
		}
		if err := tx.Create(&c).Error; err != nil {
			return err
		}
		switch c.Source {
		case "subscription":
			if _, err := adjustQualitySubscriptionTx(tx, &c, quota, "reserve"); err != nil {
				return err
			}
		case "wallet":
			// The wallet usage key is per turn, the externally searchable
			// request ID remains that of the connection.
			c.RequestID = key
			if err := qualityDebitWalletTx(tx, &c, 0, "reserve", false); err != nil {
				return err
			}
			if err := qualityDebitWalletTx(tx, &c, quota, "settle", false); err != nil {
				return err
			}
			c.RequestID = session.RequestID
		default:
			return ErrQualityReview
		}
		if err := qualityDebitTokenTx(tx, &c, quota, true); err != nil {
			return err
		}
		if err := closeQualityChargeTx(tx, &c, quota, false); err != nil {
			return err
		}
		return tx.Create(qualityReceipt(&c)).Error
	})
	if err == nil {
		refreshQualityDebitCache(&c)
	}
	return err
}
