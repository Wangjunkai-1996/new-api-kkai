package controller

import (
	"context"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/shopspring/decimal"
)

func readAlipayTopUpBonus(ctx context.Context) (operation_setting.AlipayTopUpBonus, error) {
	option, err := model.ReadAlipayTopUpBonusOption(ctx)
	if err == nil {
		bonus, parseErr := operation_setting.ParseAlipayTopUpBonus(option.Value)
		if parseErr == nil {
			return bonus, nil
		}
		err = parseErr
	}
	common.SysError("Alipay top-up bonus configuration unavailable: " + err.Error())
	return operation_setting.AlipayTopUpBonus{}, err
}

func walletTopUpOrderPromotion(order *model.TopUp) *dto.WalletTopUpPromotion {
	var snapshot struct {
		Promotion *dto.WalletTopUpPromotion `json:"promotion"`
	}
	if common.UnmarshalJsonStr(order.PricingSnapshot, &snapshot) != nil || snapshot.Promotion == nil {
		return nil
	}
	promotion := snapshot.Promotion
	base, baseErr := strconv.ParseInt(promotion.BaseQuota, 10, 64)
	bonus, bonusErr := strconv.ParseInt(promotion.BonusQuota, 10, 64)
	if promotion.Mode != "bonus" || promotion.BonusBPS < 0 || promotion.BonusBPS > 10000 ||
		baseErr != nil || bonusErr != nil || base <= 0 || bonus < 0 || bonus != order.CreditedQuota-base ||
		promotion.BonusBPS == 0 && bonus != 0 {
		return nil
	}
	baseDisplay, baseErr := decimal.NewFromString(promotion.BaseCreditDisplay.Amount)
	bonusDisplay, bonusErr := decimal.NewFromString(promotion.BonusCreditDisplay.Amount)
	if baseErr != nil || bonusErr != nil || !baseDisplay.IsPositive() || bonusDisplay.IsNegative() ||
		promotion.BaseCreditDisplay.Unit != order.CreditDisplayUnit || promotion.BonusCreditDisplay.Unit != order.CreditDisplayUnit {
		return nil
	}
	return promotion
}
