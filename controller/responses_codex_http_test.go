package controller

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Optional wire compatibility check. This uses a real local CLI, an empty
// home and only a loopback provider with synthetic model and tool output.
func TestCodexResponsesHTTP(t *testing.T) {
	t.Setenv("KKAI_RESPONSES_REASONING_RECEIPTS", "true")
	if os.Getenv("KKAI_TEST_CODEX_HTTP") != "1" {
		t.Skip("set KKAI_TEST_CODEX_HTTP=1 to run the local Codex protocol check")
	}
	t.Setenv("TEST_RESPONSES_SQL_DSN", "")
	t.Setenv("TEST_RESPONSES_LOG_SQL_DSN", "")
	for _, scenario := range []codexScenario{
		{name: "old-provider", legacy: true},
		{name: "old-provider-tools", legacy: true, tools: true, shortRetry: true},
		{name: "http-tools", tools: true},
		{name: "http-only-lost-terminal", drop: true},
		{name: "short-sse-lost-terminal", shortRetry: true, drop: true},
		{name: "short-sse-failed-after-created", shortRetry: true, earlyFailure: "response.failed"},
		{name: "http-pending-text", drop: true, pending: "text"},
		{name: "http-pending-unsupported-tools", drop: true, pending: "tools"},
		{name: "http-only-late-terminal", drop: true, late: true},
		{name: "http-only-late-missing-answer", drop: true, late: true, hideOutput: true},
		{name: "http-only-done-terminal", drop: true, late: true, done: true},
		{name: "http-only-done-missing-answer", drop: true, late: true, done: true, hideOutput: true},
		{name: "http-failed-after-created", earlyFailure: "response.failed"},
		{name: "http-error-after-created", earlyFailure: "error"},
		{name: "http-failed-after-progress", earlyFailure: "response.failed", progress: true},
		{name: "http-error-after-progress", earlyFailure: "error", progress: true},
	} {
		t.Run(scenario.name, scenario.run)
	}
}

type codexScenario struct {
	name, earlyFailure, pending                                       string
	legacy, tools, drop, shortRetry, late, hideOutput, done, progress bool
}

func (scenario codexScenario) answerIndex() int32 {
	if scenario.tools {
		return 3
	}
	return 1
}

type codexTrace struct {
	turns, upgrades, httpDispatches, httpAttempts atomic.Int32
	dropped, recovered                            atomic.Bool
	allowCompletion                               chan struct{}
	pendingPing, sawDisconnect                    atomic.Bool
}

func (scenario codexScenario) run(t *testing.T) {
	t.Chdir(t.TempDir())
	var trace codexTrace
	if scenario.pending != "" {
		trace.allowCompletion = make(chan struct{})
	}

	f := newResponsesWSBillingTest(t, `tier("input",p*2)`, func(conn *websocket.Conn, _ *http.Request) {
		_, _, _ = conn.ReadMessage()
	})
	f.closeAndWait(t)
	require.NoError(t, model.DB.Model(f.token).Update("remain_quota", 100000).Error)
	if model.MembershipEnabled() {
		activateCodexMembership(t, f.user.Id)
	}
	f.httpUpstream = func(w http.ResponseWriter, r *http.Request) {
		attempt := trace.httpDispatches.Add(1)
		body, err := io.ReadAll(r.Body)
		if !assert.NoError(t, err) {
			return
		}
		if attempt == 1 && scenario.pending != "" {
			// The client loses the stream after creation, while the provider
			// is still generating. Release it only after a real SSE flush.
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: "+codexPendingCreated+"\n\n")
			w.(http.Flusher).Flush()
			select {
			case <-trace.allowCompletion:
			case <-r.Context().Done():
				t.Error("gateway abandoned the original before settlement")
				return
			case <-time.After(18 * time.Second):
				t.Error("no heartbeat on the retry")
				return
			}
			item := `{"id":"msg_1","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"synthetic-reply-1","annotations":[]}]}`
			if scenario.pending == "tools" {
				item = `{"type":"function_call","name":"fixture_lookup","call_id":"call_old","arguments":"{}","extension":"unknown"}`
			} else {
				trace.turns.Add(1)
			}
			_, _ = fmt.Fprintf(w, `data: {"type":"response.completed","response":{"id":"resp_pending","status":"completed","output":[%s],"usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12}}}`+"\n\ndata: [DONE]\n\n", item)
			return
		}
		if attempt == 1 && scenario.earlyFailure != "" {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, `data: {"type":"response.created","response":{"id":"resp_failed","status":"in_progress","output":[]}}`+"\n\n")
			if scenario.progress {
				_, _ = io.WriteString(w, `data: {"type":"response.in_progress","response":{"id":"resp_failed","status":"in_progress","output":[]}}`+"\n\n")
			}
			if scenario.earlyFailure == "response.failed" {
				_, _ = io.WriteString(w, `data: {"type":"response.failed","response":{"id":"resp_failed","status":"failed","output":[],"error":{"code":"server_error","message":"temporary failure"}}}`+"\n\n")
			} else {
				_, _ = io.WriteString(w, `data: {"type":"error","code":"server_error","message":"temporary failure","sequence_number":2}`+"\n\n")
			}
			return
		}
		n := trace.turns.Load() + 1
		input := string(body)
		if scenario.tools && n <= 2 {
			if n == 2 {
				assert.True(t, strings.Contains(input, "call_1"))
				assert.Equal(t, 1, strings.Count(input, "synthetic-tool-result"))
			}
			trace.turns.Add(1)
			writeCodexHTTPAnswer(t, w, n, true, "response.completed")
			return
		}
		first := scenario.answerIndex()
		if (n == first && strings.Contains(input, "synthetic-user-1")) || (n == first+1 && strings.Contains(input, "synthetic-user-2")) {
			if scenario.tools {
				assert.True(t, strings.Contains(input, "call_2"))
				assert.Equal(t, 2, strings.Count(input, "synthetic-tool-result"))
			}
			if n == first+1 {
				trace.recovered.Store(strings.Count(input, fmt.Sprintf("synthetic-reply-%d", first)) == 1 && strings.Contains(input, "synthetic-user-1"))
			}
			trace.turns.Add(1)
			terminal := "response.completed"
			if scenario.done && n == 1 {
				terminal = "response.done"
			}
			writeCodexHTTPAnswer(t, w, n, false, terminal)
			return
		}
		http.Error(w, "unexpected second dispatch", http.StatusBadGateway)
	}
	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		c.Next()
		if c.Request.Method == http.MethodPost {
			if scenario.pending == "tools" && c.Writer.Status() == http.StatusBadRequest {
				assert.True(t, trace.pendingPing.Load())
			} else {
				assert.Equal(t, http.StatusOK, c.Writer.Status())
			}
			if scenario.pending != "" {
				timing := common.ResponsesTimingFor(c)
				if timing.ClientGoneMS.Load() > 0 {
					trace.sawDisconnect.Store(true)
					assert.Positive(t, timing.LastWriteMS.Load())
				}
			}
			trace.httpAttempts.Add(1)
		}
	}, middleware.RequestId())
	if scenario.late {
		engine.Use(func(c *gin.Context) {
			if c.Request.Method == http.MethodPost && trace.httpAttempts.Load() == 1 {
				f.redisServer.FastForward(145 * time.Second)
			}
		})
	}
	engine.Use(middleware.BodyStorageCleanup(), middleware.TokenAuth(), middleware.KKAIPolicyKeyCooldown())

	engine.GET("/v1/responses", func(c *gin.Context) {
		trace.upgrades.Add(1)
		ResponsesWebSocket(c)
		assert.Equal(t, http.StatusUpgradeRequired, c.Writer.Status())
		assert.Equal(t, "no-store", c.Writer.Header().Get("Cache-Control"))
	})
	engine.POST("/v1/responses", middleware.ModelRequestRateLimit(), middleware.PinTaskPluginEndpoint(), middleware.PrepareTaskPluginEndpoint(), middleware.Distribute(), func(c *gin.Context) {
		RelayTaskPluginEndpoint(c, func(c *gin.Context) { Relay(c, types.RelayFormatOpenAIResponses) })
	})
	srv := httptest.NewServer(engine)
	defer srv.Close()

	gateway := srv.URL
	var proxy *httptest.Server
	if scenario.drop {
		proxy = scenario.proxy(t, gateway, engine, &trace)
		defer proxy.Close()
		gateway = proxy.URL
	}
	scenario.exerciseCodexTurns(t, gateway, f.token.Key)
	// SSE flushes the terminal before accounting and middleware return.
	// Join the HTTP handlers before counting attempts and reading the ledger.
	if proxy != nil {
		proxy.Close()
	}
	// Direct HTTP recovery bypasses the fault proxy. Its final response can
	// reach the CLI before the gateway has counted the attempt and settled it.
	srv.Close()
	require.Equal(t, scenario.drop, trace.dropped.Load())

	if scenario.legacy {
		assert.EqualValues(t, 1, trace.upgrades.Load())
	} else {
		assert.Zero(t, trace.upgrades.Load())
	}
	if scenario.pending != "" {
		assert.True(t, trace.sawDisconnect.Load())
		assert.True(t, trace.pendingPing.Load())
	}
	if scenario.pending == "tools" {
		// The original completed on the provider. Re-dispatching its
		// unverified command could execute it twice.
		assert.GreaterOrEqual(t, trace.httpAttempts.Load(), int32(2))
		assert.EqualValues(t, 1, trace.httpDispatches.Load())
		assertCodexAccounting(t, f, 1)
		return
	}
	wantHTTP := int(scenario.answerIndex()) + 1
	dispatches := wantHTTP
	if scenario.earlyFailure != "" {
		dispatches++
	}
	assert.EqualValues(t, dispatches, trace.httpDispatches.Load(), "no repeated generation on fallback")

	if scenario.drop || scenario.earlyFailure != "" {
		assert.EqualValues(t, wantHTTP+1, trace.httpAttempts.Load())
	} else {
		assert.EqualValues(t, wantHTTP, trace.httpAttempts.Load())
	}
	require.EqualValues(t, wantHTTP, trace.turns.Load())
	require.True(t, trace.recovered.Load(), "the second turn must contain the first reply once")
	assertCodexAccounting(t, f, wantHTTP)
}

const codexRejectSecret = "0123456789abcdef0123456789abcdef"

func writeCodexHTTPAnswer(t *testing.T, w http.ResponseWriter, n int32, tool bool, terminal string) {
	t.Helper()
	w.Header().Set("Content-Type", "text/event-stream")
	id := fmt.Sprintf("resp_%d", n)
	text := fmt.Sprintf("synthetic-reply-%d", n)
	item := gin.H{"id": "msg_" + id, "type": "message", "role": "assistant", "status": "completed", "content": []any{gin.H{"type": "output_text", "text": text, "annotations": []string{}}}}
	events := []gin.H{{"type": "response.created", "response": gin.H{"id": id, "status": "in_progress"}}}
	if tool {
		item = gin.H{"id": "fc_" + id, "type": "function_call", "name": "fixture_lookup", "arguments": "{}", "call_id": fmt.Sprintf("call_%d", n), "status": "completed"}
		events = append(events, gin.H{"type": "response.output_item.added", "output_index": 0, "item": item})
	} else {
		events = append(events, gin.H{"type": "response.output_item.added", "output_index": 0, "item": gin.H{"id": item["id"], "type": "message", "status": "in_progress", "role": "assistant", "content": []any{}}},
			gin.H{"type": "response.output_text.delta", "delta": text, "item_id": item["id"], "output_index": 0, "content_index": 0})
	}
	events = append(events, gin.H{"type": "response.output_item.done", "output_index": 0, "item": item},
		gin.H{"type": terminal, "response": gin.H{"id": id, "model": "ws-billing", "status": "completed", "output": []any{item}, "usage": gin.H{"input_tokens": 10, "output_tokens": 2, "total_tokens": 12}}})
	for _, event := range events {
		payload, err := common.Marshal(event)
		if !assert.NoError(t, err) {
			return
		}
		_, _ = fmt.Fprintf(w, "data: %s\n\n", payload)
	}
	_, _ = io.WriteString(w, "data: [DONE]\n\n")
}

const codexPendingCreated = `{"type":"response.created","response":{"id":"resp_pending","status":"in_progress","output":[]}}`

// The proxy injects transport faults. All retries still traverse the
// gateway's own authentication, routing and accounting code.
func (scenario codexScenario) proxy(t *testing.T, gateway string, handler http.Handler, trace *codexTrace) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if scenario.pending != "" {
			req, err := http.NewRequestWithContext(r.Context(), r.Method, gateway+"/v1/responses", r.Body)
			if !assert.NoError(t, err) {
				return
			}
			req.Header = r.Header.Clone()
			res, err := http.DefaultClient.Do(req)
			if !assert.NoError(t, err) {
				return
			}
			defer res.Body.Close()
			if scenario.pending == "tools" && res.StatusCode == http.StatusBadRequest {
				body, err := io.ReadAll(res.Body)
				assert.NoError(t, err)
				assert.Contains(t, string(body), "responses_outcome_unknown")
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(res.StatusCode)
				_, _ = w.Write(body)
				return
			}
			if !assert.Equal(t, http.StatusOK, res.StatusCode) {
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			if trace.dropped.CompareAndSwap(false, true) {
				_, _ = io.WriteString(w, "data: "+codexPendingCreated+"\n\n")
				return
			}
			if trace.pendingPing.CompareAndSwap(false, true) {
				const ping = ": PING\n\n"
				frame := make([]byte, len(ping))
				if _, err := io.ReadFull(res.Body, frame); !assert.NoError(t, err) || !assert.Equal(t, ping, string(frame)) {
					return
				}
				_, _ = w.Write(frame)
				w.(http.Flusher).Flush()
				close(trace.allowCompletion)
			}
			_, _ = io.Copy(w, res.Body)
			return
		}
		if trace.dropped.CompareAndSwap(false, true) {
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, r)
			terminal := "response.completed"
			if scenario.done {
				terminal = "response.done"
			}
			prefix, _, found := strings.Cut(rec.Body.String(), "event: "+terminal)
			assert.True(t, found)
			assert.Contains(t, prefix, "response.output_item.done")
			if scenario.hideOutput {
				prefix, _, found = strings.Cut(prefix, "event: response.output_item.added")
				assert.True(t, found)
				assert.NotContains(t, prefix, "synthetic-reply")
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, prefix)
			return
		}
		handler.ServeHTTP(w, r)
	}))
}

func assertCodexAccounting(t *testing.T, f *responsesWSBillingTest, count int) {
	t.Helper()
	var u model.User
	require.NoError(t, model.DB.First(&u, f.user.Id).Error)
	wantCharge := 10
	if model.MembershipEnabled() {
		wantCharge = 5
		assert.EqualValues(t, 100000, u.Quota)
		var account model.MembershipAccount
		require.NoError(t, model.DB.Where("user_id = ?", u.Id).First(&account).Error)
		assert.Zero(t, account.AmountReserved)
		assert.EqualValues(t, count*wantCharge, account.AmountUsed)
	} else {
		assert.EqualValues(t, 100000-count*wantCharge, u.Quota)
	}
	var key model.Token
	require.NoError(t, model.DB.First(&key, f.token.Id).Error)
	assert.Equal(t, 100000-count*wantCharge, key.RemainQuota)
	assert.Equal(t, count*wantCharge, key.UsedQuota)
	var logs []model.Log
	require.NoError(t, model.LOG_DB.Where("user_id=? AND type=? AND quota>0", u.Id, model.LogTypeConsume).Find(&logs).Error)
	require.Len(t, logs, count)
	seen := make(map[string]bool)
	for _, entry := range logs {
		assert.NotEmpty(t, entry.RequestId)
		assert.False(t, seen[entry.RequestId])
		seen[entry.RequestId] = true
		assert.Equal(t, wantCharge, entry.Quota)
	}
}

func (scenario codexScenario) exerciseCodexTurns(t *testing.T, gateway, token string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	home := t.TempDir()
	// Use the client's default retry policy except for the old short-retry profile.
	retry := ""
	if scenario.shortRetry {
		retry = ",stream_max_retries=1"
	}
	provider := fmt.Sprintf(`model_providers.fixture={name="fixture",base_url="%s/v1",env_key="FIXTURE_TOKEN",wire_api="responses",supports_websockets=%t%s}`, gateway, scenario.legacy, retry)
	cmd := exec.CommandContext(ctx, "codex", "app-server", "-c", provider, "-c", `model_provider="fixture"`, "-c", `model="ws-billing"`, "-c", "analytics.enabled=false", "-c", "check_for_update_on_startup=false")
	cmd.Dir = home
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "CODEX_HOME=" + home, "FIXTURE_TOKEN=sk-" + token, "NO_PROXY=127.0.0.1,localhost", "HTTPS_PROXY=http://127.0.0.1:1", "HTTP_PROXY=http://127.0.0.1:1"}
	in, err := cmd.StdinPipe()
	require.NoError(t, err)
	out, err := cmd.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	defer func() {
		_ = in.Close()
		_ = cmd.Wait()
	}()
	reader := bufio.NewReader(out)
	var thread, lastTurn string
	calls, answers := 0, 0
	tools := scenario.tools
	call := func(id int, method string, params map[string]any) {
		var turn string
		retryNotices := 0
		frame, err := common.Marshal(map[string]any{"id": id, "method": method, "params": params})
		require.NoError(t, err)
		_, err = in.Write(append(frame, '\n'))
		require.NoError(t, err)
		for {
			line, err := reader.ReadBytes('\n')
			require.NoError(t, err, method)
			var r struct {
				ID     int    `json:"id"`
				Method string `json:"method"`
				Error  any    `json:"error"`
				Result struct {
					Thread struct {
						ID string `json:"id"`
					} `json:"thread"`
				} `json:"result"`
				Params struct {
					WillRetry bool   `json:"willRetry"`
					ThreadID  string `json:"threadId"`
					TurnID    string `json:"turnId"`
					CallID    string `json:"callId"`
					Item      struct {
						Type  string `json:"type"`
						Text  string `json:"text"`
						Phase string `json:"phase"`
					} `json:"item"`
					Tool string `json:"tool"`
					Turn struct {
						ID     string `json:"id"`
						Status string `json:"status"`
					} `json:"turn"`
				} `json:"params"`
			}
			require.NoError(t, common.Unmarshal(line, &r))
			require.True(t, r.Error == nil, "Codex failed %s", method)
			if r.Method == "error" && r.Params.WillRetry {
				retryNotices++
			}
			if r.Method == "turn/started" {
				require.Equal(t, thread, r.Params.ThreadID)
				require.Empty(t, turn)
				turn = r.Params.Turn.ID
				require.NotEmpty(t, turn)
				require.NotEqual(t, lastTurn, turn)
				lastTurn = turn
			}
			if r.Method == "item/completed" && r.Params.Item.Type == "agentMessage" && r.Params.Item.Phase != "commentary" {
				require.Equal(t, thread, r.Params.ThreadID)
				require.Equal(t, turn, r.Params.TurnID)
				require.Equal(t, fmt.Sprintf("synthetic-reply-%d", int(scenario.answerIndex())+id-3), r.Params.Item.Text)
				answers++
			}
			if r.Method == "item/tool/call" {
				require.True(t, tools)
				require.Equal(t, thread, r.Params.ThreadID)
				require.Equal(t, turn, r.Params.TurnID)
				require.Equal(t, "fixture_lookup", r.Params.Tool)
				calls++
				require.Equal(t, fmt.Sprintf("call_%d", calls), r.Params.CallID)
				require.LessOrEqual(t, calls, 2)
				_, err = fmt.Fprintf(in, `{"id":%d,"result":{"contentItems":[{"type":"inputText","text":"synthetic-tool-result"}],"success":true}}`+"\n", r.ID)
				require.NoError(t, err)
				continue
			}
			if r.Method == "turn/completed" {
				t.Logf("turn=%d retry_notices=%d", id-2, retryNotices)
				require.NotEmpty(t, turn)
				require.Equal(t, thread, r.Params.ThreadID)
				require.Equal(t, turn, r.Params.Turn.ID)
				if scenario.pending == "tools" {
					require.Equal(t, "failed", r.Params.Turn.Status)
					return
				}
				require.Equal(t, "completed", r.Params.Turn.Status)

				if !scenario.drop && scenario.earlyFailure == "" {
					assert.Zero(t, retryNotices)
				}
				return
			}
			if r.ID == id && method != "turn/start" {
				thread = r.Result.Thread.ID
				return
			}
		}
	}

	host := "Codex Desktop"
	call(1, "initialize", map[string]any{"clientInfo": map[string]string{"name": host, "version": "1.0"}, "capabilities": map[string]bool{"experimentalApi": true}})
	_, err = fmt.Fprintln(in, `{"method":"initialized"}`)
	require.NoError(t, err)
	start := map[string]any{"cwd": home, "modelProvider": "fixture", "model": "ws-billing", "ephemeral": true, "approvalPolicy": "never", "sandbox": "read-only"}
	if tools {
		start["dynamicTools"] = []any{map[string]any{"name": "fixture_lookup", "description": "fixture", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{}}}}
	}
	call(2, "thread/start", start)
	require.NotEmpty(t, thread)
	for i := 1; i <= 2; i++ {
		call(2+i, "turn/start", map[string]any{"threadId": thread, "input": []any{map[string]string{"type": "text", "text": fmt.Sprintf("synthetic-user-%d", i)}}})
		if scenario.pending == "tools" {
			require.Zero(t, calls)
			require.Zero(t, answers)
			return
		}
		require.Equal(t, i, answers, "client must see each answer exactly once")

		if tools {
			require.Equal(t, 2, calls)
		}
	}
}

func activateCodexMembership(t *testing.T, userID int) {
	t.Helper()
	require.NoError(t, model.DB.AutoMigrate(model.MembershipModels()...))
	catalog, err := model.PublishMembershipCatalog(model.MembershipCatalog{
		SalesEnabled: true,
		Tiers:        []model.MembershipTier{{ID: "gold", Name: "Gold", Style: "gold", Rank: 1, Currency: "USD", PriceMinor: 100, Quota: 500000, Enabled: true, Discounts: map[string]float64{"default": 0.5}}},
		Groups:       []model.MembershipGroup{{Key: "default", Published: true, Enabled: true}},
	}, 0, userID)
	require.NoError(t, err)
	order, err := model.CreateMembershipOrder(model.MembershipOrderInput{UserID: userID, TierID: "gold", ReleaseID: catalog.ReleaseID, Provider: model.PaymentProviderEpay, PaymentMethod: "alipay", TradeNo: "codex-reconnect", ExpiresAt: time.Now().Add(time.Hour).Unix()})
	require.NoError(t, err)
	_, err = model.CompleteMembershipPayment(model.MembershipPaymentInput{TradeNo: order.TradeNo, Provider: order.Provider, ReceiptID: "codex-paid", AmountMinor: order.AmountMinor, Currency: order.Currency, OneTime: true, Paid: true})
	require.NoError(t, err)
}
