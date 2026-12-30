package model

import (
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// Evidence belongs to one page in one transaction. A requested key remains
// nil if its record is absent. Never cache a prior simulation for posting.
type qualityEvidencePage struct {
	async         map[string]*QualityAsyncFunding
	business      map[string][]QualityBusinessRefund
	verified      map[string]*QualityReview
	proofs        map[string]*QualityDispatchProof
	httpRoutes    map[string]*qualityHTTPRoute
	wallet        *qualityWalletEvidence
	tasks         map[int64]*qualityTaskEvidence
	images        map[int64]*KKAIImageGeneration
	users         map[int]*User
	tokens        map[int]*Token
	receipts      map[string]*QualityBillingReceipt
	members       map[string]*MembershipBillingRecord
	accounts      map[int64]*MembershipAccount
	current       map[int]*MembershipUserState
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
		async:         make(map[string]*QualityAsyncFunding),
		business:      make(map[string][]QualityBusinessRefund),
		verified:      make(map[string]*QualityReview),
		proofs:        make(map[string]*QualityDispatchProof),
		tasks:         make(map[int64]*qualityTaskEvidence),
		images:        make(map[int64]*KKAIImageGeneration),
		users:         make(map[int]*User),
		tokens:        make(map[int]*Token),
		receipts:      make(map[string]*QualityBillingReceipt),
		members:       make(map[string]*MembershipBillingRecord),
		accounts:      make(map[int64]*MembershipAccount),
		current:       make(map[int]*MembershipUserState),
		subscriptions: make(map[int64]*UserSubscription),
		epochs:        make(map[int64]*QualitySubscriptionEpoch),
		reservations:  make(map[string]*SubscriptionPreConsumeRecord),
	}
	var taskCharges []string
	for _, c := range charges {
		if c.TenantID != 0 || !c.GPT && c.ReviewReason != "dispatch_verified" || c.State != "settled" || c.ChargedQuota <= 0 {
			continue
		}
		if c.ReviewReason == "dispatch_verified" {
			p.verified[c.ChargeID] = nil
		}
		if c.ReviewReason == "dispatch_verified" || strings.HasPrefix(c.BusinessKey, "relay:") {
			p.proofs[c.ChargeID] = nil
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
				p.async[c.BusinessKey] = nil
			}
		case "task", "image":
			if c.Source == "subscription" {
				p.async[c.BusinessKey] = nil
			}
			if n, err := strconv.ParseInt(id, 10, 64); err == nil && n > 0 {
				if kind == "task" {
					p.tasks[n] = nil
					taskCharges = append(taskCharges, c.ChargeID)
				} else {
					p.images[n] = nil
				}
			}
		case "membership":
			p.members[id] = nil
		}
		switch c.Source {
		case "membership":
			p.accounts[c.AccountID] = nil
			if preview {
				p.current[c.UserID] = nil
			}
		case "subscription":
			p.subscriptions[c.AccountID] = nil
			p.epochs[c.AccountID] = nil
		}
	}
	if err := loadQualityIndex(tx.Where("tenant_id=0 AND EXISTS (SELECT 1 FROM quality_charges c WHERE c.charge_id=quality_dispatch_proofs.charge_id AND c.attempt=quality_dispatch_proofs.attempt)"), "charge_id", p.proofs, func(p *QualityDispatchProof) string { return p.ChargeID }); err != nil {
		return nil, err
	}
	if err := p.loadLegacyHTTPRoutes(tx, charges); err != nil {
		return nil, err
	}
	if err := loadQualityIndex(tx.Table("quality_reviews AS qr").Where("tenant_id=0 AND state='recheck' AND reason IN ('missing_dispatch','model_unresolved','async_reset') AND end_at_ms>0 AND "+qualityVerifiedReviewerSQL+" AND resolved_at_ms>0 AND evidence<>''"), "charge_id", p.verified, func(r *QualityReview) string { return r.ChargeID }); err != nil {
		return nil, err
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
	wallet, err := loadQualityWalletEvidence(tx, charges, p.users, false)
	if err != nil {
		return nil, err
	}
	p.wallet = wallet
	if err := loadQualityIndex(tx, "request_id", p.reservations, func(r *SubscriptionPreConsumeRecord) string { return r.RequestId }); err != nil {
		return nil, err
	}
	if err := loadQualityIndex(tx.Select("id", "user_id", "status", "end_time", "last_reset_time", "next_reset_time", "amount_used"), "id", p.subscriptions, func(s *UserSubscription) int64 { return int64(s.Id) }); err != nil {
		return nil, err
	}
	if err := loadQualityIndex(tx, "subscription_id", p.epochs, func(e *QualitySubscriptionEpoch) int64 { return int64(e.SubscriptionID) }); err != nil {
		return nil, err
	}
	if err := loadQualityIndex(tx.Where(`tenant_id=0 AND NOT EXISTS (
		SELECT 1 FROM quality_async_fundings newer WHERE newer.tenant_id=0
		AND newer.business_key=quality_async_fundings.business_key AND newer.revision>quality_async_fundings.revision)`), "business_key", p.async, func(row *QualityAsyncFunding) string { return row.BusinessKey }); err != nil {
		return nil, err
	}
	for ids := range slices.Chunk(taskCharges, 500) {
		var rows []QualityBusinessRefund
		if err := tx.Where("charge_id IN ?", ids).Order("id").Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, r := range rows {
			p.business[r.ChargeID] = append(p.business[r.ChargeID], r)
		}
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

// The v1 atomic receipt authenticates the debit and timestamp, but lacks
// transport type. Only the route is taken from the colocated consume log.
// Missing, duplicate or malformed records never upgrade a WebSocket turn.
type qualityHTTPRoute struct {
	RequestID        string
	UserID, TokenID  int
	Quota, CreatedAt int64
	Path             string
	Metadata         string
}

func (r *qualityHTTPRoute) matches(c QualityCharge) bool {
	if r == nil || r.UserID != c.UserID || r.TokenID != c.TokenID || r.Quota != c.ChargedQuota ||
		r.CreatedAt < c.SentAtMS/1000 || r.CreatedAt > c.SettledAtMS/1000+60 {
		return false
	}
	switch r.Path {
	case "/v1/chat/completions", "/v1/responses", "/v1/messages", "/v1/responses/compact", "/v1/completions":
		return true
	}
	return false
}

func (p *qualityEvidencePage) loadLegacyHTTPRoutes(tx *gorm.DB, charges []QualityCharge) error {
	var ids []string
	for _, c := range charges {
		if c.TenantID == 0 && c.GPT && c.State == "settled" && c.ChargedQuota > 0 && strings.HasPrefix(c.BusinessKey, "relay:") && p.proofs[c.ChargeID] == nil {
			ids = append(ids, c.RequestID)
		}
	}
	if len(ids) == 0 || tx.Dialector.Name() != "postgres" {
		return nil
	}
	// Installations with separate or archived logs need audited evidence.
	var logs struct{ Available, UniqueJSON bool }
	if err := tx.Raw(`SELECT to_regclass('logs') IS NOT NULL AS available,
		current_setting('server_version_num')::integer >= 160000 AS unique_json`).Scan(&logs).Error; err != nil || !logs.Available {
		return err
	}
	// PostgreSQL 16 added IS JSON WITH UNIQUE KEYS. Older versions must
	// validate the original (not jsonb-normalized) keys before trusting a path.
	pathColumn := "min(CASE WHEN other IS JSON OBJECT WITH UNIQUE KEYS THEN other::json->>'request_path' END) AS path"
	if !logs.UniqueJSON {
		// Oversized historical metadata stays in review. Bound a 500-row
		// result to at most 8 MiB of metadata, never retaining it on the page.
		pathColumn = "min(CASE WHEN octet_length(other) <= 16384 THEN other END) AS metadata"
	}
	p.httpRoutes = make(map[string]*qualityHTTPRoute, len(ids))
	for batch := range slices.Chunk(ids, 500) {
		var routes []qualityHTTPRoute
		err := tx.Model(&Log{}).Select(`request_id,min(user_id) AS user_id,min(token_id) AS token_id,
			min(quota) AS quota,min(created_at) AS created_at,`+pathColumn).
			Where("type=? AND request_id IN ?", LogTypeConsume, batch).
			Group("request_id").Having("count(*)=1 AND min(tenant_id)=0").Scan(&routes).Error
		if err != nil {
			return err
		}
		for i := range routes {
			if !logs.UniqueJSON {
				var metadata map[string]any
				err := common.UnmarshalStrict([]byte(routes[i].Metadata), &metadata)
				routes[i].Metadata = ""
				if err != nil {
					continue
				}
				routes[i].Path, _ = metadata["request_path"].(string)
			}
			p.httpRoutes[routes[i].RequestID] = &routes[i]
		}
	}
	return nil
}
