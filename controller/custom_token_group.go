package controller

import (
	"errors"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/gin-gonic/gin"
)

// The zero value represents an omitted field. A literal false is an explicit
// opt-out, including on creation. Do not accept null as a request to opt in.
type tokenRetryInput struct {
	Set   bool
	Value bool
}

func (input *tokenRetryInput) UnmarshalJSON(data []byte) error {
	if strings.TrimSpace(string(data)) == "null" {
		return errors.New("cross_group_retry must be a boolean")
	}
	input.Set = true
	return common.Unmarshal(data, &input.Value)
}

type customGroupCatalog struct {
	Groups          []string            `json:"groups"`
	MaxCount        int                 `json:"max_count"`
	Models          map[string][]string `json:"models"`
	ModelMatchNames map[string][]string `json:"model_match_names,omitempty"`
}

func loadCustomGroupCatalog(c *gin.Context, groups []string, policy modelListPolicy) (customGroupCatalog, error) {
	index, err := model.ConfiguredGroupModels(c.Request.Context(), groups)
	if err != nil {
		return customGroupCatalog{}, err
	}
	catalog := customGroupCatalog{Groups: []string{}, MaxCount: setting.GetMaxTokenAutoGroups(), Models: index}
	for _, group := range groups {
		visible := slices.DeleteFunc(index[group], func(name string) bool { return !policy.allows(name) })
		if len(visible) == 0 {
			delete(index, group)
			continue
		}
		catalog.Groups = append(catalog.Groups, group)
		index[group] = visible
	}
	return catalog, nil
}

func (catalog customGroupCatalog) modelNames() []string {
	seen := map[string]bool{}
	names := []string{}
	for _, group := range catalog.Groups {
		for _, name := range catalog.Models[group] {
			if !seen[name] {
				names = append(names, name)
				seen[name] = true
			}
		}
	}
	return names
}

// Preserve omitted fields only within an existing aggregate. A switch from an
// Auto profile must never silently reuse that profile's override list.
func applyCustomTokenGroup(c *gin.Context, token *model.Token, request tokenRequest) bool {
	if common.GetContextKeyInt64(c, constant.ContextKeyTenantID) != model.PlatformTenantID || token.TenantID != model.PlatformTenantID {
		common.ApiErrorI18n(c, i18n.MsgTokenGroupInvalid)
		return false
	}
	groups := request.AutoGroups.Groups
	if !request.AutoGroups.Set && token.Group == service.CustomTokenGroup {
		var err error
		groups, err = token.GetAutoGroups()
		if err != nil {
			common.ApiErrorI18n(c, i18n.MsgTokenGroupInvalid)
			return false
		}
	}
	if len(groups) == 0 || len(groups) > setting.GetMaxTokenAutoGroups() {
		common.ApiErrorI18n(c, i18n.MsgTokenGroupInvalid)
		return false
	}
	user, err := model.GetUserById(c.GetInt("id"), false)
	if err != nil {
		common.ApiError(c, err)
		return false
	}
	if user.TenantID != model.PlatformTenantID || len(service.FilterUserTokenAutoGroups(user.Group, service.CustomTokenGroup, groups)) != len(groups) {
		common.ApiErrorI18n(c, i18n.MsgTokenGroupInvalid)
		return false
	}
	catalog, err := loadCustomGroupCatalog(c, groups, requestModelListPolicy(c))
	if err != nil {
		common.ApiError(c, err)
		return false
	}
	if len(catalog.Groups) != len(groups) {
		common.ApiErrorI18n(c, i18n.MsgTokenGroupInvalid)
		return false
	}
	if request.CrossGroupRetry.Set {
		token.CrossGroupRetry = request.CrossGroupRetry.Value
	} else if token.Group != service.CustomTokenGroup {
		token.CrossGroupRetry = true
	}
	token.Group = service.CustomTokenGroup
	if err = token.SetAutoGroups(groups); err != nil {
		common.ApiError(c, err)
		return false
	}
	return true
}
