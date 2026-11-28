package service

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"math"
	"math/big"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

var (
	ErrRefundStale       = errors.New("refund quote changed")
	ErrRefundUnavailable = errors.New("refund service unavailable")
	ErrRefundInvalid     = errors.New("invalid refund request")
	ErrRefundForbidden   = errors.New("refund access denied")
)

// An original payment can be locked before the case and its other items. A
// transaction waiting on the case must see another item's committed decision.
func refundWriteTransaction(db *gorm.DB, fn func(*gorm.DB) error) error {
	switch db.Dialector.Name() {
	case "postgres", "mysql":
		return db.Transaction(fn, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	default:
		return db.Transaction(fn)
	}
}

// Admissions can be paused while the worker and finance finish existing cases.
func WalletRefundNewEnabled(ctx context.Context) bool {
	if !common.GetEnvOrDefaultBool("WALLET_REFUND_NEW_ENABLED", false) || !model.WalletRefundTrackingEnabled() || model.DB == nil {
		return false
	}
	tx := model.DB.WithContext(ctx)
	if enabled, err := model.WalletRefundEnrollmentEnabled(tx); err != nil || !enabled {
		return false
	}
	var option model.Option
	// A serving instance may not have refreshed its local options yet.
	err := tx.Where(&model.Option{Key: model.WalletRefundNewEnabledOption}).Limit(1).Find(&option).Error
	return err == nil && option.Value == "true"
}

type RefundScope struct{ UserID, ActorID, Role int }
type RefundBlocker struct {
	Code    string `json:"code"`
	TopUpID int    `json:"top_up_id,omitempty"`
	TradeNo string `json:"trade_no,omitempty"`
}
type RefundRebateSummary struct {
	Eligible int64 `json:"eligible_quota,string"`
	Held     int64 `json:"held_quota,string"`
	Waived   int64 `json:"waived_quota,string"`
}
type RefundItemView struct {
	model.WalletRefundItem
	RedemptionID       int                          `json:"redemption_id,omitempty"`
	CreditedQuota      int64                        `json:"credited_quota,string,omitempty"`
	RedemptionEstimate *WalletRefundRedemptionPrice `json:"redemption_estimate,omitempty"`
	Paid               *dto.WalletMoney             `json:"paid"`
	Occupied           *dto.WalletMoney             `json:"occupied"`
	Refund             *dto.WalletMoney             `json:"refund"`
	AllowedActions     []string                     `json:"allowed_actions"`
}
type RefundQuote struct {
	Digest                   string                              `json:"quote_digest"`
	Token                    string                              `json:"quote_token"`
	ExpiresAt                int64                               `json:"expires_at"`
	Confirmable              bool                                `json:"confirmable"`
	Blockers                 []RefundBlocker                     `json:"blockers"`
	ClearQuota               int64                               `json:"clear_quota,string"`
	WalletBalanceQuota       int64                               `json:"wallet_balance_quota,string"`
	HistoricalOrders         []model.WalletRefundHistoricalOrder `json:"historical_orders,omitempty"`
	RedemptionEstimateTotals []dto.WalletMoney                   `json:"redemption_estimate_totals,omitempty"`
	legacyLots               []model.WalletRefundFundingLot
	CashTotals               []dto.WalletMoney   `json:"cash_totals"`
	Items                    []RefundItemView    `json:"items"`
	Summary                  RefundRebateSummary `json:"rebate_summary"`
	localDigest              string
}
type walletRefundClaims struct {
	Purpose     string
	Actor, User int
	Digest      string
	Expires     int64
}

func refundDigest(value any) (string, error) {
	b, err := common.Marshal(value)
	if err != nil {
		return "", err
	}
	v := sha256.Sum256(b)
	return hex.EncodeToString(v[:]), nil
}

func refundTotals(items []RefundItemView, paidOnly bool) []dto.WalletMoney {
	type key struct {
		currency string
		exponent int
	}
	sums := make(map[key]*big.Int)
	for _, i := range items {
		if i.RefundMinor <= 0 || paidOnly && i.State != "refunded" {
			continue
		}
		k := key{i.Currency, i.Exponent}
		if sums[k] == nil {
			sums[k] = new(big.Int)
		}
		sums[k].Add(sums[k], big.NewInt(i.RefundMinor))
	}
	out := make([]dto.WalletMoney, 0, len(sums))
	for k, v := range sums {
		out = append(out, dto.WalletMoney{Currency: k.currency, Exponent: k.exponent, AmountMinor: v.String()})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Currency == out[j].Currency {
			return out[i].Exponent < out[j].Exponent
		}
		return out[i].Currency < out[j].Currency
	})
	return out
}

func refundItemView(i model.WalletRefundItem) RefundItemView {
	view := RefundItemView{WalletRefundItem: i, Paid: model.WalletRefundMoney(i.PaidMinor, i.Currency, i.Exponent), Occupied: model.WalletRefundMoney(i.OccupiedMinor, i.Currency, i.Exponent), Refund: model.WalletRefundMoney(i.RefundMinor, i.Currency, i.Exponent), AllowedActions: []string{}}
	if i.SourceKind == "redemption" && i.TopUpID == 0 && i.Currency == "CNY" && i.PriceNumerator > 0 && i.PriceDenominator > 0 {
		view.Paid = nil
		suffix, _ := strings.CutPrefix(i.TransactionID, "redemption:")
		view.RedemptionID, _ = strconv.Atoi(suffix)
		view.CreditedQuota = i.ClearQuota + i.ConsumedQuota
		product := new(big.Int).Mul(big.NewInt(i.ConsumedQuota), big.NewInt(i.PriceNumerator))
		usage, remainder := new(big.Int), new(big.Int)
		usage.QuoRem(product, big.NewInt(i.PriceDenominator), remainder)
		if remainder.Sign() != 0 {
			usage.Add(usage, big.NewInt(1))
		}
		view.RedemptionEstimate = &WalletRefundRedemptionPrice{
			OnlinePrice:  *model.WalletRefundMoney(i.PaidMinor, i.Currency, i.Exponent),
			RegularUsage: dto.WalletMoney{Currency: i.Currency, Exponent: i.Exponent, AmountMinor: usage.String()},
			Refund:       *view.Refund,
		}
	}
	return view
}

// All prerequisite wallet facts are read from one primary transaction. Reward HTTP calls follow it.
func localRefundQuote(tx *gorm.DB, scope RefundScope, lock bool) (*RefundQuote, error) {
	var target model.User
	if err := tx.Select("id", "role", "tenant_id", "group", "inviter_id").Where("id = ? AND tenant_id = 0", scope.UserID).First(&target).Error; err != nil {
		return nil, err
	}
	if scope.Role < common.RoleAdminUser || target.Role >= scope.Role && scope.Role != common.RoleRootUser {
		return nil, ErrRefundForbidden
	}
	f, err := model.WalletRefundFundingQuoteTx(tx, scope.UserID, lock)
	if err != nil {
		return nil, err
	}
	q := RefundQuote{ClearQuota: max(f.Quota, 0), WalletBalanceQuota: f.Quota, Items: []RefundItemView{}, Blockers: []RefundBlocker{}}
	if f.Version == 0 && slices.Contains(f.Blockers, "FUNDING_HISTORY_UNVERIFIED") {
		q.legacyLots, err = model.WalletRefundLegacyEpayLotsTx(tx, scope.UserID, lock)
		if err != nil {
			return nil, err
		}
		if len(q.legacyLots) > 0 {
			f.Lots = q.legacyLots
			f.Blockers = slices.DeleteFunc(f.Blockers, func(code string) bool { return code == "FUNDING_HISTORY_UNVERIFIED" })
		} else {
			q.HistoricalOrders, err = model.WalletRefundHistoricalReviewTx(tx, scope.UserID)
			if err != nil {
				return nil, err
			}
		}
	}
	verifiedCodes := f.RedemptionIDs
	prices := walletRefundRedemptionPrices(target.Group, f.Lots, verifiedCodes)
	for _, lot := range f.Lots {
		if verifiedCodes[lot.ID] > 0 && lot.AvailableQuota > 0 && prices[lot.ID] == nil {
			f.Blockers = append(f.Blockers, "FUNDING_EVIDENCE_MISSING")
			break
		}
	}
	for _, b := range f.Blockers {
		q.Blockers = append(q.Blockers, RefundBlocker{Code: b})
	}
	for _, order := range q.HistoricalOrders {
		for _, code := range order.Blockers {
			q.Blockers = append(q.Blockers, RefundBlocker{Code: code, TopUpID: order.TopUpID, TradeNo: order.TradeNo})
		}
	}
	orderIDs := make([]int, 0, len(f.Lots))
	for _, lot := range f.Lots {
		if lot.TopUpID > 0 && (lot.AvailableQuota > 0 || len(q.legacyLots) > 0) {
			orderIDs = append(orderIDs, lot.TopUpID)
		}
	}
	payments, err := model.WalletRefundQuotePaymentsTx(tx, scope.UserID, orderIDs, lock)
	if err != nil {
		return nil, err
	}
	// A payment can fund only one source batch in this release.
	seen := map[int]bool{}
	for _, lot := range f.Lots {
		if lot.AvailableQuota <= 0 && len(q.legacyLots) == 0 {
			continue
		}
		i := model.WalletRefundItem{TopUpID: lot.TopUpID, LotID: lot.ID, CompletedAt: lot.CompletedAt, SourceKind: lot.SourceKind, ClearQuota: lot.AvailableQuota, ConsumedQuota: lot.ConsumedQuota, PriceNumerator: lot.PriceNumerator, PriceDenominator: lot.PriceDenominator, RebateKind: "none"}
		if lot.TopUpID > 0 {
			if seen[lot.TopUpID] {
				q.Blockers = append(q.Blockers, RefundBlocker{Code: "AMBIGUOUS_PAYMENT", TopUpID: lot.TopUpID})
			}
			seen[lot.TopUpID] = true
			facts := payments[lot.TopUpID]
			r := facts.Receipt
			i.TradeNo = facts.TradeNo
			if r.TopUpID == nil {
				q.Blockers = append(q.Blockers, RefundBlocker{Code: "UNKNOWN_PAYMENT", TopUpID: lot.TopUpID, TradeNo: facts.TradeNo})
			} else {
				i.Provider, i.ProviderAccount, i.Environment, i.TransactionID = r.Provider, r.ProviderAccountRef, r.ProviderEnvironment, r.TransactionID
				i.Currency, i.Exponent, i.PaidMinor = r.Currency, r.CurrencyExponent, r.AmountMinor
				i.EvidenceThroughID = facts.EvidenceThroughID
				i.OccupiedMinor = facts.OccupiedMinor
				if facts.InFlight {
					q.Blockers = append(q.Blockers, RefundBlocker{Code: "REFUND_IN_FLIGHT", TopUpID: lot.TopUpID})
				}
				i.RefundMinor, err = model.WalletRefundCashMinor(i.PaidMinor, i.ConsumedQuota, i.PriceNumerator, i.PriceDenominator, i.OccupiedMinor)
				if err != nil {
					q.Blockers = append(q.Blockers, RefundBlocker{Code: "MISSING_BASE_PRICE", TopUpID: lot.TopUpID, TradeNo: facts.TradeNo})
				}
			}
		}
		if price := prices[lot.ID]; price != nil && verifiedCodes[lot.ID] > 0 {
			i.SourceKind, i.Provider = "redemption", model.PaymentProviderRedemption
			i.TransactionID = "redemption:" + strconv.Itoa(verifiedCodes[lot.ID])
			i.Currency, i.Exponent = price.Refund.Currency, price.Refund.Exponent
			i.RefundMinor, i.PaidMinor = price.RefundMinor, price.OnlineMinor
			i.PriceNumerator, i.PriceDenominator = price.PriceNumerator, price.PriceDenominator
			if i.RefundMinor > 0 {
				i.RewardSynced, err = walletRefundRedemptionNoInviterTx(tx, scope.UserID, target.InviterId, lot, verifiedCodes[lot.ID])
				if err != nil {
					return nil, err
				}
			}
		}
		q.Items = append(q.Items, refundItemView(i))
	}
	sort.Slice(q.Items, func(a, b int) bool {
		i, j := q.Items[a], q.Items[b]
		if i.CompletedAt != j.CompletedAt {
			return i.CompletedAt < j.CompletedAt
		}
		if i.TopUpID != j.TopUpID {
			return i.TopUpID < j.TopUpID
		}
		return i.LotID < j.LotID
	})
	q.CashTotals = refundTotals(q.Items, false)
	evidenceVersions := make([]int64, 0, len(q.Items))
	redemptionTotal := new(big.Int)
	hasRedemption := false
	for _, item := range q.Items {
		evidenceVersions = append(evidenceVersions, item.EvidenceThroughID)
		if item.SourceKind == "redemption" && item.RedemptionEstimate != nil {
			redemptionTotal.Add(redemptionTotal, big.NewInt(item.RefundMinor))
			hasRedemption = true
		}
	}
	if hasRedemption {
		q.RedemptionEstimateTotals = []dto.WalletMoney{{Currency: "CNY", Exponent: 2, AmountMinor: redemptionTotal.String()}}
	}
	q.localDigest, err = refundDigest([]any{scope.UserID, f.Version, f.Lots, q.Items, q.Blockers, evidenceVersions})
	return &q, err
}

func WalletAdminRefundQuote(ctx context.Context, scope RefundScope) (*RefundQuote, error) {
	var q *RefundQuote
	err := model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error { var e error; q, e = localRefundQuote(tx, scope, false); return e })
	if err != nil {
		return nil, err
	}
	prior := map[int]int64{}
	for n := range q.Items {
		i := &q.Items[n]
		if i.RefundMinor <= 0 || i.RewardSynced {
			continue
		}
		r, e := WalletRefundInvitation(ctx, "preview", "", walletRefundInvitationSource(scope.UserID, i.WalletRefundItem))
		if e != nil || r.Kind == "review" {
			q.Blockers = append(q.Blockers, RefundBlocker{Code: "REBATE_UNCERTAIN", TopUpID: i.TopUpID})
			continue
		}
		i.RebateKind, i.BeneficiaryID, i.RewardVersion, i.OriginalOperationID, i.RewardID = r.Kind, r.BeneficiaryID, r.RewardVersion, r.OriginalOperationID, r.RewardID
		i.RewardSourceQuota = r.EligibleQuota
		if r.Kind == "wallet" {
			if r.BeneficiaryID == scope.UserID {
				return nil, ErrRefundInvalid
			}
			var held, eligible int64
			e = model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
				h, e := model.QuoteWalletRefundRewardTx(tx, r.BeneficiaryID, r.OriginalOperationID, r.EligibleQuota, prior[r.BeneficiaryID])
				if e == nil {
					held, eligible = h.HeldQuota, h.EligibleQuota
				}
				return e
			})
			if e != nil {
				q.Blockers = append(q.Blockers, RefundBlocker{Code: "REBATE_UNCERTAIN", TopUpID: i.TopUpID})
				continue
			}
			i.EligibleQuota, i.HeldQuota, i.WaivedQuota = eligible, held, eligible-held
			if eligible > math.MaxInt64-q.Summary.Eligible {
				return nil, ErrRefundInvalid
			}
			prior[r.BeneficiaryID] += held
			q.Summary.Eligible += eligible
			q.Summary.Held += held
			q.Summary.Waived += eligible - held
		}
	}
	q.Confirmable = len(q.Blockers) == 0 && len(q.CashTotals) > 0
	if len(q.Blockers) == 0 && (len(q.legacyLots) > 0 || len(q.RedemptionEstimateTotals) > 0) && len(q.CashTotals) == 0 {
		// This historical policy accepts only verified CNY originals. A
		// fully priced zero quote is informative but cannot authorize payment.
		q.CashTotals = []dto.WalletMoney{*model.WalletRefundMoney(0, "CNY", 2)}
	}
	if !q.Confirmable {
		q.ClearQuota = 0
	}
	// Private binding fields are included even though they are not exposed by the DTO.
	binding := []any{q.localDigest, q.Summary}
	for _, i := range q.Items {
		binding = append(binding, []any{i.TopUpID, i.BeneficiaryID, i.RewardVersion, i.OriginalOperationID, i.RewardID, i.RewardSourceQuota, i.RebateKind, i.HeldQuota})
	}
	q.Digest, err = refundDigest(binding)
	if err != nil {
		return nil, err
	}
	if q.Confirmable {
		q.ExpiresAt = time.Now().Add(5 * time.Minute).Unix()
		q.Token, err = SignWalletQuote(walletRefundClaims{"admin-wallet-refund-v1", scope.ActorID, scope.UserID, q.Digest, q.ExpiresAt})
	}
	return q, err
}

func RefundTokenDigest(token string, scope RefundScope, checkExpiry bool) (string, error) {
	var c walletRefundClaims
	if VerifyWalletQuote(token, &c) != nil || c.Purpose != "admin-wallet-refund-v1" || c.Actor != scope.ActorID || c.User != scope.UserID || len(c.Digest) != 64 || checkExpiry && c.Expires <= common.GetTimestamp() {
		return "", ErrRefundStale
	}
	return c.Digest, nil
}

type RefundDetail struct {
	model.WalletRefundCase
	Items          []RefundItemView  `json:"items"`
	CashTotals     []dto.WalletMoney `json:"cash_totals"`
	PaidTotals     []dto.WalletMoney `json:"paid_totals"`
	AllowedActions []string          `json:"allowed_actions"`
	RebateSync     string            `json:"rebate_sync"`
	InvoiceState   string            `json:"invoice_state"`
}

func WalletRefundDetail(db *gorm.DB, userID int, id string) (*RefundDetail, error) {
	var d RefundDetail
	if err := db.Where("user_id = ? AND id = ?", userID, id).First(&d.WalletRefundCase).Error; err != nil {
		return nil, err
	}
	var items []model.WalletRefundItem
	if err := db.Where("case_id = ?", id).Order("completed_at,top_up_id,id").Find(&items).Error; err != nil {
		return nil, err
	}
	d.Items = make([]RefundItemView, 0, len(items))
	d.AllowedActions = []string{}
	d.RebateSync = "complete"
	d.InvoiceState = "none"
	if d.State == "preparing" && !d.CancelRequested {
		d.AllowedActions = []string{"cancel-prepare"}
	}
	for _, i := range items {
		v := refundItemView(i)
		if d.State == "processing" {
			switch i.State {
			case "pending":
				v.AllowedActions = []string{"claim", "cancel"}
			case "claimed", "unknown":
				v.AllowedActions = []string{"claim", "receipt", "cancel"}
			}
		}
		if i.RefundMinor > 0 && !i.RewardSynced {
			d.RebateSync = "pending"
		}
		d.Items = append(d.Items, v)
	}
	d.CashTotals = refundTotals(d.Items, false)
	d.PaidTotals = refundTotals(d.Items, true)
	if d.ClearedAt != nil && db.Migrator().HasTable(&model.InvoiceRequestItem{}) {
		var count int64
		var trades []string
		for _, i := range d.Items {
			if i.RefundMinor > 0 && i.TopUpID > 0 {
				trades = append(trades, i.TradeNo)
			}
		}
		if err := db.Model(&model.InvoiceRequestItem{}).Where("tenant_id = 0 AND user_id = ? AND order_no IN ?", userID, trades).Count(&count).Error; err != nil {
			return nil, err
		}
		if count > 0 {
			d.InvoiceState = "finance_review"
		}
	}
	return &d, nil
}
func refundCommandKey(scope RefundScope, action, key string) string {
	v, _ := refundDigest([]any{scope.UserID, scope.ActorID, action, key})
	return v
}

func WalletRefundReplay(db *gorm.DB, scope RefundScope, key, action, hash string) (string, error) {
	var command model.WalletRefundCommand
	if err := db.Where("key_hash = ?", refundCommandKey(scope, action, key)).First(&command).Error; err != nil {
		return "", err
	}
	if hash != "" && hash != command.RequestHash {
		return "", model.ErrWalletRefundConflict
	}
	return command.CaseID, nil
}
func refundConfirmHash(quoteDigest, reason string) string {
	v, _ := refundDigest([]string{quoteDigest, reason})
	return v
}

func ReplayWalletRefundConfirmation(db *gorm.DB, scope RefundScope, key, token, reason string) (string, error) {
	digest, err := RefundTokenDigest(token, scope, false)
	if err != nil {
		return "", err
	}
	id, err := WalletRefundReplay(db, scope, key, "confirm", refundConfirmHash(digest, reason))
	if errors.Is(err, model.ErrWalletRefundConflict) {
		// Older accepted commands were bound to the full token, including expiry.
		return WalletRefundReplay(db, scope, key, "confirm", refundConfirmHash(token, reason))
	}
	return id, err
}
