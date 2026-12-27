package model

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type CashoutSource struct {
	TopUpID int `json:"topUpId"`
	UserID  int `json:"userId"`
}

type CashoutReceipt struct {
	CashoutSource
	AmountMinor int64  `json:"amountMinor"`
	ReceiptID   string `json:"receiptId"`
	PaidAt      int64  `json:"paidAt"`
}

// CashoutReceipts only accepts order IDs supplied by the Invitations ledger.
// Orders without a complete CNY receipt remain eligible for their original
// balance path. A query failure or contradictory evidence aborts the batch.
func CashoutReceipts(ctx context.Context, db *gorm.DB, sources []CashoutSource) ([]CashoutReceipt, error) {
	if len(sources) > 1000 || db == nil {
		return nil, ErrWalletPaymentEvidence
	}
	out := make([]CashoutReceipt, 0, len(sources))
	seen := make(map[int]bool, len(sources))
	for _, src := range sources {
		if src.TopUpID <= 0 || src.UserID <= 0 || seen[src.TopUpID] {
			return nil, ErrWalletPaymentEvidence
		}
		seen[src.TopUpID] = true
	}
	now := time.Now().Unix()
	for base := 0; base < len(sources); base += 250 {
		part := sources[base:min(len(sources), base+250)]
		ids := make([]int, 0, len(part))
		for _, s := range part {
			ids = append(ids, s.TopUpID)
		}
		var orders []TopUp
		var receipts []WalletPaymentReceipt
		if e := db.WithContext(ctx).Where("id IN ? AND tenant_id = ? AND status = ?", ids, PlatformTenantID, common.TopUpStatusSuccess).Find(&orders).Error; e != nil {
			return nil, e
		}
		if e := db.WithContext(ctx).Where("top_up_id IN ? AND processing_status = ?", ids, "credited").Find(&receipts).Error; e != nil {
			return nil, e
		}
		byID := make(map[int]TopUp, len(orders))
		for _, o := range orders {
			byID[o.Id] = o
		}
		credited := make(map[int]WalletPaymentReceipt, len(receipts))
		for _, r := range receipts {
			if r.TopUpID == nil {
				return nil, ErrWalletPaymentEvidence
			}
			if _, exists := credited[*r.TopUpID]; exists {
				return nil, ErrWalletPaymentEvidence
			}
			credited[*r.TopUpID] = r
		}
		for _, src := range part {
			o, exists := byID[src.TopUpID]
			if !exists || o.WalletLifecycleVersion != 1 || o.Currency != "CNY" || o.CurrencyExponent != 2 || o.CreditedQuota <= 0 {
				continue
			}
			if o.UserId != src.UserID {
				return nil, ErrWalletPaymentEvidence
			}
			r, ok := credited[o.Id]
			if !ok || !r.PricingVerified || r.VerificationStatus != "verified" || r.AmountMinor <= 0 || r.ExceptionReason != "" {
				continue
			}
			if r.ID <= 0 || r.TransactionID == "" || r.Provider == "" || r.ProviderAccountRef == "" || r.ProviderEnvironment == "" ||
				r.Provider != o.PaymentProvider || r.ProviderAccountRef != o.ProviderAccountRef || r.ProviderEnvironment != o.ProviderEnvironment ||
				r.Currency != o.Currency || r.CurrencyExponent != o.CurrencyExponent || r.PaidAt <= 0 || r.PaidAt < o.CreateTime || r.PaidAt > now ||
				(o.PayableMinor != nil && *o.PayableMinor != r.AmountMinor) || (o.PricingMode != "channel_adjusted" && o.PaidMinor != r.AmountMinor) ||
				r.ReceiptKey != WalletPaymentReceiptKey(r.Provider, r.ProviderAccountRef, r.ProviderEnvironment, r.TransactionID) {
				return nil, ErrWalletPaymentEvidence
			}
			out = append(out, CashoutReceipt{src, r.AmountMinor, fmt.Sprintf("wallet_receipt:%d", r.ID), r.PaidAt})
		}
	}
	return out, nil
}

// CashoutFeedback binds one private ledger dispute to one owned ticket.
// The dispute is opened before this transaction so a retry can safely finish
// creating the ticket without changing the original payout.
type CashoutFeedback struct {
	CashoutID   string `gorm:"type:varchar(64);primaryKey"`
	UserID      int    `gorm:"not null;index"`
	FeedbackRef string `gorm:"type:varchar(64);not null;uniqueIndex"`
	TicketID    *int64 `gorm:"uniqueIndex"`
}

func (CashoutFeedback) TableName() string { return "invitation_cashout_feedback" }

func CashoutFeedbackTicket(ctx context.Context, db *gorm.DB, id string, user int, ref string, create bool) (*RequestTicket, error) {
	if db == nil || id == "" || len(id) > 64 || user <= 0 || ref == "" || len(ref) > 64 {
		return nil, ErrRequestTicketInvalid
	}
	var ticket RequestTicket
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		link := CashoutFeedback{CashoutID: id, UserID: user, FeedbackRef: ref}
		query := tx
		if create {
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&link).Error; err != nil {
				return err
			}
			query = lockForUpdate(tx)
		}
		var row CashoutFeedback
		if err := query.Where("cashout_id = ? AND user_id = ? AND feedback_ref = ?", id, user, ref).Take(&row).Error; err != nil {
			return err
		}
		if row.TicketID != nil {
			return tx.Where("id = ? AND tenant_id = ? AND user_id = ?", *row.TicketID, PlatformTenantID, user).Take(&ticket).Error
		}
		if !create {
			return gorm.ErrRecordNotFound
		}
		created, err := CreateRequestTicket(tx, PlatformTenantID, user, "邀请返利提现未到账", "请核对提现申请 "+id+" 的到账情况。")
		if err != nil {
			return err
		}
		res := tx.Model(&CashoutFeedback{}).Where("cashout_id = ? AND ticket_id IS NULL", id).Update("ticket_id", created.ID)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return errors.New("cashout feedback changed")
		}
		ticket = *created
		return nil
	})
	return &ticket, err
}
