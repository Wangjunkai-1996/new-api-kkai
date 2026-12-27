package controller

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func cashoutTestContext(user int, admin bool, method, path, id string, body []byte) (*gin.Context, *httptest.ResponseRecorder) {
	r := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(r)
	c.Request = httptest.NewRequest(method, path, bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("id", user)
	c.Set("role", common.RoleCommonUser)
	if admin {
		c.Set("role", common.RoleRootUser)
	}
	c.Set("session_id", fmt.Sprintf("cashout-test-%d", user))
	c.Set("auth_version", int64(1))
	c.Set("session_version", int64(1))
	common.SetContextKey(c, constant.ContextKeyTenantContext, model.TenantContext{TenantID: model.PlatformTenantID})
	c.Params = gin.Params{{Key: "id", Value: id}}
	return c, r
}

func cashoutGatewayDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sql, err := db.DB()
	require.NoError(t, err)
	sql.SetMaxOpenConns(1)
	prev := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = prev; require.NoError(t, sql.Close()) })
	return db
}

func TestInvitationCashoutAccessAndSafeReceipt(t *testing.T) {
	cashoutGatewayDB(t)
	t.Setenv("INVITATION_CASHOUT_URL", "")
	t.Setenv("INVITATION_CASHOUT_SECRET_FILE", "")
	t.Setenv("INVITATION_CASHOUT_SECRET", strings.Repeat("x", 32))
	c, r := cashoutTestContext(11, false, "GET", "/capabilities", "", nil)
	CashoutRead(false, "capabilities")(c)
	require.Equal(t, 200, r.Code)
	assert.Contains(t, r.Body.String(), `"canApply":false`)
	t.Setenv("INVITATION_CASHOUT_URL", "invalid")
	c, r = cashoutTestContext(11, false, "GET", "/capabilities", "", nil)
	CashoutRead(false, "capabilities")(c)
	assert.Equal(t, 503, r.Code)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Empty(t, r.Header.Get("Authorization"))
		assert.Len(t, r.Header.Get("X-Cashout-Signature"), 64)
		var cmd service.CashoutCommand
		if err := common.DecodeJson(r.Body, &cmd); !assert.NoError(t, err) {
			w.WriteHeader(400)
			return
		}
		assert.False(t, cmd.Admin)
		assert.Equal(t, "TX1", cmd.CashoutID)
		_, _ = w.Write([]byte(`{"success":true,"data":{"cashoutId":"TX1","version":8,"cashStatus":"paid","channel":"wechat","userId":11,"cashMinor":990,"grossMinor":990,"payeeNameMasked":"林*","transactionId":"00001234","paidAt":"2026-01-01T10:00:00Z","settledAt":"2026-01-01T10:02:00Z","receiptImageState":"withheld","allowedActions":["user-receipt","feedback","audit-access"],"isOperator":true,"reportedPaid":true,"closePending":true,"receiptNo":"internal","proofId":"original","copyId":"redacted","account":"merchant","attemptId":"attempt","collectionExpiresAt":"private","verificationDigest":"digest"}}`))
	}))
	defer server.Close()
	t.Setenv("INVITATION_CASHOUT_URL", server.URL+"/api/internal/cashouts")
	for _, mode := range []string{"session", "pat", "token", "tenant", "other", "owner", "detail", "image", "admin"} {
		t.Run(mode, func(t *testing.T) {
			c, r := cashoutTestContext(11, false, "GET", "/TX1/receipt", "TX1", nil)
			handler := CashoutRead(false, "user-receipt")
			want := 403
			switch mode {
			case "session":
				c.Set("session_id", "")
			case "pat":
				c.Set("session_id", "pat:13")
			case "token":
				c.Set("use_access_token", true)
			case "tenant":
				common.SetContextKey(c, constant.ContextKeyTenantContext, model.TenantContext{TenantID: 4})
			case "other":
				c.Set("id", 12)
				want = 404
			case "owner":
				want = 200
			case "detail":
				handler = CashoutRead(false, "detail")
				want = 200
			case "image":
				handler = CashoutImage(false, "user-receipt")
				want = 404
			case "admin":
				handler = CashoutRead(true, "detail")
				c.Set("role", common.RoleAdminUser)
			}
			handler(c)
			require.Equal(t, want, r.Code, r.Body.String())
			assert.Contains(t, r.Header().Get("Cache-Control"), "no-store")
			for _, field := range []string{"receiptNo", "proofId", "copyId", "account", "attemptId", "reportedPaid", "closePending", "isOperator", "collectionExpiresAt", "verificationDigest", "audit-access"} {
				assert.NotContains(t, r.Body.String(), field)
			}
			if mode == "owner" {
				assert.Contains(t, r.Body.String(), `"transactionId":"00001234"`)
				assert.Contains(t, r.Body.String(), "林*")
				assert.Contains(t, r.Body.String(), `"cashMinor":990`)
			} else {
				assert.NotContains(t, r.Body.String(), "00001234")
			}
		})
	}
}

func TestInvitationCashoutRejectsUntrustedAmountsAndMissingKeys(t *testing.T) {
	cashoutGatewayDB(t)
	t.Setenv("INVITATION_CASHOUT_URL", "http://127.0.0.1:1/api/internal/cashouts")
	t.Setenv("INVITATION_CASHOUT_SECRET_FILE", "")
	t.Setenv("INVITATION_CASHOUT_SECRET", strings.Repeat("x", 32))
	for _, tc := range []struct{ action, key, body, code string }{
		{"quotes", "", "{}", "IDEMPOTENCY_KEY_REQUIRED"},
		{"quotes", "key", `{"cashMinor":1}`, "INVALID_FIELD"},
		{"create", "key", `{"quoteId":"Q","quoteVersion":1,"profileId":"P","profileVersion":1,"channel":"wechat","policyVersion":"1","cashMinor":9999}`, "INVALID_FIELD"},
		{"withdraw", "key", `{"expectedVersion":1}{}`, "INVALID_FIELD"},
		{"feedback", "key", `{"expectedVersion":1,"reasonCode":"unsupported"}`, "INVALID_FIELD"},
	} {
		c, r := cashoutTestContext(11, false, "POST", "/", "", []byte(tc.body))
		c.Request.Header.Set("Idempotency-Key", tc.key)
		CashoutWrite(false, tc.action)(c)
		require.Equal(t, 400, r.Code, r.Body.String())
		assert.Contains(t, r.Body.String(), tc.code)
	}
}

func TestInvitationCashoutPreviewIsOneUseAndBoundToEvidenceAndSession(t *testing.T) {
	db := cashoutGatewayDB(t)
	require.NoError(t, db.AutoMigrate(&model.AuthFlow{}, &model.UserSession{}))
	require.NoError(t, db.Create(&model.UserSession{SID: "original", UserID: 44, Status: model.UserSessionStatusActive, UserAuthVersion: 1, ExpiresAt: time.Now().Add(time.Hour).Unix()}).Error)
	s := cashoutRequest{identity: service.AuthIdentity{UserID: 44, SessionID: "original", UserAuthVersion: 1, SessionVersion: 1}, admin: true, role: common.RoleRootUser}
	d := cashoutLedgerDetail{cashoutDetail: cashoutDetail{cashoutRow: cashoutRow{ID: "TX1", CashMinor: 990, Status: "paying", Channel: "alipay"}, AttemptID: "A1", Version: 7, ReceiptVersion: 1, CopyVersion: 1, ProofVersion: 1}, CopyDigest: "reviewed"}
	token, _, err := s.imageGrant(d, cashoutPreviewPurpose, time.Minute)
	require.NoError(t, err)
	another := s
	another.identity.SessionID = "another"
	assert.False(t, another.validGrant(d, cashoutPreviewPurpose, token))
	changed := d
	changed.CopyDigest = "different"
	assert.False(t, s.validGrant(changed, cashoutPreviewPurpose, token))
	assert.False(t, s.validGrant(d, cashoutAuditPurpose, token))
	require.True(t, s.validGrant(d, cashoutPreviewPurpose, token))
	assert.False(t, s.validGrant(d, cashoutPreviewPurpose, token))
}
