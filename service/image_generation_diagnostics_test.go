package service

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestImageUpstreamErrorDiagnostic(t *testing.T) {
	const natural = "抱歉，刚才图片生成服务出现错误，这次没能成功生成 BLG 夺冠海报。目前无法提供成品图片。"
	for _, tc := range []struct {
		name, message, key, want  string
		structuredOnly, truncated bool
	}{
		{name: "natural_reason", message: natural, want: natural},
		{name: "ordinary_braces_and_angles", message: "{width} must be < 2048", want: "{width} must be < 2048"},
		{name: "exact_key", message: "rejected active-provider-secret", key: "active-provider-secret", want: "rejected [redacted]"},
		{name: "escaped_exact_key", message: `rejected quoted\"secret`, key: `quoted"secret`, want: "rejected [redacted]"},
		{name: "authorization", message: "rejected Authorization: Bearer abcdef-secret", want: "rejected [redacted]"},
		{name: "basic_auth", message: "rejected authorization = Basic encoded-secret", want: "rejected [redacted]"},
		{name: "json_key", message: `rejected "API_KEY" : "json-secret"`, want: `rejected "[redacted]`},
		{name: "quoted_value", message: `rejected secret = 'two word secret'`, want: "rejected [redacted]"},
		{name: "equals_key", message: "rejected api_key=equals-secret", want: "rejected [redacted]"},
		{name: "colon_key", message: "rejected api_key:colon-secret", want: "rejected [redacted]"},
		{name: "sk_key", message: "rejected sk-other-provider-secret", want: "rejected [redacted]"},
		{name: "foreign_url", message: "rejected https://user:password@foreign.example/secret?key=query-secret#fragment-secret", want: "rejected [redacted URL]"},
		{name: "upstream_url", message: "rejected https://upstream.example/v1?key=query-secret#fragment-secret", want: "rejected [redacted URL]"},
		{name: "upstream_host_ip", message: "lookup upstream.example 10.0.0.1 [2001:db8::1]", want: "lookup ***.example ***.***.***.*** [***]"},
		{name: "controls", message: "request\r\nfailed\t\x1b\u202e", want: "request  failed"},
		{name: "control_reassembles_secret_field", message: "api_\u200bkey=hidden", structuredOnly: true},
		{name: "control_reassembles_url", message: "htt\u200bps:/\u200b/foreign.example/hidden", structuredOnly: true},
		{name: "control_reassembles_key", message: "active-\u200bsecret", key: "active-secret", structuredOnly: true},
		{name: "unterminated_secret", message: `rejected "api_key": "unfinished private words`, structuredOnly: true},
		{name: "json_document", message: `{"error":{"message":"private"}}`, structuredOnly: true},
		{name: "html_document", message: "<html><body>private</body></html>", structuredOnly: true},
		{name: "invalid_utf8", message: "invalid\xffsecret", structuredOnly: true},
		{name: "too_large", message: strings.Repeat("x", 64*1024+1), structuredOnly: true},
		{name: "utf8_limit", message: strings.Repeat("图", 800), want: strings.Repeat("图", 682), truncated: true},
		{name: "redact_before_limit", message: strings.Repeat("x", 2040) + "long-provider-secret-crossing-boundary", key: "long-provider-secret-crossing-boundary", want: strings.Repeat("x", 2040) + "[redacte", truncated: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			apiErr := types.WithOpenAIError(types.OpenAIError{Message: tc.message, Type: "upstream_error", Code: "image_provider_error"}, 400, types.ErrOptionWithOriginalStatusCode(502))
			before := *apiErr
			diagnostic := imageGenerationDiagnostic(apiErr, tc.key, []string{"https://upstream.example"}, false)
			assert.Equal(t, before, *apiErr, "diagnostics must not change outcome evidence")
			assert.Equal(t, 502, diagnostic.StatusCode)
			assert.Equal(t, "upstream_error", diagnostic.Type)
			assert.Equal(t, "image_provider_error", diagnostic.Code)
			assert.Equal(t, tc.want, diagnostic.Message)
			assert.Equal(t, tc.truncated, diagnostic.Truncated)
			assert.True(t, utf8.ValidString(diagnostic.Message))
			assert.LessOrEqual(t, len(diagnostic.Message), 2048)
			if tc.structuredOnly {
				encoded, err := common.Marshal(diagnostic)
				require.NoError(t, err)
				assert.NotContains(t, string(encoded), `"message"`)
			}
		})
	}

	t.Run("safe_metadata_and_wire_status_only", func(t *testing.T) {
		for _, tag := range []string{"unsafe value", "https://secret.example", strings.Repeat("a", 129), "active-secret", "sk-other-provider-secret", "api_key:upstream-secret", "password:secret"} {
			apiErr := types.WithOpenAIError(types.OpenAIError{Message: natural, Type: tag, Code: tag}, 502)
			diagnostic := imageGenerationDiagnostic(apiErr, "active-secret", nil, false)
			assert.Empty(t, diagnostic.Type, tag)
			assert.Empty(t, diagnostic.Code, tag)
			assert.Zero(t, diagnostic.StatusCode, "mapped/final HTTP status is not wire evidence")
		}
		apiErr := types.WithOpenAIError(types.OpenAIError{Message: natural, Type: "upstream_error", Code: map[string]any{"secret": "value"}}, 502)
		assert.Empty(t, imageGenerationDiagnostic(apiErr, "", nil, false).Code)
	})

	t.Run("policy_has_no_free_text", func(t *testing.T) {
		for _, code := range []string{"content_policy", "content_policy_violation", "request_policy_blocked"} {
			apiErr := types.WithOpenAIError(types.OpenAIError{Message: "private policy description", Type: "upstream_error", Code: code}, 400, types.ErrOptionWithOriginalStatusCode(400))
			before := *apiErr
			assert.Equal(t, "image request was rejected by a policy check", imageGenerationDiagnostic(apiErr, "", nil, false).Message)
			assert.Equal(t, before, *apiErr)
		}
		apiErr := types.WithOpenAIError(types.OpenAIError{Message: "private evidence description", Type: "upstream_error", Code: "unknown_error"}, 502, types.ErrOptionWithPolicyEvidence("policy evidence"))
		assert.Equal(t, "image request was rejected by a policy check", imageGenerationDiagnostic(apiErr, "", nil, false).Message)
	})
}

func imageErrorLogTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := newImageAccountingRecoveryTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Log{}))
	require.NoError(t, db.Create(&model.User{Id: 7, Username: "image-diagnostic", Password: "password"}).Error)
	previousDB, previousLogDB := model.DB, model.LOG_DB
	previousMainType, previousLogType := common.MainDatabaseType(), common.LogDatabaseType()
	previousErrorLog, previousCache := constant.ErrorLogEnabled, common.MemoryCacheEnabled
	model.DB, model.LOG_DB, constant.ErrorLogEnabled, common.MemoryCacheEnabled = db, db, true, false
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	t.Cleanup(func() {
		model.DB, model.LOG_DB, constant.ErrorLogEnabled, common.MemoryCacheEnabled = previousDB, previousLogDB, previousErrorLog, previousCache
		common.SetDatabaseTypes(previousMainType, previousLogType)
	})
	return db
}

func TestImageAsyncErrorLogDiagnostics(t *testing.T) {
	db := imageErrorLogTestDB(t)
	var output bytes.Buffer
	common.LogWriterMu.Lock()
	previousWriter, previousErrorWriter := gin.DefaultWriter, gin.DefaultErrorWriter
	gin.DefaultWriter, gin.DefaultErrorWriter = &output, &output
	common.LogWriterMu.Unlock()
	t.Cleanup(func() {
		common.LogWriterMu.Lock()
		gin.DefaultWriter, gin.DefaultErrorWriter = previousWriter, previousErrorWriter
		common.LogWriterMu.Unlock()
	})
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	c.Set("id", 7)
	c.Set("token_id", 17)
	c.Set(common.RequestIdKey, "image-diagnostic-request")
	const reason = "Image provider did not produce an image"
	apiErr := types.WithOpenAIError(types.OpenAIError{Message: reason + " active-secret Authorization: Bearer other-secret", Type: "upstream_error", Code: "image_provider_error"}, 502, types.ErrOptionWithOriginalStatusCode(502))
	before := *apiErr
	ProcessChannelErrorAfterPolicy(c, types.ChannelError{ChannelId: 3, UsingKey: "active-secret"}, apiErr, &relaycommon.RelayInfo{DurableImageExecution: true}, false)
	assert.Equal(t, before, *apiErr)
	var logs []model.Log
	require.NoError(t, db.Find(&logs).Error)
	require.Len(t, logs, 1)
	assert.Equal(t, "status_code=502, image provider request failed", logs[0].Content)
	assert.NotContains(t, output.String(), reason)
	for _, secret := range []string{"active-secret", "other-secret"} {
		assert.NotContains(t, logs[0].Other, secret)
		assert.NotContains(t, output.String(), secret)
	}
	var other struct {
		Admin struct {
			Diagnostic imageUpstreamErrorDiagnostic `json:"image_upstream_error"`
		} `json:"admin_info"`
	}
	require.NoError(t, common.UnmarshalJsonStr(logs[0].Other, &other))
	assert.Equal(t, reason+" [redacted] [redacted]", other.Admin.Diagnostic.Message)
	assert.Equal(t, 502, other.Admin.Diagnostic.StatusCode)
	tokenLogs, err := model.GetLogByTokenId(17)
	require.NoError(t, err)
	require.Len(t, tokenLogs, 1)
	assert.NotContains(t, tokenLogs[0].Other, "image_upstream_error")
	assert.NotContains(t, tokenLogs[0].Other, reason)
}

func TestImagePolicyAttemptLogExplainsRejection(t *testing.T) {
	imageErrorLogTestDB(t)
	const origin = "http://image.test"
	const path = "/v1/images/edits"
	t.Setenv("KKAI_IMAGE_OUTCOME_GATEWAY_ORIGIN", origin)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, path, nil)
	c.Set("id", 7)
	c.Set("token_id", 17)
	c.Set(common.RequestIdKey, "image-policy-attempt")
	response := &http.Response{
		Request:    httptest.NewRequest(http.MethodPost, origin+path, nil),
		StatusCode: http.StatusBadRequest,
		Body:       io.NopCloser(strings.NewReader(`{"error":{"type":"image_generation_user_error","code":"moderation_blocked","message":"Your request was rejected by the safety system. Contact us at help.openai.com and include the request ID private-provider-diagnostic."}}`)),
	}
	apiErr := RelayErrorHandler(c.Request.Context(), response, false)
	ProcessChannelErrorAfterPolicy(c, types.ChannelError{ChannelId: 3}, apiErr, &relaycommon.RelayInfo{DurableImageExecution: true}, false)

	rows, err := model.GetLogByTokenId(17)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, imageContentPolicyMessage, rows[0].Content)
	assert.NotContains(t, rows[0].Other, "help.openai.com")
	assert.NotContains(t, rows[0].Other, "private-provider-diagnostic")
	var other struct {
		Code  string           `json:"error_code"`
		Parts []common.Message `json:"content_parts"`
	}
	require.NoError(t, common.UnmarshalJsonStr(rows[0].Other, &other))
	assert.Equal(t, ImageExecutionFailureContentPolicy, other.Code)
	require.Len(t, other.Parts, 1)
	assert.Equal(t, rows[0].Content, other.Parts[0].Key)

	var adminRow model.Log
	require.NoError(t, model.LOG_DB.First(&adminRow, rows[0].Id).Error)
	var adminOther struct {
		Admin struct {
			Diagnostic imageUpstreamErrorDiagnostic `json:"image_upstream_error"`
		} `json:"admin_info"`
	}
	require.NoError(t, common.UnmarshalJsonStr(adminRow.Other, &adminOther))
	assert.Equal(t, imageUpstreamErrorDiagnostic{
		Type: "image_generation_user_error", Code: "moderation_blocked", StatusCode: http.StatusBadRequest,
		Message: "image request was rejected by a policy check",
	}, adminOther.Admin.Diagnostic)
}

func TestImageAsyncMalformedResponseOmitsBodyFromSystemLog(t *testing.T) {
	var output bytes.Buffer
	common.LogWriterMu.Lock()
	previousWriter := gin.DefaultErrorWriter
	gin.DefaultErrorWriter = &output
	common.LogWriterMu.Unlock()
	t.Cleanup(func() {
		common.LogWriterMu.Lock()
		gin.DefaultErrorWriter = previousWriter
		common.LogWriterMu.Unlock()
	})
	const origin = "http://sub2api-image:8080"
	t.Setenv("KKAI_IMAGE_OUTCOME_GATEWAY_ORIGIN", origin)
	for _, tc := range []struct {
		name     string
		ctx      context.Context
		request  *http.Request
		showBody bool
	}{
		{"async", WithImageExecutionFence(context.Background(), 7, model.ImageExecutionFence{}), nil, false},
		{"sync", context.Background(), httptest.NewRequest(http.MethodPost, origin+"/v1/images/edits", nil), false},
		{"channel_test", context.Background(), httptest.NewRequest(http.MethodPost, origin+"/v1/images/generations", nil), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			output.Reset()
			resp := &http.Response{Request: tc.request, StatusCode: 502, Body: io.NopCloser(strings.NewReader("<html>private malformed body bearer secret</html>"))}
			apiErr := RelayErrorHandler(tc.ctx, resp, tc.showBody)
			require.NotNil(t, apiErr)
			assert.Equal(t, "bad response status code 502", apiErr.Error())
			assert.Contains(t, output.String(), "response body omitted")
			assert.NotContains(t, output.String(), "private")
			assert.NotContains(t, output.String(), "secret")
		})
	}
}

func TestImageErrorDescriptionAttemptLogs(t *testing.T) {
	db := imageErrorLogTestDB(t)
	const origin = "http://image.test"
	t.Setenv("KKAI_IMAGE_OUTCOME_GATEWAY_ORIGIN", origin)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/edits", nil)
	c.Set("id", 7)
	c.Set("token_id", 17)
	c.Set(common.RequestIdKey, "image-attempts")
	common.SetContextKey(c, constant.ContextKeyRequestStartTime, time.Now().Add(-449*time.Millisecond))
	info := &relaycommon.RelayInfo{RelayFormat: types.RelayFormatOpenAIImage}
	const providerMessage = "Reference image 2 has an unsupported format (image/gif). Use PNG, JPEG or WebP."
	body, err := common.Marshal(map[string]any{"error": types.OpenAIError{
		Type: "invalid_request_error", Code: "invalid_request", Message: providerMessage, Param: "image",
	}})
	require.NoError(t, err)
	for _, host := range []string{origin, "http://other-provider.test"} {
		response := &http.Response{
			Request:    httptest.NewRequest(http.MethodPost, host+"/v1/images/edits", nil),
			StatusCode: http.StatusBadRequest,
			Body:       io.NopCloser(bytes.NewReader(body)),
		}
		apiErr := RelayErrorHandler(c.Request.Context(), response, false)
		ProcessChannelErrorAfterPolicy(c, types.ChannelError{ChannelId: 3}, apiErr, info, false)
	}
	var rows []model.Log
	require.NoError(t, db.Order("id").Find(&rows).Error)
	require.Len(t, rows, 2)
	var other struct {
		Description types.ImageErrorDescription `json:"image_error"`
		Parts       []common.Message            `json:"content_parts"`
		DurationMs  int64                       `json:"duration_ms"`
	}
	require.NoError(t, common.UnmarshalJsonStr(rows[0].Other, &other))
	require.Equal(t, types.ImageErrorReferenceFormatUnsupported, other.Description.Reason)
	require.NotNil(t, other.Description.Params)
	assert.Equal(t, 2, other.Description.Params.ReferenceIndex)
	require.Len(t, other.Parts, 1)
	assert.Equal(t, "This attempt could not read reference image 2 because its format is unsupported.", rows[0].Content)
	assert.Equal(t, rows[0].Content, other.Parts[0].Error())
	assert.GreaterOrEqual(t, other.DurationMs, int64(449))
	assert.NotContains(t, rows[1].Other, types.ImageErrorReferenceFormatUnsupported)
	assert.NotContains(t, rows[1].Content, providerMessage)

	for _, tokenID := range []int{17, 18} {
		rows, err := model.GetLogByTokenId(tokenID)
		require.NoError(t, err)
		if tokenID == 18 {
			assert.Empty(t, rows)
			continue
		}
		require.Len(t, rows, 2)
		for _, row := range rows {
			assert.NotContains(t, row.Other, "admin_info")
			assert.NotContains(t, row.Other, providerMessage)
		}
	}
	selfRows, _, err := model.GetUserLogs(8, model.LogTypeError, 0, 0, "", "", 0, 20, "", "image-attempts", "")
	require.NoError(t, err)
	assert.Empty(t, selfRows)
}

func TestImageChatRejectionAttemptLog(t *testing.T) {
	for path, body := range map[string]string{
		"/v1/chat/completions": `{"error":{"type":"invalid_request_error","message":"This model is not supported on the Chat Completions endpoint"}}`,
		"/v1/responses":        `{"error":{"type":"invalid_request_error","code":"image_endpoint_unsupported","message":"Use the Images API."}}`,
	} {
		t.Run(path, func(t *testing.T) {
			checkImageChatRejectionAttemptLog(t, path, body)
		})
	}
}

func checkImageChatRejectionAttemptLog(t *testing.T, path, body string) {
	t.Helper()
	db := imageErrorLogTestDB(t)
	const origin = "http://image.test"
	t.Setenv("KKAI_IMAGE_OUTCOME_GATEWAY_ORIGIN", origin)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, path, nil)
	c.Set("original_model", "gpt-image-2.5")
	resp := &http.Response{
		Request: httptest.NewRequest(http.MethodPost, origin+path, nil), StatusCode: http.StatusBadRequest,
		Body: io.NopCloser(strings.NewReader(body)),
	}
	apiErr := RelayErrorHandler(c.Request.Context(), resp, false)
	ProcessChannelErrorAfterPolicy(c, types.ChannelError{ChannelId: 49}, apiErr, &relaycommon.RelayInfo{}, false)
	var row model.Log
	require.NoError(t, db.First(&row).Error)
	var other struct {
		Description types.ImageErrorDescription `json:"image_error"`
		Parts       []common.Message            `json:"content_parts"`
	}
	require.NoError(t, common.UnmarshalJsonStr(row.Other, &other))
	assert.Equal(t, types.ImageErrorChatEndpointUnsupported, other.Description.Reason)
	require.Len(t, other.Parts, 1)
	assert.Equal(t, imageErrorCatalog[types.ImageErrorChatEndpointUnsupported].attempt, other.Parts[0].Error())
}
