package controller

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func walletRefundError(c *gin.Context, err error) {
	status, code := 503, "REFUND_DEPENDENCY_UNAVAILABLE"
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		status, code = 404, "NOT_FOUND"
	case errors.Is(err, service.ErrRefundInvalid):
		status, code = 400, "VALIDATION_FAILED"
	case errors.Is(err, service.ErrRefundForbidden):
		status, code = 403, "FORBIDDEN"
	case errors.Is(err, service.ErrRefundStale):
		status, code = 409, "REFUND_QUOTE_STALE"
	case errors.Is(err, model.ErrWalletRefundConflict):
		status, code = 409, "REFUND_VERSION_CONFLICT"
	case errors.Is(err, model.ErrWalletRefundEvidence), errors.Is(err, model.ErrWalletRefundFunding):
		status, code = 422, "REFUND_EVIDENCE_MISMATCH"
	}
	c.AbortWithStatusJSON(status, gin.H{"success": false, "code": code, "message": code})
}

func refundScope(c *gin.Context) (service.RefundScope, bool) {
	id, session := middleware.GetSessionAuthIdentity(c)
	tenant, ok := middleware.GetTenantContext(c)
	user, e := strconv.Atoi(c.Param("id"))
	role := c.GetInt("role")
	s := service.RefundScope{UserID: user, ActorID: id.UserID, Role: role}
	if !session || c.GetBool("use_access_token") || !ok || tenant.TenantID != model.PlatformTenantID || role < common.RoleAdminUser {
		walletRefundError(c, service.ErrRefundForbidden)
		return s, false
	}
	if e != nil || user <= 0 {
		walletRefundError(c, service.ErrRefundInvalid)
		return s, false
	}
	if model.DB == nil || !model.DB.Migrator().HasTable(&model.WalletRefundCase{}) || c.Request.Method != http.MethodGet && common.IsStandbyReadonly() {
		walletRefundError(c, service.ErrRefundUnavailable)
		return s, false
	}
	var u model.User
	target := model.DB.WithContext(c.Request.Context()).Select("id", "role").Where("id = ? AND tenant_id = 0", user)
	// Soft-deleted accounts retain their role for historical access checks.
	// Hard deletion removes the role and therefore closes this user-scoped path.
	if c.Request.Method == http.MethodGet {
		target = target.Unscoped()
	}
	if err := target.First(&u).Error; err != nil {
		walletRefundError(c, err)
		return s, false
	}
	if role != common.RoleRootUser && role <= u.Role {
		walletRefundError(c, service.ErrRefundForbidden)
		return s, false
	}
	return s, true
}
func WalletRefundQuote(c *gin.Context) {
	s, ok := refundScope(c)
	if !ok {
		return
	}
	if !service.WalletRefundNewEnabled(c.Request.Context()) {
		walletRefundError(c, service.ErrRefundUnavailable)
		return
	}
	q, e := service.WalletAdminRefundQuote(c.Request.Context(), s)
	if e != nil {
		walletRefundError(c, e)
		return
	}
	common.ApiSuccess(c, q)
}
func writeRefundDetail(c *gin.Context, s service.RefundScope, id string, status int) {
	d, e := service.WalletRefundDetail(model.DB.WithContext(c.Request.Context()), s.UserID, id)
	if e != nil {
		walletRefundError(c, e)
		return
	}
	canManage := authz.Can(s.ActorID, s.Role, authz.WalletRefundManage)
	if !canManage {
		d.AllowedActions = []string{}
	}
	canSettle := authz.Can(s.ActorID, s.Role, authz.WalletRefundSettle)
	for n := range d.Items {
		item := &d.Items[n]
		if !canSettle {
			item.AllowedActions = []string{}
		} else if d.FeeRateBPS != 0 && item.State == "pending" && d.ActorID != s.ActorID {
			// A second operator must explicitly take over before touching this payout.
			item.ClaimedBy = d.ActorID
			item.AllowedActions = []string{"claim"}
		}
		if canManage && d.ActorID == s.ActorID && d.State == "processing" && item.CanRegisterPayout(s.ActorID) {
			item.AllowedActions = append(item.AllowedActions, "mark-paid")
		}
	}
	if status == 201 && d.State == "preparing" {
		status = 202
	}
	c.JSON(status, gin.H{"success": true, "data": d})
}
func WalletRefundConfirm(c *gin.Context) {
	s, ok := refundScope(c)
	if !ok {
		return
	}
	var in struct {
		Token  string `json:"quote_token"`
		Reason string `json:"reason"`
	}
	if !invoiceDecode(c, &in) {
		return
	}
	key := c.GetHeader("Idempotency-Key")
	if !walletKeyPattern.MatchString(key) {
		walletRefundError(c, service.ErrRefundInvalid)
		return
	}
	reason, e := service.RefundReason(in.Reason)
	if e != nil {
		walletRefundError(c, e)
		return
	}
	if prior, e := service.ReplayWalletRefundConfirmation(model.DB.WithContext(c.Request.Context()), s, key, in.Token, reason); e == nil {
		writeRefundDetail(c, s, prior, 200)
		return
	} else if !errors.Is(e, gorm.ErrRecordNotFound) {
		walletRefundError(c, e)
		return
	}
	if !service.WalletRefundNewEnabled(c.Request.Context()) {
		walletRefundError(c, service.ErrRefundUnavailable)
		return
	}
	digest, e := service.RefundTokenDigest(in.Token, s, true)
	if e != nil {
		walletRefundError(c, e)
		return
	}
	h := sha256.Sum256([]byte(reason))
	if requireAdminUserProof(c, service.VerificationScopeAdminUserRefund, service.AdminUserRefundContext{UserID: s.UserID, QuoteDigest: digest, ReasonDigest: hex.EncodeToString(h[:])}) == nil {
		return
	}
	id, e := service.AcceptWalletRefund(c.Request.Context(), s, key, in.Token, reason)
	if e != nil {
		walletRefundError(c, e)
		return
	}
	writeRefundDetail(c, s, id, 201)
}
func WalletRefundGet(c *gin.Context) {
	s, ok := refundScope(c)
	if ok {
		writeRefundDetail(c, s, c.Param("refund_id"), 200)
	}
}
func WalletRefundList(c *gin.Context) {
	s, ok := refundScope(c)
	if !ok {
		return
	}
	filter, ok := invoiceFilter(c)
	if !ok {
		return
	}
	db := model.DB.WithContext(c.Request.Context())
	q := db.Model(&model.WalletRefundCase{}).Where("user_id = ?", s.UserID)
	if key := c.Query("operation_key"); key != "" {
		id, err := service.WalletRefundReplay(db, s, key, "confirm", "")
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			walletRefundError(c, err)
			return
		}
		q = q.Where("id = ?", id)
	}
	if id := c.Query("refund_id"); id != "" {
		q = q.Where("id = ?", id)
	}
	if ord := c.Query("trade_no"); ord != "" {
		q = q.Where("id IN (?)", db.Model(&model.WalletRefundItem{}).Select("case_id").Where("trade_no = ?", ord))
	}
	if st := c.Query("state"); st != "" {
		q = q.Where("state = ?", st)
	}
	var total int64
	var rows []model.WalletRefundCase
	if e := q.Count(&total).Error; e != nil {
		walletRefundError(c, e)
		return
	}
	if e := q.Order("created_at DESC,id DESC").Offset((filter.P - 1) * filter.PageSize).Limit(filter.PageSize).Find(&rows).Error; e != nil {
		walletRefundError(c, e)
		return
	}
	common.ApiSuccess(c, gin.H{"items": rows, "total": total})
}
func WalletRefundMutation(action string) gin.HandlerFunc {
	return func(c *gin.Context) {
		s, ok := refundScope(c)
		if !ok {
			return
		}
		key := c.GetHeader("Idempotency-Key")
		if !walletKeyPattern.MatchString(key) {
			walletRefundError(c, service.ErrRefundInvalid)
			return
		}
		var in service.RefundActionInput
		if !invoiceDecode(c, &in) {
			return
		}
		id, e := service.RefundAction(model.DB.WithContext(c.Request.Context()), s, c.Param("refund_id"), c.Param("item_id"), action, key, in)
		if e != nil {
			walletRefundError(c, e)
			return
		}
		if id != "" {
			writeRefundDetail(c, s, id, 200)
			return
		}
		common.ApiSuccess(c, gin.H{"recorded": true})
	}
}
func WalletRefundActivity(c *gin.Context) {
	identity, ok := middleware.GetSessionAuthIdentity(c)
	scope, site := middleware.GetTenantContext(c)
	if !ok || c.GetBool("use_access_token") || !site || scope.TenantID != 0 {
		walletRefundError(c, service.ErrRefundForbidden)
		return
	}
	f, ok := invoiceFilter(c)
	if !ok {
		return
	}
	type view struct {
		ID        string           `json:"id"`
		Kind      string           `json:"kind"`
		Quota     string           `json:"quota"`
		CreatedAt int64            `json:"created_at"`
		Amount    *dto.WalletMoney `json:"amount,omitempty"`
	}
	result := []view{}
	var total int64
	if model.DB == nil {
		walletRefundError(c, service.ErrRefundUnavailable)
		return
	}
	if model.DB.Migrator().HasTable(&model.WalletRefundActivity{}) {
		db := model.DB.WithContext(c.Request.Context())
		q := db.Model(&model.WalletRefundActivity{}).Where("user_id = ?", identity.UserID)
		var rows []model.WalletRefundActivity
		if e := q.Count(&total).Error; e != nil {
			walletRefundError(c, e)
			return
		}
		if e := q.Order("id DESC").Offset((f.P - 1) * f.PageSize).Limit(f.PageSize).Find(&rows).Error; e != nil {
			walletRefundError(c, e)
			return
		}
		for _, r := range rows {
			result = append(result, view{strconv.FormatInt(r.ID, 10), r.Kind, strconv.FormatInt(r.Quota, 10), r.CreatedAt, model.WalletRefundMoney(r.AmountMinor, r.Currency, r.Exponent)})
		}
	}
	common.ApiSuccess(c, gin.H{"items": result, "total": total})
}
