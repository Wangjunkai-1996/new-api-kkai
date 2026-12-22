package controller

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestPricingRateLimits(t *testing.T) {
	enabled, minutes := setting.ModelRequestRateLimitEnabled, setting.ModelRequestRateLimitDurationMinutes
	groups, users := setting.ModelRequestRateLimitGroup2JSONString(), setting.ModelRequestRateLimitUser2JSONString()
	t.Cleanup(func() {
		setting.ModelRequestRateLimitEnabled, setting.ModelRequestRateLimitDurationMinutes = enabled, minutes
		require.NoError(t, setting.UpdateModelRequestRateLimitGroupByJSONString(groups))
		require.NoError(t, setting.UpdateModelRequestRateLimitUserByJSONString(users))
	})
	require.NoError(t, setting.UpdateModelRequestRateLimitGroupByJSONString(`{"public":[0,30],"private":[20,10]}`))
	require.NoError(t, setting.UpdateModelRequestRateLimitUserByJSONString(`{"username:alex":[8,4]}`))
	c, _ := gin.CreateTestContext(nil)
	c.Set("username", "alex")
	c.Set("id", 77)
	visible := map[string]string{"public": "Public"}
	setting.ModelRequestRateLimitEnabled, setting.ModelRequestRateLimitDurationMinutes = true, 5
	assert.Equal(t, map[string]pricingRateLimit{"public": {Minutes: 5, Total: 8, Successful: 4}}, pricingRateLimits(c, visible))
	common.SetContextKey(c, constant.ContextKeyTenantID, int64(12))
	assert.Equal(t, map[string]pricingRateLimit{"public": {Minutes: 5, Total: 0, Successful: 30}}, pricingRateLimits(c, visible))
	setting.ModelRequestRateLimitEnabled = false
	assert.Nil(t, pricingRateLimits(c, visible))
}
