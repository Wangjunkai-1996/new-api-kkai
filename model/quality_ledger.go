package model

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"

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

func QualityLedgerModels() []any {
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

// ApplyQualityRefundTx requires the caller's fenced transaction. Every
// error, including review, must roll it back before changing item status.
func ApplyQualityRefundTx(tx *gorm.DB, charge *QualityCharge, batchID string, nowMS int64) (int64, error) {
	if tx == nil || charge == nil || charge.ChargeID == "" || batchID == "" || nowMS <= 0 || common.BatchUpdateEnabled {
		return 0, ErrQualityReview
	}
	var c QualityCharge
	if err := lockForUpdate(tx).Where("charge_id = ? AND tenant_id = ? AND user_id = ?", charge.ChargeID, charge.TenantID, charge.UserID).Take(&c).Error; err != nil {
		return 0, err
	}
	if c.TenantID != 0 || c.UserID <= 0 || c.State != "settled" || !c.GPT || c.GroupUID == "" || c.SentAtMS <= 0 || c.ChargedQuota <= 0 || c.OtherRefundedQuota < 0 || c.OtherRefundedQuota > c.ChargedQuota || c.RefundedQuota < 0 {
		return 0, ErrQualityReview
	}
	// The worker may already have parked this item in memory. Preserve
	// its scheduling decision while refreshing the financial fields.
	c.NextCheckMS = charge.NextCheckMS
	amount := c.ChargedQuota - c.OtherRefundedQuota
	if amount <= 0 || c.RefundedQuota > amount {
		return 0, ErrQualityReview
	}
	var item QualityRefundItem
	if err := lockForUpdate(tx).Where("charge_id = ? AND tenant_id = ? AND user_id = ?", c.ChargeID, c.TenantID, c.UserID).Take(&item).Error; err != nil {
		return 0, err
	}
	if c.RefundedQuota > 0 {
		var total int64
		if err := tx.Model(&QualityCredit{}).Where("charge_id = ? AND item_id = ?", c.ChargeID, item.ItemID).Select("COALESCE(SUM(quota),0)").Scan(&total).Error; err != nil {
			return 0, err
		}
		if total != amount || total != c.RefundedQuota {
			return 0, ErrQualityReview
		}
		*charge = c
		return c.KeyRestoredQuota, nil
	}
	if item.State != "pending" || item.PendingQuota != amount {
		return 0, ErrQualityReview
	}
	if err := CheckQualityChargeEvidence(tx, c); err != nil {
		return 0, err
	}
	var user User
	if err := lockForUpdate(tx).Where("id = ? AND tenant_id = ?", c.UserID, c.TenantID).First(&user).Error; err != nil {
		return 0, qualityEvidenceError(err)
	}
	parts, err := qualityReturnFundsTx(tx, &c, &user, amount, nowMS/1000)
	if err != nil {
		return 0, qualityEvidenceError(err)
	}
	left := amount
	for _, part := range parts {
		if part.quota <= 0 || part.quota > left {
			return 0, ErrQualityReview
		}
		left -= part.quota
		credit := QualityCredit{CreditID: common.GetUUID(), ChargeID: c.ChargeID, ItemID: item.ItemID, BatchID: batchID, TenantID: c.TenantID, UserID: c.UserID, AllocationKey: part.key, Destination: part.destination, Quota: part.quota, CreditedAtMS: nowMS}
		if err := tx.Create(&credit).Error; err != nil {
			return 0, err
		}
	}
	if left != 0 {
		return 0, ErrQualityReview
	}
	if err := qualityRestoreTokenTx(tx, &c); err != nil {
		return 0, err
	}
	c.RefundedQuota = amount
	c.UpdatedAtMS = nowMS
	if err := qualityChanged(tx.Model(&c).Where("refunded_quota = 0 AND other_refunded_quota = ? AND state = ?", c.OtherRefundedQuota, "settled").Updates(map[string]any{"refunded_quota": amount, "key_restored_quota": c.KeyRestoredQuota, "key_review_reason": c.KeyReviewReason, "updated_at_ms": nowMS})); err != nil {
		return 0, err
	}
	*charge = c
	return c.KeyRestoredQuota, nil
}

func qualityReturnFundsTx(tx *gorm.DB, c *QualityCharge, user *User, amount, now int64) ([]qualityAllocation, error) {
	var wallet int64
	switch c.Source {
	case "wallet":
		return qualityWalletTx(tx, c, user, amount)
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
		wallet, err = qualitySubscriptionWallet(c, sub, epoch, amount, now)
		if err != nil {
			return nil, err
		}
		if amount > wallet {
			if err := qualityChanged(tx.Model(&sub).Where("amount_used >= ?", amount-wallet).UpdateColumn("amount_used", gorm.Expr("amount_used - ?", amount-wallet))); err != nil {
				return nil, err
			}
		}
	default:
		return nil, ErrQualityReview
	}
	var parts []qualityAllocation
	if wallet > 0 {
		if err := creditWalletGiftTx(tx, c.UserID, wallet, "quality_compensation", c.ChargeID); err != nil {
			return nil, err
		}
		parts = append(parts, qualityAllocation{"expired", "wallet", wallet})
	}
	if wallet < amount {
		parts = append(parts, qualityAllocation{fmt.Sprintf("%s:%d", c.Source, c.AccountID), c.Source, amount - wallet})
	}
	return parts, nil
}

func qualityWalletTx(tx *gorm.DB, c *QualityCharge, user *User, amount int64) ([]qualityAllocation, error) {
	if c.Tracked && !WalletRefundTrackingEnabled() {
		return nil, ErrQualityReview
	}
	if WalletRefundTrackingEnabled() {
		tracked, err := walletRefundAccountTracked(tx, c.UserID)
		if err != nil {
			return nil, err
		}
		if tracked != c.Tracked {
			return nil, ErrQualityReview
		}
	}
	if !c.Tracked {
		return []qualityAllocation{{"balance", "wallet", amount}}, increaseUserQuotaWithDB(tx, c.UserID, amount)
	}
	if c.WalletUsageID == "" || c.OtherRefundedQuota != 0 {
		return nil, ErrQualityReview
	}
	var usage WalletRefundUsage
	if err := lockForUpdate(tx).Where("request_id = ? AND user_id = ?", c.WalletUsageID, c.UserID).Take(&usage).Error; err != nil {
		return nil, err
	}
	if usage.State != "settle" || usage.FinalQuota != amount || usage.UnfundedQuota < 0 || usage.UnfundedQuota > amount {
		return nil, ErrQualityReview
	}
	var allocations []WalletRefundUsageAllocation
	if err := lockForUpdate(tx).Where("request_id = ? AND quota > 0", usage.RequestID).Order("lot_id").Find(&allocations).Error; err != nil {
		return nil, err
	}
	var parts []qualityAllocation
	left := amount
	if debt := usage.UnfundedQuota; debt > 0 {
		if user.Quota > -debt {
			return nil, ErrQualityReview
		}
		left -= debt
		parts = append(parts, qualityAllocation{"debt", "wallet", debt})
	}
	for _, a := range allocations {
		if a.Quota > left {
			return nil, ErrQualityReview
		}
		var lot WalletRefundFundingLot
		if err := lockForUpdate(tx).Where("id = ? AND user_id = ?", a.LotID, c.UserID).Take(&lot).Error; err != nil {
			return nil, err
		}
		if !lot.balanced() || lot.ConsumedQuota < a.Quota || lot.FrozenQuota > 0 {
			return nil, ErrQualityReview
		}
		if err := qualityChanged(tx.Model(&lot).Where("consumed_quota >= ?", a.Quota).Updates(map[string]any{"consumed_quota": gorm.Expr("consumed_quota - ?", a.Quota), "available_quota": gorm.Expr("available_quota + ?", a.Quota)})); err != nil {
			return nil, err
		}
		parts = append(parts, qualityAllocation{"lot:" + strconv.FormatInt(a.LotID, 10), "wallet", a.Quota})
		left -= a.Quota
	}
	if left != 0 {
		return nil, ErrQualityReview
	}
	if err := increaseUserQuotaWithDB(tx, c.UserID, amount); err != nil {
		return nil, err
	}
	if err := classifyWalletRefundChange(tx, c.UserID, user.Quota, user.Quota+amount, "quality_refund", c.ChargeID); err != nil {
		return nil, err
	}
	return parts, bumpRefundWalletVersion(tx, c.UserID)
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
	budget, valid := qualityTokenBudget(&token)
	if c.KeyChargedQuota < 0 || c.KeyChargedQuota > math.MaxInt || c.KeyUsedQuota < 0 ||
		int64(token.UsedQuota) < c.KeyUsedQuota || int64(token.RemainQuota) > math.MaxInt-c.KeyChargedQuota ||
		token.UnlimitedQuota != c.KeyUnlimited || c.KeyBudgetKnown && !token.UnlimitedQuota && (!valid || budget != c.KeyBudget) {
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
