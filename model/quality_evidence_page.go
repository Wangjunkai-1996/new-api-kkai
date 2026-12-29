package model

import (
	"slices"
	"strconv"
	"strings"

	"gorm.io/gorm"
)

// Evidence belongs to one page in one transaction. A requested key remains
// nil if its record is absent. Never cache a prior simulation for posting.
type qualityEvidencePage struct {
	tasks         map[int64]*qualityTaskEvidence
	images        map[int64]*KKAIImageGeneration
	users         map[int]*User
	tokens        map[int]*Token
	receipts      map[string]*QualityBillingReceipt
	members       map[string]*MembershipBillingRecord
	accounts      map[int64]*MembershipAccount
	current       map[int]*MembershipUserState
	funding       map[int]*WalletRefundFundingAccount
	usages        map[string]*WalletRefundUsage
	splits        map[string][]WalletRefundUsageAllocation
	lots          map[int64]*WalletRefundFundingLot
	subscriptions map[int64]*UserSubscription
	epochs        map[int64]*QualitySubscriptionEpoch
	reservations  map[string]*SubscriptionPreConsumeRecord
}

// Bound SQL parameters independently of the number of lots in a payment.
func loadQualityIndex[K comparable, T any](q *gorm.DB, field string, index map[K]*T, key func(*T) K) error {
	ids := make([]K, 0, len(index))
	for k := range index {
		ids = append(ids, k)
	}
	for batch := range slices.Chunk(ids, 500) {
		var rows []T
		if err := q.Session(&gorm.Session{}).Where(field+" IN ?", batch).Find(&rows).Error; err != nil {
			return err
		}
		for i := range rows {
			index[key(&rows[i])] = &rows[i]
		}
	}
	return nil
}

func loadQualityEvidence(tx *gorm.DB, charges []QualityCharge, preview bool) (*qualityEvidencePage, error) {
	p := &qualityEvidencePage{
		tasks:         make(map[int64]*qualityTaskEvidence),
		images:        make(map[int64]*KKAIImageGeneration),
		users:         make(map[int]*User),
		tokens:        make(map[int]*Token),
		receipts:      make(map[string]*QualityBillingReceipt),
		members:       make(map[string]*MembershipBillingRecord),
		accounts:      make(map[int64]*MembershipAccount),
		current:       make(map[int]*MembershipUserState),
		funding:       make(map[int]*WalletRefundFundingAccount),
		usages:        make(map[string]*WalletRefundUsage),
		splits:        make(map[string][]WalletRefundUsageAllocation),
		lots:          make(map[int64]*WalletRefundFundingLot),
		subscriptions: make(map[int64]*UserSubscription),
		epochs:        make(map[int64]*QualitySubscriptionEpoch),
		reservations:  make(map[string]*SubscriptionPreConsumeRecord),
	}
	tracking := WalletRefundTrackingEnabled()
	for _, c := range charges {
		if c.TenantID != 0 || !c.GPT || c.State != "settled" || c.ChargedQuota <= 0 {
			continue
		}
		p.users[c.UserID] = nil
		if c.TokenID > 0 {
			p.tokens[c.TokenID] = nil
		}
		kind, id, _ := strings.Cut(c.BusinessKey, ":")
		switch kind {
		case "relay", "realtime":
			p.receipts[c.BusinessKey] = nil
			if c.Source == "subscription" && kind == "relay" {
				p.reservations[c.RequestID] = nil
			}
		case "task", "image":
			if n, err := strconv.ParseInt(id, 10, 64); err == nil && n > 0 {
				if kind == "task" {
					p.tasks[n] = nil
				} else {
					p.images[n] = nil
				}
			}
		case "membership":
			p.members[id] = nil
		}
		switch c.Source {
		case "wallet":
			if tracking {
				if c.Tracked {
					p.usages[c.WalletUsageID] = nil
				} else {
					p.funding[c.UserID] = nil
				}
			}
		case "membership":
			p.accounts[c.AccountID] = nil
			if preview {
				p.current[c.UserID] = nil
			}
		case "subscription":
			p.subscriptions[c.AccountID] = nil
			if preview {
				p.epochs[c.AccountID] = nil
			}
		}
	}
	if err := loadQualityIndex(tx.Select("id", "quota").Where("tenant_id=0"), "id", p.users, func(u *User) int { return u.Id }); err != nil {
		return nil, err
	}
	if err := loadQualityIndex(tx.Unscoped().Select("id", "user_id", "tenant_id"), "id", p.tokens, func(t *Token) int { return t.Id }); err != nil {
		return nil, err
	}
	if err := loadQualityIndex(tx.Where("tenant_id=0"), "business_key", p.receipts, func(r *QualityBillingReceipt) string { return r.BusinessKey }); err != nil {
		return nil, err
	}
	if err := loadQualityIndex(tx.Select("request_id", "user_id", "state", "charged_quota", "source", "account_id", "token_id", "group_key"), "request_id", p.members, func(r *MembershipBillingRecord) string { return r.RequestID }); err != nil {
		return nil, err
	}
	if err := loadQualityIndex(tx.Select("id", "user_id", "expires_at", "status", "amount_used"), "id", p.accounts, func(a *MembershipAccount) int64 { return a.ID }); err != nil {
		return nil, err
	}
	if err := loadQualityIndex(tx.Select("user_id", "current_account_id"), "user_id", p.current, func(s *MembershipUserState) int { return s.UserID }); err != nil {
		return nil, err
	}
	if err := loadQualityIndex(tx.Select("user_id"), "user_id", p.funding, func(a *WalletRefundFundingAccount) int { return a.UserID }); err != nil {
		return nil, err
	}
	if err := loadQualityIndex(tx, "request_id", p.usages, func(u *WalletRefundUsage) string { return u.RequestID }); err != nil {
		return nil, err
	}
	if len(p.usages) > 0 {
		ids := make([]string, 0, len(p.usages))
		for id := range p.usages {
			ids = append(ids, id)
		}
		var splits []WalletRefundUsageAllocation
		if err := tx.Where("request_id IN ? AND quota>0", ids).Find(&splits).Error; err != nil {
			return nil, err
		}
		for _, s := range splits {
			p.splits[s.RequestID] = append(p.splits[s.RequestID], s)
			p.lots[s.LotID] = nil
		}
		if err := loadQualityIndex(tx, "id", p.lots, func(l *WalletRefundFundingLot) int64 { return l.ID }); err != nil {
			return nil, err
		}
	}
	if err := loadQualityIndex(tx, "request_id", p.reservations, func(r *SubscriptionPreConsumeRecord) string { return r.RequestId }); err != nil {
		return nil, err
	}
	if err := loadQualityIndex(tx.Select("id", "user_id", "status", "end_time", "next_reset_time", "amount_used"), "id", p.subscriptions, func(s *UserSubscription) int64 { return int64(s.Id) }); err != nil {
		return nil, err
	}
	if err := loadQualityIndex(tx, "subscription_id", p.epochs, func(e *QualitySubscriptionEpoch) int64 { return int64(e.SubscriptionID) }); err != nil {
		return nil, err
	}
	if len(p.tasks) > 0 {
		// Only billing columns leave the database. Never load the private
		// request, credential or response into a simulation page.
		field := qualityJSONField(tx)
		columns := []string{"id", "user_id", "status", "quota"}
		for _, name := range []string{"billing_state", "billing_source", "token_id", "subscription_id", "token_quota"} {
			columns = append(columns, field("private_data", name)+" AS "+name)
		}
		q := tx.Model(&Task{}).Select(strings.Join(columns, ",")).Where("tenant_id=0")
		if err := loadQualityIndex(q, "id", p.tasks, func(r *qualityTaskEvidence) int64 { return r.ID }); err != nil {
			return nil, err
		}
	}
	if err := loadQualityIndex(tx.Select("id", "user_id", "billing_state", "final_quota", "billing_source", "subscription_id"), "id", p.images, func(r *KKAIImageGeneration) int64 { return r.ID }); err != nil {
		return nil, err
	}
	return p, nil
}

type qualityTaskEvidence struct {
	ID                          int64
	UserID                      int
	Status                      TaskStatus
	Quota                       int64
	BillingState, BillingSource string
	TokenID                     int
	SubscriptionID, TokenQuota  int64
}
