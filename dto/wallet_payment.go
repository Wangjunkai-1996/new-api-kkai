package dto

// Wallet money and concurrency counters are decimal strings at the API boundary.
type WalletMoney struct {
	AmountMinor string `json:"amount_minor"`
	Currency    string `json:"currency"`
	Exponent    int    `json:"exponent"`
}
type WalletCreditDisplay struct {
	Amount string `json:"amount"`
	Unit   string `json:"unit"`
}
type WalletCampaignTerms struct {
	Version      string `json:"version"`
	Name         string `json:"name"`
	RateBPS      int64  `json:"rate_bps"`
	RegularMinor string `json:"regular_minor"`
	SavedMinor   string `json:"saved_minor"`
	EndsAt       int64  `json:"ends_at"`
}
type WalletTopUpPromotion struct {
	Mode               string              `json:"mode"`
	BonusBPS           int                 `json:"bonus_bps"`
	BaseQuota          string              `json:"base_quota"`
	BonusQuota         string              `json:"bonus_quota"`
	BaseCreditDisplay  WalletCreditDisplay `json:"base_credit_display"`
	BonusCreditDisplay WalletCreditDisplay `json:"bonus_credit_display"`
}
type WalletFundingSummary struct {
	CashPayments          []WalletMoney       `json:"cash_payments"`
	ConfirmedPaymentCount int64               `json:"confirmed_payment_count"`
	UnknownPaymentCount   int64               `json:"unknown_payment_count"`
	RebateCreditedQuota   string              `json:"rebate_credited_quota"`
	RebateCreditDisplay   WalletCreditDisplay `json:"rebate_credit_display"`
	QuotaEpoch            string              `json:"quota_epoch"`
	RefundAdjusted        bool                `json:"refund_adjusted"`
	ServerTime            int64               `json:"server_time"`
}
type WalletUsageOverview struct {
	AsOf                          int64  `json:"as_of"`
	AvailableQuota                string `json:"available_quota"`
	MemberWalletReservedQuota     string `json:"member_wallet_reserved_quota"`
	MemberWalletReservedCount     int64  `json:"member_wallet_reserved_count"`
	MemberWalletSettledTodayQuota string `json:"member_wallet_settled_today_quota"`
	SettlementDay                 string `json:"settlement_day"`
	SettlementTimezone            string `json:"settlement_timezone"`
}
type WalletReview struct {
	ReasonCode    string `json:"reason_code"`
	OwnerLabel    string `json:"owner_label"`
	LastCheckedAt *int64 `json:"last_checked_at"`
}
type WalletLegacyDisplay struct {
	Amount *string `json:"amount"`
	Money  *string `json:"money"`
}
type WalletOrder struct {
	Campaign          *WalletCampaignTerms  `json:"campaign,omitempty"`
	TradeNo           string                `json:"trade_no"`
	Version           string                `json:"version"`
	DisplayStatus     string                `json:"display_status"`
	StatusGroup       string                `json:"status_group"`
	AllowedActions    []string              `json:"allowed_actions"`
	ExpectedPayment   *WalletMoney          `json:"expected_payment"`
	PricingMode       string                `json:"pricing_mode"`
	PayablePayment    *WalletMoney          `json:"payable_payment"`
	PricingNoticeCode *string               `json:"pricing_notice_code"`
	CreditedQuota     *string               `json:"credited_quota"`
	CreditDisplay     *WalletCreditDisplay  `json:"credit_display"`
	Promotion         *WalletTopUpPromotion `json:"promotion,omitempty"`
	PaymentProvider   string                `json:"payment_provider"`
	PaymentMethod     string                `json:"payment_method"`
	CreatedAt         int64                 `json:"created_at"`
	DeadlineAt        *int64                `json:"deadline_at"`
	DeadlineSource    string                `json:"deadline_source"`
	LocalEndReason    *string               `json:"local_end_reason"`
	LocalEndedAt      *int64                `json:"local_ended_at"`
	CloseReason       *string               `json:"close_reason"`
	ClosedAt          *int64                `json:"closed_at"`
	CompletedAt       *int64                `json:"completed_at"`
	LastCheckedAt     *int64                `json:"last_checked_at"`
	ReasonCode        *string               `json:"reason_code"`
	ReceivedPayment   *WalletMoney          `json:"received_payment"`
	PaymentState      string                `json:"payment_state,omitempty"`
	Review            *WalletReview         `json:"review"`
	LegacyDisplay     *WalletLegacyDisplay  `json:"legacy_display"`
}
type WalletFlow struct {
	ID       *string      `json:"id"`
	Revision string       `json:"revision"`
	Phase    string       `json:"phase"`
	Order    *WalletOrder `json:"order"`
}
type WalletState struct {
	Flow                  WalletFlow `json:"flow"`
	CanCreate             bool       `json:"can_create"`
	CreateBlockReasonCode *string    `json:"create_block_reason_code"`
	OtherUnfinishedCount  int64      `json:"other_unfinished_count"`
	ServerTime            int64      `json:"server_time"`
}
type WalletCheckout struct {
	Kind   string            `json:"kind"`
	URL    string            `json:"url,omitempty"`
	Method string            `json:"method,omitempty"`
	Action string            `json:"action,omitempty"`
	Fields map[string]string `json:"fields,omitempty"`
}
type WalletQuoteRequest struct {
	PaidMinor          string `json:"paid_minor,omitempty"`
	CampaignVersion    string `json:"campaign_version,omitempty"`
	PaymentProvider    string `json:"payment_provider"`
	PaymentMethod      string `json:"payment_method"`
	Amount             string `json:"amount,omitempty"`
	ProductID          string `json:"product_id,omitempty"`
	WaffoPayMethodType string `json:"waffo_pay_method_type,omitempty"`
	WaffoPayMethodName string `json:"waffo_pay_method_name,omitempty"`
}

// WalletRefundTerms records the price per raw wallet quota in the original
// currency's minor units. Amounts are rational integers to avoid rounding each use.
type WalletRefundTerms struct {
	Version          string `json:"version"`
	FeeRateBPS       int    `json:"fee_rate_bps,omitempty"`
	PriceNumerator   string `json:"price_numerator"`
	PriceDenominator string `json:"price_denominator"`
	Currency         string `json:"currency"`
	CurrencyExponent int    `json:"currency_exponent"`
}
type WalletQuote struct {
	Campaign          *WalletCampaignTerms  `json:"campaign,omitempty"`
	RefundTerms       *WalletRefundTerms    `json:"refund_terms,omitempty"`
	QuoteToken        string                `json:"quote_token"`
	ExpiresAt         int64                 `json:"expires_at"`
	ExpectedPayment   *WalletMoney          `json:"expected_payment"`
	PricingMode       string                `json:"pricing_mode"`
	PayablePayment    *WalletMoney          `json:"payable_payment"`
	PricingNoticeCode *string               `json:"pricing_notice_code"`
	CreditedQuota     string                `json:"credited_quota"`
	CreditDisplay     WalletCreditDisplay   `json:"credit_display"`
	Promotion         *WalletTopUpPromotion `json:"promotion,omitempty"`
	PaymentProvider   string                `json:"payment_provider"`
	PaymentMethod     string                `json:"payment_method"`
	ServerTime        int64                 `json:"server_time"`
}
type WalletTimelineEvent struct {
	EventType   string `json:"event_type"`
	OccurredAt  int64  `json:"occurred_at"`
	SummaryCode string `json:"summary_code"`
}
