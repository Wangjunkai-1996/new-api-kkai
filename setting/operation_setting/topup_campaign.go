package operation_setting

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
)

const TopUpCampaignOptionKey = "payment_setting.topup_campaign"
const MaxCampaignMinor int64 = 99_999_999

// A single schedule prevents overlapping campaigns. Times are Unix seconds,
// the end is exclusive, and all amounts are CNY fen.
type TopUpCampaign struct {
	Enabled  bool     `json:"enabled"`
	Name     string   `json:"name"`
	StartsAt int64    `json:"starts_at"`
	EndsAt   int64    `json:"ends_at"`
	RateBPS  int64    `json:"rate_bps"`
	MinMinor int64    `json:"min_minor"`
	Presets  []int64  `json:"presets"`
	Methods  []string `json:"methods"`
}

const DefaultTopUpCampaign = `{"enabled":false,"name":"元旦充值特惠","starts_at":1798732800,"ends_at":1798992000,"rate_bps":8500,"min_minor":100,"presets":[100,1000,5000,8500,10000,17000,42500,85000],"methods":["alipay"]}`

func ParseTopUpCampaign(value string) (TopUpCampaign, error) {
	var fields map[string]common.RawMessage
	var c TopUpCampaign
	invalid := common.NewMessage("Invalid top-up campaign settings")
	if len(value) > 4096 || common.UnmarshalStrict([]byte(value), &fields) != nil || len(fields) != 8 ||
		(string(fields["enabled"]) != "true" && string(fields["enabled"]) != "false") ||
		common.UnmarshalJsonStr(value, &c) != nil || c.Name == "" || strings.TrimSpace(c.Name) != c.Name ||
		utf8.RuneCountInString(c.Name) > 32 || strings.IndexFunc(c.Name, unicode.IsControl) >= 0 ||
		c.StartsAt <= 0 || c.EndsAt <= c.StartsAt || c.EndsAt > 253402300799 || c.RateBPS < 1 || c.RateBPS >= 10000 ||
		c.MinMinor < 100 || c.MinMinor > MaxCampaignMinor || len(c.Presets) == 0 || len(c.Presets) > 16 ||
		len(c.Methods) == 0 || len(c.Methods) > 16 {
		return TopUpCampaign{}, invalid
	}
	for i, amount := range c.Presets {
		if amount < c.MinMinor || amount > MaxCampaignMinor || (i > 0 && amount <= c.Presets[i-1]) {
			return TopUpCampaign{}, invalid
		}
	}
	for i, method := range c.Methods {
		if method == "" || len(method) > 64 || strings.TrimSpace(method) != method || strings.IndexFunc(method, unicode.IsControl) >= 0 ||
			slices.Contains(c.Methods[:i], method) || slices.Contains([]string{"stripe", "waffo", "waffo_pancake", "creem"}, method) {
			return TopUpCampaign{}, invalid
		}
	}
	return c, nil
}

func (c TopUpCampaign) Active(method string, now int64) bool {
	return c.Enabled && c.StartsAt <= now && now < c.EndsAt && slices.Contains(c.Methods, method)
}

func (c TopUpCampaign) Version() string {
	data, _ := common.Marshal(c)
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}
