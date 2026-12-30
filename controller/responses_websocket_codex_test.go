package controller

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/wsmanager"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Optional wire compatibility check. This uses a real local CLI, an empty
// home and only a loopback provider with synthetic model and tool output.
func TestCodexResponsesDrainReconnect(t *testing.T) {
	t.Setenv("KKAI_RESPONSES_REASONING_RECEIPTS", "true")
	if os.Getenv("KKAI_TEST_CODEX_WS") != "1" {
		t.Skip("set KKAI_TEST_CODEX_WS=1 to run the local Codex protocol check")
	}
	t.Setenv("TEST_RESPONSES_SQL_DSN", "")
	t.Setenv("TEST_RESPONSES_LOG_SQL_DSN", "")
	for _, scenario := range []codexScenario{
		{name: "commentary-partial-http", drain: true, drop: true, forceHTTP: true},
		{name: "commentary-partial-ws", drain: true, drop: true},
		{name: "commentary-two-progress", drain: true, drop: true, forceHTTP: true},
		{name: "commentary-mixed-reasoning", reasoning: true, drain: true, drop: true, forceHTTP: true},
		{name: "commentary-body-lost", drain: true, drop: true, forceHTTP: true},
		{name: "commentary-ws", drain: true, drop: true},
		{name: "commentary-drift", drain: true, drop: true, forceHTTP: true, drift: true},
		{name: "commentary-before-final", drain: true, drop: true, forceHTTP: true},
		{name: "lost-terminal-false", drain: true},
		{name: "lost-terminal-true", drain: true, drop: true},
		{name: "lost-terminal-upgrade-426", drain: true, drop: true, forceHTTP: true},
		{name: "http-only-lost-terminal", httpOnly: true, drop: true},
		{name: "reasoning-before-answer", reasoning: true, drain: true, drop: true, forceHTTP: true},
		{name: "reasoning-with-status", reasoning: true, reasoningStatus: "completed", drain: true, drop: true, forceHTTP: true},
		{name: "reasoning-in-progress", reasoning: true, reasoningStatus: "in_progress", drain: true, drop: true, forceHTTP: true},
		{name: "reasoning-mismatch", reasoning: true, drift: true, drain: true, drop: true, forceHTTP: true},
		{name: "tools-before-fallback", tools: true, drain: true, drop: true, forceHTTP: true},
		{name: "lost-output-and-terminal", drain: true, drop: true, hideOutput: true},
		{name: "lost-all-output", drain: true, drop: true, hideOutput: true},
		{name: "lost-output-http", drain: true, drop: true, hideOutput: true, forceHTTP: true},
		{name: "upstream-disconnect-after-send", unknown: true},
		{name: "disconnect-after-created", unknown: true},
		{name: "unsigned-1013-after-send", unknown: true, busy: true},
		{name: "same-turn-repeated-tool-output", tools: true},
	} {
		t.Run(scenario.name, scenario.run)
	}
}

type codexScenario struct {
	name, reasoningStatus                              string
	drain, drop, forceHTTP, hideOutput, unknown, tools bool
	httpOnly, reasoning, drift, busy                   bool
}

func (scenario codexScenario) answerIndex() int32 {
	if scenario.tools {
		return 3
	}
	return 1
}

type codexTrace struct {
	turns, sockets, httpDispatches, httpAttempts atomic.Int32
	wsConflicts, upgrades, receipts              atomic.Int32
	dropped, recovered                           atomic.Bool
}

func (scenario codexScenario) run(t *testing.T) {
	t.Chdir(t.TempDir())
	l, err := wsmanager.Deployment.ServeDrain("drain.sock")
	require.NoError(t, err)
	defer l.Close()
	control, err := net.Dial("unix", "drain.sock")
	require.NoError(t, err)
	defer control.Close()
	require.NoError(t, control.SetDeadline(time.Now().Add(20*time.Second)))
	var trace codexTrace
	f := scenario.provider(t, control, &trace)
	require.NoError(t, model.DB.Model(f.token).Update("remain_quota", 100000).Error)
	if model.MembershipEnabled() {
		activateCodexMembership(t, f.user.Id)
	}
	expectConflict := scenario.drift || scenario.reasoningStatus == "in_progress"
	f.httpUpstream = func(w http.ResponseWriter, r *http.Request) {
		trace.httpDispatches.Add(1)
		body, err := io.ReadAll(r.Body)
		if !assert.NoError(t, err) {
			return
		}
		n := trace.turns.Load() + 1
		if scenario.unknown {
			n--
		}
		input := string(body)
		if ((scenario.httpOnly || scenario.unknown) && n == 1 && strings.Contains(input, "synthetic-user-1")) || (n == 2 && strings.Contains(input, "synthetic-user-2")) {
			if n == 2 {
				trace.recovered.Store(strings.Count(input, "synthetic-reply-1") == 1 && strings.Contains(input, "synthetic-user-1"))
			}
			trace.turns.Add(1)
			writeCodexHTTPAnswer(t, w, n)
			return
		}
		http.Error(w, "unexpected second dispatch", http.StatusBadGateway)
	}
	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		c.Next()
		if c.Request.Method == http.MethodPost {
			want := http.StatusOK
			if expectConflict {
				want = http.StatusConflict
			}
			assert.Equal(t, want, c.Writer.Status())
			trace.httpAttempts.Add(1)
		}
	}, middleware.RequestId(), middleware.BodyStorageCleanup(), middleware.TokenAuth(), middleware.KKAIPolicyKeyCooldown())
	engine.GET("/v1/responses", ResponsesWebSocket)
	engine.POST("/v1/responses", middleware.ModelRequestRateLimit(), middleware.PinTaskPluginEndpoint(), middleware.PrepareTaskPluginEndpoint(), middleware.Distribute(), func(c *gin.Context) {
		RelayTaskPluginEndpoint(c, func(c *gin.Context) { Relay(c, types.RelayFormatOpenAIResponses) })
	})
	srv := httptest.NewServer(engine)
	defer srv.Close()
	reopen := sync.OnceFunc(func() {
		assert.NoError(t, f.client.SetReadDeadline(time.Now().Add(2*time.Second)))
		_, _, readErr := f.client.ReadMessage()
		assert.True(t, websocket.IsCloseError(readErr, websocket.CloseServiceRestart), "unused connection must receive 1012")
		// Reopen the test process as the receiving slot.
		assert.NoError(t, control.Close())
		assert.Eventually(t, func() bool {
			done := wsmanager.Deployment.BeginRealtime()
			if done == nil {
				return false
			}
			done()
			return true
		}, time.Second, time.Millisecond)
	})
	gateway := srv.URL
	var proxy *httptest.Server
	if scenario.drop || scenario.unknown {
		proxy = scenario.proxy(t, gateway, engine, reopen, &trace)
		defer proxy.Close()
		gateway = proxy.URL
	}
	if scenario.httpOnly || scenario.unknown {
		reopen = func() {}
	}
	scenario.exerciseCodexTurns(t, gateway, f.token.Key, expectConflict, reopen)
	// SSE flushes the terminal before accounting and middleware return.
	// Join the HTTP handlers before counting attempts and reading the ledger.
	if proxy != nil {
		proxy.Close()
	}
	require.Equal(t, scenario.drop, trace.dropped.Load())
	wantHTTP := 0
	if scenario.httpOnly || scenario.unknown {
		wantHTTP = 2
	} else if scenario.forceHTTP && !expectConflict && !scenario.tools {
		wantHTTP = 1
	}
	assert.EqualValues(t, wantHTTP, trace.httpDispatches.Load(), "no repeated generation on fallback")
	if !expectConflict && (scenario.forceHTTP || scenario.httpOnly) {
		assert.EqualValues(t, wantHTTP+1, trace.httpAttempts.Load(), "one recovery without dispatch")
	}
	if scenario.drop && !expectConflict && !scenario.forceHTTP && !scenario.httpOnly {
		assert.EqualValues(t, 1, trace.receipts.Load())
	} else {
		assert.Zero(t, trace.receipts.Load())
	}
	wantCharges := 2
	if expectConflict {
		assert.Positive(t, trace.httpAttempts.Load(), "Codex must reach the HTTP gateway")
		if scenario.forceHTTP {
			assert.Positive(t, trace.upgrades.Load())
		} else {
			assert.Positive(t, trace.wsConflicts.Load())
		}
		assert.EqualValues(t, 1, trace.turns.Load(), "only the first request may be sent")
		wantCharges = 1
	} else if scenario.unknown {
		assert.Zero(t, trace.wsConflicts.Load())
		assert.EqualValues(t, 3, trace.turns.Load(), "one lost attempt and two completed turns")
		require.True(t, trace.recovered.Load())
	} else if scenario.tools {
		wantCharges = 3
		require.EqualValues(t, wantCharges, trace.turns.Load())
	} else {
		require.EqualValues(t, wantCharges, trace.turns.Load())
		require.True(t, trace.recovered.Load(), "Codex must restore the full chain on a fresh socket")
	}
	assertCodexAccounting(t, f, wantCharges)
}

func (scenario codexScenario) provider(t *testing.T, control net.Conn, trace *codexTrace) *responsesWSBillingTest {
	t.Helper()
	return newResponsesWSBillingTest(t, `tier("input",p*2)`, func(ws *websocket.Conn, _ *http.Request) {
		var toolTurn string
		conn := trace.sockets.Add(1)
		for {
			_, body, err := ws.ReadMessage()
			if err != nil {
				return
			}
			var req struct {
				Input    common.RawMessage `json:"input"`
				Generate *bool             `json:"generate"`
				Previous string            `json:"previous_response_id"`
				StreamID string            `json:"stream_id"`
				Metadata struct {
					Turn string `json:"turn_id"`
				} `json:"client_metadata"`
			}
			if !assert.NoError(t, common.Unmarshal(body, &req)) {
				return
			}
			warm := req.Generate != nil && !*req.Generate
			n := int32(0)
			if !warm {
				n = trace.turns.Add(1)
			}
			if scenario.unknown && !warm {
				// The provider may have accepted the write without any output.
				if scenario.name == "disconnect-after-created" {
					assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.created","response":{"id":"resp_pending","status":"in_progress","output":[]}}`)))
				}
				if scenario.busy {
					_ = ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseTryAgainLater, "too many concurrent requests, please retry later"), time.Now().Add(time.Second))
				}
				return
			}
			if scenario.tools && !warm {
				if n == 1 {
					toolTurn = req.Metadata.Turn
					assert.NotEmpty(t, toolTurn)
				} else {
					assert.Equal(t, toolTurn, req.Metadata.Turn)
					assert.Contains(t, string(req.Input), fmt.Sprintf("call_%d", n-1))
					assert.Contains(t, string(req.Input), "synthetic-tool-result")
				}
			}
			if scenario.drain && n == scenario.answerIndex() {
				// Cut over during generation. The gateway must send the
				// terminal to Codex before closing the old transport.
				_, err = control.Write([]byte("drain-v1\n"))
				if !assert.NoError(t, err) {
					return
				}
				var status map[string]int
				if !assert.NoError(t, common.DecodeJson(control, &status)) {
					return
				}
				assert.Equal(t, 1, status["active"])
			}
			if scenario.drain && !scenario.tools && n == 2 {
				input := string(req.Input)
				trace.recovered.Store(conn > 1 && req.Previous == "" &&
					strings.Contains(input, "synthetic-user-1") &&
					strings.Count(input, "synthetic-reply-1") == 1 &&
					strings.Contains(input, "synthetic-user-2"))
			}
			id := fmt.Sprintf("resp_%d", n)
			text := fmt.Sprintf("synthetic-reply-%d", n)
			item := map[string]any{"id": "msg_" + id, "role": "assistant", "type": "message", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": text, "annotations": []string{}}}}
			write := func(kind string, m map[string]any) {
				m["type"] = kind
				if req.StreamID != "" {
					m["stream_id"] = req.StreamID
				}
				payload, err := common.Marshal(m)
				if assert.NoError(t, err) {
					assert.NoError(t, ws.WriteMessage(websocket.TextMessage, payload))
				}
			}
			write("response.created", map[string]any{"response": map[string]any{"id": id, "status": "in_progress"}})
			output := []any{}
			input := 0
			if !warm {
				input = 10
				if strings.HasPrefix(scenario.name, "commentary-") && n == 1 {
					messages := []string{"synthetic-progress"}
					if scenario.name == "commentary-two-progress" {
						messages = append(messages, "synthetic-next")
					}
					for i, progress := range messages {
						midID := fmt.Sprintf("msg_progress_%d", i)
						mid := gin.H{"id": midID, "type": "message", "role": "assistant", "phase": "commentary", "status": "in_progress", "content": []any{}}
						write("response.output_item.added", gin.H{"output_index": i, "item": mid})
						write("response.output_text.delta", gin.H{"output_index": i, "item_id": midID, "content_index": 0, "delta": progress})
						mid["status"] = "completed"
						mid["content"] = []any{gin.H{"type": "output_text", "text": progress, "annotations": []string{}}}
						write("response.output_item.done", gin.H{"output_index": i, "item": mid})
						if scenario.drift {
							mid["content"] = []any{gin.H{"type": "output_text", "text": "different"}}
						}
						output = append(output, mid)
					}
					item["phase"] = "final_answer"
				}
				if scenario.reasoning && n == 1 {
					reasoning := gin.H{"type": "reasoning", "id": "rs_1", "summary": []any{gin.H{"type": "summary_text", "text": "fixture-only"}}, "encrypted_content": "opaque-fixture"}
					if scenario.reasoningStatus != "" {
						reasoning["status"] = scenario.reasoningStatus
					}
					write("response.output_item.added", gin.H{"output_index": len(output), "item": reasoning})
					write("response.output_item.done", gin.H{"output_index": len(output), "item": reasoning})
					if scenario.drift {
						reasoning["encrypted_content"] = "different"
					}
					output = append(output, reasoning)
				}
				index := len(output)
				if scenario.tools && n <= 2 {
					item = map[string]any{"id": "fc_" + id, "type": "function_call", "name": "fixture_lookup", "arguments": "{}", "call_id": fmt.Sprintf("call_%d", n), "status": "completed"}
					write("response.output_item.added", map[string]any{"output_index": index, "item": item})
				} else {
					write("response.output_item.added", map[string]any{"output_index": index, "item": map[string]any{"id": item["id"], "type": "message", "status": "in_progress", "role": "assistant", "content": []any{}}})
					write("response.output_text.delta", map[string]any{"delta": text, "item_id": item["id"], "output_index": index, "content_index": 0})
				}
				output = append(output, item)
				write("response.output_item.done", map[string]any{"output_index": index, "item": item})
			}
			write("response.completed", map[string]any{"response": map[string]any{"id": id, "model": "ws-billing", "status": "completed", "output": output, "usage": map[string]int{"input_tokens": input, "output_tokens": input / 5, "total_tokens": input + input/5}}})
		}
	})
}

func writeCodexHTTPAnswer(t *testing.T, w http.ResponseWriter, n int32) {
	t.Helper()
	w.Header().Set("Content-Type", "text/event-stream")
	id := fmt.Sprintf("resp_%d", n)
	text := fmt.Sprintf("synthetic-reply-%d", n)
	item := gin.H{"id": "msg_" + id, "type": "message", "role": "assistant", "status": "completed", "content": []any{gin.H{"type": "output_text", "text": text, "annotations": []string{}}}}
	for _, event := range []gin.H{
		{"type": "response.created", "response": gin.H{"id": id, "status": "in_progress"}},
		{"type": "response.output_item.added", "output_index": 0, "item": gin.H{"id": item["id"], "type": "message", "status": "in_progress", "role": "assistant", "content": []any{}}},
		{"type": "response.output_text.delta", "delta": text, "item_id": item["id"], "output_index": 0, "content_index": 0},
		{"type": "response.output_item.done", "output_index": 0, "item": item},
		{"type": "response.completed", "response": gin.H{"id": id, "model": "ws-billing", "status": "completed", "output": []any{item}, "usage": gin.H{"input_tokens": 10, "output_tokens": 2, "total_tokens": 12}}},
	} {
		payload, err := common.Marshal(event)
		if !assert.NoError(t, err) {
			return
		}
		_, _ = fmt.Fprintf(w, "data: %s\n\n", payload)
	}
	_, _ = io.WriteString(w, "data: [DONE]\n\n")
}

// The proxy injects faults after billing. All retries still traverse the
// gateway's own authentication, routing and accounting code.
func (scenario codexScenario) proxy(t *testing.T, gateway string, handler http.Handler, reopen func(), trace *codexTrace) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !websocket.IsWebSocketUpgrade(r) {
			if scenario.httpOnly && trace.dropped.CompareAndSwap(false, true) {
				rec := httptest.NewRecorder()
				handler.ServeHTTP(rec, r)
				prefix, _, found := strings.Cut(rec.Body.String(), "event: response.completed")
				assert.True(t, found)
				assert.Contains(t, prefix, "response.output_item.done")
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, prefix)
				return
			}
			handler.ServeHTTP(w, r)
			return
		}
		if scenario.forceHTTP && trace.dropped.Load() {
			trace.upgrades.Add(1)
			http.Error(w, "use HTTP", http.StatusUpgradeRequired)
			return
		}
		down, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer down.Close()
		headers := r.Header.Clone()
		for _, key := range []string{"Connection", "Upgrade", "Sec-WebSocket-Key", "Sec-WebSocket-Version", "Sec-WebSocket-Extensions", "Sec-WebSocket-Protocol"} {
			headers.Del(key)
		}
		up, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(gateway, "http")+"/v1/responses", headers)
		if err != nil {
			return
		}
		defer up.Close()
		go func() {
			defer up.Close()
			for {
				kind, frame, err := down.ReadMessage()
				if err != nil {
					return
				}
				if up.WriteMessage(kind, frame) != nil {
					return
				}
			}
		}()
		for {
			kind, frame, err := up.ReadMessage()
			if err != nil {
				return
			}
			var event struct {
				Type     string `json:"type"`
				Status   int    `json:"status"`
				Response struct {
					ID     string              `json:"id"`
					Output []common.RawMessage `json:"output"`
				} `json:"response"`
			}
			if !assert.NoError(t, common.Unmarshal(frame, &event)) {
				return
			}
			if event.Type == "error" && event.Status == http.StatusConflict {
				trace.wsConflicts.Add(1)
			}
			if (scenario.name == "commentary-body-lost" || strings.HasPrefix(scenario.name, "commentary-partial-")) && !trace.dropped.Load() && strings.HasPrefix(event.Type, "response.output") {
				var seq struct {
					Index int `json:"output_index"`
				}
				require.NoError(t, common.Unmarshal(frame, &seq))
				if seq.Index == 1 {
					if scenario.name == "commentary-body-lost" || event.Type == "response.output_item.done" {
						continue
					}
					if event.Type == "response.output_text.delta" {
						var data map[string]any
						require.NoError(t, common.Unmarshal(frame, &data))
						data["delta"] = "synthetic-"
						frame, err = common.Marshal(data)
						require.NoError(t, err)
					}
				}
			}
			if scenario.hideOutput && !trace.dropped.Load() && (event.Type == "response.output_item.done" ||
				(scenario.name == "lost-all-output" && strings.HasPrefix(event.Type, "response.output"))) {
				continue
			}
			if scenario.drop && event.Type == "response.completed" && event.Response.ID == fmt.Sprintf("resp_%d", scenario.answerIndex()) && trace.dropped.CompareAndSwap(false, true) {
				_ = up.SetReadDeadline(time.Now().Add(3 * time.Second))
				_, _, err = up.ReadMessage()
				assert.True(t, websocket.IsCloseError(err, 1012), "server must issue ordered close")
				reopen()
				return
			}
			if trace.dropped.Load() && event.Type == "response.completed" && event.Response.ID == fmt.Sprintf("resp_%d", scenario.answerIndex()) {
				assert.NotNil(t, event.Response.Output)
				assert.Empty(t, event.Response.Output, "restoring the terminal must not replay text")
				trace.receipts.Add(1)
			}
			if down.WriteMessage(kind, frame) != nil {
				return
			}
		}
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

func (scenario codexScenario) exerciseCodexTurns(t *testing.T, gateway, token string, expectConflict bool, afterFirst func()) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	home := t.TempDir()
	provider := fmt.Sprintf(`model_providers.fixture={name="fixture",base_url="%s/v1",env_key="FIXTURE_TOKEN",wire_api="responses",supports_websockets=%t,stream_max_retries=2}`, gateway, !scenario.httpOnly)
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
	var thread string
	calls, answers := 0, 0
	tools := scenario.tools
	call := func(id int, method string, params map[string]any) {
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
					Tool string `json:"tool"`
					Turn struct {
						Status string `json:"status"`
					} `json:"turn"`
				} `json:"params"`
			}
			require.NoError(t, common.Unmarshal(line, &r))
			require.True(t, r.Error == nil, "Codex failed %s", method)
			if r.Method == "item/completed" && strings.Contains(string(line), fmt.Sprintf("synthetic-reply-%d", scenario.answerIndex())) {
				answers++
			}
			if r.Method == "item/tool/call" {
				require.True(t, tools)
				require.Equal(t, "fixture_lookup", r.Params.Tool)
				calls++
				require.LessOrEqual(t, calls, 2)
				_, err = fmt.Fprintf(in, `{"id":%d,"result":{"contentItems":[{"type":"inputText","text":"synthetic-tool-result"}],"success":true}}`+"\n", r.ID)
				require.NoError(t, err)
				continue
			}
			if r.Method == "turn/completed" {
				status := "completed"
				if expectConflict {
					status = "failed"
				}
				require.Equal(t, status, r.Params.Turn.Status)
				return
			}
			if r.ID == id && method != "turn/start" {
				thread = r.Result.Thread.ID
				return
			}
		}
	}
	call(1, "initialize", map[string]any{"clientInfo": map[string]string{"name": "fixture", "version": "1.0"}, "capabilities": map[string]bool{"experimentalApi": true}})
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
		if !expectConflict {
			require.Equal(t, 1, answers, "client must see the first answer exactly once")
		}
		if tools {
			require.Equal(t, 2, calls)
			return
		}
		if expectConflict {
			return
		}
		if i == 1 {
			afterFirst()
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

// Sub2API rejects an incomplete reconnect before generation, unlike an
// interrupted stream whose provider may already have processed the input.
func TestResponsesSub2FullInputRequiredThenHTTP(t *testing.T) {
	t.Setenv("TEST_RESPONSES_SQL_DSN", "")
	t.Setenv("TEST_RESPONSES_LOG_SQL_DSN", "")
	f := newResponsesWSBillingTest(t, `tier("input",p*2)`, func(ws *websocket.Conn, _ *http.Request) {
		if _, _, err := ws.ReadMessage(); !assert.NoError(t, err) {
			return
		}
		const rejection = `{"type":"error","status":400,"error":{"type":"invalid_request_error","code":"full_input_required","message":"Reconnect with complete, self-contained input and no previous response ID."}}`
		assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(rejection)))
		_ = ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.ClosePolicyViolation, "full_input_required"), time.Now().Add(time.Second))
	})
	require.NoError(t, model.DB.Model(f.token).Update("remain_quota", 100000).Error)
	if model.MembershipEnabled() {
		activateCodexMembership(t, f.user.Id)
	}
	const fields = `"model":"ws-billing","stream":true,"client_metadata":{"session_id":"s","thread_id":"s","turn_id":"t"}`
	const result = `{"type":"function_call_output","call_id":"call_1","output":"synthetic-tool-result"}`
	require.NoError(t, f.client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create",`+fields+`,"input":[`+result+`]}`)))
	rejected := readResponsesWSTestEvent(t, f.client)
	require.Equal(t, float64(http.StatusBadRequest), rejected["status"])
	require.Contains(t, fmt.Sprint(rejected["error"]), "full_input_required")
	f.closeAndWait(t)
	assertCodexAccounting(t, f, 0)

	var generations atomic.Int32
	f.httpUpstream = func(w http.ResponseWriter, r *http.Request) {
		generations.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintln(w, `data: {"type":"response.completed","response":{"id":"resp_once","status":"completed","usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12}}}`+"\n\ndata: [DONE]")
	}
	const complete = `{` + fields + `,"input":[{"role":"user","content":"synthetic-user"},{"type":"function_call","call_id":"call_1","name":"fixture_lookup","arguments":"{}"},` + result + `]}`
	for _, status := range []int{http.StatusOK, http.StatusConflict} {
		request, err := http.NewRequest(http.MethodPost, f.gatewayURL+"/v1/responses", strings.NewReader(complete))
		require.NoError(t, err)
		request.Header.Set("Authorization", "Bearer sk-"+f.token.Key)
		request.Header.Set("Content-Type", "application/json")
		response, err := (&http.Client{Timeout: 3 * time.Second}).Do(request)
		require.NoError(t, err)
		body, err := io.ReadAll(response.Body)
		require.NoError(t, response.Body.Close())
		require.NoError(t, err)
		require.Equal(t, status, response.StatusCode, "%s", body)
		if status == http.StatusConflict {
			assert.Contains(t, string(body), "原对话")
			assert.Contains(t, string(body), "手动重试")
			assert.Contains(t, string(body), "可能产生费用")
			assert.NotContains(t, string(body), "duplicate response.create")
		}
		select {
		case <-f.httpDone:
		case <-time.After(3 * time.Second):
			t.Fatal("HTTP handler did not finish")
		}
	}
	assert.EqualValues(t, 1, generations.Load())
	assertCodexAccounting(t, f, 1)
}

// A repeated event on a new transport has no proof that output was delivered.
// It must not reach either pre-consumption or a second upstream dispatch.
func TestResponsesWebSocketAmbiguousReplay(t *testing.T) {
	f := newResponsesWSBillingTest(t, `tier("request",fixed(0.002))`, func(ws *websocket.Conn, _ *http.Request) {
		if _, _, err := ws.ReadMessage(); err != nil {
			return
		}
		assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.completed","response":{"id":"resp_once","status":"completed","usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12}}}`)))
		_, _, _ = ws.ReadMessage()
	})
	const create = `{"type":"response.create","event_id":"repeat","model":"ws-billing","input":"synthetic"}`
	require.NoError(t, f.client.WriteMessage(websocket.TextMessage, []byte(create)))
	require.Equal(t, "response.completed", readResponsesWSTestEvent(t, f.client)["type"])
	f.closeAndWait(t)
	engine := gin.New()
	done := make(chan struct{})
	engine.GET("/v1/responses", middleware.RequestId(), middleware.TokenAuth(), func(c *gin.Context) { defer close(done); ResponsesWebSocket(c) })
	server := httptest.NewServer(engine)
	defer server.Close()
	ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/v1/responses", http.Header{"Authorization": []string{"Bearer sk-" + f.token.Key}})
	require.NoError(t, err)
	defer ws.Close()
	require.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(create)))
	response := readResponsesWSTestEvent(t, ws)
	assert.Equal(t, "error", response["type"])
	assert.Equal(t, float64(http.StatusConflict), response["status"])
	assert.Equal(t, "repeat", response["event_id"])
	assert.Contains(t, fmt.Sprint(response["error"]), "手动重试")
	_ = ws.Close()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("retry did not finish")
	}
	assert.EqualValues(t, 1, f.connections.Load())
	assertResponsesWSAccounting(t, f, []int{1000})
}
