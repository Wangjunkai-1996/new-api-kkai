package controller

import (
	"mime/multipart"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const (
	cashoutAuditPurpose   = "cashout_proof_audit"
	cashoutPreviewPurpose = "cashout_copy_preview"
)

func (s cashoutRequest) collectionAsset(c *gin.Context, d cashoutLedgerDetail) (service.CashoutAsset, error) {
	if !s.admin || d.UserID == s.identity.UserID || !d.IsOperator || d.ReportedPaid || d.RefundPaused || d.Status != "paying" || d.Account == "" || d.Account != service.CashoutPayoutAccount(d.Channel) || !slices.Contains(d.AllowedActions, "collection") {
		return service.CashoutAsset{}, &service.CashoutError{Status: 403, Code: "FORBIDDEN"}
	}
	store, err := service.NewCashoutAssets()
	if err != nil {
		return service.CashoutAsset{}, err
	}
	a, err := store.Read(c.Request.Context(), d.ProfileID, service.CashoutCollectionQR, "", "", d.UserID)
	if err != nil {
		return service.CashoutAsset{}, err
	}
	if a.Channel != d.Channel || a.Name == "" || a.MaskedName != d.PayeeNameMasked || a.Digest != d.ProfileDigest {
		return service.CashoutAsset{}, service.ErrCashoutAssetConflict
	}
	return a, nil
}

func readCashoutProof(c *gin.Context, d cashoutLedgerDetail, copyImage bool) (service.CashoutAsset, error) {
	store, err := service.NewCashoutAssets()
	if err != nil {
		return service.CashoutAsset{}, err
	}
	if copyImage {
		a, err := store.Read(c.Request.Context(), d.CopyID, service.CashoutPayoutRedacted, d.ID, d.AttemptID, 0)
		if err != nil {
			return a, err
		}
		if a.ProofID != d.ProofID || a.Digest != d.CopyDigest || d.ReceiptVersion <= 0 || a.ReceiptVersion != d.ReceiptVersion || d.CopyVersion <= 0 {
			return a, service.ErrCashoutAssetConflict
		}
		return a, nil
	}
	a, err := store.Read(c.Request.Context(), d.ProofID, service.CashoutPayoutProof, d.ID, d.AttemptID, 0)
	if err != nil {
		return a, err
	}
	if a.Digest != d.ProofDigest || d.ProofVersion <= 0 {
		return a, service.ErrCashoutAssetConflict
	}
	return a, nil
}

// Auth flows persist token hashes only. An audited view is time limited. A
// successful preview permits exactly one confirmation of this evidence version.
func (s cashoutRequest) imageGrant(d cashoutLedgerDetail, purpose string, ttl time.Duration) (string, time.Time, error) {
	// Use the same time zone as model.ConsumeAuthFlowWithAction for SQLite text comparisons.
	expiry := time.Now().Add(ttl)
	token, _, err := model.CreateAuthFlow(model.AuthFlowCreate{UserId: s.identity.UserID, SessionId: s.identity.SessionID, Purpose: purpose, Payload: s.verifyDigest(d), ExpiresAt: expiry})
	return token, expiry, err
}

func (s cashoutRequest) validGrant(d cashoutLedgerDetail, purpose, token string) bool {
	if token == "" || len(token) > 256 {
		return false
	}
	match := model.AuthFlowMatch{Purpose: purpose, UserId: s.identity.UserID, SessionId: s.identity.SessionID}
	if purpose == cashoutPreviewPurpose {
		_, err := model.ConsumeAuthFlowWithAction(token, match, func(_ *gorm.DB, f *model.AuthFlow) error {
			if f.Payload != s.verifyDigest(d) {
				return model.ErrAuthFlowInvalid
			}
			return nil
		})
		return err == nil
	}
	f, err := model.GetAuthFlow(token, match)
	return err == nil && f.Payload == s.verifyDigest(d)
}

func CashoutImage(admin bool, kind string) gin.HandlerFunc {
	return func(c *gin.Context) {
		s, ok := beginCashout(c, admin)
		if !ok {
			return
		}
		if admin && (!s.can(authz.CashoutRead) || kind == "collection" && !s.can(authz.CashoutPay)) {
			cashoutFailure(c, 403, "FORBIDDEN")
			return
		}
		lookup := "detail"
		if kind == "user-receipt" || kind == "collection" {
			lookup = kind
		}
		d, err := s.detail(c, lookup)
		if err != nil {
			cashoutError(c, err)
			return
		}
		var a service.CashoutAsset
		switch kind {
		case "collection":
			a, err = s.collectionAsset(c, d)
		case "user-receipt":
			if admin || !validUserCashoutReceipt(d) || d.ReceiptImageState != "published" {
				cashoutFailure(c, 404, "NOT_FOUND")
				return
			}
			a, err = readCashoutProof(c, d, true)
			if err == nil {
				// Revocation or replacement while the file was being read wins.
				current, check := s.detail(c, lookup)
				if check != nil || current.ReceiptImageState != "published" || current.CopyID != d.CopyID || current.CopyVersion != d.CopyVersion || current.CopyDigest != a.Digest {
					cashoutFailure(c, 404, "NOT_FOUND")
					return
				}
			}
		case "proofs", "redactions":
			if !admin || d.UserID == s.identity.UserID {
				cashoutFailure(c, 403, "FORBIDDEN")
				return
			}
			if d.Status == "paid" {
				if kind == "proofs" && (!s.can(authz.CashoutAudit) || !s.validGrant(d, cashoutAuditPurpose, c.GetHeader("X-Cashout-Audit"))) ||
					kind == "redactions" && (!s.can(authz.CashoutReconcile) || !slices.Contains(d.AllowedActions, "republish")) {
					cashoutFailure(c, 403, "FORBIDDEN")
					return
				}
			} else if !s.can(authz.CashoutPay) || !d.IsOperator || !d.ReportedPaid || !slices.Contains([]string{"paying", "reconciling"}, d.Status) {
				cashoutFailure(c, 403, "FORBIDDEN")
				return
			}
			a, err = readCashoutProof(c, d, kind == "redactions")
			if err == nil && kind == "redactions" {
				if common.IsStandbyReadonly() {
					cashoutError(c, service.ErrCashoutUnavailable)
					return
				}
				token, _, grantErr := s.imageGrant(d, cashoutPreviewPurpose, 5*time.Minute)
				if grantErr != nil {
					cashoutError(c, grantErr)
					return
				}
				c.Header("X-Cashout-Preview", token)
			}
		default:
			cashoutFailure(c, 404, "NOT_FOUND")
			return
		}
		if err != nil {
			cashoutError(c, err)
			return
		}
		auditCashoutRead(c, s, kind+"_image")
		c.Data(http.StatusOK, a.MIME, a.Bytes)
	}
}

type cashoutManagementInput struct {
	AuditToken       string                `json:"auditToken,omitempty"`
	ExpectedVersion  int64                 `json:"expectedVersion"`
	AttemptID        string                `json:"attemptId,omitempty"`
	Reason           string                `json:"reason,omitempty"`
	PublicReason     string                `json:"publicReason,omitempty"`
	Note             string                `json:"note,omitempty"`
	Decision         string                `json:"decision,omitempty"`
	OperatorID       int                   `json:"operatorId,omitempty"`
	EvidenceRef      string                `json:"evidenceRef,omitempty"`
	ProofID          string                `json:"proofId,omitempty"`
	ProofVersion     int64                 `json:"proofVersion,omitempty"`
	ReceiptVersion   int64                 `json:"receiptVersion,omitempty"`
	CopyVersion      int64                 `json:"copyVersion,omitempty"`
	AccountConfirmed bool                  `json:"accountConfirmed,omitempty"`
	TransactionID    string                `json:"transactionId,omitempty"`
	ReceiptNo        string                `json:"receiptNo,omitempty"`
	PaidMinor        int64                 `json:"paidMinor,omitempty"`
	PaidAt           string                `json:"paidAt,omitempty"`
	Rects            []service.CashoutRect `json:"rects,omitempty"`
	PrivacyReviewed  bool                  `json:"privacyReviewed,omitempty"`
	PreviewToken     string                `json:"previewToken,omitempty"`
}

func (s cashoutRequest) manage(c *gin.Context, action, key string) {
	d, err := s.detail(c, "detail")
	if err != nil {
		cashoutError(c, err)
		return
	}
	if d.UserID == s.identity.UserID || !slices.Contains(s.publicDetail(c, d).AllowedActions, action) {
		cashoutFailure(c, 403, "FORBIDDEN")
		return
	}
	var in cashoutManagementInput
	var upload multipart.File
	if action == "proofs" {
		upload, err = cashoutUpload(c)
		if err != nil {
			cashoutError(c, err)
			return
		}
		defer upload.Close()
		in.ExpectedVersion = formCashoutInt(c, "expectedVersion")
		in.AttemptID = c.PostForm("attemptId")
	} else if !decodeCashout(c, &in) {
		return
	}
	if in.ExpectedVersion != d.Version || d.AttemptID != "" && d.AttemptID != in.AttemptID {
		cashoutFailure(c, 409, "STALE_VERSION")
		return
	}
	payload := gin.H{"expectedVersion": d.Version, "attemptId": d.AttemptID}
	switch action {
	case "approve":
	case "reject":
		reason := strings.TrimSpace(in.Reason)
		if reason == "" {
			reason = strings.TrimSpace(in.PublicReason)
		}
		if reason == "" {
			cashoutFailure(c, 400, "INVALID_FIELD")
			return
		}
		payload["publicReason"] = reason
	case "claim":
		account := service.CashoutPayoutAccount(d.Channel)
		if account == "" || d.RefundPaused {
			cashoutFailure(c, 409, "CHANNEL_UNAVAILABLE")
			return
		}
		store, e := service.NewCashoutAssets()
		if e != nil {
			cashoutError(c, e)
			return
		}
		a, e := store.Read(c.Request.Context(), d.ProfileID, service.CashoutCollectionQR, "", "", d.UserID)
		if e != nil || a.Digest != d.ProfileDigest || a.Channel != d.Channel || a.MaskedName != d.PayeeNameMasked {
			cashoutFailure(c, 422, "EVIDENCE_REQUIRED")
			return
		}
		payload["account"], payload["sessionBinding"] = account, s.sessionDigest()
	case "hide-collection":
		payload["sessionBinding"] = s.sessionDigest()
	case "report-paid":
		if !d.IsOperator || d.ReportedPaid {
			cashoutFailure(c, 409, "STALE_VERSION")
			return
		}
	case "reconcile", "withhold":
		if action == "withhold" && (in.CopyVersion <= 0 || in.CopyVersion != d.CopyVersion) {
			cashoutFailure(c, 409, "STALE_VERSION")
			return
		}
		payload["reason"] = in.Reason
	case "assign-reconciliation":
		if in.OperatorID <= 0 || in.OperatorID == d.UserID || in.OperatorID == s.identity.UserID {
			cashoutFailure(c, 400, "INVALID_FIELD")
			return
		}
		operator, e := model.GetUserById(in.OperatorID, false)
		if e != nil || operator.TenantID != model.PlatformTenantID || operator.Status != common.UserStatusEnabled || operator.Role < common.RoleAdminUser ||
			!authz.Can(in.OperatorID, operator.Role, authz.CashoutPay) || !authz.Can(in.OperatorID, operator.Role, authz.CashoutRead) {
			cashoutFailure(c, 403, "FORBIDDEN")
			return
		}
		payload["operatorId"], payload["reason"] = in.OperatorID, in.Reason
	case "close-unpaid":
		if d.ReportedPaid || strings.TrimSpace(in.Reason) == "" || strings.TrimSpace(in.EvidenceRef) == "" {
			cashoutFailure(c, 422, "EVIDENCE_REQUIRED")
			return
		}
		payload["reason"], payload["evidenceRef"] = in.Reason, in.EvidenceRef
	case "review":
		payload["decision"], payload["note"] = in.Decision, in.Note
	case "proofs":
		if !d.IsOperator || !d.ReportedPaid || d.AttemptID == "" || d.ProofVersion >= maxCashoutWireInteger {
			cashoutFailure(c, 403, "FORBIDDEN")
			return
		}
		store, e := service.NewCashoutAssets()
		if e != nil {
			cashoutError(c, e)
			return
		}
		a, e := store.SaveProof(c.Request.Context(), s.identity.UserID, key, d.ID, d.AttemptID, upload)
		if e != nil {
			cashoutError(c, e)
			return
		}
		payload["proofId"], payload["proofVersion"], payload["proofDigest"] = a.ID, d.ProofVersion+1, a.Digest
	case "receipt":
		if in.ProofID == "" || in.ProofID != d.ProofID || in.ProofVersion != d.ProofVersion || !in.AccountConfirmed || in.TransactionID == "" || in.ReceiptNo == "" || in.PaidMinor <= 0 || in.PaidMinor > maxCashoutWireInteger {
			cashoutFailure(c, 422, "EVIDENCE_REQUIRED")
			return
		}
		if _, e := time.Parse(time.RFC3339, in.PaidAt); e != nil {
			cashoutFailure(c, 400, "INVALID_FIELD")
			return
		}
		if _, e := readCashoutProof(c, d, false); e != nil {
			cashoutError(c, e)
			return
		}
		payload["proofId"], payload["proofVersion"], payload["accountConfirmed"] = d.ProofID, d.ProofVersion, true
		payload["transactionId"], payload["receiptNo"], payload["paidAt"], payload["paidMinor"] = in.TransactionID, in.ReceiptNo, in.PaidAt, in.PaidMinor
	case "redactions":
		if in.ProofVersion != d.ProofVersion || in.ReceiptVersion != d.ReceiptVersion || d.ReceiptVersion <= 0 || d.TransactionID == "" || d.CopyVersion >= maxCashoutWireInteger {
			cashoutFailure(c, 409, "STALE_VERSION")
			return
		}
		if d.Status == "paid" && (!s.can(authz.CashoutAudit) || !s.validGrant(d, cashoutAuditPurpose, in.AuditToken)) {
			cashoutFailure(c, 403, "FORBIDDEN")
			return
		}
		store, e := service.NewCashoutAssets()
		if e != nil {
			cashoutError(c, e)
			return
		}
		if _, e = readCashoutProof(c, d, false); e != nil {
			cashoutError(c, e)
			return
		}
		a, e := store.Redact(c.Request.Context(), s.identity.UserID, key, d.ID, d.AttemptID, d.ProofID, d.ReceiptVersion, in.Rects)
		if e != nil {
			cashoutError(c, e)
			return
		}
		payload["proofVersion"], payload["receiptVersion"] = d.ProofVersion, d.ReceiptVersion
		payload["copyId"], payload["copyVersion"], payload["copyDigest"] = a.ID, d.CopyVersion+1, a.Digest
	case "settle", "republish":
		if !in.PrivacyReviewed || in.CopyVersion != d.CopyVersion || in.ProofVersion != d.ProofVersion || in.ReceiptVersion != d.ReceiptVersion || d.TransactionID == "" || d.ReceiptNo == "" || d.PaidAt == "" || d.Account == "" || !d.ReportedPaid ||
			action == "settle" && !d.IsOperator || action == "republish" && strings.TrimSpace(in.Reason) == "" {
			cashoutFailure(c, 422, "EVIDENCE_REQUIRED")
			return
		}
		if _, e := readCashoutProof(c, d, false); e != nil {
			cashoutError(c, e)
			return
		}
		if _, e := readCashoutProof(c, d, true); e != nil {
			cashoutError(c, e)
			return
		}
		if !s.validGrant(d, cashoutPreviewPurpose, in.PreviewToken) {
			cashoutFailure(c, 409, "PREVIEW_REQUIRED")
			return
		}
		payload["privacyReviewed"], payload["proofVersion"], payload["receiptVersion"], payload["copyVersion"] = true, d.ProofVersion, d.ReceiptVersion, d.CopyVersion
		payload["proofDigest"], payload["copyDigest"] = d.ProofDigest, d.CopyDigest
		if action == "republish" {
			payload["reason"] = in.Reason
		}
	case "audit-access":
		if strings.TrimSpace(in.Reason) == "" || len(in.Reason) > 500 || d.Status != "paid" {
			cashoutFailure(c, 400, "INVALID_FIELD")
			return
		}
		token, until, e := s.imageGrant(d, cashoutAuditPurpose, time.Minute)
		if e != nil {
			cashoutError(c, e)
			return
		}
		auditCashoutRead(c, s, "audit_"+cashoutDigest(in.Reason)[:16])
		common.ApiSuccess(c, gin.H{"token": token, "expiresAt": until.Format(time.RFC3339)})
		return
	default:
		cashoutFailure(c, 403, "FORBIDDEN")
		return
	}
	switch action {
	case "claim", "settle", "republish", "close-unpaid":
		if requireAdminUserProof(c, service.VerificationScopeAdminInvitationCashout, service.CashoutVerificationContext{Action: action, Digest: s.verifyDigest(d)}) == nil {
			return
		}
	}
	var result cashoutResult
	if err = s.call(c, action, key, payload, &result); err != nil {
		cashoutError(c, err)
		return
	}
	if result.Issue != "" {
		if result.Issue == "DUPLICATE_TRANSACTION" || result.Issue == "AMOUNT_MISMATCH" {
			cashoutFailure(c, 409, result.Issue)
			return
		}
		cashoutError(c, service.ErrCashoutUnavailable)
		return
	}
	common.ApiSuccess(c, result)
}
