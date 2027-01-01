package service

import (
	"errors"
	"math"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/shopspring/decimal"
)

// WalletCampaignPrice captures the same undiscounted group price used for
// ordinary Epay refunds. No amount discount or Alipay bonus enters this path.
type WalletCampaignPrice struct {
	RegularUnit  decimal.Decimal
	Unit         decimal.Decimal
	QuotaPerUnit decimal.Decimal
	Tokens       bool
}

func NewWalletCampaignPrice(group string, rateBPS int64) (WalletCampaignPrice, error) {
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	_, regular := epayTopUpPriceWithDiscount(1, group, false, false)
	if !regular.IsPositive() || rateBPS <= 0 || rateBPS >= 10000 {
		return WalletCampaignPrice{}, errors.New("invalid campaign price")
	}
	return WalletCampaignPrice{
		RegularUnit: regular, Unit: regular.Mul(decimal.NewFromInt(rateBPS)).Shift(-4),
		QuotaPerUnit: decimal.NewFromFloat(common.QuotaPerUnit),
		Tokens:       operation_setting.GetQuotaDisplayType() == operation_setting.QuotaDisplayTypeTokens,
	}, nil
}

type CampaignCredit struct {
	Quota        int64
	WholeCredits int64
	RegularMinor int64
}

func (price WalletCampaignPrice) Credit(minor int64) (CampaignCredit, error) {
	invalid := errors.New("invalid campaign payment")
	if minor < 100 || minor > operation_setting.MaxCampaignMinor || !price.Unit.IsPositive() || !price.QuotaPerUnit.IsPositive() {
		return CampaignCredit{}, invalid
	}
	// Integer quotient avoids a rounded division followed by a second rounding.
	quota, _ := decimal.NewFromInt(minor).Shift(-2).Mul(price.QuotaPerUnit).QuoRem(price.Unit, 0)
	if !quota.IsPositive() || quota.GreaterThan(decimal.NewFromInt(math.MaxInt64)) {
		return CampaignCredit{}, invalid
	}
	whole, _ := quota.QuoRem(price.QuotaPerUnit, 0)
	regular := quota.Mul(price.RegularUnit).Shift(2).DivRound(price.QuotaPerUnit, 0)
	if whole.GreaterThan(decimal.NewFromInt(math.MaxInt64)) || regular.LessThan(decimal.NewFromInt(minor)) || regular.GreaterThan(decimal.NewFromInt(math.MaxInt64)) {
		return CampaignCredit{}, invalid
	}
	return CampaignCredit{Quota: quota.IntPart(), WholeCredits: whole.IntPart(), RegularMinor: regular.IntPart()}, nil
}
