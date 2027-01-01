package controller

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
)

func readTopUpCampaign(ctx context.Context) (operation_setting.TopUpCampaign, error) {
	option, err := model.ReadTopUpCampaignOption(ctx)
	if err != nil {
		return operation_setting.TopUpCampaign{}, err
	}
	return operation_setting.ParseTopUpCampaign(option.Value)
}

type campaignPreset struct {
	PaidMinor int64                   `json:"paid_minor"`
	Credit    dto.WalletCreditDisplay `json:"credit"`
}

func campaignPresets(price service.WalletCampaignPrice, amounts []int64) ([]campaignPreset, error) {
	presets := make([]campaignPreset, 0, len(amounts))
	for _, minor := range amounts {
		credit, err := price.Credit(minor)
		if err != nil {
			return nil, err
		}
		presets = append(presets, campaignPreset{minor, walletCreditDisplay(credit.Quota, price.QuotaPerUnit, price.Tokens)})
	}
	return presets, nil
}

func walletCampaignInfo(c *gin.Context) gin.H {
	cfg, err := readTopUpCampaign(c.Request.Context())
	unavailable := gin.H{"status": "unavailable"}
	if err != nil {
		return unavailable
	}
	now := time.Now().Unix()
	if !cfg.Enabled || now >= cfg.EndsAt {
		return nil
	}
	methods := make([]string, 0, len(cfg.Methods))
	for _, method := range cfg.Methods {
		if operation_setting.ContainsPayMethod(method) {
			methods = append(methods, method)
		}
	}
	if len(methods) == 0 {
		return nil
	}
	if now < cfg.StartsAt {
		return gin.H{"status": "scheduled", "starts_at": cfg.StartsAt, "server_time": now}
	}
	unavailable["methods"] = methods
	user, err := model.GetUserById(c.GetInt("id"), false)
	if err != nil || user == nil || user.TenantID != 0 {
		return unavailable
	}
	price, err := service.NewWalletCampaignPrice(user.Group, cfg.RateBPS)
	if err != nil {
		return unavailable
	}
	presets, err := campaignPresets(price, cfg.Presets)
	if err != nil {
		return unavailable
	}
	return gin.H{"status": "active", "version": cfg.Version(), "server_time": now,
		"starts_at": cfg.StartsAt, "ends_at": cfg.EndsAt, "name": cfg.Name, "methods": methods,
		"min_minor": cfg.MinMinor, "max_minor": operation_setting.MaxCampaignMinor, "rate_bps": cfg.RateBPS,
		"regular_unit": price.RegularUnit.String(), "unit_price": price.Unit.String(), "presets": presets}
}

// PreviewTopUpCampaign runs the checkout calculation against saved group prices.
// It never changes the schedule or creates a payment attempt.
func PreviewTopUpCampaign(c *gin.Context) {
	var request struct {
		RateBPS int64   `json:"rate_bps"`
		Amounts []int64 `json:"amounts"`
	}
	if c.ShouldBindJSON(&request) != nil || len(request.Amounts) == 0 || len(request.Amounts) > 20 {
		walletError(c, http.StatusBadRequest, "VALIDATION_FAILED", nil)
		return
	}
	groups := map[string]float64{}
	if common.UnmarshalJsonStr(common.TopupGroupRatio2JSONString(), &groups) != nil {
		walletError(c, 503, "WALLET_STATE_UNAVAILABLE", nil)
		return
	}
	if groups == nil {
		groups = map[string]float64{}
	}
	groups["default"] = 1
	preview := map[string][]campaignPreset{}
	for group := range groups {
		price, err := service.NewWalletCampaignPrice(group, request.RateBPS)
		if err != nil {
			walletError(c, 400, "VALIDATION_FAILED", nil)
			return
		}
		presets, err := campaignPresets(price, request.Amounts)
		if err != nil {
			walletError(c, 400, "VALIDATION_FAILED", nil)
			return
		}
		preview[group] = presets
	}
	walletSuccess(c, 200, preview)
}

// An active campaign never reinterprets the ordinary amount as a cash input.
// During a switch stale clients must refresh, even when the numbers coincide.
func walletCampaignQuote(ctx context.Context, q *walletQuoteClaims, group string) (decimal.Decimal, error) {
	input := q.Input
	cfg, err := readTopUpCampaign(ctx)
	if err != nil {
		return decimal.Zero, err
	}
	now := time.Now().Unix()
	if !cfg.Active(input.PaymentMethod, now) {
		if input.PaidMinor != "" {
			return decimal.Zero, errors.New("QUOTE_STALE")
		}
		if cfg.Enabled && now < cfg.StartsAt && slices.Contains(cfg.Methods, input.PaymentMethod) {
			q.ExpiresAt = min(q.ExpiresAt, cfg.StartsAt)
		}
		return decimal.Zero, nil
	}
	if input.PaidMinor == "" {
		return decimal.Zero, errors.New("CLIENT_UPGRADE_REQUIRED")
	}
	if input.CampaignVersion != cfg.Version() {
		return decimal.Zero, errors.New("QUOTE_STALE")
	}
	minor, err := strconv.ParseInt(input.PaidMinor, 10, 64)
	if err != nil || strconv.FormatInt(minor, 10) != input.PaidMinor || minor < cfg.MinMinor || minor > operation_setting.MaxCampaignMinor {
		return decimal.Zero, errors.New("VALIDATION_FAILED")
	}
	price, err := service.NewWalletCampaignPrice(group, cfg.RateBPS)
	if err != nil {
		return decimal.Zero, err
	}
	credit, err := price.Credit(minor)
	if err != nil {
		return decimal.Zero, errors.New("VALIDATION_FAILED")
	}
	q.Campaign = &dto.WalletCampaignTerms{Version: input.CampaignVersion, Name: cfg.Name, RateBPS: cfg.RateBPS,
		RegularMinor: strconv.FormatInt(credit.RegularMinor, 10), SavedMinor: strconv.FormatInt(credit.RegularMinor-minor, 10), EndsAt: cfg.EndsAt}
	q.ExpiresAt = min(q.ExpiresAt, cfg.EndsAt)
	q.CreditedQuota = credit.Quota
	// Only the legacy projection is integral. Settlement uses CreditedQuota.
	q.StoredAmount = credit.WholeCredits
	q.CreditDisplay = walletCreditDisplay(credit.Quota, price.QuotaPerUnit, price.Tokens)
	refundPrice := price.RegularUnit.Shift(2).Rat()
	refundPrice.Quo(refundPrice, price.QuotaPerUnit.Rat())
	q.RefundTerms = walletRefundTermsAtPrice("CNY", 2, refundPrice)
	if q.RefundTerms == nil {
		return decimal.Zero, errors.New("WALLET_STATE_UNAVAILABLE")
	}
	return decimal.NewFromInt(minor).Shift(-2), nil
}

func walletOrderCampaign(order *model.TopUp) *dto.WalletCampaignTerms {
	var snapshot struct {
		Campaign *dto.WalletCampaignTerms `json:"campaign"`
	}
	if common.UnmarshalJsonStr(order.PricingSnapshot, &snapshot) != nil || snapshot.Campaign == nil {
		return nil
	}
	terms := snapshot.Campaign
	regular, err := strconv.ParseInt(terms.RegularMinor, 10, 64)
	saved, saveErr := strconv.ParseInt(terms.SavedMinor, 10, 64)
	if err != nil || saveErr != nil || saved < 0 || regular < saved || regular-saved != order.PaidMinor || order.Currency != "CNY" ||
		terms.Name == "" || terms.RateBPS <= 0 || terms.RateBPS >= 10000 || terms.Version == "" {
		return nil
	}
	return terms
}
