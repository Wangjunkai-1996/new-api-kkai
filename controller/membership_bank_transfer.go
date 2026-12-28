package controller

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func AdminMembershipBankOptions(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		membershipAPIError(c, model.ErrMembershipInvalidInput)
		return
	}
	if !model.MembershipEnabled() {
		membershipAPIError(c, model.ErrMembershipDisabled)
		return
	}
	if !model.MembershipPaymentSchemaAvailable() {
		membershipAPIError(c, model.ErrMembershipPaymentSchema)
		return
	}
	user, err := model.GetUserById(id, false)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		membershipAPIError(c, model.ErrMembershipNotFound)
		return
	}
	if err != nil {
		membershipAPIError(c, err)
		return
	}
	if user.TenantID != model.PlatformTenantID || user.Status != common.UserStatusEnabled || user.Role != common.RoleCommonUser {
		membershipAPIError(c, model.ErrMembershipConflict)
		return
	}
	catalog, err := model.GetMembershipCatalog()
	if err != nil {
		membershipAPIError(c, err)
		return
	}
	if !catalog.SalesEnabled {
		membershipAPIError(c, model.ErrMembershipDisabled)
		return
	}
	self, err := model.GetMembershipSelf(id)
	if err != nil {
		membershipAPIError(c, err)
		return
	}
	var active *model.MembershipAccount
	var currentName string
	if self.Account != nil && self.Account.ActiveAt(self.ServerTime) {
		active = self.Account
		currentName = active.TierID
		if self.Tier != nil {
			currentName = self.Tier.Name
		}
	}
	tiers := make([]gin.H, 0, len(catalog.Tiers))
	for _, tier := range catalog.Tiers {
		if !tier.Enabled || tier.Currency != "CNY" || (active != nil && active.TierID != tier.ID && tier.Rank <= active.Rank) {
			continue
		}
		tiers = append(tiers, gin.H{"id": tier.ID, "name": tier.Name, "currency": tier.Currency, "price_minor": tier.PriceMinor, "quota": tier.Quota})
	}
	common.ApiSuccess(c, gin.H{"user_id": id, "username": user.Username, "email": user.Email, "release_id": catalog.ReleaseID, "account": active, "current_name": currentName, "tiers": tiers})
}

func AdminConfirmMembershipBankTransfer(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	var input model.MembershipBankInput
	if err != nil || id <= 0 || common.DecodeJson(http.MaxBytesReader(c.Writer, c.Request.Body, 8192), &input) != nil {
		membershipAPIError(c, model.ErrMembershipInvalidInput)
		return
	}
	actorID := c.GetInt("id")
	order, err := model.ConfirmMembershipBankTransfer(actorID, id, input)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		membershipAPIError(c, model.ErrMembershipNotFound)
		return
	}
	if err != nil {
		membershipAPIError(c, err)
		return
	}
	view, err := membershipOrderResponse(order, true)
	if err != nil {
		membershipAPIError(c, err)
		return
	}
	model.RecordOperationAuditLog(actorID, c.GetInt("role"), "Confirmed corporate transfer for membership", c.ClientIP(), "membership.bank_transfer."+view.Action,
		model.AuditFields{"target_user_id": id, "order_id": order.ID, "trade_no": order.TradeNo, "tier_id": order.TierID, "amount_minor": order.AmountMinor, "currency": order.Currency},
		auditOperatorInfo(c), &model.AuditRequestInfo{Method: c.Request.Method, Route: c.FullPath(), Status: http.StatusOK, Success: true}, c)
	markAuditLogged(c)
	common.ApiSuccess(c, view)
}
