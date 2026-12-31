package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestResponsesFirst503OptionInvalid(t *testing.T) {
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPut, "/api/option/", strings.NewReader(`{"key":"ResponsesFirst503Mode","value":"invalid"}`))
	c.Request.Header.Set("Content-Type", "application/json")
	UpdateOption(c)
	require.Contains(t, rec.Body.String(), `"success":false`)
	require.Contains(t, rec.Body.String(), "503")
}

// Use the same runtime option a root operator would set on installations
// without environment passthrough. The Codex fixture owns a temporary DB.
func setFirst503RuntimeOption(t *testing.T, mode string) {
	t.Helper()
	t.Setenv("KKAI_RESPONSES_FIRST_503", "")
	require.NoError(t, model.DB.AutoMigrate(&model.Option{}, &model.SystemTask{}))
	common.OptionMapRWMutex.Lock()
	key := common.ResponsesFirst503Option
	previous, exists := common.OptionMap[key]
	empty := common.OptionMap == nil
	if empty {
		common.OptionMap = make(map[string]string)
	}
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		defer common.OptionMapRWMutex.Unlock()
		if empty {
			common.OptionMap = nil
		} else if exists {
			common.OptionMap[key] = previous
		} else {
			delete(common.OptionMap, key)
		}
	})
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPut, "/api/option/", strings.NewReader(`{"key":"ResponsesFirst503Mode","value":"`+mode+`"}`))
	c.Request.Header.Set("Content-Type", "application/json")
	UpdateOption(c)
	require.Contains(t, rec.Body.String(), `"success":true`)
	var option model.Option
	require.NoError(t, model.DB.Where(&model.Option{Key: key}).Take(&option).Error)
	require.Equal(t, mode, option.Value)
}
