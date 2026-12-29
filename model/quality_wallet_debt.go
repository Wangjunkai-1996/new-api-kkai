package model

import (
	"math"
	"slices"
	"strings"

	"gorm.io/gorm"
)

type walletUnpaidDebt struct {
	quota    int64
	conflict bool
}

// A usage is immutable after settlement. Only an applied refund of that
// usage's debt allocation can reduce it, never a gift or a top-up. Use the
// same net debt for the cash-out gate and for guarantee reconciliation.
func walletUnpaidDebts(tx *gorm.DB, ids []int) (map[int]walletUnpaidDebt, error) {
	var rows []struct {
		UserID             int
		RequestID          string
		State              string
		UnfundedQuota      int64
		Quota              int64
		FinalQuota         int64
		Guaranteed         int64
		Business           int64
		RefundedQuota      int64
		OtherRefundedQuota int64
	}
	err := tx.Table("wallet_refund_usages u").
		Select(`u.user_id,u.request_id,u.state,u.unfunded_quota,u.quota,u.final_quota,
COALESCE(c.refunded_quota,0) AS refunded_quota, COALESCE(c.other_refunded_quota,0) AS other_refunded_quota,
COALESCE((SELECT a.quota FROM quality_credits a WHERE a.charge_id=c.charge_id AND a.tenant_id=0 AND a.user_id=u.user_id AND a.allocation_key='debt' AND a.destination='wallet'),0) AS guaranteed,
COALESCE((SELECT SUM(b.quota) FROM quality_business_refunds b WHERE b.charge_id=c.charge_id AND b.tenant_id=0 AND b.user_id=u.user_id AND b.allocation_key='debt' AND b.destination='wallet'),0) AS business`).
		Joins(`LEFT JOIN quality_charges c ON c.wallet_usage_id=u.request_id AND c.tenant_id=0 AND c.user_id=u.user_id AND c.tracked AND c.source='wallet' AND c.state IN ('settled','review') AND c.charged_quota=u.final_quota`).
		Where("u.user_id IN ? AND u.unfunded_quota<>0", ids).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make(map[int]walletUnpaidDebt)
	seen := make(map[string]bool)
	for _, r := range rows {
		d := out[r.UserID]
		if seen[r.RequestID] || r.UnfundedQuota < 0 || r.UnfundedQuota > r.Quota ||
			r.State != "reserved" && (r.State != "settle" || r.FinalQuota != r.Quota) ||
			r.Business < 0 || r.Business > r.OtherRefundedQuota || r.Business > r.UnfundedQuota ||
			r.Guaranteed < 0 || r.Guaranteed > r.RefundedQuota || r.Guaranteed > r.UnfundedQuota-r.Business ||
			r.OtherRefundedQuota > r.FinalQuota || r.RefundedQuota > r.FinalQuota-r.OtherRefundedQuota {
			d.conflict = true
		} else if left := r.UnfundedQuota - r.Guaranteed - r.Business; left > math.MaxInt64-d.quota {
			d.conflict = true
		} else {
			d.quota += left
		}
		seen[r.RequestID] = true
		out[r.UserID] = d
	}
	return out, nil
}

// Only usage_overrun movements change the request's debt. Increasing the
// reservation consumes positive balance first. A decrease cancels that
// request's debt first, even if another request also owes money.
func walletOriginalDebt(history []WalletRefundFundingChange, u *WalletRefundUsage) bool {
	var debt int64
	for _, row := range history {
		if row.UserID != u.UserID || row.Reference != u.RequestID {
			return false
		}
		before, after := row.BeforeQuota, row.AfterQuota
		if before > after {
			start := min(int64(0), before)
			if after >= start {
				return false
			}
			if after < 0 && start > math.MaxInt64+after || start-after > math.MaxInt64-debt {
				return false
			}
			debt += start - after
		} else {
			if before == after || debt == 0 || before < 0 && after > math.MaxInt64+before {
				return false
			}
			debt -= min(debt, after-before)
		}
	}
	return debt == u.UnfundedQuota
}

// Redeem captures the original lot as "unknown" until its voucher is
// independently verified. A reference alone must not classify a manual
// adjustment or turn a redemption into a payment of someone else's debt.
func verifiedQualityRedemptionChangesTx(tx *gorm.DB, changes []WalletRefundFundingChange, first map[int]int64) (map[int64]bool, error) {
	byKey := make(map[string]WalletRefundFundingChange)
	var keys []string
	for _, c := range changes {
		if (c.Kind != "unknown" && c.Kind != "redemption") || !strings.HasPrefix(c.Reference, "redemption:") {
			continue
		}
		if _, seen := byKey[c.Reference]; seen {
			byKey[c.Reference] = WalletRefundFundingChange{}
			continue
		}
		byKey[c.Reference] = c
		if first[c.UserID] > 0 && c.ID > first[c.UserID] {
			keys = append(keys, c.Reference)
		}
	}
	verified := make(map[int64]bool)
	for batch := range slices.Chunk(keys, 200) {
		var lots []WalletRefundFundingLot
		if err := tx.Where("source_kind IN ? AND source_key IN ?", []string{"unknown", "redemption"}, batch).Find(&lots).Error; err != nil {
			return nil, err
		}
		vouchers, err := verifiedWalletRedemptionLotsTx(tx, lots)
		if err != nil {
			return nil, err
		}
		for _, lot := range lots {
			c := byKey[lot.SourceKey]
			if c.ID > 0 && c.UserID == lot.UserID && c.Kind == lot.SourceKind && vouchers[lot.ID] > 0 && lot.balanced() &&
				c.BeforeQuota <= math.MaxInt64-lot.TotalQuota && c.BeforeQuota+lot.TotalQuota == c.AfterQuota {
				verified[c.ID] = true
			}
		}
	}
	return verified, nil
}

// Load once per evidence page, restricted to users with debt, the affected
// request IDs and the indexed change kinds. Do not replay unrelated requests
// or assume that the sign of the current balance proves a refund is safe.
func (w *qualityWalletEvidence) verifyDebts(tx *gorm.DB, users map[int]*User) error {
	var ids []int
	var requests []string
	for id, u := range w.usages {
		if u != nil && u.UnfundedQuota > 0 {
			ids = append(ids, u.UserID)
			requests = append(requests, id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	debts, err := walletUnpaidDebts(tx, ids)
	if err != nil {
		return err
	}
	var changes []WalletRefundFundingChange
	if err := tx.Where("user_id IN ? AND kind = 'usage_overrun' AND reference IN ?", ids, requests).Order("id").Find(&changes).Error; err != nil {
		return err
	}
	histories := make(map[string][]WalletRefundFundingChange)
	first := make(map[int]int64)
	for _, change := range changes {
		if first[change.UserID] == 0 {
			first[change.UserID] = change.ID
		}
		histories[change.Reference] = append(histories[change.Reference], change)
	}
	var adjustments []WalletRefundFundingChange
	if err := tx.Where("user_id IN ? AND kind IN ?", ids, []string{"", "unknown", "redemption", "admin_debt"}).Find(&adjustments).Error; err != nil {
		return err
	}
	verified, err := verifiedQualityRedemptionChangesTx(tx, adjustments, first)
	if err != nil {
		return err
	}
	unknown := make(map[int]int64)
	for _, change := range adjustments {
		if verified[change.ID] {
			continue
		}
		if change.Kind != "admin_debt" {
			unknown[change.UserID] = max(unknown[change.UserID], change.ID)
			continue
		}
		d := debts[change.UserID]
		if change.BeforeQuota > 0 || change.AfterQuota >= change.BeforeQuota ||
			change.BeforeQuota > math.MaxInt64+change.AfterQuota || change.BeforeQuota-change.AfterQuota > math.MaxInt64-d.quota {
			d.conflict = true
		} else {
			d.quota += change.BeforeQuota - change.AfterQuota
		}
		debts[change.UserID] = d
	}
	// Reserved and frozen funds already reduced both available and the
	// user's balance. Clearing those funds must not subtract them again.
	var lots []WalletRefundFundingLot
	if err := tx.Select("user_id", "available_quota").Where("user_id IN ? AND available_quota<>0", ids).Find(&lots).Error; err != nil {
		return err
	}
	available := make(map[int]int64)
	for _, lot := range lots {
		if lot.AvailableQuota < 0 || lot.AvailableQuota > math.MaxInt64-available[lot.UserID] {
			d := debts[lot.UserID]
			d.conflict = true
			debts[lot.UserID] = d
			continue
		}
		available[lot.UserID] += lot.AvailableQuota
	}
	for _, id := range requests {
		u := w.usages[id]
		d, ok := debts[u.UserID]
		user := users[u.UserID]
		h := histories[id]
		w.debtVerified[id] = ok && !d.conflict && user != nil && available[u.UserID]-d.quota == user.Quota &&
			len(h) > 0 && h[0].ID > unknown[u.UserID] && walletOriginalDebt(h, u)
	}
	return nil
}
