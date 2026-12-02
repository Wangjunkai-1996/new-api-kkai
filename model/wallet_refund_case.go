package model

import (
	"errors"
	"math"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/dto"
	"gorm.io/gorm"
)

var ErrWalletRefundConflict = errors.New("refund state changed")
var ErrWalletRefundEvidence = errors.New("refund evidence does not match payment")

// WalletRefundFeeBPS is the immutable rate for the second wallet refund policy.
const WalletRefundFeeBPS = 300

// WalletRefundFeeCasePrefix distinguishes fee-bearing cases from wr_ cases
// accepted before this policy. Both use the same persistent schema.
const WalletRefundFeeCasePrefix = "wr2_"

// WalletRefundFeeMinor rounds the fee half up per payout in the original
// currency's minor unit. Split the product to avoid int64 overflow.
func WalletRefundFeeMinor(gross int64) int64 {
	if gross <= 0 {
		return 0
	}
	return gross/10000*WalletRefundFeeBPS + (gross%10000*WalletRefundFeeBPS+5000)/10000
}

type WalletRefundCase struct {
	ID              string `gorm:"primaryKey;type:varchar(48)" json:"refund_id"`
	UserID          int    `gorm:"not null;index" json:"user_id"`
	ActiveUser      *int   `gorm:"uniqueIndex" json:"-"`
	ActorID         int    `json:"actor_id"`
	State           string `gorm:"type:varchar(32);not null;index" json:"state"`
	Version         int64  `json:"version"`
	Reason          string `gorm:"type:text" json:"reason"`
	QuoteDigest     string `gorm:"type:char(64)" json:"-"`
	LocalDigest     string `gorm:"type:char(64)" json:"-"`
	ClearQuota      int64  `json:"clear_quota,string"`
	CancelRequested bool   `json:"cancel_requested"`
	CreatedAt       int64  `json:"created_at"`
	ClearedAt       *int64 `json:"cleared_at"`
}

type WalletRefundItem struct {
	ID                  string `gorm:"type:varchar(48);primaryKey" json:"item_id"`
	CaseID              string `gorm:"type:varchar(48);index;not null" json:"-"`
	TopUpID             int    `gorm:"index" json:"top_up_id"`
	LotID               int64  `json:"-"`
	TradeNo             string `gorm:"type:varchar(255);index" json:"trade_no"`
	Provider            string `gorm:"type:varchar(50)" json:"provider"`
	ProviderAccount     string `gorm:"type:varchar(128)" json:"provider_account"`
	Environment         string `gorm:"type:varchar(32)" json:"environment"`
	TransactionID       string `gorm:"type:varchar(255)" json:"transaction_id"`
	CompletedAt         int64  `json:"completed_at"`
	SourceKind          string `gorm:"type:varchar(32)" json:"source_kind"`
	ClearQuota          int64  `json:"clear_quota,string"`
	ConsumedQuota       int64  `json:"consumed_quota,string"`
	PriceNumerator      int64  `json:"price_numerator,string"`
	PriceDenominator    int64  `json:"price_denominator,string"`
	Currency            string `gorm:"type:varchar(8)" json:"-"`
	Exponent            int    `json:"-"`
	PaidMinor           int64  `json:"-"`
	OccupiedMinor       int64  `json:"-"`
	RefundMinor         int64  `json:"-"`
	State               string `gorm:"type:varchar(32);index" json:"state"`
	Version             int64  `json:"version"`
	ClaimedBy           int    `json:"claimed_by"`
	ClaimedAt           int64  `json:"-"`
	LastUncertainAt     int64  `json:"-"`
	EvidenceThroughID   int64  `json:"-"`
	EvidenceRef         string `gorm:"type:varchar(255)" json:"evidence_ref"`
	RebateKind          string `gorm:"type:varchar(20)" json:"rebate_kind"`
	RewardVersion       string `gorm:"type:varchar(128)" json:"-"`
	RewardID            int64  `json:"-"`
	RewardSourceQuota   int64  `json:"-"`
	OriginalOperationID string `gorm:"type:varchar(128)" json:"-"`
	BeneficiaryID       int    `json:"-"`
	EligibleQuota       int64  `json:"eligible_quota,string"`
	HeldQuota           int64  `json:"held_quota,string"`
	WaivedQuota         int64  `json:"waived_quota,string"`
	RewardSynced        bool   `json:"reward_synced"`
}

// CanRegisterPayout limits the initiator's one-click action to an unambiguous
// payment. Handoffs and uncertain attempts use the receipt reconciliation flow.
func (item WalletRefundItem) CanRegisterPayout(actorID int) bool {
	return item.RefundMinor > 0 && item.LastUncertainAt == 0 &&
		(item.State == "pending" && item.ClaimedBy == 0 || item.State == "claimed" && item.ClaimedBy == actorID)
}

// The persisted original cash, usage price and prior occupancy fix the gross
// amount at approval. Check it against the actual payout stored on the item.
func (item WalletRefundItem) SnapshotGross() (int64, error) {
	gross, err := WalletRefundCashMinor(item.PaidMinor, item.ConsumedQuota, item.PriceNumerator, item.PriceDenominator, item.OccupiedMinor)
	if err != nil {
		return 0, err
	}
	net := gross
	if strings.HasPrefix(item.CaseID, WalletRefundFeeCasePrefix) {
		net -= WalletRefundFeeMinor(gross)
	}
	if net != item.RefundMinor {
		return 0, ErrWalletRefundEvidence
	}
	return gross, nil
}

// WalletRefundSettledFees totals fees retained on earlier successful payouts.
// Channel evidence and invoicing count only the cash actually transferred.
// Callers supply one batch of the original payments they are reading.
func WalletRefundSettledFees(tx *gorm.DB, topUpIDs []int) (map[int]int64, error) {
	var paid []WalletRefundItem
	err := tx.Select("case_id", "top_up_id", "paid_minor", "occupied_minor", "refund_minor", "consumed_quota", "price_numerator", "price_denominator").
		Where("top_up_id IN ? AND state = ?", topUpIDs, "refunded").Find(&paid).Error
	if err != nil {
		return nil, err
	}
	fees := make(map[int]int64)
	for _, item := range paid {
		if !strings.HasPrefix(item.CaseID, WalletRefundFeeCasePrefix) {
			continue
		}
		gross, err := item.SnapshotGross()
		if err != nil {
			return nil, err
		}
		fee := gross - item.RefundMinor
		if fee > math.MaxInt64-fees[item.TopUpID] {
			return nil, ErrWalletRefundEvidence
		}
		fees[item.TopUpID] += fee
	}
	return fees, nil
}

type WalletRefundCommand struct {
	Observation string `gorm:"type:text"`
	KeyHash     string `gorm:"type:char(64);primaryKey"`
	RequestHash string `gorm:"type:char(64);not null"`
	CaseID      string `gorm:"type:varchar(48);index"`
	ActorID     int
	Action      string `gorm:"type:varchar(32)"`
	Reason      string `gorm:"type:text"`
	EvidenceRef string `gorm:"type:varchar(255)"`
	ItemID      string `gorm:"type:varchar(48)"`
	CreatedAt   int64
}

type WalletRefundEvidence struct {
	ID               int64  `gorm:"primaryKey"`
	UserID           int    `gorm:"index"`
	TopUpID          int    `gorm:"index"`
	EventKey         string `gorm:"type:char(64);uniqueIndex"`
	ExternalKey      string `gorm:"type:char(64);index"`
	Kind             string `gorm:"type:varchar(32)"`
	ActorID          int
	Currency         string `gorm:"type:varchar(8)"`
	AmountMinor      int64
	EvidenceRef      string `gorm:"type:varchar(255)"`
	ProviderRefundID string `gorm:"type:varchar(191)"`
	Reason           string `gorm:"type:text"`
	ObservedAt       int64
	CreatedAt        int64
}

type WalletRefundActivity struct {
	ID          int64  `gorm:"primaryKey" json:"id,string"`
	UserID      int    `gorm:"not null;index" json:"-"`
	ItemID      string `gorm:"type:varchar(48)" json:"-"`
	Kind        string `gorm:"type:varchar(32)" json:"kind"`
	Quota       int64  `json:"quota,string"`
	AmountMinor int64  `json:"-"`
	Currency    string `gorm:"type:varchar(8)" json:"-"`
	Exponent    int    `json:"-"`
	CreatedAt   int64  `json:"created_at"`
}

func WalletRefundCaseSchemaModels() []any {
	return []any{&WalletRefundCase{}, &WalletRefundItem{}, &WalletRefundCommand{}, &WalletRefundEvidence{}, &WalletRefundActivity{}}
}

func WalletRefundMoney(minor int64, currency string, exponent int) *dto.WalletMoney {
	if currency == "" {
		return nil
	}
	return &dto.WalletMoney{Currency: currency, AmountMinor: strconv.FormatInt(minor, 10), Exponent: exponent}
}

// WalletRefundPayment returns the exact original transaction and refuses ambiguous receipts.
func WalletRefundPayment(tx *gorm.DB, userID, topUpID int, now int64, lock bool) (TopUp, WalletPaymentReceipt, error) {
	var order TopUp
	q := WalletTopUpOnlyQuery(tx.Model(&TopUp{}))
	if lock {
		q = lockForUpdate(q)
	}
	if err := q.Where("top_ups.id = ? AND top_ups.user_id = ? AND top_ups.tenant_id = 0 AND top_ups.status = ?", topUpID, userID, "success").First(&order).Error; err != nil {
		return order, WalletPaymentReceipt{}, err
	}
	var receipt WalletPaymentReceipt
	if err := walletRefundOriginalPaymentQuery(tx.Model(&TopUp{}).Where("top_ups.id = ?", topUpID), now).Select("paid.*").Scan(&receipt).Error; err != nil {
		return order, WalletPaymentReceipt{}, err
	}
	native := receipt.ID != 0 && (walletConfirmedPayment{Currency: receipt.Currency}).hasValidCurrency()
	if order.WalletLifecycleVersion == 0 && order.PaymentProvider == PaymentProviderEpay {
		var link WalletRefundEvidence
		if err := tx.Where("top_up_id = ? AND user_id = ? AND kind = ?", topUpID, userID, walletRefundOriginalPayment).Limit(1).Find(&link).Error; err != nil {
			return order, WalletPaymentReceipt{}, err
		}
		if link.ID != 0 || !native {
			transactionID := order.ProviderOrderID
			if link.ID != 0 {
				transactionID = link.EvidenceRef
			}
			var nativeID int64
			if native {
				nativeID = receipt.ID
			}
			historical, err := historicalInvoiceRefundReceipt(tx, order, transactionID, now, nativeID)
			if err != nil {
				return order, WalletPaymentReceipt{}, err
			}
			if link.ID != 0 && link.ExternalKey != historicalWalletPaymentLinkKey(historical.ReceiptKey) {
				return order, WalletPaymentReceipt{}, ErrWalletRefundEvidence
			}
			if native && (receipt.TransactionID != transactionID || receipt.AmountMinor != historical.AmountMinor || receipt.Currency != historical.Currency || receipt.CurrencyExponent != historical.CurrencyExponent) {
				return order, WalletPaymentReceipt{}, ErrWalletRefundEvidence
			}
			order.Currency, order.CurrencyExponent = historical.Currency, historical.CurrencyExponent
			return order, historical, nil
		}
	}
	if native {
		return order, receipt, nil
	}
	return order, WalletPaymentReceipt{}, ErrWalletRefundEvidence
}

func walletRefundOriginalPaymentQuery(q *gorm.DB, now int64) *gorm.DB {
	return walletConfirmedPaymentQuery(q, now).
		Where("paid.id IS NOT NULL AND paid.transaction_id <> '' AND paid.provider_account_ref <> '' AND paid.provider_environment <> ''").
		Where("NOT EXISTS (SELECT 1 FROM wallet_payment_receipts r WHERE r.top_up_id = top_ups.id AND r.id <> paid.id)").
		Where("NOT EXISTS (SELECT 1 FROM wallet_payment_events e WHERE (e.top_up_id = top_ups.id OR e.receipt_id = paid.id) AND e.kind = ? AND e.status = ?)", "receipt_conflict", "review_required")
}

func LockRefundRow(tx *gorm.DB) *gorm.DB { return lockForUpdate(tx) }
func HoldInvoiceForWalletRefund(tx *gorm.DB, item WalletRefundItem, userID int, now int64) error {
	return holdInvoiceForPaymentExceptionTx(tx, item.Provider, item.TradeNo, userID, now)
}

// External observations are append-only. An in-flight adjustment that later
// succeeds occupies its money once, under the original channel identity.
func WalletRefundOccupancy(tx *gorm.DB, topUpID int, exceptExternal string) (int64, bool, error) {
	var evidence []WalletRefundEvidence
	q := tx.Where("top_up_id = ?", topUpID)
	if exceptExternal != "" {
		q = q.Where("external_key <> ?", exceptExternal)
	}
	if err := q.Order("id").Find(&evidence).Error; err != nil {
		return 0, false, err
	}
	return walletRefundEvidenceOccupancy(evidence)
}

func walletRefundEvidenceOccupancy(evidence []WalletRefundEvidence) (int64, bool, error) {
	latest := make(map[string]WalletRefundEvidence)
	for _, e := range evidence {
		if e.Kind == "paid_check" || e.Kind == walletRefundOriginalPayment {
			continue
		}
		latest[e.ExternalKey] = e
	}
	var occupied int64
	open := false
	for _, e := range latest {
		switch e.Kind {
		case "in_flight":
			open = true
		case "external_refund", "chargeback", "refunded":
		default:
			continue
		}
		if e.AmountMinor < 0 || e.AmountMinor > math.MaxInt64-occupied {
			return 0, false, ErrWalletRefundEvidence
		}
		occupied += e.AmountMinor
	}
	return occupied, open, nil
}

type WalletRefundInvoiceAmount struct {
	Minor   int64
	Pending bool
}

// Locking callers already own the original payments. Use current reads for
// claims and adjustments as well, particularly under MySQL REPEATABLE READ.
func WalletRefundInvoiceAmounts(tx *gorm.DB, ids []int, lock bool) (map[int]WalletRefundInvoiceAmount, error) {
	q := tx
	if lock {
		q = lockForUpdate(tx).Session(&gorm.Session{})
	}
	var rows []WalletRefundEvidence
	if err := q.Where("top_up_id IN ?", ids).Order("id").Find(&rows).Error; err != nil {
		return nil, err
	}
	latest := map[string]WalletRefundEvidence{}
	for _, r := range rows {
		if r.Kind == "paid_check" || r.Kind == walletRefundOriginalPayment {
			continue
		}
		latest[r.ExternalKey] = r
	}
	out := map[int]WalletRefundInvoiceAmount{}
	for _, r := range latest {
		if r.Kind != "in_flight" && r.Kind != "chargeback" && r.Kind != "external_refund" && r.Kind != "refunded" {
			continue
		}
		v := out[r.TopUpID]
		if r.AmountMinor < 0 || r.AmountMinor > math.MaxInt64-v.Minor {
			return nil, ErrWalletRefundEvidence
		}
		v.Minor += r.AmountMinor
		v.Pending = v.Pending || r.Kind == "in_flight"
		out[r.TopUpID] = v
	}
	var items []WalletRefundItem
	if err := q.Select("top_up_id").Where("top_up_id IN ? AND refund_minor > 0 AND state IN ?", ids, []string{"pending", "claimed", "unknown"}).Find(&items).Error; err != nil {
		return nil, err
	}
	for _, r := range items {
		v := out[r.TopUpID]
		v.Pending = true
		out[r.TopUpID] = v
	}
	return out, nil
}
