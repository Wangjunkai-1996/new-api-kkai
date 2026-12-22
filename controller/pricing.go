package controller

import (
	"net/http"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"github.com/gin-gonic/gin"
)

func filterPricingByUsableGroups(pricing []model.Pricing, usableGroup map[string]string) []model.Pricing {
	if len(pricing) == 0 {
		return pricing
	}
	if len(usableGroup) == 0 {
		return []model.Pricing{}
	}

	filtered := make([]model.Pricing, 0, len(pricing))
	for _, item := range pricing {
		// The pricing cache is shared by all viewers.
		groups := make([]string, 0, len(item.EnableGroup))
		for _, group := range item.EnableGroup {
			if _, ok := usableGroup[group]; ok || group == "all" {
				groups = append(groups, group)
			}
		}
		if len(groups) > 0 {
			item.EnableGroup = groups
			filtered = append(filtered, item)
		}
	}
	return filtered
}

type pricingRateLimit struct {
	Minutes    int `json:"minutes"`
	Total      int `json:"total"`
	Successful int `json:"successful"`
}

func pricingRateLimits(c *gin.Context, groups map[string]string) map[string]pricingRateLimit {
	if !setting.ModelRequestRateLimitEnabled || setting.ModelRequestRateLimitDurationMinutes <= 0 {
		return nil
	}
	limits := make(map[string]pricingRateLimit, len(groups))
	for group := range groups {
		total, successful := middleware.ModelRateLimitForGroup(c, group)
		limits[group] = pricingRateLimit{Minutes: setting.ModelRequestRateLimitDurationMinutes, Total: total, Successful: successful}
	}
	return limits
}

func GetPricing(c *gin.Context) {
	if common.GetContextKeyInt64(c, constant.ContextKeyTenantID) > 0 {
		getTenantPricing(c)
		return
	}
	group := common.GetContextKeyString(c, constant.ContextKeyUserGroup)
	usableGroup := service.GetUserUsableGroups(group)
	pricing := filterPricingByUsableGroups(model.GetPricing(), usableGroup)
	groupRatio := ratio_setting.GetGroupRatioCopy()
	for name := range groupRatio {
		if _, ok := usableGroup[name]; !ok {
			delete(groupRatio, name)
			continue
		}
		if group != "" {
			if ratio, ok := ratio_setting.GetGroupGroupRatio(group, name); ok {
				groupRatio[name] = ratio
			}
		}
	}
	groupDisplayNames := make(map[string]string, len(usableGroup))
	for groupName, description := range usableGroup {
		groupDisplayNames[groupName] = setting.GetGroupDisplayNameWithFallback(
			groupName,
			description,
		)
	}
	autoGroupProfiles := make(map[string][]string)
	for _, autoGroup := range service.GetUserAutoGroups(group) {
		autoGroupProfiles[autoGroup] = service.GetUserAutoGroupCandidates(group, autoGroup)
	}
	membershipQuotes := []service.MembershipGroupQuote{}
	if userID := c.GetInt("id"); userID > 0 && model.MembershipEnabled() {
		catalog, err := model.GetMembershipCatalog()
		if err != nil {
			membershipAPIError(c, err)
			return
		}
		membershipQuotes, err = service.GetMembershipGroupQuotes(userID, catalog)
		if err != nil {
			membershipAPIError(c, err)
			return
		}
	}

	c.JSON(200, gin.H{
		"success":                 true,
		"data":                    pricing,
		"model_order":             service.BuildModelSquareOrder(pricing),
		"vendors":                 model.GetVendors(),
		"group_ratio":             groupRatio,
		"membership_group_quotes": membershipQuotes,
		"usable_group":            usableGroup,
		"request_rate_limits":     pricingRateLimits(c, usableGroup),
		"group_display_names":     groupDisplayNames,
		"supported_endpoint":      model.GetSupportedEndpointMap(),
		"auto_groups":             service.GetUserAutoGroup(group),
		"auto_group_chains":       autoGroupProfiles,
		"pricing_version":         "a42d372ccf0b5dd13ecf71203521f9d2",
	})
}

type modelSquareUsage struct {
	ModelName  string `json:"model_name"`
	Icon       string `json:"icon,omitempty"`
	VendorName string `json:"vendor_name,omitempty"`
	VendorIcon string `json:"vendor_icon,omitempty"`
	Requests   int64  `json:"requests"`
	Tokens     int64  `json:"tokens"`
}

// GetModelSquareUsage lists every model of the model square, whichever group
// can see it, with its usage for the order preview.
func GetModelSquareUsage(c *gin.Context) {
	days := c.DefaultQuery("days", "7")
	if err := operation_setting.ValidateModelSquareOption("model_square_setting.sort_days", days); err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, err)
		return
	}
	dayCount, _ := strconv.Atoi(days)
	totals, err := service.GetModelUsageTotals(dayCount)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	usage := make(map[string]model.ModelUsageTotal, len(totals))
	for _, total := range totals {
		usage[total.ModelName] = total
	}
	pricing := model.GetPricing()
	vendors := make(map[int]model.PricingVendor)
	for _, vendor := range model.GetVendors() {
		vendors[vendor.ID] = vendor
	}
	rows := make([]modelSquareUsage, 0, len(pricing))
	for _, item := range pricing {
		vendor := vendors[item.VendorID]
		total := usage[item.ModelName]
		rows = append(rows, modelSquareUsage{
			ModelName:  item.ModelName,
			Icon:       item.Icon,
			VendorName: vendor.Name,
			VendorIcon: vendor.Icon,
			Requests:   total.Requests,
			Tokens:     total.Tokens,
		})
	}
	common.ApiSuccess(c, rows)
}

func ResetModelRatio(c *gin.Context) {
	defaultStr := ratio_setting.DefaultModelRatio2JSONString()
	err := model.UpdateOption("ModelRatio", defaultStr)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	err = ratio_setting.UpdateModelRatioByJSONString(defaultStr)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccessT(c, "Model ratios reset", nil)
}
