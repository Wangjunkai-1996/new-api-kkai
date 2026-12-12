package service

import (
	"errors"
	"math"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/shopspring/decimal"
)

// TopUpPromotionFactors applies the current group price and exact selected amount tier.
func TopUpPromotionFactors(group string, amount int64) (float64, float64) {
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	return topUpPromotionFactors(group, amount)
}

func topUpPromotionFactors(group string, amount int64) (float64, float64) {
	ratio := common.GetTopupGroupRatio(group)
	if ratio == 0 {
		ratio = 1
	}
	discount := 1.0
	if configured := operation_setting.GetPaymentSetting().AmountDiscount[int(amount)]; configured > 0 {
		discount = configured
	}
	return ratio, discount
}

// EpayTopUpPrice returns the quoted CNY price and the regular CNY price for
// one wallet credit, before the amount-tier promotion. The raw request amount
// is also the tier key, including on sites that use token display.
func EpayTopUpPrice(amount int64, group string, tenant bool) (payable, regularUnit decimal.Decimal) {
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	return epayTopUpPrice(amount, group, tenant)
}

// The caller holds the option read lock across the complete quote.
func epayTopUpPrice(amount int64, group string, tenant bool) (payable, regularUnit decimal.Decimal) {
	return epayTopUpPriceWithDiscount(amount, group, tenant, true)
}

func epayTopUpPriceWithDiscount(amount int64, group string, tenant, applyDiscount bool) (payable, regularUnit decimal.Decimal) {
	unit, price := common.QuotaPerUnit, operation_setting.Price
	ratio, discount := topUpPromotionFactors(group, amount)
	if !applyDiscount || tenant {
		discount = 1
	}
	if tenant {
		ratio = 1
	}
	for _, value := range []float64{unit, price, ratio, discount} {
		if value <= 0 || math.IsNaN(value) || math.IsInf(value, 0) {
			return decimal.Zero, decimal.Zero
		}
	}
	display := decimal.NewFromInt(amount)
	if operation_setting.GetQuotaDisplayType() == operation_setting.QuotaDisplayTypeTokens {
		display = display.Div(decimal.NewFromFloat(unit))
	}
	regularUnit = decimal.NewFromFloat(price).Mul(decimal.NewFromFloat(ratio))
	return display.Mul(regularUnit).Mul(decimal.NewFromFloat(discount)), regularUnit
}

type EpayTopUpBonusPricing struct {
	Payable       decimal.Decimal
	RegularUnit   decimal.Decimal
	QuotaPerUnit  decimal.Decimal
	Tokens        bool
	StoredAmount  int64
	BaseQuota     int64
	BonusQuota    int64
	CreditedQuota int64
}

// EpayTopUpBonusPrice snapshots the conventional price and quota unit for the
// payable amount, credited quotas, displays, and refund terms.
func EpayTopUpBonusPrice(amount int64, group string, bonusBPS int) (EpayTopUpBonusPricing, error) {
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	base, err := walletTopUpCreditedQuota(amount)
	if err != nil {
		return EpayTopUpBonusPricing{}, err
	}
	baseDecimal := decimal.NewFromInt(base)
	bonus := baseDecimal.Mul(decimal.NewFromInt(int64(bonusBPS))).Shift(-4).Round(0)
	total := baseDecimal.Add(bonus)
	if total.GreaterThan(decimal.NewFromInt(math.MaxInt64)) {
		return EpayTopUpBonusPricing{}, common.NewMessage("Top-up quota exceeds the range the system can represent")
	}
	payable, regular := epayTopUpPriceWithDiscount(amount, group, false, false)
	unit := decimal.NewFromFloat(common.QuotaPerUnit)
	tokens := operation_setting.GetQuotaDisplayType() == operation_setting.QuotaDisplayTypeTokens
	storedAmount := amount
	if tokens {
		storedAmount = decimal.NewFromInt(amount).Div(unit).IntPart()
	}
	return EpayTopUpBonusPricing{
		Payable: payable, RegularUnit: regular, QuotaPerUnit: unit, Tokens: tokens,
		StoredAmount: storedAmount, BaseQuota: base, BonusQuota: bonus.IntPart(), CreditedQuota: total.IntPart(),
	}, nil
}

// WalletTopUpCreditedQuota applies the same whole-credit rule to the online
// order and a redemption being matched to its online denomination.
func WalletTopUpCreditedQuota(amount int64) (int64, error) {
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	return walletTopUpCreditedQuota(amount)
}

func walletTopUpCreditedQuota(amount int64) (int64, error) {
	if common.QuotaPerUnit <= 0 || math.IsNaN(common.QuotaPerUnit) || math.IsInf(common.QuotaPerUnit, 0) {
		return 0, errors.New("额度单位配置错误")
	}
	quota := decimal.NewFromInt(amount)
	if operation_setting.GetQuotaDisplayType() == operation_setting.QuotaDisplayTypeTokens {
		quotaPerUnit := decimal.NewFromFloat(common.QuotaPerUnit)
		storedAmount := quota.Div(quotaPerUnit).Truncate(0)
		if storedAmount.GreaterThan(decimal.NewFromInt(math.MaxInt64)) {
			return 0, common.NewMessage("Top-up quota exceeds the range the system can represent")
		}
		quota = storedAmount.Mul(quotaPerUnit)
	} else {
		quota = quota.Mul(decimal.NewFromFloat(common.QuotaPerUnit))
	}
	rounded := quota.Round(0).BigInt()
	if rounded.Sign() <= 0 {
		return 0, errors.New("充值额度必须大于 0")
	}
	if !rounded.IsInt64() {
		return 0, common.NewMessage("Top-up quota exceeds the range the system can represent")
	}
	return rounded.Int64(), nil
}
