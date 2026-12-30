package model

import (
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// A cash refund or reward temporarily owns the lot. Leave the charge on
// the retry queue, never release that hold on behalf of the other operation.
var ErrQualityWalletFrozen = errors.New("quality wallet funding temporarily frozen")

type qualityWalletEvidence struct {
	funding      map[int]*WalletRefundFundingAccount
	usages       map[string]*WalletRefundUsage
	splits       map[string][]WalletRefundUsageAllocation
	lots         map[int64]*WalletRefundFundingLot
	payments     map[int]WalletRefundInvoiceAmount
	debtVerified map[string]bool
}

// The feature flag can be switched off after a tracked debit. A disabled
// writer must still distinguish an absent ledger from an enrolled payer.
func qualityWalletLedgerInstalled(tx *gorm.DB) (bool, error) {
	if WalletRefundTrackingEnabled() {
		return true, nil
	}
	if tx.Dialector.Name() == "postgres" {
		var installed bool
		err := tx.Raw(`SELECT pg_catalog.to_regclass('wallet_refund_usages') IS NOT NULL
				OR pg_catalog.to_regclass('wallet_refund_funding_accounts') IS NOT NULL`).Scan(&installed).Error
		return installed, err
	}
	return tx.Migrator().HasTable(&WalletRefundUsage{}) || tx.Migrator().HasTable(&WalletRefundFundingAccount{}), nil
}

func loadQualityWalletEvidence(tx *gorm.DB, charges []QualityCharge, users map[int]*User, lock bool) (*qualityWalletEvidence, error) {
	w := &qualityWalletEvidence{
		funding:      make(map[int]*WalletRefundFundingAccount),
		usages:       make(map[string]*WalletRefundUsage),
		splits:       make(map[string][]WalletRefundUsageAllocation),
		lots:         make(map[int64]*WalletRefundFundingLot),
		debtVerified: make(map[string]bool),
	}
	for _, c := range charges {
		if c.TenantID == 0 && c.Source == "wallet" && (c.State == "settled" || c.State == "review") && c.ChargedQuota > 0 {
			w.funding[c.UserID] = nil
			if c.Tracked {
				w.usages[c.WalletUsageID] = nil
			}
		}
	}
	if len(w.funding) == 0 {
		return w, nil
	}
	installed, err := qualityWalletLedgerInstalled(tx)
	if err != nil || !installed {
		return w, err
	}
	q := tx
	if lock {
		q = lockForUpdate(tx).Session(&gorm.Session{})
	}
	if err := loadQualityIndex(q.Select("user_id", "ready"), "user_id", w.funding, func(a *WalletRefundFundingAccount) int { return a.UserID }); err != nil {
		return nil, err
	}
	if !WalletRefundTrackingEnabled() || len(w.usages) == 0 {
		return w, nil
	}
	if err := loadQualityIndex(q, "request_id", w.usages, func(u *WalletRefundUsage) string { return u.RequestID }); err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(w.usages))
	for id := range w.usages {
		ids = append(ids, id)
	}
	for batch := range slices.Chunk(ids, 500) {
		var splits []WalletRefundUsageAllocation
		if err := q.Where("request_id IN ? AND quota<>0", batch).Order("id DESC").Find(&splits).Error; err != nil {
			return nil, err
		}
		for _, s := range splits {
			w.splits[s.RequestID] = append(w.splits[s.RequestID], s)
			w.lots[s.LotID] = nil
		}
	}
	if err := loadQualityIndex(q.Order("id"), "id", w.lots, func(l *WalletRefundFundingLot) int64 { return l.ID }); err != nil {
		return nil, err
	}
	var payments []int
	for _, lot := range w.lots {
		if lot != nil && lot.TopUpID > 0 {
			payments = append(payments, lot.TopUpID)
		}
	}
	if len(payments) > 0 {
		slices.Sort(payments)
		var err error
		// Cash settlement locks the case before the payer. Never acquire
		// a case lock here in the opposite order. The user lock serializes
		// balance changes and any cash quote must revalidate its version.
		w.payments, err = WalletRefundInvoiceAmounts(tx, payments, false)
		if err != nil {
			return nil, err
		}
	}
	if err := w.verifyDebts(tx, users); err != nil {
		return nil, err
	}
	return w, nil
}

// The immutable original usage remains gross. Both business refunds and
// the guarantee consume its remaining allocations, debt first, then in
// reverse reservation order, just like a pre-settlement downward adjustment.
func (w *qualityWalletEvidence) plan(c QualityCharge, refunds []QualityBusinessRefund, amount int64) ([]qualityAllocation, error) {
	if c.UserID <= 0 || c.TenantID != 0 || c.Source != "wallet" || (c.State != "settled" && c.State != "review") || c.ChargedQuota <= 0 ||
		c.RefundedQuota != 0 || c.OtherRefundedQuota < 0 || c.OtherRefundedQuota > c.ChargedQuota || amount < 0 || amount > c.ChargedQuota-c.OtherRefundedQuota {
		return nil, ErrQualityReview
	}
	account := w.funding[c.UserID]
	if account != nil && !WalletRefundTrackingEnabled() {
		return nil, ErrQualityWalletFrozen
	}
	if !c.Tracked {
		if account != nil {
			return nil, ErrQualityReview
		}
		return []qualityAllocation{{"balance", "wallet", amount}}, nil
	}
	// A receipt proves the amount, but two requests from the same payer
	// can have the same amount and have spent completely different lots.
	kind, key, ok := strings.Cut(c.BusinessKey, ":")
	if !ok || key == "" {
		return nil, ErrQualityReview
	}
	expected := c.BusinessKey
	switch kind {
	case "relay":
		expected = c.RequestID
	case "membership":
		expected = walletRefundUsageKey(kind, key)
	case "realtime", "task", "image":
	default:
		return nil, ErrQualityReview
	}
	if c.WalletUsageID != expected {
		return nil, ErrQualityReview
	}
	u := w.usages[c.WalletUsageID]
	if account == nil || !account.Ready || c.WalletUsageID == "" || u == nil || u.UserID != c.UserID || u.State != "settle" ||
		u.FinalQuota != c.ChargedQuota || u.Quota != u.FinalQuota || u.UnfundedQuota < 0 || u.UnfundedQuota > u.FinalQuota ||
		u.UnfundedQuota > 0 && !w.debtVerified[u.RequestID] {
		return nil, ErrQualityReview
	}
	paid := make(map[string]int64)
	unverified := c.OtherRefundedQuota
	for _, r := range refunds {
		if r.UserID != c.UserID || r.TenantID != c.TenantID || r.ChargeID != c.ChargeID || r.OperationID == "" {
			return nil, ErrQualityReview
		}
		if r.Quota == 0 && r.CoveredQuota > 0 && r.AllocationKey == "covered" && r.Destination == "covered" {
			continue
		}
		if r.Destination != "wallet" || r.CoveredQuota != 0 || r.Quota <= 0 || r.Quota > unverified {
			return nil, ErrQualityReview
		}
		paid[r.AllocationKey] += r.Quota
		unverified -= r.Quota
	}
	if unverified != 0 || paid["debt"] > u.UnfundedQuota {
		return nil, ErrQualityReview
	}
	var parts []qualityAllocation
	if debt := min(amount, u.UnfundedQuota-paid["debt"]); debt > 0 {
		parts = append(parts, qualityAllocation{"debt", "wallet", debt})
		amount -= debt
	}
	delete(paid, "debt")
	left := u.FinalQuota - u.UnfundedQuota
	frozen := false
	for _, s := range w.splits[u.RequestID] {
		lot := w.lots[s.LotID]
		key := "lot:" + strconv.FormatInt(s.LotID, 10)
		if s.Quota <= 0 || s.Quota > left || paid[key] > s.Quota || lot == nil || lot.UserID != c.UserID || !lot.balanced() || lot.ConsumedQuota < s.Quota-paid[key] {
			return nil, ErrQualityReview
		}
		if n := min(amount, s.Quota-paid[key]); n > 0 {
			frozen = frozen || lot.FrozenQuota > 0 || w.payments[lot.TopUpID].Pending
			parts = append(parts, qualityAllocation{key, "wallet", n})
			amount -= n
		}
		left -= s.Quota
		delete(paid, key)
	}
	if len(paid) != 0 || left != 0 || amount != 0 {
		return nil, ErrQualityReview
	}
	if frozen {
		return nil, ErrQualityWalletFrozen
	}
	return parts, nil
}

// The caller owns the charge and payer locks. Re-read the allocations under
// those locks even when a previous simulation already validated them.
func postQualityWalletRefundTx(tx *gorm.DB, c *QualityCharge, user *User, amount int64, kind string) ([]qualityAllocation, error) {
	if amount <= 0 || c.UserID != user.Id || common.BatchUpdateEnabled {
		return nil, ErrQualityReview
	}
	w, err := loadQualityWalletEvidence(tx, []QualityCharge{*c}, map[int]*User{user.Id: user}, true)
	if err != nil {
		return nil, err
	}
	var refunds []QualityBusinessRefund
	if c.Tracked {
		if err := tx.Where("charge_id=?", c.ChargeID).Find(&refunds).Error; err != nil {
			return nil, err
		}
	}
	parts, err := w.plan(*c, refunds, amount)
	if err != nil {
		return nil, err
	}
	if !c.Tracked {
		return parts, increaseUserQuotaWithDB(tx, c.UserID, amount)
	}
	for _, part := range parts {
		if part.key == "debt" {
			continue
		}
		raw, ok := strings.CutPrefix(part.key, "lot:")
		lotID, err := strconv.ParseInt(raw, 10, 64)
		if !ok || err != nil {
			return nil, ErrQualityReview
		}
		result := tx.Model(&WalletRefundFundingLot{}).Where("id=? AND user_id=? AND consumed_quota>=? AND frozen_quota=0", lotID, c.UserID, part.quota).
			Updates(map[string]any{"consumed_quota": gorm.Expr("consumed_quota - ?", part.quota), "available_quota": gorm.Expr("available_quota + ?", part.quota)})
		if err := qualityChanged(result); err != nil {
			return nil, err
		}
	}
	if err := increaseUserQuotaWithDB(tx, c.UserID, amount); err != nil {
		return nil, err
	}
	if err := classifyWalletRefundChange(tx, c.UserID, user.Quota, user.Quota+amount, kind, c.ChargeID); err != nil {
		return nil, err
	}
	return parts, bumpRefundWalletVersion(tx, c.UserID)
}
