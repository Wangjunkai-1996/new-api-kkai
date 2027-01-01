package model

import (
	"context"

	"github.com/QuantumNous/new-api/setting/operation_setting"
	"gorm.io/gorm"
)

// ReadAlipayTopUpBonusOption reads the committed configuration from the wallet
// database so activity changes do not depend on the options sync interval.
// Keep the raw value available for administrators to repair invalid settings.
func ReadAlipayTopUpBonusOption(ctx context.Context) (Option, error) {
	if DB == nil {
		return Option{}, gorm.ErrInvalidDB
	}
	return readWalletOption(DB.WithContext(ctx), operation_setting.AlipayTopUpBonusOptionKey, operation_setting.DefaultAlipayTopUpBonus)
}

func ReadTopUpCampaignOption(ctx context.Context) (Option, error) {
	if DB == nil {
		return Option{}, gorm.ErrInvalidDB
	}
	return readWalletOption(DB.WithContext(ctx), operation_setting.TopUpCampaignOptionKey, operation_setting.DefaultTopUpCampaign)
}

func readWalletOption(db *gorm.DB, key, fallback string) (Option, error) {
	var option Option
	query := db.Where(&Option{Key: key}).Limit(1).Find(&option)
	if query.Error == nil && query.RowsAffected == 0 {
		return Option{Key: key, Value: fallback}, nil
	}
	return option, query.Error
}
