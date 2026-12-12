package model

import (
	"context"
	"errors"

	"github.com/QuantumNous/new-api/setting/operation_setting"
)

// ReadAlipayTopUpBonusOption reads the committed configuration from the wallet
// database so activity changes do not depend on the options sync interval.
// Keep the raw value available for administrators to repair invalid settings.
func ReadAlipayTopUpBonusOption(ctx context.Context) (Option, error) {
	if DB == nil {
		return Option{}, errors.New("options database unavailable")
	}
	var option Option
	query := DB.WithContext(ctx).Where(&Option{Key: operation_setting.AlipayTopUpBonusOptionKey}).Limit(1).Find(&option)
	if query.Error == nil && query.RowsAffected == 0 {
		return Option{Key: operation_setting.AlipayTopUpBonusOptionKey, Value: operation_setting.DefaultAlipayTopUpBonus}, nil
	}
	return option, query.Error
}
