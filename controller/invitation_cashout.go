package controller

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const maxCashoutWireInteger int64 = 1<<53 - 1

var cashoutIdentifier = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
var cashoutOperationKey = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,128}$`)

type cashoutRequest struct {
	identity service.AuthIdentity
	admin    bool
	role     int
	id       string
	ledger   *service.CashoutLedger
}

func beginCashout(c *gin.Context, admin bool) (cashoutRequest, bool) {
	c.Header("Cache-Control", "private, no-store")
	c.Header("Referrer-Policy", "no-referrer")
	c.Header("X-Content-Type-Options", "nosniff")
	id, session := middleware.GetSessionAuthIdentity(c)
	tenant, validTenant := middleware.GetTenantScope(c)
	_, pat := model.ParseAccessTokenSessionID(id.SessionID)
	if pat || !session || c.GetBool("use_access_token") || !validTenant || tenant.TenantID != model.PlatformTenantID || model.DB == nil || (admin && c.GetInt("role") < common.RoleAdminUser) {
		cashoutFailure(c, http.StatusForbidden, "FORBIDDEN")
		return cashoutRequest{}, false
	}
	order := c.Param("id")
	if order != "" && !cashoutIdentifier.MatchString(order) {
		cashoutFailure(c, http.StatusNotFound, "NOT_FOUND")
		return cashoutRequest{}, false
	}
	ledger, _ := service.NewCashoutLedger()
	return cashoutRequest{id, admin, c.GetInt("role"), order, ledger}, true
}

func (s cashoutRequest) can(p authz.Permission) bool {
	return s.admin && authz.Can(s.identity.UserID, s.role, p)
}

func (s cashoutRequest) call(c *gin.Context, action, key string, data any, out any) error {
	if s.ledger == nil {
		return service.ErrCashoutUnavailable
	}
	return s.ledger.Call(c.Request.Context(), service.CashoutCommand{Action: action, UserID: s.identity.UserID, Admin: s.admin, CashoutID: s.id, OperationID: key, Payload: data}, out)
}

func cashoutFailure(c *gin.Context, status int, code string) {
	c.AbortWithStatusJSON(status, gin.H{"success": false, "code": code, "message": code, "data": nil})
}

func cashoutError(c *gin.Context, err error) {
	var remote *service.CashoutError
	switch {
	case errors.As(err, &remote):
		cashoutFailure(c, remote.Status, remote.Code)
	case errors.Is(err, gorm.ErrRecordNotFound), errors.Is(err, service.ErrCashoutAssetNotFound):
		cashoutFailure(c, 404, "NOT_FOUND")
	case errors.Is(err, service.ErrCashoutAssetTooLarge):
		cashoutFailure(c, 413, "INVALID_IMAGE")
	case errors.Is(err, service.ErrCashoutAssetInvalid):
		cashoutFailure(c, 422, "INVALID_IMAGE")
	case errors.Is(err, service.ErrCashoutAssetConflict):
		cashoutFailure(c, 409, "IDEMPOTENCY_CONFLICT")
	default:
		cashoutFailure(c, 503, "DEPENDENCY_UNAVAILABLE")
	}
}

type cashoutCapabilities struct {
	CanApply       bool     `json:"canApply"`
	HasCashHistory bool     `json:"hasCashHistory"`
	CanClaim       bool     `json:"canClaim"`
	Channels       []string `json:"channels"`
	PolicyVersion  string   `json:"policyVersion"`
	NoticeVersion  string   `json:"noticeVersion"`
	Notice         string   `json:"notice,omitempty"`
	ReasonCode     string   `json:"reasonCode,omitempty"`
}

func activeCashoutChannels(available []string) []string {
	channels := make([]string, 0, 2)
	for _, ch := range []string{"wechat", "alipay"} {
		if slices.Contains(available, ch) && service.CashoutPayoutAccount(ch) != "" {
			channels = append(channels, ch)
		}
	}
	return channels
}

func cashoutOpeningReady(c *gin.Context) bool {
	if common.IsStandbyReadonly() || !service.CashoutReadSchemaReady(c.Request.Context(), model.DB) {
		return false
	}
	days, err := strconv.Atoi(os.Getenv("KKAI_CASHOUT_PROFILE_RETENTION_DAYS"))
	if err != nil || days < 1 || days > 36500 {
		return false
	}
	_, err = service.NewCashoutAssets()
	return err == nil
}

func (s cashoutRequest) capabilities(c *gin.Context) (cashoutCapabilities, error) {
	var caps cashoutCapabilities
	action := "capabilities"
	if s.admin {
		action = "admin-capabilities"
	}
	err := s.call(c, action, "", nil, &caps)
	caps.Channels = activeCashoutChannels(caps.Channels)
	caps.CanApply = !s.admin && s.role == common.RoleCommonUser && caps.CanApply && len(caps.Channels) > 0 && caps.NoticeVersion != "" && strings.TrimSpace(caps.Notice) != "" && cashoutOpeningReady(c)
	if !caps.CanApply && caps.ReasonCode == "" {
		caps.ReasonCode = "CASHOUT_UNAVAILABLE"
	}
	return caps, err
}

type cashoutRow struct {
	ID           string `json:"cashoutId"`
	UserID       int    `json:"userId"`
	Status       string `json:"cashStatus"`
	Channel      string `json:"channel"`
	CashMinor    int64  `json:"cashMinor"`
	CreatedAt    string `json:"createdAt"`
	SettledAt    string `json:"settledAt,omitempty"`
	RefundPaused bool   `json:"refundPaused"`
	PublicReason string `json:"publicReason,omitempty"`
}

type cashoutDetail struct {
	cashoutRow
	Version             int64    `json:"version"`
	GrossMinor          int64    `json:"grossMinor"`
	DeductionMinor      int64    `json:"deductionMinor"`
	CreditDisplay       string   `json:"creditDisplay"`
	RecordCount         int64    `json:"recordCount"`
	PayeeNameMasked     string   `json:"payeeNameMasked,omitempty"`
	ReceiptImageState   string   `json:"receiptImageState,omitempty"`
	AllowedActions      []string `json:"allowedActions"`
	PaidAt              string   `json:"paidAt,omitempty"`
	AttemptID           string   `json:"attemptId,omitempty"`
	ProofID             string   `json:"proofId,omitempty"`
	ProofVersion        int64    `json:"proofVersion,omitempty"`
	ReceiptVersion      int64    `json:"receiptVersion,omitempty"`
	CopyVersion         int64    `json:"copyVersion,omitempty"`
	Account             string   `json:"account,omitempty"`
	IsOperator          bool     `json:"isOperator,omitempty"`
	ClosePending        bool     `json:"closePending,omitempty"`
	ReportedPaid        bool     `json:"reportedPaid,omitempty"`
	CollectionExpiresAt string   `json:"collectionExpiresAt,omitempty"`
	VerificationDigest  string   `json:"verificationDigest,omitempty"`
}

type cashoutLedgerDetail struct {
	cashoutDetail
	TransactionID string `json:"transactionId"`
	ReceiptNo     string `json:"receiptNo"`
	ProfileDigest string `json:"profileDigest"`
	ProfileID     string `json:"profileId"`

	ProofDigest string `json:"proofDigest"`
	CopyID      string `json:"copyId"`
	CopyDigest  string `json:"copyDigest"`
	FeedbackRef string `json:"feedbackRef"`
}

type cashoutPublicReceipt struct {
	ID              string `json:"cashoutId"`
	Status          string `json:"cashStatus"`
	Channel         string `json:"channel"`
	Currency        string `json:"currency"`
	CashMinor       int64  `json:"cashMinor"`
	PayeeNameMasked string `json:"payeeNameMasked"`
	TransactionID   string `json:"transactionId"`
	PaidAt          string `json:"paidAt"`
	SettledAt       string `json:"settledAt"`
	ImageState      string `json:"receiptImageState"`
}

func (s cashoutRequest) detail(c *gin.Context, action string) (cashoutLedgerDetail, error) {
	var d cashoutLedgerDetail
	var payload any
	if action == "collection" {
		purpose := "name"
		if strings.HasSuffix(c.Request.URL.Path, "/image") {
			purpose = "image"
		}
		payload = gin.H{"sessionBinding": s.sessionDigest(), "purpose": purpose}
	}
	if err := s.call(c, action, "", payload, &d); err != nil {
		return d, err
	}
	if d.ID != s.id || d.UserID <= 0 || d.Version <= 0 || d.CashMinor <= 0 || d.CashMinor > maxCashoutWireInteger ||
		d.GrossMinor > maxCashoutWireInteger || d.GrossMinor < d.CashMinor || d.GrossMinor-d.DeductionMinor != d.CashMinor || d.DeductionMinor < 0 || (d.Channel != "wechat" && d.Channel != "alipay") {
		return d, service.ErrCashoutUnavailable
	}
	if !s.admin && d.UserID != s.identity.UserID {
		return d, &service.CashoutError{Status: 404, Code: "NOT_FOUND"}
	}
	return d, nil
}

func (s cashoutRequest) sessionDigest() string {
	return cashoutDigest([]any{"cashout-session-v1", s.identity})
}

func (s cashoutRequest) verifyDigest(d cashoutLedgerDetail) string {
	// Binds the server-owned amount, account, recipient snapshot, attempt, and
	// evidence references to one order version and interactive session.
	account := d.Account
	if d.AttemptID == "" && d.Status == "awaiting_payment" {
		account = service.CashoutPayoutAccount(d.Channel)
	}
	return cashoutDigest([]any{"cashout-verification-v1", s.sessionDigest(), d.ID, d.Version, d.CashMinor, d.Channel, account, d.ProfileID, d.ProfileDigest, d.AttemptID, d.ProofVersion, d.ProofDigest, d.ReceiptVersion, d.CopyVersion, d.CopyDigest})
}

func cashoutDigest(data any) string {
	raw, _ := common.Marshal(data)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func (s cashoutRequest) permittedAction(action string) bool {
	switch action {
	case "notifications-read":
		return s.can(authz.CashoutRead)
	case "approve", "reject", "review":
		return s.can(authz.CashoutReview)
	case "reconcile", "assign-reconciliation", "close-unpaid", "withhold", "republish":
		return s.can(authz.CashoutReconcile)
	case "claim", "collection", "hide-collection", "report-paid", "proofs", "receipt", "redactions", "settle", "attempt":
		return s.can(authz.CashoutPay)
	case "audit-access":
		return s.can(authz.CashoutAudit)
	case "policy", "update-policy":
		return s.can(authz.CashoutConfigure)
	default:
		return false
	}
}

func (s cashoutRequest) publicDetail(c *gin.Context, d cashoutLedgerDetail) cashoutDetail {
	result := d.cashoutDetail
	result.AllowedActions = make([]string, 0, len(d.AllowedActions))
	for _, action := range d.AllowedActions {
		allowed := !s.admin && slices.Contains([]string{"withdraw", "user-receipt", "feedback"}, action) || s.admin && s.permittedAction(action)
		if action == "claim" && service.CashoutPayoutAccount(d.Channel) == "" {
			allowed = false
		}
		if s.admin && action == "redactions" && d.Status == "paid" {
			allowed = s.can(authz.CashoutReconcile) && s.can(authz.CashoutAudit)
		}
		if allowed {
			result.AllowedActions = append(result.AllowedActions, action)
		}
	}
	if s.admin && d.UserID != s.identity.UserID && s.can(authz.CashoutAudit) && d.ProofID != "" && d.Status == "paid" {
		result.AllowedActions = append(result.AllowedActions, "audit-access")
	}
	if !s.admin {
		result.AttemptID = ""
		result.ClosePending = false
		result.ReportedPaid = false
		result.VerificationDigest = ""
	}
	if !d.IsOperator || !s.can(authz.CashoutPay) || d.Status != "paying" && d.Status != "reconciling" {
		result.IsOperator = false
		result.CollectionExpiresAt = ""
		result.Account = ""
		result.ProofID = ""
		result.ProofVersion = 0
		result.ReceiptVersion = 0
		result.CopyVersion = 0
	}
	if s.admin {
		if d.Status == "paid" && s.can(authz.CashoutReconcile) {
			result.CopyVersion = d.CopyVersion
		}
		result.VerificationDigest = s.verifyDigest(d)
		if c.Request.Method == http.MethodGet && d.Status == "paid" && s.can(authz.CashoutReconcile) && d.ReceiptImageState == "withheld" {
			if s.can(authz.CashoutAudit) {
				result.ProofID = d.ProofID
			}
			result.ProofVersion = d.ProofVersion
			result.ReceiptVersion = d.ReceiptVersion
			result.CopyVersion = d.CopyVersion
		}
	}
	// The ledger retains monotonic counters even when a new proof invalidates
	// its dependent receipt and user copy. Only advertise usable evidence.
	if d.TransactionID == "" {
		result.ReceiptVersion = 0
	}
	if d.CopyID == "" {
		result.CopyVersion = 0
	}
	return result
}

func (s cashoutRequest) canRead(action string) bool {
	switch action {
	case "policy":
		return s.can(authz.CashoutConfigure)
	case "operations", "resolve-operation":
		return s.can(authz.CashoutRead) || s.can(authz.CashoutConfigure)
	default:
		return s.can(authz.CashoutRead)
	}
}

func CashoutRead(admin bool, action string) gin.HandlerFunc {
	return func(c *gin.Context) {
		s, ok := beginCashout(c, admin)
		if !ok {
			return
		}
		if action == "capabilities" {
			caps, err := s.capabilities(c)
			if err != nil {
				if os.Getenv("INVITATION_CASHOUT_URL") != "" {
					cashoutError(c, err)
					return
				}
				caps = cashoutCapabilities{Channels: []string{}, ReasonCode: "CASHOUT_UNAVAILABLE"}
			}
			if admin {
				ready := s.ledger != nil && err == nil
				common.ApiSuccess(c, gin.H{"canList": ready && s.can(authz.CashoutRead), "canReview": s.can(authz.CashoutReview),
					"canPay": s.can(authz.CashoutPay), "canAudit": s.can(authz.CashoutAudit), "canConfigure": ready && s.can(authz.CashoutConfigure),
					"canReconcile": s.can(authz.CashoutReconcile), "canClaim": ready && caps.CanClaim && s.can(authz.CashoutPay) && len(caps.Channels) > 0})
			} else {
				common.ApiSuccess(c, caps)
			}
			return
		}
		if admin && !s.canRead(action) {
			cashoutFailure(c, 403, "FORBIDDEN")
			return
		}
		switch action {
		case "notifications":
			var feed struct {
				Items []struct {
					EventID   string `json:"eventId"`
					ID        string `json:"cashoutId"`
					Action    string `json:"action"`
					CreatedAt string `json:"createdAt"`
				} `json:"items"`
				Unread int64 `json:"unread"`
			}
			if err := s.call(c, action, "", nil, &feed); err != nil {
				cashoutError(c, err)
				return
			}
			common.ApiSuccess(c, feed)
		case "preview":
			s.quote(c, "preview", "")
		case "policy":
			var policy cashoutPolicy
			if err := s.call(c, action, "", nil, &policy); err != nil {
				cashoutError(c, err)
				return
			}
			policy.InstalledChannels = activeCashoutChannels([]string{"wechat", "alipay"})
			common.ApiSuccess(c, policy)
		case "operations":
			s.readOperation(c, action)
		case "list":
			var filter struct {
				Page       int    `form:"page"`
				PageSize   int    `form:"pageSize"`
				CashStatus string `form:"cashStatus"`
				ID         string `form:"cashoutId"`
				UserID     int    `form:"userId"`
				From       string `form:"from"`
				To         string `form:"to"`
			}
			filter.Page, filter.PageSize = 1, 20
			if c.ShouldBindQuery(&filter) != nil || filter.Page < 1 || filter.Page > 1_000_000 || filter.PageSize < 1 || filter.PageSize > 100 || filter.UserID < 0 || filter.ID != "" && !cashoutIdentifier.MatchString(filter.ID) {
				cashoutFailure(c, 400, "INVALID_FIELD")
				return
			}
			var list struct {
				Items        []cashoutRow `json:"items"`
				Total        int64        `json:"total"`
				Page         int          `json:"page"`
				PageSize     int          `json:"pageSize"`
				PendingCount int64        `json:"pendingCount"`
			}
			if err := s.call(c, action, "", gin.H{"page": filter.Page, "pageSize": filter.PageSize, "cashStatus": filter.CashStatus, "cashoutId": filter.ID, "userId": filter.UserID, "from": filter.From, "to": filter.To}, &list); err != nil {
				cashoutError(c, err)
				return
			}
			common.ApiSuccess(c, list)
		case "detail", "attempt", "collection", "user-receipt", "feedback":
			if admin && action != "detail" && !s.permittedAction(action) {
				cashoutFailure(c, 403, "FORBIDDEN")
				return
			}
			lookup := action
			if action == "feedback" {
				lookup = "user-receipt"
			}
			d, err := s.detail(c, lookup)
			if err != nil {
				cashoutError(c, err)
				return
			}
			switch action {
			case "collection":
				a, err := s.collectionAsset(c, d)
				if err != nil {
					cashoutError(c, err)
					return
				}
				auditCashoutRead(c, s, "collection")
				common.ApiSuccess(c, gin.H{"payeeName": a.Name, "account": d.Account, "expiresAt": d.CollectionExpiresAt})
			case "user-receipt":
				if !validUserCashoutReceipt(d) {
					cashoutFailure(c, 404, "NOT_FOUND")
					return
				}
				common.ApiSuccess(c, cashoutPublicReceipt{d.ID, d.Status, d.Channel, "CNY", d.CashMinor, d.PayeeNameMasked, d.TransactionID, d.PaidAt, d.SettledAt, d.ReceiptImageState})
			case "feedback":
				if d.FeedbackRef == "" {
					cashoutFailure(c, 404, "NOT_FOUND")
					return
				}
				ticket, err := model.CashoutFeedbackTicket(c.Request.Context(), model.DB, s.id, s.identity.UserID, d.FeedbackRef, false)
				if err != nil {
					cashoutError(c, err)
					return
				}
				common.ApiSuccess(c, gin.H{"ticketId": ticket.ID, "status": ticket.Status})
			case "attempt":
				if !d.IsOperator || d.AttemptID == "" || (d.Status != "paying" && d.Status != "reconciling") {
					cashoutFailure(c, 403, "FORBIDDEN")
					return
				}
				var receipt any
				if d.TransactionID != "" {
					receipt = gin.H{"transactionId": d.TransactionID, "receiptNo": d.ReceiptNo, "paidMinor": d.CashMinor, "paidAt": d.PaidAt}
				}
				auditCashoutRead(c, s, "attempt")
				common.ApiSuccess(c, gin.H{"attemptId": d.AttemptID, "receipt": receipt, "expectedVersion": d.Version})
			default:
				common.ApiSuccess(c, s.publicDetail(c, d))
			}
		default:
			cashoutFailure(c, 404, "NOT_FOUND")
		}
	}
}

func validUserCashoutReceipt(d cashoutLedgerDetail) bool {
	return d.Status == "paid" && d.TransactionID != "" && d.SettledAt != "" && d.PaidAt != "" && d.PayeeNameMasked != "" &&
		slices.Contains([]string{"published", "processing", "withheld"}, d.ReceiptImageState)
}

func auditCashoutRead(c *gin.Context, s cashoutRequest, action string) {
	model.RecordAuditLog(c, model.AuditLog{UserId: s.identity.UserID, ActorRole: s.role, Category: model.AuditCategoryOperation, Action: "invitation_cashout." + action, Success: true, Status: 200, Content: "Invitation cashout " + s.id})
}

func formCashoutInt(c *gin.Context, key string) int64 {
	value, _ := strconv.ParseInt(c.PostForm(key), 10, 64)
	return value
}
