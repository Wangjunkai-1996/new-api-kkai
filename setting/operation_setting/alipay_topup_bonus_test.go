package operation_setting

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAlipayTopUpBonusConfiguration(t *testing.T) {
	disabled, err := ParseAlipayTopUpBonus(DefaultAlipayTopUpBonus)
	require.NoError(t, err)
	assert.False(t, disabled.Enabled)
	assert.Empty(t, disabled.TiersBPS)

	enabled, err := ParseAlipayTopUpBonus(`{"enabled": true, "tiers_bps":{"100":200,"9007199254740991":10000}}`)
	require.NoError(t, err)
	assert.True(t, enabled.Enabled)
	assert.Equal(t, map[int64]int{100: 200, 9007199254740991: 10000}, enabled.TiersBPS)
}

func TestAlipayTopUpBonusRejectsInvalidConfiguration(t *testing.T) {
	for _, tc := range []struct{ name, value string }{
		{"missing field", `{"enabled":false}`},
		{"wrong field casing", `{"Enabled":true,"tiers_bps":{"100":200}}`},
		{"unknown field", `{"enabled":true,"tiers_bps":{"100":200},"discount":1}`},
		{"null flag", `{"enabled":null,"tiers_bps":{}}`},
		{"null tiers", `{"enabled":false,"tiers_bps":null}`},
		{"enabled without tiers", `{"enabled":true,"tiers_bps":{}}`},
		{"duplicate flag", `{"enabled":true,"enabled":false,"tiers_bps":{"100":200}}`},
		{"duplicate tier", `{"enabled":true,"tiers_bps":{"100":200,"\u003100":400}}`},
		{"noncanonical amount", `{"enabled":true,"tiers_bps":{"0100":200}}`},
		{"unsafe amount", `{"enabled":true,"tiers_bps":{"9007199254740992":200}}`},
		{"zero amount", `{"enabled":true,"tiers_bps":{"0":200}}`},
		{"noninteger rate", `{"enabled":true,"tiers_bps":{"100":2.5}}`},
		{"null rate", `{"enabled":true,"tiers_bps":{"100":null}}`},
		{"zero rate", `{"enabled":true,"tiers_bps":{"100":0}}`},
		{"excessive rate", `{"enabled":true,"tiers_bps":{"100":10001}}`},
		{"trailing value", DefaultAlipayTopUpBonus + " null"},
		{"large payload", strings.Repeat(" ", 16*1024) + DefaultAlipayTopUpBonus},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseAlipayTopUpBonus(tc.value)
			assert.Error(t, err)
		})
	}
}
