package service

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service/authz"
	"gorm.io/gorm"
)

const walletRefundTopic = "wallet.refund.v1"

type refundWork struct {
	CaseID string `json:"case_id"`
	ItemID string `json:"item_id,omitempty"`
	Action string `json:"action"`
}

func enqueueRefund(ctx context.Context, tx *gorm.DB, caseID, itemID, action string) error {
	key := fmt.Sprintf("refund:%s:%s:%s", caseID, itemID, action)
	return EnqueueKKAIOutboxEvent(ctx, tx, key, walletRefundTopic, caseID, time.Now(), refundWork{caseID, itemID, action})
}

func AcceptWalletRefund(ctx context.Context, scope RefundScope, key, token, reason string) (string, error) {
	if !WalletRefundNewEnabled(ctx) {
		return "", ErrRefundUnavailable
	}
	digest, e := RefundTokenDigest(token, scope, true)
	if e != nil {
		return "", e
	}
	q, e := WalletAdminRefundQuote(ctx, scope)
	if e != nil {
		return "", e
	}
	if !q.Confirmable || digest != q.Digest {
		return "", ErrRefundStale
	}
	id, e := common.GenerateRandomCharsKey(32)
	if e != nil {
		return "", e
	}
	id = model.WalletRefundFeeCasePrefix + id
	c := model.WalletRefundCase{ID: id, UserID: scope.UserID, ActiveUser: &scope.UserID, ActorID: scope.ActorID, Reason: reason, QuoteDigest: digest, LocalDigest: q.localDigest, State: "preparing", Version: 1, ClearQuota: q.ClearQuota, CreatedAt: common.GetTimestamp()}
	db := model.DB.WithContext(ctx)
	hash := refundConfirmHash(digest, reason)
	e = refundWriteTransaction(db, func(tx *gorm.DB) error {
		enrolled, err := model.WalletRefundEnrollmentEnabled(model.LockRefundRow(tx))
		if err != nil {
			return err
		}
		if !enrolled {
			return ErrRefundUnavailable
		}
		// Serialize admission with a pause. Release both locks before external work.
		var option model.Option
		if err := model.LockRefundRow(tx).Where(&model.Option{Key: model.WalletRefundNewEnabledOption}).Limit(1).Find(&option).Error; err != nil {
			return err
		}
		if option.Value != "true" {
			return ErrRefundUnavailable
		}
		// Payment completion locks the original order before the wallet owner.
		if len(q.legacyLots) > 0 {
			var locked []int
			if err := model.LockRefundRow(tx).Model(&model.TopUp{}).Where("user_id = ? AND tenant_id = 0", scope.UserID).Order("id").Pluck("id", &locked).Error; err != nil {
				return err
			}
		}
		// Deletion locks the same active user before checking refund cases.
		var target model.User
		if err := model.LockRefundRow(tx).Select("id").Where("tenant_id = 0").First(&target, scope.UserID).Error; err != nil {
			return err
		}
		if err := checkRefundAuthority(tx, scope, authz.WalletRefundManage); err != nil {
			return err
		}
		if len(q.legacyLots) > 0 {
			// Approval covers the original cash, per-order usage, balance and adjustments.
			// Reconstruct them while locked before opening a historical funding account.
			checked, err := localRefundQuote(tx, scope, true)
			if err != nil {
				return err
			}
			if len(checked.legacyLots) == 0 || len(checked.Blockers) != 0 || checked.localDigest != q.localDigest {
				return ErrRefundStale
			}
			if err := model.BookWalletRefundLegacyEpayLotsTx(tx, scope.UserID, scope.ActorID, checked.legacyLots); err != nil {
				return err
			}
			booked, err := localRefundQuote(tx, scope, true)
			if err != nil {
				return err
			}
			if len(booked.Blockers) != 0 || len(booked.legacyLots) != 0 || booked.ClearQuota != q.ClearQuota {
				return ErrRefundStale
			}
			// The signed preview also lists spent orders. Only lots that still
			// carry wallet funds create holds and settlement items.
			bookedItems := make(map[int]model.WalletRefundItem, len(booked.Items))
			for _, view := range booked.Items {
				bookedItems[view.TopUpID] = view.WalletRefundItem
			}
			for n, item := range checked.Items {
				if item.ClearQuota == 0 {
					continue
				}
				persisted, ok := bookedItems[item.TopUpID]
				if !ok || persisted.LotID <= 0 {
					return ErrRefundStale
				}
				item.LotID = persisted.LotID
				if item.WalletRefundItem != persisted {
					return ErrRefundStale
				}
				q.Items[n].LotID = persisted.LotID
				delete(bookedItems, item.TopUpID)
			}
			if len(bookedItems) != 0 {
				return ErrRefundStale
			}
			c.LocalDigest = booked.localDigest
		}
		if len(q.RedemptionEstimateTotals) > 0 {
			// The current tier, consumption and invitation provenance must still match the approved quote.
			checked, err := localRefundQuote(tx, scope, true)
			if err != nil {
				return err
			}
			if len(checked.Blockers) != 0 || checked.localDigest != q.localDigest {
				return ErrRefundStale
			}
		}
		if err := tx.Create(&c).Error; err != nil {
			return err
		}
		for n, view := range q.Items {
			if view.ClearQuota == 0 {
				continue
			}
			i := view.WalletRefundItem
			i.CaseID = id
			i.ID = fmt.Sprintf("%s_%d", id, n+1)
			i.Version = 1
			i.State = "pending"
			if i.RefundMinor == 0 {
				i.State = "attached"
				i.RewardSynced = true
			}
			if err := tx.Create(&i).Error; err != nil {
				return err
			}
		}
		command := model.WalletRefundCommand{KeyHash: refundCommandKey(scope, "confirm", key), RequestHash: hash, ActorID: scope.ActorID, CaseID: id, Reason: reason, Action: "confirm", CreatedAt: c.CreatedAt}
		if err := tx.Create(&command).Error; err != nil {
			return err
		}
		return enqueueRefund(ctx, tx, id, "", "prepare")
	})
	if e != nil {
		if prior, re := ReplayWalletRefundConfirmation(db, scope, key, token, reason); re == nil {
			return prior, nil
		} else if errors.Is(re, model.ErrWalletRefundConflict) {
			return "", re
		}
		var active model.WalletRefundCase
		if db.Where("active_user = ?", scope.UserID).First(&active).Error == nil {
			return "", model.ErrWalletRefundConflict
		}
		return "", e
	}
	return id, nil
}

func requestRefundCancellation(tx *gorm.DB, c *model.WalletRefundCase) error {
	if c.State != "preparing" || c.ClearedAt != nil {
		return model.ErrWalletRefundConflict
	}
	if c.CancelRequested {
		return nil
	}
	if err := tx.Model(c).Updates(map[string]any{"cancel_requested": true, "version": c.Version + 1}).Error; err != nil {
		return err
	}
	return enqueueRefund(tx.Statement.Context, tx, c.ID, "", "abort")
}

func handleWalletRefundWork(ctx context.Context, event model.KKAIOutboxEvent) error {
	var w refundWork
	if err := common.UnmarshalJsonStr(event.Payload, &w); err != nil {
		return PermanentKKAIOutboxError(err)
	}
	db := model.DB.WithContext(ctx)
	var c model.WalletRefundCase
	if err := db.Where("id = ?", w.CaseID).First(&c).Error; err != nil {
		return err
	}
	if w.ItemID != "" {
		var i model.WalletRefundItem
		if err := db.Where("case_id = ? AND id = ?", w.CaseID, w.ItemID).First(&i).Error; err != nil {
			return err
		}
		if i.RewardSynced {
			return nil
		}
		if w.Action == "commit" && i.State != "refunded" || w.Action == "release" && i.State != "cancelled" {
			return model.ErrWalletRefundConflict
		}
		if err := notifyRefundReward(ctx, c, i, w.Action); err != nil {
			return DeferKKAIOutboxUntil(time.Now().Add(time.Minute), err)
		}
		return db.Model(&i).Update("reward_synced", true).Error
	}
	if c.State != "preparing" {
		return nil
	}
	var items []model.WalletRefundItem
	if err := db.Where("case_id = ?", c.ID).Order("completed_at, top_up_id, lot_id").Find(&items).Error; err != nil {
		return err
	}
	if c.CancelRequested {
		for _, i := range items {
			if i.RefundMinor > 0 && !i.RewardSynced {
				if err := notifyRefundReward(ctx, c, i, "release"); err != nil {
					return DeferKKAIOutboxUntil(time.Now().Add(time.Minute), err)
				}
			}
		}
		return refundWriteTransaction(db, func(tx *gorm.DB) error {
			var current model.WalletRefundCase
			if err := model.LockRefundRow(tx).First(&current, "id = ?", c.ID).Error; err != nil {
				return err
			}
			if current.State != "preparing" || !current.CancelRequested {
				return nil
			}
			if err := tx.Model(&model.WalletRefundItem{}).Where("case_id = ?", c.ID).Updates(map[string]any{
				"state": "cancelled", "reward_synced": true, "version": gorm.Expr("version + 1"),
			}).Error; err != nil {
				return err
			}
			return tx.Model(&current).Updates(map[string]any{"state": "cancelled", "active_user": nil, "version": current.Version + 1}).Error
		})
	}
	for _, i := range items {
		if i.RefundMinor <= 0 || i.RewardSynced {
			continue
		}
		req := walletRefundInvitationSource(c.UserID, i)
		req.RewardVersion = i.RewardVersion
		r, err := WalletRefundInvitation(ctx, "prepare", i.ID, req)
		if err != nil {
			if errors.Is(err, ErrWalletRefundInvitationConflict) {
				return cancelStaleRefund(db, c.ID)
			}
			return DeferKKAIOutboxUntil(time.Now().Add(time.Minute), err)
		}
		if r.Kind == "review" {
			return DeferKKAIOutboxUntil(time.Now().Add(time.Minute), ErrRefundUnavailable)
		}
		if r.State != "prepared" || r.Kind != i.RebateKind || r.BeneficiaryID != i.BeneficiaryID || r.RewardVersion != i.RewardVersion || r.EligibleQuota != i.RewardSourceQuota || r.OriginalOperationID != i.OriginalOperationID || r.RewardID != i.RewardID {
			return cancelStaleRefund(db, c.ID)
		}
	}
	err := refundWriteTransaction(db, func(tx *gorm.DB) error {
		if err := model.LockRefundRow(tx).First(&c, "id = ?", c.ID).Error; err != nil {
			return err
		}
		if c.State != "preparing" || c.CancelRequested {
			return nil
		}
		// Payment rows precede user wallets in payment finalization and invoicing.
		var payments []int
		wallets := []int{c.UserID}
		for _, item := range items {
			if item.TopUpID > 0 {
				payments = append(payments, item.TopUpID)
			}
			if item.RebateKind == "wallet" {
				wallets = append(wallets, item.BeneficiaryID)
			}
		}
		var locked []int
		if len(payments) > 0 {
			if err := model.LockRefundRow(tx).Model(&model.TopUp{}).Where("user_id = ? AND id IN ?", c.UserID, payments).Order("id").Pluck("id", &locked).Error; err != nil {
				return err
			}
			if len(locked) != len(payments) {
				return ErrRefundStale
			}
		}
		if err := model.LockRefundRow(tx).Model(&model.User{}).Where("tenant_id = 0 AND id IN ?", wallets).Order("id").Pluck("id", &locked).Error; err != nil {
			return err
		}
		var actor model.User
		if err := tx.Select("id", "tenant_id", "role", "status").First(&actor, c.ActorID).Error; err != nil {
			return err
		}
		if actor.TenantID != 0 || actor.Status != common.UserStatusEnabled || !authz.Can(actor.Id, actor.Role, authz.WalletRefundManage) {
			return ErrRefundStale
		}
		scope := RefundScope{c.UserID, c.ActorID, actor.Role}
		local, err := localRefundQuote(tx, scope, true)
		if err != nil {
			return err
		}
		if local.localDigest != c.LocalDigest || len(local.Blockers) > 0 {
			return ErrRefundStale
		}
		// Acquire beneficiaries in a stable order while preserving FIFO across their orders.
		byRecipient := append([]model.WalletRefundItem(nil), items...)
		sort.SliceStable(byRecipient, func(a, b int) bool { return byRecipient[a].BeneficiaryID < byRecipient[b].BeneficiaryID })
		for _, i := range byRecipient {
			if i.RebateKind != "wallet" {
				continue
			}
			h, err := model.HoldWalletRefundRewardTx(tx, i.ID, i.BeneficiaryID, i.OriginalOperationID, i.RewardSourceQuota, i.HeldQuota)
			if err != nil {
				return err
			}
			if h.HeldQuota != i.HeldQuota || h.EligibleQuota != i.EligibleQuota {
				return ErrRefundStale
			}
			if h.HeldQuota > 0 {
				if err := recordRefundActivity(tx, i.BeneficiaryID, i, "rebate_hold", -h.HeldQuota, false); err != nil {
					return err
				}
			}
		}
		for _, i := range items {
			if err := model.HoldWalletRefundFundsTx(tx, c.UserID, i.ID, i.LotID, i.ClearQuota); err != nil {
				return err
			}
			if i.RefundMinor > 0 && i.TopUpID > 0 {
				if err := model.HoldInvoiceForWalletRefund(tx, i, c.UserID, common.GetTimestamp()); err != nil {
					return err
				}
			}
			if err := recordRefundActivity(tx, c.UserID, i, "refund_hold", -i.ClearQuota, false); err != nil {
				return err
			}
		}
		return tx.Model(&c).Updates(map[string]any{"state": "processing", "cleared_at": common.GetTimestamp(), "version": c.Version + 1}).Error
	})
	if errors.Is(err, ErrRefundStale) || errors.Is(err, ErrRefundForbidden) || errors.Is(err, model.ErrWalletRefundFunding) || errors.Is(err, model.ErrWalletRefundConflict) || errors.Is(err, gorm.ErrRecordNotFound) {
		return cancelStaleRefund(db, c.ID)
	}
	if err == nil {
		invalidateRefundWallets(c.UserID, items)
	}
	return err
}

func cancelStaleRefund(db *gorm.DB, id string) error {
	return refundWriteTransaction(db, func(tx *gorm.DB) error {
		var c model.WalletRefundCase
		if err := model.LockRefundRow(tx).First(&c, "id = ?", id).Error; err != nil {
			return err
		}
		if c.State != "preparing" {
			return nil
		}
		return requestRefundCancellation(tx, &c)
	})
}
func notifyRefundReward(ctx context.Context, c model.WalletRefundCase, i model.WalletRefundItem, action string) error {
	req := walletRefundInvitationSource(c.UserID, i)
	req.RewardVersion, req.DecisionVersion = i.RewardVersion, i.Version
	req.HeldQuota, req.EligibleQuota, req.EvidenceRef = i.HeldQuota, i.EligibleQuota, i.EvidenceRef
	if c.CancelRequested && c.ClearedAt == nil && action == "release" {
		req.EligibleQuota, req.HeldQuota = 0, 0
		req.EvidenceRef = c.ID + ":prepare-cancel"
	}
	r, err := WalletRefundInvitation(ctx, action, i.ID, req)
	if err != nil {
		return err
	}
	if action == "commit" && r.State != "committed" || action == "release" && r.State != "released" {
		return model.ErrWalletRefundConflict
	}
	return nil
}
func recordRefundActivity(tx *gorm.DB, userID int, i model.WalletRefundItem, kind string, quota int64, money bool) error {
	a := model.WalletRefundActivity{UserID: userID, ItemID: i.ID, Kind: kind, Quota: quota, CreatedAt: common.GetTimestamp()}
	if money {
		a.Currency = i.Currency
		a.Exponent = i.Exponent
		a.AmountMinor = i.RefundMinor
	}
	return tx.Create(&a).Error
}
func invalidateRefundWallets(userID int, items []model.WalletRefundItem) {
	users := map[int]bool{userID: true}
	for _, i := range items {
		if i.BeneficiaryID > 0 {
			users[i.BeneficiaryID] = true
		}
	}
	for id := range users {
		if err := model.InvalidateUserCache(id); err != nil {
			common.SysError("failed to refresh refund wallet cache")
		}
	}
}
