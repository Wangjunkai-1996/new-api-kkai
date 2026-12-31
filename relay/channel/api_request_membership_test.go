package channel

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	commonpkg "github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/kkaiattribution"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	hosttypes "github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestResponsesRefusalRequiresSignedPOST(t *testing.T) {
	const secret = "0123456789abcdef0123456789abcdef"
	const body = kkaiattribution.ResponsesRefusalBody
	for _, tc := range []struct {
		name   string
		status int
		data   string
	}{
		{"valid", 400, body}, {"postpaid", 400, body}, {"tenant", 400, body},
		{"later", 400, body}, {"uncertain", 400, body}, {"prior_http", 400, body},
		{"unguarded", 400, body}, {"unsigned", 400, body}, {"wrong_nonce", 400, body},
		{"duplicate", 400, body}, {"wrong_status", 503, body}, {"conflict", 409, body},
		{"with_usage", 400, body[:len(body)-1] + `,"usage":{"total_tokens":1}}`},
		{"truncated", 400, body[:len(body)-1]}, {"untrusted", 400, body},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, info := membershipTransportFixture(t)
			info.RelayFormat, info.ResponsesRetryGuard, info.OriginModelName = types.RelayFormatOpenAIResponses, tc.name != "unguarded", "test"
			if tc.name == "later" {
				info.RetryIndex = 1
			}
			info.ResponsesObservedHTTP = tc.name == "prior_http"
			info.BillingOutcomeUnknown = tc.name == "uncertain"
			info.MembershipPostpaid = tc.name == "postpaid"
			if tc.name == "tenant" {
				prepareTenantTransport(t, ctx, info)
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				nonce := r.Header.Get(kkaiattribution.NonceHeader)
				if tc.name == "wrong_nonce" {
					nonce = strings.Repeat("a", 32)
				}
				mac := hmac.New(sha256.New, []byte(secret))
				mac.Write([]byte("kkai.responses.refusal.v1\n" + nonce + "\n400\n" + body))
				proof := hex.EncodeToString(mac.Sum(nil))
				if tc.name != "unsigned" {
					w.Header().Set(kkaiattribution.ResponsesRefusalHeader, proof)
				}
				if tc.name == "duplicate" {
					w.Header().Add(kkaiattribution.ResponsesRefusalHeader, proof)
				}
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.data)
			}))
			t.Cleanup(server.Close)
			previous := internalAttributionSigner
			t.Cleanup(func() { internalAttributionSigner = previous })
			signer, err := kkaiattribution.NewSigner([]string{server.URL}, secret)
			require.NoError(t, err)
			internalAttributionSigner = signer
			request, err := http.NewRequest(http.MethodPost, server.URL+"/v1/responses", strings.NewReader(`{"model":"test"}`))
			require.NoError(t, err)
			if tc.name == "untrusted" {
				request.Header.Set(kkaiattribution.NonceHeader, strings.Repeat("a", 32))
			} else {
				require.NoError(t, applyInternalAttributionHeaders(request, ctx, info))
			}
			response, err := doRequest(ctx, request, info)
			require.NoError(t, err)
			// The new envelope is deliberately outside the generic rejection list.
			require.False(t, ConfirmedMembershipRejection(response))
			data, err := io.ReadAll(response.Body)
			require.NoError(t, err)
			require.NoError(t, response.Body.Close())
			assert.Empty(t, response.Header.Get(kkaiattribution.ResponsesRefusalHeader))
			assert.Equal(t, tc.data, string(data))
			record, err := model.GetMembershipBillingRecord(info.RequestId)
			require.NoError(t, err)
			valid := tc.name == "valid" || tc.name == "postpaid" || tc.name == "tenant"
			assert.Equal(t, valid, info.ResponsesRefused)
			assert.Equal(t, !valid && info.ResponsesRetryGuard, info.ResponsesPossiblySent)
			assert.Equal(t, !valid, info.BillingOutcomeUnknown)
			assert.Equal(t, valid, record.DispatchedAt == 0)
			assert.EqualValues(t, 80, record.ReservedQuota)
		})
	}
}

func membershipTransportFixture(t *testing.T) (*gin.Context, *relaycommon.RelayInfo) {
	t.Helper()
	previousDB := model.DB
	mainDB, logDB := commonpkg.MainDatabaseType(), commonpkg.LogDatabaseType()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.User{}))
	require.NoError(t, db.AutoMigrate(model.MembershipModels()...))
	model.DB = db
	commonpkg.SetDatabaseTypes(commonpkg.DatabaseTypeSQLite, commonpkg.DatabaseTypeSQLite)
	t.Cleanup(func() {
		model.DB = previousDB
		commonpkg.SetDatabaseTypes(mainDB, logDB)
		sqlDB, err := db.DB()
		require.NoError(t, err)
		require.NoError(t, sqlDB.Close())
	})
	require.NoError(t, db.Create(&model.User{Id: 7, Username: "transport-member", Quota: 420}).Error)
	require.NoError(t, db.Create(&model.MembershipBillingRecord{RequestID: "transport-call", Scope: model.MembershipBillingScopeRelay, UserID: 7, Source: model.MembershipWalletSource, ReservedQuota: 80, State: "reserved", CreatedAt: commonpkg.GetTimestamp()}).Error)
	service.InitHttpClient()
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", http.NoBody)
	info := &relaycommon.RelayInfo{RequestId: "transport-call", MembershipBillingRequestID: "transport-call", ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 11}}
	return ctx, info
}

func prepareTenantTransport(t *testing.T, ctx *gin.Context, info *relaycommon.RelayInfo) {
	t.Helper()
	require.NoError(t, model.DB.AutoMigrate(&model.Token{}, &model.TenantConsumption{}))
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", 7).Updates(map[string]any{"tenant_id": 7, "quota": 0, "status": commonpkg.UserStatusEnabled}).Error)
	token := model.Token{UserId: 7, TenantID: 7, Key: "free-transport", Status: commonpkg.TokenStatusEnabled, ExpiredTime: -1}
	require.NoError(t, model.DB.Create(&token).Error)
	info.MembershipBillingRequestID = ""
	info.TenantID, info.UserId, info.TokenId = 7, 7, token.Id
	info.OriginModelName = "test"
	info.ChannelType = constant.ChannelTypeOpenAI
	info.ApiType, _ = commonpkg.ChannelType2APIType(info.ChannelType)
	info.TenantBudget = &hosttypes.MembershipPricing{OutputCopies: 1}
	info.PriceData.FreeModel = true
	require.Nil(t, service.PreConsumeBilling(ctx, 0, info))
	assert.Zero(t, info.TenantQuoteID)
	require.True(t, info.HasDurableBilling())
}

func TestTenantFreeTransportPreservesUnknownExecutionOutcome(t *testing.T) {
	for _, tc := range []struct {
		name          string
		status        int
		body          string
		transportFail bool
		beforeWrite   bool
		unknown       bool
	}{
		{name: "failure before write", transportFail: true, beforeWrite: true},
		{name: "failure after write", transportFail: true, unknown: true},
		{name: "gateway timeout", status: http.StatusGatewayTimeout, body: `{"error":{"type":"server_error"}}`, unknown: true},
		{name: "confirmed rejection", status: http.StatusTooManyRequests, body: `{"error":{"type":"rate_limit_error"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, info := membershipTransportFixture(t)
			prepareTenantTransport(t, ctx, info)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.transportFail {
					connection, _, err := w.(http.Hijacker).Hijack()
					if assert.NoError(t, err) {
						assert.NoError(t, connection.Close())
					}
					return
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			t.Cleanup(upstream.Close)
			if tc.beforeWrite {
				upstream.Close()
			}
			request, err := http.NewRequest(http.MethodPost, upstream.URL, strings.NewReader(`{"model":"test"}`))
			require.NoError(t, err)
			response, err := doRequest(ctx, request, info)
			if tc.transportFail {
				require.Error(t, err)
				assert.Nil(t, response)
			} else {
				require.NoError(t, err)
				body, readErr := io.ReadAll(response.Body)
				require.NoError(t, readErr)
				require.NoError(t, response.Body.Close())
				assert.Equal(t, tc.body, string(body))
			}
			assert.Equal(t, tc.unknown, info.BillingOutcomeUnknown)
		})
	}
}

func TestMembershipTransportRequiresStructuredZeroUsageRejection(t *testing.T) {
	for _, tc := range []struct {
		name     string
		status   int
		body     string
		rejected bool
	}{
		{"rate_limit", 429, `{"error":{"type":"rate_limit_error","message":"try later"}}`, true},
		{"invalid_request", 400, `{"error":{"type":"invalid_request_error","message":"bad field"}}`, true},
		{"gemini_validation", 400, `{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"bad field"}}`, true},
		{"gateway_timeout", 504, `{"error":{"type":"rate_limit_error"}}`, false},
		{"upstream_execution_failure", 500, `{"error":{"type":"server_error"},"usage":{"total_tokens":21}}`, false},
		{"nominal_validation_with_usage", 400, `{"error":{"type":"invalid_request_error","details":{"usage":{"input_tokens":21}}}}`, false},
		{"nominal_limit_with_output", 429, `{"error":{"type":"rate_limit_error"},"output":[{"text":"finished"}]}`, false},
		{"unstructured_rejection", 403, `forbidden`, false},
		{"unknown_error_type", 400, `{"error":{"type":"execution_error"}}`, false},
		{"redirect", 307, `{"error":{"type":"invalid_request_error"}}`, false},
		{"oversized_rejection", 429, `{"error":{"type":"rate_limit_error","message":"` + strings.Repeat("x", 64<<10) + `"}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, info := membershipTransportFixture(t)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			t.Cleanup(upstream.Close)
			request, err := http.NewRequest(http.MethodPost, upstream.URL, strings.NewReader(`{"model":"test"}`))
			require.NoError(t, err)
			response, err := doRequest(ctx, request, info)
			require.NoError(t, err)
			body, err := io.ReadAll(response.Body)
			require.NoError(t, err)
			require.NoError(t, response.Body.Close())
			assert.Equal(t, tc.body, string(body), "classification must preserve the original policy/error payload")
			assert.Equal(t, !tc.rejected, info.BillingOutcomeUnknown)
			record, err := model.GetMembershipBillingRecord(info.RequestId)
			require.NoError(t, err)
			assert.Equal(t, "reserved", record.State)
			assert.EqualValues(t, 80, record.ReservedQuota)
			if tc.rejected {
				assert.Zero(t, record.DispatchedAt)
				assert.Zero(t, record.ReviewChannelID)
			} else {
				assert.NotZero(t, record.DispatchedAt)
				assert.Equal(t, 11, record.ReviewChannelID)
			}
			var user model.User
			require.NoError(t, model.DB.First(&user, 7).Error)
			assert.EqualValues(t, 420, user.Quota, "classifying a response cannot change reserved funds")
		})
	}
}

func TestMembershipTransportDistinguishesFailureBeforeAndAfterWrite(t *testing.T) {
	for _, afterWrite := range []bool{false, true} {
		name := "before_write"
		if afterWrite {
			name = "after_write"
		}
		t.Run(name, func(t *testing.T) {
			ctx, info := membershipTransportFixture(t)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				connection, _, err := w.(http.Hijacker).Hijack()
				if assert.NoError(t, err) {
					assert.NoError(t, connection.Close())
				}
			}))
			t.Cleanup(upstream.Close)
			if !afterWrite {
				upstream.Close()
			}
			request, err := http.NewRequest(http.MethodPost, upstream.URL, strings.NewReader(`{"model":"test"}`))
			require.NoError(t, err)
			response, err := doRequest(ctx, request, info)
			require.Error(t, err)
			assert.Nil(t, response)
			assert.Equal(t, afterWrite, info.BillingOutcomeUnknown)
			record, err := model.GetMembershipBillingRecord(info.RequestId)
			require.NoError(t, err)
			assert.Equal(t, "reserved", record.State)
			if afterWrite {
				assert.NotZero(t, record.DispatchedAt)
			} else {
				assert.Zero(t, record.DispatchedAt)
			}
		})
	}
}
