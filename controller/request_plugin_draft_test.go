package controller

import (
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/request_plugin_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestRequestPluginSavePreservesSensitiveWordDraft(t *testing.T) {
	const key = request_plugin_setting.InstancesOption
	const path = "/api/request_plugin/instances"
	db := modelManagementDB(t, "sqlite", "")
	require.NoError(t, db.AutoMigrate(&model.SystemTask{}))
	previous, err := common.Marshal(request_plugin_setting.GetInstances())
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{key: string(previous)}))
	})
	reserved := request_plugin_setting.Instance{ID: "rp_kkaiword", Name: "Other", Plugin: "other"}
	response := modelManagementRequest(t, UpdateRequestPluginInstances, http.MethodPut, path,
		requestPluginInstancesRequest{Instances: []request_plugin_setting.Instance{reserved}}, nil)
	require.Equal(t, http.StatusBadRequest, response.Code)
	require.NoError(t, db.Create(&[]model.Option{
		{Key: "SensitiveWords", Value: "legacy"},
		{Key: "CheckSensitiveEnabled", Value: "true"},
	}).Error)
	require.NoError(t, model.MigrateSensitiveWords())
	var option model.Option
	require.NoError(t, db.First(&option, model.Option{Key: key}).Error)
	draft := gjson.Get(option.Value, "0").Raw
	require.Equal(t, reserved.ID, gjson.Get(draft, "id").String())
	reserved.Plugin, reserved.Enabled = "request-filter", true
	response = modelManagementRequest(t, UpdateRequestPluginInstances, http.MethodPut, path,
		requestPluginInstancesRequest{Instances: []request_plugin_setting.Instance{reserved}}, nil)
	require.Equal(t, http.StatusBadRequest, response.Code)
	require.Error(t, model.UpdateOption(key, "[]"))
	require.Error(t, model.UpdateOptionsBulk(map[string]string{key: "[]"}))

	// The draft exists in storage before the writing node's next option sync.
	ordinary := request_plugin_setting.Instance{ID: "rp_keep", Name: "Other", Plugin: "offline-plugin"}
	for _, instances := range [][]request_plugin_setting.Instance{{ordinary}, {}} {
		response = modelManagementRequest(t, UpdateRequestPluginInstances, http.MethodPut, path,
			requestPluginInstancesRequest{Instances: instances}, nil)
		require.Equal(t, http.StatusOK, response.Code)
		require.True(t, gjson.Get(response.Body.String(), "success").Bool(), response.Body.String())
		assert.NotContains(t, response.Body.String(), reserved.ID)
		assert.Len(t, request_plugin_setting.GetInstances(), len(instances))
		require.NoError(t, db.First(&option, model.Option{Key: key}).Error)
		saved := gjson.Parse(option.Value).Array()
		require.Len(t, saved, len(instances)+1)
		assert.JSONEq(t, draft, saved[len(instances)].Raw)
		if len(instances) != 0 {
			assert.Equal(t, ordinary.ID, saved[0].Get("id").String())
		}
	}
	// Even a stale writer marking the draft enabled cannot make it executable.
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{key: `[{"id":"rp_kkaiword","plugin":"request-filter","enabled":true,"global":true}]`}))
	assert.Empty(t, request_plugin_setting.GetInstances())
}
