package controller

import (
	"errors"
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

type cashoutPolicy struct {
	Enabled           bool     `json:"rebateCashoutEnabled"`
	Wechat            bool     `json:"wechatCashoutEnabled"`
	Alipay            bool     `json:"alipayCashoutEnabled"`
	Claim             bool     `json:"cashoutClaimEnabled"`
	PolicyVersion     string   `json:"policyVersion"`
	NoticeVersion     string   `json:"noticeVersion"`
	Notice            string   `json:"notice"`
	MinMinor          int64    `json:"minMinor"`
	MaxMinor          int64    `json:"maxMinor"`
	DailyMinor        int64    `json:"dailyMinor"`
	Interval          int64    `json:"intervalSeconds"`
	Separate          bool     `json:"separateApproval"`
	InstalledChannels []string `json:"installedChannels,omitempty"`
}

type cashoutQuote struct {
	Eligible       bool     `json:"eligible"`
	QuoteID        string   `json:"quoteId,omitempty"`
	QuoteVersion   int64    `json:"quoteVersion,omitempty"`
	PolicyVersion  string   `json:"policyVersion,omitempty"`
	ExpiresAt      string   `json:"expiresAt,omitempty"`
	Reason         string   `json:"reasonCode,omitempty"`
	Channels       []string `json:"channels"`
	RecordCount    int      `json:"recordCount"`
	Currency       string   `json:"currency"`
	CreditDisplay  string   `json:"creditDisplay"`
	GrossMinor     int64    `json:"grossMinor"`
	DeductionMinor int64    `json:"deductionMinor"`
	CashMinor      int64    `json:"cashMinor"`
}

type cashoutResult struct {
	ID                  string `json:"cashoutId,omitempty"`
	AttemptID           string `json:"attemptId,omitempty"`
	Version             int64  `json:"version,omitempty"`
	Status              string `json:"cashStatus,omitempty"`
	CashMinor           int64  `json:"cashMinor,omitempty"`
	Issue               string `json:"issue,omitempty"`
	ProofVersion        int64  `json:"proofVersion,omitempty"`
	ReceiptVersion      int64  `json:"receiptVersion,omitempty"`
	CopyVersion         int64  `json:"copyVersion,omitempty"`
	CollectionExpiresAt string `json:"collectionExpiresAt,omitempty"`
}

func (s cashoutRequest) readOperation(c *gin.Context, action string) {
	key := c.Param("operation")
	if !cashoutOperationKey.MatchString(key) {
		cashoutFailure(c, 400, "INVALID_FIELD")
		return
	}
	var op struct {
		Status string            `json:"status"`
		Result common.RawMessage `json:"result"`
	}
	if err := s.call(c, action, key, nil, &op); err != nil {
		cashoutError(c, err)
		return
	}
	if op.Status == "failed" {
		common.ApiSuccess(c, gin.H{"state": "failed"})
		return
	}
	if op.Status != "succeeded" {
		common.ApiSuccess(c, gin.H{"state": "unknown"})
		return
	}
	var result cashoutResult
	var quote cashoutQuote
	var ticket struct {
		Ref string `json:"feedbackRef"`
	}
	if common.Unmarshal(op.Result, &result) != nil || common.Unmarshal(op.Result, &quote) != nil || common.Unmarshal(op.Result, &ticket) != nil {
		cashoutError(c, service.ErrCashoutUnavailable)
		return
	}
	if result.Issue != "" {
		common.ApiSuccess(c, gin.H{"state": "failed"})
		return
	}
	var value any = result
	switch {
	case ticket.Ref != "" && !s.admin:
		row, err := model.CashoutFeedbackTicket(c.Request.Context(), model.DB, result.ID, s.identity.UserID, ticket.Ref, action == "resolve-operation" && service.CashoutReadSchemaReady(c.Request.Context(), model.DB))
		if errors.Is(err, gorm.ErrRecordNotFound) {
			common.ApiSuccess(c, gin.H{"state": "unknown"})
			return
		}
		if err != nil {
			cashoutError(c, err)
			return
		}
		value = gin.H{"ticketId": row.ID, "status": row.Status}
	case !s.admin && quote.QuoteID != "":
		quote.Channels = activeCashoutChannels(quote.Channels)
		value = quote
	case s.admin && quote.PolicyVersion != "" && s.permittedAction("policy"):
		var policy cashoutPolicy
		if common.Unmarshal(op.Result, &policy) != nil {
			cashoutError(c, service.ErrCashoutUnavailable)
			return
		}
		value = policy
	}
	common.ApiSuccess(c, gin.H{"state": "succeeded", "result": value})
}

func (s cashoutRequest) sources(c *gin.Context, quote string) ([]model.CashoutSource, error) {
	var response struct {
		Items []model.CashoutSource `json:"items"`
	}
	action := "candidates"
	if quote != "" {
		action = "quote-sources"
	}
	if err := s.call(c, action, "", gin.H{"quoteId": quote}, &response); err != nil {
		return nil, err
	}
	if response.Items == nil || len(response.Items) > 1000 || quote != "" && len(response.Items) == 0 {
		return nil, service.ErrCashoutUnavailable
	}
	return response.Items, nil
}

func (s cashoutRequest) quote(c *gin.Context, action, key string) {
	caps, err := s.capabilities(c)
	if err != nil {
		cashoutError(c, err)
		return
	}
	if !caps.CanApply {
		cashoutFailure(c, 409, "CASHOUT_UNAVAILABLE")
		return
	}
	sources, err := s.sources(c, "")
	if err != nil {
		cashoutError(c, err)
		return
	}
	receipts, err := model.CashoutReceipts(c.Request.Context(), model.DB, sources)
	if err != nil {
		cashoutError(c, err)
		return
	}
	var q cashoutQuote
	if err = s.call(c, action, key, gin.H{"receipts": receipts}, &q); err != nil {
		cashoutError(c, err)
		return
	}
	q.Channels = activeCashoutChannels(q.Channels)
	if !q.Eligible || len(q.Channels) == 0 {
		if q.Reason == "" {
			q.Reason = "CASHOUT_UNAVAILABLE"
		}
		if action == "preview" {
			common.ApiSuccess(c, gin.H{"cashMinor": 0, "recordCount": q.RecordCount, "reasonCode": q.Reason})
			return
		}
		cashoutFailure(c, 409, q.Reason)
		return
	}
	if q.Currency != "CNY" || q.RecordCount < 1 || q.CashMinor < 1 || q.GrossMinor > maxCashoutWireInteger || q.DeductionMinor < 0 || q.GrossMinor < q.DeductionMinor || q.CashMinor != q.GrossMinor-q.DeductionMinor {
		cashoutError(c, service.ErrCashoutUnavailable)
		return
	}
	common.ApiSuccess(c, q)
}

func cashoutUpload(c *gin.Context) (multipart.File, error) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, service.CashoutImageMaxBytes+(32<<10))
	if err := c.Request.ParseMultipartForm(service.CashoutImageMaxBytes + (32 << 10)); err != nil {
		var large *http.MaxBytesError
		if errors.As(err, &large) {
			return nil, service.ErrCashoutAssetTooLarge
		}
		return nil, service.ErrCashoutAssetInvalid
	}
	form := c.Request.MultipartForm
	if len(form.File) != 1 || len(form.File["file"]) != 1 {
		return nil, service.ErrCashoutAssetInvalid
	}
	for _, vs := range form.Value {
		if len(vs) != 1 {
			return nil, service.ErrCashoutAssetInvalid
		}
	}
	return form.File["file"][0].Open()
}

func (s cashoutRequest) profile(c *gin.Context, key string) {
	caps, err := s.capabilities(c)
	if err != nil {
		cashoutError(c, err)
		return
	}
	if !caps.CanApply {
		cashoutFailure(c, 409, "CASHOUT_UNAVAILABLE")
		return
	}
	file, err := cashoutUpload(c)
	if err != nil {
		cashoutError(c, err)
		return
	}
	defer file.Close()
	version := formCashoutInt(c, "quoteVersion")
	channel, quote := c.PostForm("channel"), c.PostForm("quoteId")
	if c.PostForm("consent") != "true" || c.PostForm("noticeVersion") != caps.NoticeVersion || version != 1 || !cashoutIdentifier.MatchString(quote) || !slices.Contains(caps.Channels, channel) {
		cashoutFailure(c, 400, "INVALID_FIELD")
		return
	}
	if _, err = s.sources(c, quote); err != nil {
		cashoutError(c, err)
		return
	}
	store, err := service.NewCashoutAssets()
	if err != nil {
		cashoutError(c, err)
		return
	}
	a, err := store.SaveProfile(c.Request.Context(), s.identity.UserID, key, quote, version, channel, c.PostForm("payeeName"), caps.NoticeVersion, file)
	if err != nil {
		cashoutError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"profileId": a.ID, "profileVersion": 1, "payeeNameMasked": a.MaskedName, "expiresAt": a.ExpiresAt.UTC().Format(time.RFC3339)})
}

func decodeCashout(c *gin.Context, target any) bool {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 32<<10)
	if common.DecodeJsonSingle(c.Request.Body, target) != nil {
		cashoutFailure(c, 400, "INVALID_FIELD")
		return false
	}
	return true
}

func (s cashoutRequest) apply(c *gin.Context, key string) {
	// Only references to server-owned snapshots are permitted on submission.
	var in map[string]common.RawMessage
	if !decodeCashout(c, &in) {
		return
	}
	var quote, profile, channel, policy string
	var quoteV, profileV int64
	if len(in) != 6 || common.Unmarshal(in["quoteId"], &quote) != nil || !cashoutIdentifier.MatchString(quote) ||
		common.Unmarshal(in["profileId"], &profile) != nil || profile == "" ||
		common.Unmarshal(in["channel"], &channel) != nil || common.Unmarshal(in["policyVersion"], &policy) != nil ||
		common.Unmarshal(in["quoteVersion"], &quoteV) != nil || quoteV != 1 || common.Unmarshal(in["profileVersion"], &profileV) != nil || profileV != 1 {
		cashoutFailure(c, 400, "INVALID_FIELD")
		return
	}
	caps, err := s.capabilities(c)
	if err != nil {
		cashoutError(c, err)
		return
	}
	if !caps.CanApply || policy != caps.PolicyVersion || !slices.Contains(caps.Channels, channel) {
		cashoutFailure(c, 409, "QUOTE_CHANGED")
		return
	}
	sources, err := s.sources(c, quote)
	if err != nil {
		cashoutError(c, err)
		return
	}
	receipts, err := model.CashoutReceipts(c.Request.Context(), model.DB, sources)
	if err != nil {
		cashoutError(c, err)
		return
	}
	if len(receipts) != len(sources) {
		cashoutFailure(c, 409, "QUOTE_CHANGED")
		return
	}
	store, err := service.NewCashoutAssets()
	if err != nil {
		cashoutError(c, err)
		return
	}
	a, err := store.PinProfile(c.Request.Context(), s.identity.UserID, profile, quote, quoteV, channel, key)
	if err != nil {
		cashoutError(c, err)
		return
	}
	if a.NoticeVersion != caps.NoticeVersion {
		cashoutFailure(c, 409, "QUOTE_CHANGED")
		return
	}
	data := gin.H{"quoteId": quote, "quoteVersion": quoteV, "channel": channel, "profileId": profile, "profileVersion": profileV, "policyVersion": policy,
		"payeeNameMasked": a.MaskedName, "profileDigest": a.Digest, "receipts": receipts}
	var result cashoutResult
	if err := s.call(c, "create", key, data, &result); err != nil {
		cashoutError(c, err)
		return
	}
	common.ApiSuccess(c, result)
}

func (s cashoutRequest) updatePolicy(c *gin.Context, key string) {
	var input map[string]common.RawMessage
	if !decodeCashout(c, &input) {
		return
	}
	var before cashoutPolicy
	if err := s.call(c, "policy", "", nil, &before); err != nil {
		cashoutError(c, err)
		return
	}
	next := before
	for k, v := range input {
		if !slices.Contains([]string{"expectedVersion", "rebateCashoutEnabled", "wechatCashoutEnabled", "alipayCashoutEnabled", "cashoutClaimEnabled", "notice", "noticeVersion", "minMinor", "maxMinor", "dailyMinor", "intervalSeconds", "separateApproval"}, k) || string(v) == "null" {
			cashoutFailure(c, 400, "INVALID_FIELD")
			return
		}
	}
	payload, err := common.Marshal(input)
	if err != nil || common.Unmarshal(payload, &next) != nil {
		cashoutFailure(c, 400, "INVALID_FIELD")
		return
	}
	if next.Enabled || next.Claim {
		if !cashoutOpeningReady(c) || !next.Wechat && !next.Alipay || next.Wechat && service.CashoutPayoutAccount("wechat") == "" || next.Alipay && service.CashoutPayoutAccount("alipay") == "" {
			cashoutFailure(c, 409, "CHANNEL_UNAVAILABLE")
			return
		}
		if next.MinMinor <= 0 || next.MaxMinor < next.MinMinor || next.DailyMinor < next.MaxMinor || next.DailyMinor > maxCashoutWireInteger || next.Interval < 0 || !cashoutIdentifier.MatchString(next.NoticeVersion) || strings.TrimSpace(next.Notice) == "" {
			cashoutFailure(c, 400, "INVALID_FIELD")
			return
		}
	}
	if before.Notice != next.Notice && next.NoticeVersion == before.NoticeVersion {
		cashoutFailure(c, 409, "NOTICE_VERSION_REQUIRED")
		return
	}
	var result cashoutPolicy
	if err = s.call(c, "update-policy", key, input, &result); err != nil {
		cashoutError(c, err)
		return
	}
	common.ApiSuccess(c, result)
}

func (s cashoutRequest) canWrite(action string) bool {
	if action == "resolve-operation" {
		return s.canRead(action)
	}
	if action == "update-policy" {
		return s.can(authz.CashoutConfigure)
	}
	return s.can(authz.CashoutRead) && (s.permittedAction(action) || action == "redactions" && s.can(authz.CashoutReconcile))
}

func CashoutWrite(admin bool, action string) gin.HandlerFunc {
	return func(c *gin.Context) {
		s, ok := beginCashout(c, admin)
		if !ok {
			return
		}
		if s.ledger == nil || common.IsStandbyReadonly() {
			cashoutError(c, service.ErrCashoutUnavailable)
			return
		}
		if admin && !s.canWrite(action) {
			cashoutFailure(c, 403, "FORBIDDEN")
			return
		}
		key := c.GetHeader("Idempotency-Key")
		if !cashoutOperationKey.MatchString(key) {
			cashoutFailure(c, 400, "IDEMPOTENCY_KEY_REQUIRED")
			return
		}
		switch action {
		case "resolve-operation":
			if key != c.Param("operation") {
				cashoutFailure(c, 400, "INVALID_FIELD")
				return
			}
			s.readOperation(c, action)
		case "notifications-read":
			var in struct {
				EventID string `json:"eventId"`
			}
			if !decodeCashout(c, &in) {
				return
			}
			if !cashoutOperationKey.MatchString(in.EventID) {
				cashoutFailure(c, 400, "INVALID_FIELD")
				return
			}
			if err := s.call(c, action, key, in, nil); err != nil {
				cashoutError(c, err)
				return
			}
			common.ApiSuccess(c, gin.H{"read": true})
		case "quotes":
			var empty map[string]common.RawMessage
			if !decodeCashout(c, &empty) {
				return
			}
			if empty == nil || len(empty) != 0 {
				cashoutFailure(c, 400, "INVALID_FIELD")
				return
			}
			s.quote(c, action, key)
		case "collection-profiles":
			s.profile(c, key)
		case "create":
			s.apply(c, key)
		case "update-policy":
			s.updatePolicy(c, key)
		case "withdraw", "feedback":
			var in struct {
				ExpectedVersion int64  `json:"expectedVersion"`
				ReasonCode      string `json:"reasonCode,omitempty"`
			}
			if !decodeCashout(c, &in) {
				return
			}
			if in.ExpectedVersion <= 0 || action == "feedback" && in.ReasonCode != "not_received" {
				cashoutFailure(c, 400, "INVALID_FIELD")
				return
			}
			var result struct {
				cashoutResult
				FeedbackRef string `json:"feedbackRef"`
			}
			if err := s.call(c, action, key, in, &result); err != nil {
				cashoutError(c, err)
				return
			}
			if action == "withdraw" {
				common.ApiSuccess(c, result.cashoutResult)
				return
			}
			if result.ID != s.id || result.FeedbackRef == "" {
				cashoutError(c, service.ErrCashoutUnavailable)
				return
			}
			ticket, err := model.CashoutFeedbackTicket(c.Request.Context(), model.DB, s.id, s.identity.UserID, result.FeedbackRef, true)
			if err != nil {
				cashoutError(c, err)
				return
			}
			common.ApiSuccess(c, gin.H{"ticketId": ticket.ID, "status": ticket.Status})
		default:
			if !admin {
				cashoutFailure(c, 403, "FORBIDDEN")
				return
			}
			s.manage(c, action, key)
		}
	}
}
