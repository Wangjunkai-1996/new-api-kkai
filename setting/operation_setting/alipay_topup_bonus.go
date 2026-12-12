package operation_setting

import (
	"strconv"

	"github.com/QuantumNous/new-api/common"
)

const AlipayTopUpBonusOptionKey = "payment_setting.alipay_topup_bonus"
const DefaultAlipayTopUpBonus = `{"enabled":false,"tiers_bps":{}}`

type AlipayTopUpBonus struct {
	Enabled  bool
	TiersBPS map[int64]int
}

func ParseAlipayTopUpBonus(value string) (AlipayTopUpBonus, error) {
	var fields map[string]common.RawMessage
	if len(value) > 16*1024 || common.UnmarshalStrict([]byte(value), &fields) != nil || len(fields) != 2 {
		return AlipayTopUpBonus{}, common.NewMessage("Invalid Alipay top-up bonus configuration")
	}
	var config AlipayTopUpBonus
	switch string(fields["enabled"]) {
	case "true":
		config.Enabled = true
	case "false":
	default:
		return AlipayTopUpBonus{}, common.NewMessage("Alipay top-up bonus enabled must be true or false")
	}
	var tiers map[string]common.RawMessage
	if common.Unmarshal(fields["tiers_bps"], &tiers) != nil || tiers == nil {
		return AlipayTopUpBonus{}, common.NewMessage("Alipay top-up bonus tiers must be an object")
	}
	config.TiersBPS = make(map[int64]int, len(tiers))
	for key, rawRate := range tiers {
		amount, err := strconv.ParseInt(key, 10, 64)
		if err != nil || amount <= 0 || amount > 9007199254740991 || strconv.FormatInt(amount, 10) != key {
			return AlipayTopUpBonus{}, common.NewMessage("Alipay top-up bonus tier amounts must be canonical positive integers")
		}
		var bps int
		if common.Unmarshal(rawRate, &bps) != nil || bps < 1 || bps > 10000 {
			return AlipayTopUpBonus{}, common.NewMessage("Alipay top-up bonus rates must be between 1 and 10000 basis points")
		}
		config.TiersBPS[amount] = bps
	}
	if config.Enabled && len(tiers) == 0 {
		return AlipayTopUpBonus{}, common.NewMessage("Enable Alipay top-up bonus with at least one tier")
	}
	return config, nil
}
