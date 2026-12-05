package controller

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/kkaiattribution"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/service"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSub2ResponsesNoReplayAcrossChannels(t *testing.T) {
	const uncertain = "upstream_execution_uncertain"
	for _, tc := range []struct {
		name                                string
		status                              int
		errorType, code                     string // an empty code returns a plain HTTP error
		trusted, signedOrdinary, disconnect bool
		wantStatus                          int
		wantCode                            string
	}{
		{name: "trusted gateway reports uncertain outcome", status: 502, errorType: "upstream_error", code: uncertain, trusted: true, wantStatus: 409, wantCode: uncertain},
		{name: "trusted gateway loses the response", disconnect: true, trusted: true, wantStatus: 409, wantCode: uncertain},
		{name: "proxy lost the response", status: 502, trusted: true, wantStatus: 409, wantCode: uncertain},
		{name: "proxy timed out waiting", status: 504, trusted: true, wantStatus: 409, wantCode: uncertain},
		{name: "JSON bad_gateway", status: 502, errorType: "upstream_error", code: "bad_gateway", trusted: true, wantStatus: 409, wantCode: uncertain},
		{name: "JSON gateway_timeout", status: 504, errorType: "server_error", code: "gateway_timeout", trusted: true, wantStatus: 409, wantCode: uncertain},
		{name: "JSON server_error", status: 500, errorType: "server_error", code: "server_error", trusted: true, wantStatus: 409, wantCode: uncertain},
		{name: "mismatched pool response", status: 502, errorType: "upstream_error", code: "account_pool_exhausted", trusted: true, wantStatus: 409, wantCode: uncertain},
		{name: "confirmed pool admission rejection", status: 503, errorType: "api_error", code: "account_pool_exhausted", trusted: true, wantStatus: 200},
		{name: "policy audit unavailable", status: 503, errorType: "api_error", code: "policy_audit_unavailable", trusted: true, wantStatus: 503, wantCode: "policy_audit_unavailable"},
		{name: "signed ordinary JSON gateway", status: 502, errorType: "upstream_error", code: "bad_gateway", signedOrdinary: true, wantStatus: 200},
		{name: "ordinary channel can retry", status: 502, errorType: "upstream_error", code: uncertain, wantStatus: 200},
		{name: "ordinary JSON gateway error", status: 502, errorType: "server_error", code: "bad_gateway", wantStatus: 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newResponsesWSBillingTest(t, `tier("request", fixed(0.002))`, func(*websocket.Conn, *http.Request) {})
			var firstCalls, backupCalls atomic.Int32
			primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					w.WriteHeader(http.StatusNoContent)
					return
				}
				firstCalls.Add(1)
				assert.Equal(t, tc.trusted || tc.signedOrdinary, r.Header.Get(kkaiattribution.SignatureHeader) != "")
				_, _ = io.Copy(io.Discard, r.Body)
				if tc.disconnect {
					conn, _, err := http.NewResponseController(w).Hijack()
					if assert.NoError(t, err) {
						_ = conn.Close()
					}
					return
				}
				if tc.code == "" {
					http.Error(w, "Upstream connection failed", tc.status)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = fmt.Fprintf(w, `{"error":{"type":%q,"code":%q,"message":"upstream declined or failed"}}`, tc.errorType, tc.code)
			}))
			t.Cleanup(primary.Close)
			backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				backupCalls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprint(w, `{"id":"resp_backup","status":"completed","output":[],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`)
			}))
			t.Cleanup(backup.Close)

			retries := common.RetryTimes
			common.RetryTimes = 1
			t.Cleanup(func() { common.RetryTimes = retries })
			// Reload the previously configured signer after t.Setenv restores the environment.
			t.Cleanup(func() { require.NoError(t, channel.InitInternalAttribution()) })
			t.Setenv(kkaiattribution.OriginsEnvironmentVariable, primary.URL)
			t.Setenv(kkaiattribution.SecretEnvironmentVariable, strings.Repeat("x", 32))
			allowed := ""
			if tc.trusted {
				allowed = primary.URL
			} else if !tc.signedOrdinary {
				t.Setenv(kkaiattribution.OriginsEnvironmentVariable, backup.URL)
			}
			t.Setenv(kkaiattribution.Sub2ResponsesOriginsEnvironmentVariable, allowed)
			require.NoError(t, channel.InitInternalAttribution())
			require.NoError(t, model.DB.Model(fixture.channel).Updates(map[string]any{"priority": 10, "base_url": primary.URL, "header_override": `{"Idempotency-Key":"test-only"}`}).Error)
			require.NoError(t, model.DB.Model(&model.Ability{}).Where("channel_id = ?", fixture.channel.Id).Update("priority", 10).Error)
			fallback := &model.Channel{Name: "codex-backup", BaseURL: &backup.URL, Type: fixture.channel.Type, Key: "backup", Group: "default", Models: "ws-billing", Status: common.ChannelStatusEnabled}
			require.NoError(t, model.DB.Create(fallback).Error)
			require.NoError(t, model.DB.Create(&model.Ability{Group: "default", Model: "ws-billing", ChannelId: fallback.Id, Enabled: true}).Error)
			t.Cleanup(func() {
				require.NoError(t, model.DB.Where("channel_id = ?", fallback.Id).Delete(&model.Ability{}).Error)
				require.NoError(t, model.DB.Delete(fallback).Error)
			})
			providerClient, err := service.GetHttpClientWithProxySettings("", fixture.channel.GetSetting())
			require.NoError(t, err)
			warm, err := providerClient.Get(primary.URL)
			require.NoError(t, err)
			require.NoError(t, warm.Body.Close())
			request, err := http.NewRequest(http.MethodPost, fixture.gatewayURL+"/v1/responses", strings.NewReader(`{"model":"ws-billing","input":"test"}`))
			require.NoError(t, err)
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("Authorization", "Bearer sk-"+fixture.token.Key)
			response, err := http.DefaultClient.Do(request)
			require.NoError(t, err)
			data, err := io.ReadAll(response.Body)
			require.NoError(t, err)
			require.NoError(t, response.Body.Close())
			require.EqualValues(t, 1, firstCalls.Load(), string(data))
			var wantBackup int32
			if tc.wantStatus == http.StatusOK {
				wantBackup = 1
			}
			require.Equal(t, wantBackup, backupCalls.Load(), string(data))
			require.Equal(t, tc.wantStatus, response.StatusCode, string(data))
			if tc.wantCode != "" {
				var result struct {
					Error struct {
						Code string `json:"code"`
					} `json:"error"`
				}
				require.NoError(t, common.Unmarshal(data, &result))
				require.Equal(t, tc.wantCode, result.Error.Code, string(data))
			}
		})
	}
}
