package model

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// QualityCharge belongs to the payer. BusinessKey remains stable across
// redispatch and across recovery workers, unlike a transport attempt.
type QualityCharge struct {
	ChargeID           string `json:"charge_id" gorm:"type:varchar(64);primaryKey"`
	TenantID           int    `json:"tenant_id" gorm:"uniqueIndex:uq_quality_origin;index:idx_quality_scan;index:idx_quality_payer;index:idx_quality_due"`
	UserID             int    `json:"user_id" gorm:"index:idx_quality_payer"`
	BusinessKey        string `json:"-" gorm:"type:varchar(160);uniqueIndex:uq_quality_origin"`
	RequestID          string `json:"request_id" gorm:"type:varchar(128);index:idx_quality_payer"`
	GroupUID           string `json:"group_uid" gorm:"column:group_uid;type:varchar(64);index:idx_quality_scan"`
	GroupKey           string `json:"group_key" gorm:"type:varchar(180)"`
	Model              string `json:"model" gorm:"type:varchar(255)"`
	GPT                bool   `json:"gpt" gorm:"column:gpt"`
	SentAtMS           int64  `json:"sent_at_ms" gorm:"column:sent_at_ms;index:idx_quality_scan"`
	Attempt            int    `json:"-"`
	RetryIndex         int    `json:"-"`
	State              string `json:"state" gorm:"type:varchar(32);index:idx_quality_updated"`
	Source             string `json:"source" gorm:"type:varchar(24)"`
	AccountID          int64  `json:"-"`
	Epoch              int64  `json:"-"`
	PriorEpochQuota    int64  `json:"-"`
	WalletUsageID      string `json:"-" gorm:"type:varchar(128);index"`
	Tracked            bool   `json:"-"`
	ReservedQuota      int64  `json:"-"`
	AssessedQuota      int64  `json:"-"`
	ChargedQuota       int64  `json:"charged_quota"`
	OtherRefundedQuota int64  `json:"other_refunded_quota"`
	RefundedQuota      int64  `json:"refunded_quota"`
	TokenID            int    `json:"-"`
	KeyUnlimited       bool   `json:"-"`
	KeyBudget          int64  `json:"-"`
	KeyBudgetKnown     bool   `json:"-"`
	KeyChargedQuota    int64  `json:"-"`
	KeyUsedQuota       int64  `json:"-"`
	KeyRestoredQuota   int64  `json:"key_restored_quota"`
	KeyReviewReason    string `json:"-" gorm:"type:varchar(64)"`
	ReviewReason       string `json:"-" gorm:"type:varchar(64)"`
	SettledAtMS        int64  `json:"settled_at_ms" gorm:"column:settled_at_ms"`
	NextCheckMS        int64  `json:"-" gorm:"column:next_check_ms;not null;index:idx_quality_due"`
	UpdatedAtMS        int64  `json:"-" gorm:"column:updated_at_ms;index:idx_quality_updated"`
}

type QualityCredit struct {
	CreditID      string `json:"credit_id" gorm:"type:varchar(64);primaryKey"`
	ItemID        string `json:"item_id" gorm:"type:varchar(64);index"`
	ChargeID      string `json:"charge_id" gorm:"type:varchar(64);uniqueIndex:uq_quality_credit"`
	BatchID       string `json:"batch_id" gorm:"type:varchar(64);index"`
	TenantID      int    `json:"tenant_id" gorm:"index:idx_quality_credit_user"`
	UserID        int    `json:"user_id" gorm:"index:idx_quality_credit_user"`
	Destination   string `json:"destination" gorm:"type:varchar(32)"`
	AllocationKey string `json:"-" gorm:"type:varchar(64);uniqueIndex:uq_quality_credit"`
	Quota         int64  `json:"quota"`
	CreditedAtMS  int64  `json:"credited_at_ms" gorm:"column:credited_at_ms"`
}

// Keep this extension separate so disabled installations and previous
// binaries can still read UserSubscription without a new column.
type QualitySubscriptionEpoch struct {
	SubscriptionID int `gorm:"primaryKey;autoIncrement:false"`
	Epoch          int64
}

func (QualitySubscriptionEpoch) TableName() string { return "quality_subscription_epochs" }

func QualityLedgerModels() []any { return append(qualityV1LedgerModels(), qualityV2LedgerModels()...) }
func qualityV2LedgerModels() []any {
	return []any{&QualityAsyncFunding{}, &QualityBusinessRefund{}, &QualityDispatchProof{}}
}
func qualityV1LedgerModels() []any {
	return []any{&QualityCharge{}, &QualityCredit{}, &QualitySubscriptionEpoch{}, &QualityBillingReceipt{}}
}

var ErrQualityReview = errors.New("quality refund requires reconciliation")

func qualityChanged(res *gorm.DB) error {
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return ErrQualityReview
	}
	return nil
}

func qualityEpochTx(tx *gorm.DB, id int, reset bool) (int64, error) {
	var e QualitySubscriptionEpoch
	err := lockForUpdate(tx).Where("subscription_id = ?", id).Take(&e).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		if !reset {
			return 0, nil
		}
		e = QualitySubscriptionEpoch{SubscriptionID: id, Epoch: 1}
		return 1, tx.Create(&e).Error
	}
	if err != nil || !reset {
		return e.Epoch, err
	}
	if e.Epoch == math.MaxInt64 {
		return 0, ErrQualityReview
	}
	return e.Epoch + 1, qualityChanged(tx.Model(&e).Where("epoch = ?", e.Epoch).UpdateColumn("epoch", e.Epoch+1))
}

type qualityAllocation struct {
	key, destination string
	quota            int64
}

// A task correction or membership settlement already owns its business
// row before touching the debit. Acquire the same root before the charge.
// Ordinary relay and realtime use the charge itself as their root.
func lockQualityOriginTx(tx *gorm.DB, route *QualityCharge) error {
	kind, key, ok := strings.Cut(route.BusinessKey, ":")
	if !ok || (kind != "task" && kind != "image" && kind != "membership") {
		return nil
	}
	if kind != "membership" {
		id, err := strconv.ParseInt(key, 10, 64)
		if err != nil || id <= 0 {
			return ErrQualityReview
		}
		var row any = &Task{}
		if kind == "image" {
			row = &KKAIImageGeneration{}
		}
		if err := lockForUpdate(tx).Select("id").Where("id=? AND user_id=?", id, route.UserID).Take(row).Error; err != nil {
			return qualityEvidenceError(err)
		}
	}
	var user User
	if err := lockForUpdate(tx).Select("id").Where("id=? AND tenant_id=?", route.UserID, route.TenantID).Take(&user).Error; err != nil {
		return qualityEvidenceError(err)
	}
	return nil
}

func (item *QualityRefundItem) hasPosting() bool {
	return item.State == "credited" || item.BatchID != "" || item.KeyRestoredQuota != 0
}

// The charge lock serializes business corrections and guarantee credits.
// Allocation uniqueness alone cannot stop a second posting if its route
// changed (for example, membership expired after the first posting).
func checkQualityCreditHistory(tx *gorm.DB, c *QualityCharge, item *QualityRefundItem) error {
	if item == nil {
		item = &QualityRefundItem{}
		err := tx.Where("tenant_id=? AND charge_id=?", c.TenantID, c.ChargeID).Take(item).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
	}
	if item.ItemID != "" && (item.UserID != c.UserID || item.TenantID != c.TenantID || item.ChargeID != c.ChargeID) {
		return ErrQualityReview
	}
	if c.RefundedQuota == 0 {
		if item.hasPosting() || c.KeyRestoredQuota != 0 {
			return ErrQualityReview
		}
	} else if c.RefundedQuota < 0 || c.OtherRefundedQuota < 0 || c.OtherRefundedQuota > c.ChargedQuota ||
		c.RefundedQuota != c.ChargedQuota-c.OtherRefundedQuota || item.State != "credited" ||
		item.BatchID == "" || item.PendingQuota != 0 || item.KeyRestoredQuota != c.KeyRestoredQuota {
		return ErrQualityReview
	}
	var credits []QualityCredit
	if err := tx.Where("charge_id=?", c.ChargeID).Find(&credits).Error; err != nil {
		return err
	}
	left := c.RefundedQuota
	for _, credit := range credits {
		if credit.TenantID != c.TenantID || credit.UserID != c.UserID || credit.ItemID == "" || credit.ItemID != item.ItemID ||
			credit.BatchID != item.BatchID || credit.Quota <= 0 || credit.Quota > left {
			return ErrQualityReview
		}
		left -= credit.Quota
	}
	if left != 0 {
		return ErrQualityReview
	}
	// The worker publishes the outbox and the final item in one commit.
	var out QualityOutbox
	err := tx.Where("charge_id=?", c.ChargeID).Take(&out).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		if item.State == "credited" {
			return ErrQualityReview
		}
		return nil
	}
	if err != nil {
		return err
	}
	if item.State != "credited" || out.TenantID != c.TenantID || out.UserID != c.UserID ||
		out.StatementID != item.StatementID || out.Quota != c.RefundedQuota {
		return ErrQualityReview
	}
	return nil
}

// The worker holds the origin, charge and item locks. Reconcile the persisted
// decision with the current debit before changing balances.
func creditQualityFundsTx(tx *gorm.DB, charge *QualityCharge, item *QualityRefundItem, batchID string, nowMS int64) error {
	var c QualityCharge
	if err := lockForUpdate(tx).Where("charge_id = ? AND tenant_id = ? AND user_id = ?", charge.ChargeID, charge.TenantID, charge.UserID).Take(&c).Error; err != nil {
		return err
	}
	if c.BusinessKey != charge.BusinessKey || c.GroupUID != charge.GroupUID || c.SentAtMS != charge.SentAtMS ||
		c.RefundedQuota != 0 || c.ChargedQuota <= 0 || c.ChargedQuota > math.MaxInt32 ||
		c.OtherRefundedQuota < 0 || c.OtherRefundedQuota >= c.ChargedQuota {
		return ErrQualityReview
	}
	c.NextCheckMS = charge.NextCheckMS
	amount := c.ChargedQuota - c.OtherRefundedQuota
	var saved QualityRefundItem
	if err := lockForUpdate(tx).Where("charge_id = ? AND tenant_id = ? AND user_id = ?", c.ChargeID, c.TenantID, c.UserID).Take(&saved).Error; err != nil {
		return err
	}
	if saved != *item || item.State != "pending" || item.PendingQuota != amount {
		return ErrQualityReview
	}
	if err := checkQualityCreditHistory(tx, &c, item); err != nil {
		return err
	}
	var user User
	if err := lockForUpdate(tx).Where("id = ? AND tenant_id = ?", c.UserID, c.TenantID).First(&user).Error; err != nil {
		return qualityEvidenceError(err)
	}
	if err := CheckQualityChargeEvidence(tx, c); err != nil {
		return err
	}
	parts, err := qualityReturnFundsTx(tx, &c, &user, amount, nowMS/1000)
	if err != nil {
		return qualityEvidenceError(err)
	}
	left := amount
	for _, part := range parts {
		if part.quota <= 0 || part.quota > left {
			return ErrQualityReview
		}
		left -= part.quota
		credit := QualityCredit{CreditID: common.GetUUID(), ChargeID: c.ChargeID, ItemID: item.ItemID, BatchID: batchID, TenantID: c.TenantID, UserID: c.UserID, AllocationKey: part.key, Destination: part.destination, Quota: part.quota, CreditedAtMS: nowMS}
		if err := tx.Create(&credit).Error; err != nil {
			return err
		}
	}
	if left != 0 {
		return ErrQualityReview
	}
	if err := qualityRestoreTokenTx(tx, &c); err != nil {
		return err
	}
	c.RefundedQuota = amount
	c.UpdatedAtMS = nowMS
	if err := qualityChanged(tx.Model(&c).Where("refunded_quota = 0 AND other_refunded_quota = ? AND state = ?", c.OtherRefundedQuota, "settled").Updates(map[string]any{"refunded_quota": amount, "key_restored_quota": c.KeyRestoredQuota, "key_review_reason": c.KeyReviewReason, "updated_at_ms": nowMS})); err != nil {
		return err
	}
	*charge = c
	return nil
}

func qualityReturnFundsTx(tx *gorm.DB, c *QualityCharge, user *User, amount, now int64) ([]qualityAllocation, error) {
	var wallet int64
	switch c.Source {
	case "wallet":
		return postQualityWalletRefundTx(tx, c, user, amount, "quality_refund")
	case "membership":
		_, state, err := lockMembershipUserTx(tx, c.UserID)
		if err != nil {
			return nil, err
		}
		var account MembershipAccount
		if err := lockForUpdate(tx).Where("id = ? AND user_id = ?", c.AccountID, c.UserID).Take(&account).Error; err != nil {
			return nil, err
		}
		wallet, err = qualityMemberWallet(account, state.CurrentAccountID, amount, now)
		if err != nil {
			return nil, err
		}
		if wallet == 0 {
			account.AmountUsed -= amount
			if account.Available() > 0 {
				account.Status = MembershipActive
			}
			if err := tx.Save(&account).Error; err != nil {
				return nil, err
			}
		}
	case "subscription":
		return qualityReturnSubscriptionTx(tx, c, amount, now, c.ChargeID)
	default:
		return nil, ErrQualityReview
	}
	return qualityCreditEntitlementTx(tx, c, amount, wallet, c.ChargeID)
}

func qualityReturnSubscriptionTx(tx *gorm.DB, c *QualityCharge, amount, now int64, reference string) ([]qualityAllocation, error) {
	var sub UserSubscription
	err := lockForUpdate(tx).Where("id = ?", c.AccountID).Take(&sub).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	if err == nil && sub.UserId != c.UserID {
		return nil, ErrQualityReview
	}
	epoch, err := qualityEpochTx(tx, int(c.AccountID), false)
	if err != nil {
		return nil, err
	}
	wallet, err := qualitySubscriptionWallet(c, sub, epoch, amount, now)
	if err != nil {
		return nil, err
	}
	if amount > wallet {
		if err := qualityChanged(tx.Model(&sub).Where("amount_used >= ?", amount-wallet).UpdateColumn("amount_used", gorm.Expr("amount_used - ?", amount-wallet))); err != nil {
			return nil, err
		}
	}
	return qualityCreditEntitlementTx(tx, c, amount, wallet, reference)
}

func qualityCreditEntitlementTx(tx *gorm.DB, c *QualityCharge, amount, wallet int64, reference string) ([]qualityAllocation, error) {
	var parts []qualityAllocation
	if wallet > 0 {
		if !WalletRefundTrackingEnabled() {
			installed, err := qualityWalletLedgerInstalled(tx)
			if err != nil {
				return nil, err
			}
			if installed {
				tracked, err := walletRefundAccountTracked(tx, c.UserID)
				if err != nil {
					return nil, err
				}
				if tracked {
					return nil, ErrQualityWalletFrozen
				}
			}
		}
		if err := creditWalletGiftTx(tx, c.UserID, wallet, "quality_compensation", reference); err != nil {
			return nil, err
		}
		parts = append(parts, qualityAllocation{"expired", "wallet", wallet})
	}
	if wallet < amount {
		parts = append(parts, qualityAllocation{fmt.Sprintf("%s:%d", c.Source, c.AccountID), c.Source, amount - wallet})
	}
	return parts, nil
}

func qualityRestoreTokenTx(tx *gorm.DB, c *QualityCharge) error {
	if c.TokenID == 0 || c.KeyChargedQuota == 0 && c.KeyUsedQuota == 0 {
		return nil
	}
	var token Token
	err := lockForUpdate(tx).Where("id = ? AND tenant_id = ? AND user_id = ?", c.TokenID, c.TenantID, c.UserID).Take(&token).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		c.KeyReviewReason = "deleted"
		return nil
	}
	if err != nil {
		return err
	}
	if c.KeyReviewReason != "" {
		return nil
	}
	if err := c.verifyKeyHold(tx); err != nil {
		return err
	}
	if c.KeyReviewReason != "" {
		return nil
	}
	if !c.KeyBudgetKnown {
		c.KeyReviewReason = "missing_key_budget"
		return nil
	}
	budget, valid := qualityTokenBudget(&token)
	if c.KeyChargedQuota < 0 || c.KeyChargedQuota > math.MaxInt || c.KeyUsedQuota < 0 ||
		int64(token.UsedQuota) < c.KeyUsedQuota || int64(token.RemainQuota) > math.MaxInt-c.KeyChargedQuota ||
		token.UnlimitedQuota != c.KeyUnlimited || !token.UnlimitedQuota && (!valid || budget != c.KeyBudget) {
		c.KeyReviewReason = "limit_changed"
		return nil
	}
	token.UsedQuota -= int(c.KeyUsedQuota)
	token.RemainQuota += int(c.KeyChargedQuota)
	if !token.UnlimitedQuota {
		c.KeyRestoredQuota = c.KeyChargedQuota
		if token.Status == common.TokenStatusExhausted && token.RemainQuota > 0 {
			token.Status = common.TokenStatusEnabled
		}
	}
	return tx.Save(&token).Error
}

func RefreshQualityRefundCache(c *QualityCharge) error {
	return refreshQualityRefundCacheContext(context.Background(), c)
}

func refreshQualityRefundCacheContext(ctx context.Context, c *QualityCharge) error {
	if c == nil || !common.RedisEnabled {
		return nil
	}
	err := invalidateUserCacheContext(ctx, c.UserID)
	if c.TokenID <= 0 {
		return err
	}
	var t Token
	if lookup := DB.WithContext(ctx).Unscoped().Select("key").Where("id = ? AND user_id = ? AND tenant_id = ?", c.TokenID, c.UserID, c.TenantID).Take(&t).Error; lookup != nil {
		if errors.Is(lookup, gorm.ErrRecordNotFound) {
			return err
		}
		return errors.Join(err, lookup)
	}
	return errors.Join(err, invalidateTokenCacheForMutationContext(ctx, t.Key))
}
