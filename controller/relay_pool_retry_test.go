package controller

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRelayExhaustedPoolIsNotReplayed(t *testing.T) {
	for _, tt := range []struct {
		name, code, errType                      string
		status, retries, firstCalls, finalStatus int
		backup                                   bool
		intermediateFailure, disableMemoryCache  bool
		requestRetryExhausted                    bool
		wire                                     string
	}{
		{"single exhausted pool", "account_pool_exhausted", "api_error", 503, 2, 1, 503, false, false, false, false, ""},
		{"single exhausted egress", "egress_capacity_exhausted", "rate_limit_error", 429, 2, 1, 429, false, false, false, false, ""},
		{"single cooling pool", "account_pool_rate_limited", "rate_limit_error", 429, 2, 1, 429, false, false, false, false, ""},
		{"healthy backup", "account_pool_exhausted", "api_error", 503, 2, 1, 200, true, false, false, false, ""},
		{"retries disabled", "account_pool_exhausted", "api_error", 503, 0, 1, 503, true, false, false, false, ""},
		{"ordinary key limit", "rate_limit_exceeded", "rate_limit_error", 429, 2, 3, 429, false, false, false, false, ""},
		{"pool then ordinary failure cached", "account_pool_exhausted", "api_error", 503, 2, 1, 200, true, true, false, false, ""},
		{"pool then ordinary failure database", "account_pool_exhausted", "api_error", 503, 2, 1, 200, true, true, true, false, ""},
		{"request budget exhausted before output", "upstream_error", "upstream_error", 502, 2, 1, 502, false, false, false, true, ""},
		{"request budget does not reset on backup", "upstream_error", "upstream_error", 502, 2, 1, 502, true, false, false, true, ""},
		{"ordinary 502 retains retries", "upstream_error", "upstream_error", 502, 2, 3, 502, false, false, false, false, ""},
		{"terminal JSON after committed heartbeat", "image_request_timeout", "server_error", 200, 2, 1, 200, true, false, false, true, "json"},
		{"terminal event after committed SSE heartbeat", "upstream_outcome_unknown", "upstream_error", 200, 2, 1, 502, true, false, false, true, "sse"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			service.InitHttpClient()
			db := setupImageStudioIntegrationState(t)
			common.MemoryCacheEnabled = !tt.disableMemoryCache
			constant.ErrorLogEnabled = false
			previousRetries := common.RetryTimes
			common.RetryTimes = tt.retries
			t.Cleanup(func() { common.RetryTimes = previousRetries })
			require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"gpt-image-1":0}`))
			var token model.Token
			require.NoError(t, db.First(&token).Error)
			user, err := model.GetUserCache(token.UserId)
			require.NoError(t, err)
			var firstCalls, backupCalls, intermediateCalls atomic.Int32
			firstUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				firstCalls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				if tt.wire != "" {
					eventPrefix, heartbeat, eventType := "", " \n", ""
					if tt.wire == "sse" {
						w.Header().Set("Content-Type", "text/event-stream")
						eventPrefix, heartbeat, eventType = "event: error\ndata: ", ": ping\n\n", `"type":"error",`
					}
					w.WriteHeader(tt.status)
					_, _ = fmt.Fprint(w, heartbeat)
					w.(http.Flusher).Flush()
					_, _ = fmt.Fprintf(w, `%s{%s"error":{"code":%q,"type":%q,"message":"capacity unavailable","metadata":{"kkai_image_retry_status":"exhausted"}}}`+"\n\n", eventPrefix, eventType, tt.code, tt.errType)
					return
				}
				w.Header().Set("Retry-After", "90")
				if tt.requestRetryExhausted {
					w.Header().Set("X-Sub2-Retry-Status", "exhausted")
				}
				w.WriteHeader(tt.status)
				_, _ = fmt.Fprintf(w, `{"error":{"code":%q,"type":%q,"message":"capacity unavailable"}}`, tt.code, tt.errType)
			}))
			t.Cleanup(firstUpstream.Close)
			if tt.requestRetryExhausted {
				t.Setenv("KKAI_IMAGE_OUTCOME_GATEWAY_ORIGIN", firstUpstream.URL)
			}
			var first model.Channel
			require.NoError(t, db.First(&first).Error)
			require.NoError(t, db.Model(&first).Updates(map[string]any{"base_url": firstUpstream.URL, "priority": 30}).Error)
			require.NoError(t, db.Model(&model.Ability{}).Where("channel_id = ?", first.Id).Update("priority", 30).Error)
			if tt.intermediateFailure {
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					intermediateCalls.Add(1)
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusInternalServerError)
					_, _ = w.Write([]byte(`{"error":{"code":"internal_error","type":"api_error","message":"temporary failure"}}`))
				}))
				t.Cleanup(upstream.Close)
				priority := int64(20)
				intermediate := first
				intermediate.Id, intermediate.Key, intermediate.BaseURL, intermediate.Priority = 0, "intermediate-key", &upstream.URL, &priority
				require.NoError(t, db.Create(&intermediate).Error)
				require.NoError(t, db.Create(&model.Ability{Group: first.Group, Model: first.Models, ChannelId: intermediate.Id,
					Enabled: true, Priority: &priority, Weight: 100}).Error)
			}
			if tt.backup {
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					backupCalls.Add(1)
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"created":1,"data":[{"url":"https://images.example/result.png"}]}`))
				}))
				t.Cleanup(upstream.Close)
				priority, weight, autoBan := int64(10), uint(100), 0
				backup := model.Channel{Type: constant.ChannelTypeOpenAI, Key: "backup-key", Status: common.ChannelStatusEnabled,
					Name: "backup", Models: first.Models, Group: first.Group, BaseURL: &upstream.URL, Priority: &priority, Weight: &weight, AutoBan: &autoBan}
				require.NoError(t, db.Create(&backup).Error)
				require.NoError(t, db.Create(&model.Ability{Group: first.Group, Model: first.Models, ChannelId: backup.Id,
					Enabled: true, Priority: &priority, Weight: weight}).Error)
			}
			require.NoError(t, model.SyncChannelCacheOnce())
			engine := gin.New()
			engine.POST("/v1/images/generations", func(c *gin.Context) {
				user.WriteContext(c)
				common.SetContextKey(c, constant.ContextKeyUsingGroup, token.Group)
				require.NoError(t, middleware.SetupContextForToken(c, &token))
			}, middleware.Distribute(), func(c *gin.Context) { Relay(c, types.RelayFormatOpenAIImage) })
			request := httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(`{"model":"gpt-image-1","prompt":"a square","n":1}`))
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("Authorization", "Bearer pooltesttoken")
			response := httptest.NewRecorder()
			engine.ServeHTTP(response, request)
			require.Equal(t, tt.finalStatus, response.Code, response.Body.String())
			assert.EqualValues(t, tt.firstCalls, firstCalls.Load())
			if tt.intermediateFailure {
				assert.EqualValues(t, 1, intermediateCalls.Load(), "ordinary errors still advance to a lower-priority backup")
			}
			if tt.wire != "" {
				assert.Zero(t, backupCalls.Load())
				assert.Contains(t, response.Body.String(), `"reason":"`+tt.code+`"`)
				assert.NotContains(t, response.Body.String(), "kkai_image_retry_status")
			} else if tt.finalStatus == http.StatusOK {
				assert.EqualValues(t, 1, backupCalls.Load())
				assert.Empty(t, response.Header().Get("Retry-After"), "a recovered request must not inherit failed-attempt headers")
			} else {
				assert.Zero(t, backupCalls.Load())
				if tt.code != "rate_limit_exceeded" && tt.code != "upstream_error" {
					assert.Equal(t, "90", response.Header().Get("Retry-After"))
					assert.Contains(t, response.Body.String(), tt.code)
				}
			}
			require.NoError(t, db.First(&first, first.Id).Error)
			assert.Equal(t, common.ChannelStatusEnabled, first.Status, "request-local exhaustion must not disable a channel")
		})
	}
}

func TestShouldRetryStopsAfterOutputOrCancellation(t *testing.T) {
	apiErr := types.WithOpenAIError(types.OpenAIError{Code: "account_pool_exhausted", Type: "api_error"}, 503,
		types.ErrOptionWithOriginalStatusCode(503))
	for _, committed := range []bool{false, true} {
		ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
		requestContext, cancel := context.WithCancel(context.Background())
		ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(requestContext)
		if committed {
			ctx.Header("Content-Type", "text/event-stream")
			_, err := ctx.Writer.WriteString("data: output\n\n")
			require.NoError(t, err)
		} else {
			cancel()
		}
		assert.False(t, shouldRetry(ctx, nil, apiErr, 2))
		cancel()
	}
}

func TestMembershipUnknownOutcomeStopsOtherwiseRetryableChannelFailure(t *testing.T) {
	for _, unknown := range []bool{false, true} {
		t.Run(fmt.Sprintf("unknown_%v", unknown), func(t *testing.T) {
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			info := &relaycommon.RelayInfo{
				MembershipBillingRequestID: "reserved-request",
				BillingOutcomeUnknown:      unknown,
			}
			apiErr := types.NewErrorWithStatusCode(fmt.Errorf("upstream timed out"),
				types.ErrorCodeChannelResponseTimeExceeded, http.StatusGatewayTimeout)
			decision := decideRelayRetry(ctx, info, apiErr, 2)
			if unknown {
				assert.Equal(t, "stop", decision.Action)
				assert.Equal(t, "billing_outcome_unknown", decision.Reason)
			} else {
				assert.Equal(t, "retry", decision.Action)
			}
		})
	}
}

func TestResponsesRelayExhaustedBudgetStopsOuterRetry(t *testing.T) {
	for _, exhausted := range []bool{true, false} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("exhausted_%v/stream_%v", exhausted, stream), func(t *testing.T) {
				gin.SetMode(gin.TestMode)
				service.InitHttpClient()
				db := setupImageStudioIntegrationState(t)
				constant.ErrorLogEnabled = false
				previousRetries, previousCountToken := common.RetryTimes, constant.CountToken
				common.RetryTimes, constant.CountToken = 2, false
				t.Cleanup(func() { common.RetryTimes, constant.CountToken = previousRetries, previousCountToken })
				require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"gpt-5.6-sol":0}`))
				var token model.Token
				require.NoError(t, db.First(&token).Error)
				user, err := model.GetUserCache(token.UserId)
				require.NoError(t, err)

				var firstCalls, backupCalls atomic.Int32
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					assert.Equal(t, http.MethodPost, r.Method)
					assert.Equal(t, "/v1/responses", r.URL.Path)
					var request struct {
						Model  string `json:"model"`
						Stream bool   `json:"stream"`
					}
					assert.NoError(t, common.DecodeJson(r.Body, &request))
					assert.Equal(t, "gpt-5.6-sol", request.Model)
					assert.Equal(t, stream, request.Stream)
					switch r.Header.Get("Authorization") {
					case "Bearer provider-key":
						firstCalls.Add(1)
					case "Bearer backup-key":
						backupCalls.Add(1)
					default:
						t.Errorf("unexpected upstream credential")
					}
					w.Header().Set("Content-Type", "application/json")
					if exhausted {
						w.Header().Set("X-Sub2-Retry-Status", "exhausted")
					}
					w.WriteHeader(http.StatusBadGateway)
					_, _ = w.Write([]byte(`{"error":{"code":"upstream_error","type":"upstream_error","message":"temporary upstream failure"}}`))
				}))
				t.Cleanup(upstream.Close)
				var first model.Channel
				require.NoError(t, db.First(&first).Error)
				require.NoError(t, db.Model(&first).Updates(map[string]any{
					"base_url": upstream.URL, "models": "gpt-5.6-sol", "priority": 30,
				}).Error)
				require.NoError(t, db.Model(&model.Ability{}).Where("channel_id = ?", first.Id).
					Updates(map[string]any{"model": "gpt-5.6-sol", "priority": 30}).Error)
				priority, weight, autoBan := int64(10), uint(100), 0
				backup := model.Channel{Type: constant.ChannelTypeOpenAI, Key: "backup-key", Status: common.ChannelStatusEnabled,
					Name: "same pool backup channel", Models: "gpt-5.6-sol", Group: first.Group,
					BaseURL: &upstream.URL, Priority: &priority, Weight: &weight, AutoBan: &autoBan}
				require.NoError(t, db.Create(&backup).Error)
				require.NoError(t, db.Create(&model.Ability{Group: first.Group, Model: backup.Models, ChannelId: backup.Id,
					Enabled: true, Priority: &priority, Weight: weight}).Error)
				require.NoError(t, model.SyncChannelCacheOnce())

				engine := gin.New()
				engine.POST("/v1/responses", func(c *gin.Context) {
					user.WriteContext(c)
					c.Set(common.RequestIdKey, "responses-retry-test")
					common.SetContextKey(c, constant.ContextKeyUsingGroup, token.Group)
					require.NoError(t, middleware.SetupContextForToken(c, &token))
				}, middleware.Distribute(), func(c *gin.Context) { Relay(c, types.RelayFormatOpenAIResponses) })
				request := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(
					fmt.Sprintf(`{"model":"gpt-5.6-sol","input":"hello","stream":%v,"max_output_tokens":8}`, stream)))
				request.Header.Set("Content-Type", "application/json")
				request.Header.Set("Authorization", "Bearer pooltesttoken")
				response := httptest.NewRecorder()
				engine.ServeHTTP(response, request)

				require.Equal(t, http.StatusBadGateway, response.Code, response.Body.String())
				var envelope struct {
					Error types.OpenAIError `json:"error"`
				}
				require.NoError(t, common.Unmarshal(response.Body.Bytes(), &envelope))
				assert.Equal(t, "upstream_error", envelope.Error.Code)
				assert.Equal(t, "upstream_error", envelope.Error.Type)
				assert.Equal(t, "temporary upstream failure", envelope.Error.Message)
				if exhausted {
					assert.EqualValues(t, 1, firstCalls.Load())
					assert.Zero(t, backupCalls.Load(), "an exhausted request must not reset its budget through another channel")
				} else {
					assert.EqualValues(t, 3, firstCalls.Load()+backupCalls.Load())
					assert.Positive(t, backupCalls.Load(), "an ordinary 502 still retries through the eligible backup channel")
				}
			})
		}
	}
}

func TestRealtimeRetryAfterClientHandshake(t *testing.T) {
	for _, tt := range []struct {
		name         string
		format       types.RelayFormat
		upstreamOpen bool
		code         types.ErrorCode
		retries      int
		canceled     bool
		want         bool
	}{
		{"upstream dial failed", types.RelayFormatOpenAIRealtime, false, types.ErrorCodeDoRequestFailed, 2, false, true},
		{"response phase started", types.RelayFormatOpenAIRealtime, true, types.ErrorCodeDoRequestFailed, 2, false, false},
		{"non-dial failure", types.RelayFormatOpenAIRealtime, false, types.ErrorCodeBadResponseBody, 2, false, false},
		{"retry budget exhausted", types.RelayFormatOpenAIRealtime, false, types.ErrorCodeDoRequestFailed, 0, false, false},
		{"client canceled", types.RelayFormatOpenAIRealtime, false, types.ErrorCodeDoRequestFailed, 2, true, false},
		{"upgrade header on HTTP relay", types.RelayFormatOpenAI, false, types.ErrorCodeDoRequestFailed, 2, false, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			result := make(chan bool, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				ctx, _ := gin.CreateTestContext(w)
				requestContext, cancel := context.WithCancel(r.Context())
				defer cancel()
				ctx.Request = r.WithContext(requestContext)
				conn, err := upgrader.Upgrade(ctx.Writer, ctx.Request, nil)
				if err != nil {
					t.Errorf("upgrade client websocket: %v", err)
					return
				}
				defer conn.Close()
				info := &relaycommon.RelayInfo{RelayFormat: tt.format, ClientWs: conn}
				if tt.upstreamOpen {
					info.TargetWs = &websocket.Conn{}
				}
				if tt.canceled {
					cancel()
				}
				apiErr := types.NewErrorWithStatusCode(fmt.Errorf("upstream unavailable"), tt.code, http.StatusBadGateway)
				result <- shouldRetry(ctx, info, apiErr, tt.retries)
			}))
			t.Cleanup(server.Close)
			client, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
			require.NoError(t, err)
			t.Cleanup(func() { _ = client.Close() })
			assert.Equal(t, tt.want, <-result)
		})
	}
}

func TestCustomGroupRelayRetry(t *testing.T) {
	for _, tc := range []struct {
		name                          string
		initialStatus                 int
		quota                         int
		retry                         bool
		expectedStatus, expectedCalls int
	}{
		{"reprice before second send", 503, 10000, true, 200, 1},
		{"unaffordable new group", 503, 150, true, 403, 0},
		{"unknown outcome", 502, 10000, true, 502, 0},
		{"disabled", 503, 10000, false, 503, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupAutoGroupAccessRouter(t)
			service.InitHttpClient()
			db := model.DB
			require.NoError(t, db.AutoMigrate(&model.Log{}, &model.UserSubscription{}))
			if model.MembershipEnabled() {
				require.NoError(t, db.AutoMigrate(model.MembershipModels()...))
			}
			model.LOG_DB = db
			previousRetries, previousUnit, previousPrices, previousLog := common.RetryTimes, common.QuotaPerUnit, ratio_setting.ModelPrice2JSONString(), constant.ErrorLogEnabled
			t.Cleanup(func() {
				common.RetryTimes, common.QuotaPerUnit, constant.ErrorLogEnabled = previousRetries, previousUnit, previousLog
				require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(previousPrices))
			})
			common.RetryTimes, common.QuotaPerUnit, constant.ErrorLogEnabled = 2, 100000, false
			require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"zz-shared-model":0.001}`))
			require.NoError(t, db.Model(&model.User{}).Where("id = ?", 1).Update("quota", 10000).Error)
			token := model.Token{UserId: 1, Key: "customretrykey", Status: common.TokenStatusEnabled, ExpiredTime: -1, RemainQuota: tc.quota, Group: service.CustomTokenGroup, CrossGroupRetry: tc.retry}
			require.NoError(t, token.SetAutoGroups([]string{"default", "vip"}))
			require.NoError(t, db.Create(&token).Error)
			var firstCalls, backupCalls atomic.Int32
			first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				firstCalls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.initialStatus)
				_, _ = fmt.Fprint(w, `{"error":{"code":"upstream_error","type":"api_error","message":"temporarily unavailable"}}`)
			}))
			defer first.Close()
			backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				backupCalls.Add(1)
				var reserved model.Token
				if assert.NoError(t, db.First(&reserved, token.Id).Error) {
					assert.Equal(t, tc.quota-200, reserved.RemainQuota)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprint(w, `{"id":"chatcmpl-ok","model":"zz-shared-model","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`)
			}))
			defer backup.Close()
			require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", 1).Update("base_url", first.URL).Error)
			require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", 2).Update("base_url", backup.URL).Error)
			router := gin.New()
			router.POST("/v1/chat/completions", middleware.TokenAuth(), middleware.Distribute(), func(c *gin.Context) { Relay(c, types.RelayFormatOpenAI) })
			request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"zz-shared-model","messages":[{"role":"user","content":"hello"}]}`))
			request.Header.Set("Authorization", "Bearer sk-"+token.Key)
			request.Header.Set("Content-Type", "application/json")
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)
			assert.Equal(t, tc.expectedStatus, response.Code, response.Body.String())
			assert.EqualValues(t, 1, firstCalls.Load())
			assert.EqualValues(t, tc.expectedCalls, backupCalls.Load())
			if tc.expectedStatus == http.StatusOK {
				var charged model.Token
				require.NoError(t, db.First(&charged, token.Id).Error)
				assert.Equal(t, tc.quota-200, charged.RemainQuota)
				var log model.Log
				require.NoError(t, db.Where("token_id = ? AND type = ?", token.Id, model.LogTypeConsume).First(&log).Error)
				assert.Equal(t, "vip", log.Group)
				assert.Equal(t, 200, log.Quota)
				assert.Contains(t, log.Other, `"custom_group_from":"default"`)
			} else {
				// Wallet and token refunds complete asynchronously.
				require.Eventually(t, func() bool {
					var key model.Token
					var wallet model.User
					return db.First(&key, token.Id).Error == nil && key.RemainQuota == tc.quota && db.First(&wallet, token.UserId).Error == nil && wallet.Quota == 10000
				}, time.Second, 10*time.Millisecond)
			}
		})
	}
}
