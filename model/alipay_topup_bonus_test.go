package model

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAlipayTopUpBonusOptionWritesAndSync(t *testing.T) {
	db := useFrontendOptionMigrationDB(t)
	common.OptionMapRWMutex.Lock()
	previous := common.OptionMap
	common.OptionMap = make(map[string]string)
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		common.OptionMap = previous
		common.OptionMapRWMutex.Unlock()
	})
	key := operation_setting.AlipayTopUpBonusOptionKey
	ctx := context.Background()
	option, err := ReadAlipayTopUpBonusOption(ctx)
	require.NoError(t, err)
	assert.Equal(t, Option{Key: key, Value: operation_setting.DefaultAlipayTopUpBonus}, option)
	valid := `{"enabled":true,"tiers_bps":{"100":200}}`
	invalid := `{"enabled":true,"tiers_bps":{"100":10100}}`
	require.NoError(t, UpdateOption(key, valid))
	assert.Error(t, UpdateOption(key, invalid))
	assert.Error(t, UpdateOptionsBulk(map[string]string{key: invalid, "OtherDraft": "changed"}))
	requireOptionMissing(t, db, "OtherDraft")
	option, err = ReadAlipayTopUpBonusOption(ctx)
	require.NoError(t, err)
	assert.Equal(t, valid, option.Value)
	require.NoError(t, db.Save(&Option{Key: key, Value: invalid}).Error)
	assert.ErrorContains(t, SyncOptionsOnce(), key)
	assert.Equal(t, valid, common.OptionMap[key])
	option, err = ReadAlipayTopUpBonusOption(ctx)
	require.NoError(t, err)
	assert.Equal(t, invalid, option.Value, "administrators can repair the raw stored setting")
	require.NoError(t, UpdateOptionsBulk(map[string]string{key: operation_setting.DefaultAlipayTopUpBonus}))
	option, err = ReadAlipayTopUpBonusOption(ctx)
	require.NoError(t, err)
	assert.Equal(t, operation_setting.DefaultAlipayTopUpBonus, option.Value)
}
