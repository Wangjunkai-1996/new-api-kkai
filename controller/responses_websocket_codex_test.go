package controller

import (
	"bufio"
	"context"
	"crypto/hmac"
	"crypto/sha256"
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
	"github.com/QuantumNous/new-api/pkg/kkaiattribution"
	"github.com/QuantumNous/new-api/pkg/wsmanager"
	relaychannel "github.com/QuantumNous/new-api/relay/channel"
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
	t.Setenv("KKAI_RESPONSES_FAST_FALLBACK", "true")
	t.Setenv("KKAI_RESPONSES_FIRST_503", "observe")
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
		{name: "lost-terminal-indexed-output", drain: true, drop: true},
		{name: "lost-terminal-upgrade-426", drain: true, drop: true, forceHTTP: true},
		{name: "http-only-lost-terminal", httpOnly: true, drop: true},
		{name: "short-sse-lost-terminal", httpOnly: true, shortRetry: true, drop: true},
		{name: "short-sse-failed-after-created", httpOnly: true, shortRetry: true, earlyFailure: "response.failed"},
		{name: "http-pending-text", httpOnly: true, drop: true, pending: "text"},
		{name: "http-pending-unsupported-tools", httpOnly: true, drop: true, pending: "tools"},
		{name: "http-only-late-terminal", httpOnly: true, drop: true, late: true},
		{name: "http-only-late-missing-answer", httpOnly: true, drop: true, late: true, hideOutput: true},
		{name: "http-only-done-terminal", httpOnly: true, drop: true, late: true, done: true},
		{name: "http-only-done-missing-answer", httpOnly: true, drop: true, late: true, done: true, hideOutput: true},
		{name: "http-failed-after-created", httpOnly: true, earlyFailure: "response.failed"},
		{name: "http-error-after-created", httpOnly: true, earlyFailure: "error"},
		{name: "http-failed-after-progress", httpOnly: true, earlyFailure: "response.failed", progress: true},
		{name: "http-error-after-progress", httpOnly: true, earlyFailure: "error", progress: true},
		{name: "reasoning-before-answer", reasoning: true, drain: true, drop: true, forceHTTP: true},
		{name: "reasoning-with-status", reasoning: true, reasoningStatus: "completed", drain: true, drop: true, forceHTTP: true},
		{name: "reasoning-in-progress", reasoning: true, reasoningStatus: "in_progress", drain: true, drop: true, forceHTTP: true},
		{name: "reasoning-mismatch", reasoning: true, drift: true, drain: true, drop: true, forceHTTP: true},
		{name: "tools-before-fallback", tools: true, drain: true, drop: true, forceHTTP: true},
		{name: "lost-output-and-terminal", drain: true, drop: true, hideOutput: true},
		{name: "lost-all-output", drain: true, drop: true, hideOutput: true},
		{name: "lost-output-http", drain: true, drop: true, hideOutput: true, forceHTTP: true},
		{name: "upstream-disconnect-after-send", unknown: true},
		{name: "disconnect-after-created", unknown: true, created: true, disableHint: true},
		{name: "disconnect-after-created-tools", unknown: true, created: true, disableHint: true, tools: true},
		{name: "disconnect-after-created-continuation", unknown: true, created: true, disableHint: true, later: true},
		{name: "unsigned-1013-after-send", unknown: true, busy: true},
		{name: "unsigned-1013-disabled", unknown: true, busy: true, disableHint: true},
		{name: "slow-post-after-1013", unknown: true, busy: true, disableHint: true, late: true},
		{name: "slow-post-after-426", unknown: true, busy: true, late: true},
		{name: "disconnect-during-continuation", unknown: true, later: true},
		{name: "first503-later", later: true, signed: true, first503: "signed"},
		{name: "first503-tool-unknown", tools: true, lostTool: true, first503: "regeneration"},
		{name: "first503-tool-warm", tools: true, lostTool: true, signed: true, first503: "tools"},
		{name: "first503-tool-cold", tools: true, lostTool: true, signed: true, cold: true, first503: "tools"},
		{name: "first503-http-busy", later: true, signed: true, first503: "signed", firstPostUnavailable: true},
		{name: "first503-observe-later", later: true, signed: true, first503: "observe"},
		{name: "first503-observe-unknown", tools: true, lostTool: true, first503: "observe"},
		{name: "first503-observe", tools: true, lostTool: true, signed: true, first503: "observe"},
		{name: "tool-result-unknown", tools: true, lostTool: true},
		{name: "tool-result-cold-rejection", tools: true, lostTool: true, cold: true, signed: true},
		{name: "tool-result-warm-rejection", tools: true, lostTool: true, signed: true},
		{name: "tool-result-short-retry", tools: true, lostTool: true, signed: true, shortRetry: true},
		{name: "tool-result-short-unknown", tools: true, lostTool: true, shortRetry: true},
		{name: "tools-after-fallback", unknown: true, tools: true},
		{name: "same-turn-repeated-tool-output", tools: true},
	} {
		t.Run(scenario.name, scenario.run)
	}
}

type codexScenario struct {
	first503                                           string
	firstPostUnavailable                               bool
	lostTool, cold, signed, shortRetry                 bool
	later, disableHint, late                           bool
	done, progress, created                            bool
	name, reasoningStatus, earlyFailure, pending       string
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
	turns, sockets, httpDispatches, httpAttempts  atomic.Int32
	wsConflicts, waits, hints, upgrades, receipts atomic.Int32
	dropped, recovered, busyPost                  atomic.Bool
	allowCompletion                               chan struct{}
	pendingPing, sawDisconnect                    atomic.Bool
}

func (scenario codexScenario) run(t *testing.T) {
	t.Chdir(t.TempDir())
	if scenario.first503 != "" {
		t.Setenv("KKAI_RESPONSES_FIRST_503", scenario.first503)
	}
	// Exercise both fallback mechanisms together, and the cold case with v3 alone.
	if scenario.disableHint || scenario.httpOnly || scenario.name == "first503-tool-cold" {
		t.Setenv("KKAI_RESPONSES_FAST_FALLBACK", "false")
	}
	l, err := wsmanager.Deployment.ServeDrain("drain.sock")
	require.NoError(t, err)
	defer l.Close()
	control, err := net.Dial("unix", "drain.sock")
	require.NoError(t, err)
	defer control.Close()
	require.NoError(t, control.SetDeadline(time.Now().Add(20*time.Second)))
	var trace codexTrace
	if scenario.pending != "" {
		trace.allowCompletion = make(chan struct{})
	}
	f := scenario.provider(t, control, &trace)
	if scenario.name == "first503-later" {
		setFirst503RuntimeOption(t, scenario.first503)
	}
	require.NoError(t, model.DB.Model(f.token).Update("remain_quota", 100000).Error)
	if model.MembershipEnabled() {
		activateCodexMembership(t, f.user.Id)
	}
	if scenario.signed {
		t.Cleanup(func() { require.NoError(t, relaychannel.InitInternalAttribution()) })
		t.Setenv("KKAI_ATTRIBUTION_ORIGINS", f.channel.GetBaseURL())
		t.Setenv("KKAI_ATTRIBUTION_SECRET", codexRejectSecret)
		t.Setenv("KKAI_ATTRIBUTION_CONFIG_FILE", "")
		require.NoError(t, relaychannel.InitInternalAttribution())
	}
	regenerate := scenario.drift || scenario.reasoningStatus == "in_progress"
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
		if scenario.name == "lost-terminal-indexed-output" {
			// Keep HTTP usable in the regression fixture, but count every
			// request and dispatch below. A lost terminal needs neither.
			writeCodexHTTPAnswer(t, w, attempt, false, "response.completed")
			return
		}
		if scenario.signed && scenario.later {
			input := string(body)
			for j := int32(1); j <= attempt+1; j++ {
				assert.Equal(t, 1, strings.Count(input, fmt.Sprintf("synthetic-user-%d", j)))
				if j <= attempt {
					assert.Equal(t, 1, strings.Count(input, fmt.Sprintf("synthetic-reply-%d", j)))
				}
			}
			assert.LessOrEqual(t, attempt, int32(2))
			writeCodexHTTPAnswer(t, w, attempt+1, false, "response.completed")
			return
		}
		if scenario.lostTool || regenerate {
			input := string(body)
			assert.Contains(t, input, "synthetic-user-1")
			if scenario.lostTool {
				assert.Equal(t, 2, strings.Count(input, "synthetic-tool-result"))
				assert.Contains(t, input, "call_2")
			}
			if attempt == 2 {
				assert.Contains(t, input, "synthetic-user-2")
				assert.Contains(t, input, fmt.Sprintf("synthetic-reply-%d", scenario.answerIndex()))
			}
			assert.LessOrEqual(t, attempt, int32(2))
			writeCodexHTTPAnswer(t, w, scenario.answerIndex()+attempt-1, false, "response.completed")
			return
		}
		if scenario.created && attempt == 1 {
			var payload struct {
				Tools []struct{ Type string } `json:"tools"`
			}
			if !assert.NoError(t, common.Unmarshal(body, &payload)) {
				return
			}
			for _, tool := range payload.Tools {
				assert.NotContains(t, tool.Type, "web_search", "the interrupted provider may already have searched")
			}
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
		if scenario.unknown {
			n--
		}
		input := string(body)
		if scenario.tools && scenario.unknown && n <= 2 {
			if n == 2 {
				assert.Contains(t, input, "call_1")
				assert.Equal(t, 1, strings.Count(input, "synthetic-tool-result"))
			}
			trace.turns.Add(1)
			writeCodexHTTPAnswer(t, w, n, true, "response.completed")
			return
		}
		first := scenario.answerIndex()
		if ((scenario.httpOnly || scenario.unknown) && n == first && strings.Contains(input, "synthetic-user-1")) || (n == first+1 && strings.Contains(input, "synthetic-user-2")) {
			if scenario.tools {
				assert.Contains(t, input, "call_2")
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
			if scenario.firstPostUnavailable && c.Writer.Status() == http.StatusServiceUnavailable {
				return
			}
			assert.Equal(t, http.StatusOK, c.Writer.Status())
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
			if c.Request.Method != http.MethodPost {
				return
			}
			n := trace.httpAttempts.Load()
			switch {
			case scenario.httpOnly && n == 1:
				// HTTP retry after losing the terminal or the full answer.
				f.redisServer.FastForward(145 * time.Second)
			case scenario.unknown && n == 0:
				// The fallback arrived at +80s and reached the guard at +145s.
				common.ResponsesTimingFor(c).Arrival = time.Now().Add(-65 * time.Second)
				f.redisServer.FastForward(145 * time.Second)
			}
		})
	}
	engine.Use(middleware.BodyStorageCleanup(), middleware.TokenAuth(), middleware.KKAIPolicyKeyCooldown())
	engine.GET("/v1/responses", ResponsesWebSocket)
	if scenario.firstPostUnavailable {
		engine.Use(func(c *gin.Context) {
			if c.Request.Method == http.MethodPost && trace.busyPost.CompareAndSwap(false, true) {
				c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"type": "server_error", "message": "temporary capacity"}})
			}
		})
	}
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
	if scenario.drop || scenario.unknown || scenario.lostTool || scenario.first503 != "" {
		proxy = scenario.proxy(t, gateway, engine, reopen, &trace)
		defer proxy.Close()
		gateway = proxy.URL
	}
	if scenario.httpOnly || scenario.unknown || scenario.lostTool || regenerate || scenario.first503 != "" {
		reopen = func() {}
	}
	scenario.exerciseCodexTurns(t, gateway, f.token.Key, reopen)
	// SSE flushes the terminal before accounting and middleware return.
	// Join the HTTP handlers before counting attempts and reading the ledger.
	if proxy != nil {
		proxy.Close()
	}
	// Direct HTTP recovery bypasses the fault proxy. Its final response can
	// reach the CLI before the gateway has counted the attempt and settled it.
	srv.Close()
	require.Equal(t, scenario.drop, trace.dropped.Load())
	require.Zero(t, trace.wsConflicts.Load(), "a retry must never surface a 409")
	if scenario.first503 != "" {
		assert.EqualValues(t, 2, trace.httpAttempts.Load())
		assert.EqualValues(t, 2, trace.httpDispatches.Load())
		assert.Equal(t, scenario.firstPostUnavailable, trace.busyPost.Load())
		if scenario.first503 == "observe" {
			if scenario.signed {
				assert.EqualValues(t, 6, trace.waits.Load())
			} else {
				assert.EqualValues(t, 5, trace.waits.Load())
			}
			assert.Zero(t, trace.hints.Load())
		} else {
			assert.EqualValues(t, 1, trace.waits.Load())
			assert.EqualValues(t, 1, trace.hints.Load())
		}
		assert.Zero(t, trace.upgrades.Load(), "only the gateway may issue the 426")
		if scenario.later {
			assertCodexAccounting(t, f, 3)
		} else {
			assertCodexAccounting(t, f, 4)
		}
		return
	}
	if scenario.lostTool || regenerate {
		assert.EqualValues(t, 2, trace.httpAttempts.Load())
		assert.EqualValues(t, 2, trace.httpDispatches.Load())
		if scenario.lostTool {
			if scenario.shortRetry {
				// Signed requests see the initial refusal and one retry.
				// An ambiguous close only produces a wait on the reconnect.
				want := 1
				if scenario.signed {
					want++
				}
				assert.EqualValues(t, want, trace.waits.Load())
				assert.Zero(t, trace.hints.Load())
			} else if scenario.signed && !scenario.cold {
				assert.EqualValues(t, 6, trace.waits.Load(), "baseline with five stream retries")
				assert.Zero(t, trace.hints.Load())
			}
			assertCodexAccounting(t, f, 4)
		} else {
			assertCodexAccounting(t, f, 3)
		}
		return
	}
	wantHTTP := 0
	if scenario.httpOnly || scenario.unknown {
		wantHTTP = int(scenario.answerIndex()) + 1
		if scenario.later {
			wantHTTP--
		}
	} else if scenario.forceHTTP && !scenario.tools {
		wantHTTP = 1
	}
	dispatches := wantHTTP
	if scenario.earlyFailure != "" || scenario.pending == "tools" {
		dispatches++ // Failed or completed without a restorable tool receipt.
	}
	assert.EqualValues(t, dispatches, trace.httpDispatches.Load(), "no repeated generation on fallback")
	if scenario.forceHTTP || scenario.httpOnly {
		assert.EqualValues(t, wantHTTP+1, trace.httpAttempts.Load(), "exactly one recovery attempt")
	}
	if scenario.drop && !scenario.forceHTTP && !scenario.httpOnly {
		assert.EqualValues(t, 1, trace.receipts.Load())
	} else {
		assert.Zero(t, trace.receipts.Load())
	}
	if scenario.name == "lost-terminal-indexed-output" {
		assert.Zero(t, trace.waits.Load(), "a settled answer needs no 503 loop")
		assert.Zero(t, trace.httpAttempts.Load(), "the first WS reconnect should recover the terminal")
	}
	if !scenario.unknown {
		assert.Zero(t, trace.hints.Load())
	}
	if scenario.pending != "" {
		assert.True(t, trace.sawDisconnect.Load())
		assert.True(t, trace.pendingPing.Load())
	}
	wantCharges := 2
	if scenario.unknown {
		if scenario.disableHint {
			assert.EqualValues(t, 5, trace.waits.Load())
			assert.Zero(t, trace.hints.Load())
		} else {
			assert.EqualValues(t, 1, trace.waits.Load(), "one verified full create before transport change")
			assert.EqualValues(t, 1, trace.hints.Load())
		}
		wantCharges = int(scenario.answerIndex()) + 1
		assert.EqualValues(t, wantHTTP, trace.httpAttempts.Load())
		assert.EqualValues(t, wantCharges+1, trace.turns.Load(), "only one lost attempt")
		require.True(t, trace.recovered.Load())
	} else if scenario.tools {
		wantCharges = 3
		require.EqualValues(t, wantCharges, trace.turns.Load())
	} else {
		require.EqualValues(t, wantCharges, trace.turns.Load())
		require.True(t, trace.recovered.Load(), "Codex must restore the full chain on a fresh socket")
	}
	if scenario.pending == "tools" {
		wantCharges++ // Both the completed original and the replacement settled.
	}
	assertCodexAccounting(t, f, wantCharges)
}

const codexRejectSecret = "0123456789abcdef0123456789abcdef"

func (scenario codexScenario) provider(t *testing.T, control net.Conn, trace *codexTrace) *responsesWSBillingTest {
	t.Helper()
	return newResponsesWSBillingTest(t, `tier("input",p*2)`, func(ws *websocket.Conn, r *http.Request) {
		ordinal := 0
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
			ordinal++
			warm := req.Generate != nil && !*req.Generate
			n := int32(0)
			if !warm {
				n = trace.turns.Add(1)
			}
			if (scenario.lostTool && n >= 3) || (scenario.signed && scenario.later && n >= 2) {
				if scenario.later {
					assert.Contains(t, string(req.Input), "synthetic-user-2")
				} else {
					assert.Contains(t, string(req.Input), "call_2")
				}
				if scenario.cold {
					assert.Empty(t, req.Previous)
					assert.Equal(t, 1, ordinal)
				}
				reason := "session routing unavailable; please retry later"
				if scenario.signed {
					nonce := r.Header.Get(kkaiattribution.NonceHeader)
					assert.NotEmpty(t, nonce)
					mac := hmac.New(sha256.New, []byte(codexRejectSecret))
					fmt.Fprintf(mac, "kkai.ws.not-sent.v1\n%s\n%d", nonce, ordinal)
					reason = fmt.Sprintf("kkai.ws.not-sent.v1:%x", mac.Sum(nil))
				}
				_ = ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseTryAgainLater, reason), time.Now().Add(time.Second))
				return
			}
			if scenario.unknown && !warm && (!scenario.later || n == 2) {
				if scenario.later {
					assert.Equal(t, "resp_1", req.Previous, "the healthy turn must retain native continuation")
				}
				// The provider may have accepted the write without any output.
				if scenario.created {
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
			if scenario.name == "lost-terminal-indexed-output" && n == 1 {
				item["output_index"] = 0
				item["created_at"] = int64(1700000000)
				item["completed_at"] = int64(1700000001)
			}
			write("response.completed", map[string]any{"response": map[string]any{"id": id, "model": "ws-billing", "status": "completed", "output": output, "usage": map[string]int{"input_tokens": input, "output_tokens": input / 5, "total_tokens": input + input/5}}})
			if scenario.cold && n == 2 {
				_ = ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseServiceRestart, "fixture cold reconnect"), time.Now().Add(time.Second))
				return
			}
		}
	})
}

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
func (scenario codexScenario) proxy(t *testing.T, gateway string, handler http.Handler, reopen func(), trace *codexTrace) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !websocket.IsWebSocketUpgrade(r) {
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
			if scenario.httpOnly && trace.dropped.CompareAndSwap(false, true) {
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
			return
		}
		if scenario.forceHTTP && trace.dropped.Load() {
			trace.upgrades.Add(1)
			http.Error(w, "use HTTP", http.StatusUpgradeRequired)
			return
		}
		headers := r.Header.Clone()
		for _, key := range []string{"Connection", "Upgrade", "Sec-WebSocket-Key", "Sec-WebSocket-Version", "Sec-WebSocket-Extensions", "Sec-WebSocket-Protocol"} {
			headers.Del(key)
		}
		up, resp, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(gateway, "http")+"/v1/responses", headers)
		if err != nil {
			if resp != nil {
				defer resp.Body.Close()
				if resp.StatusCode == http.StatusUpgradeRequired {
					trace.hints.Add(1)
					assert.Equal(t, "no-store", resp.Header.Get("Cache-Control"))
				}
				w.WriteHeader(resp.StatusCode)
			} else {
				w.WriteHeader(http.StatusBadGateway)
			}
			return
		}
		defer up.Close()
		down, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer down.Close()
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
				Type     string            `json:"type"`
				Status   int               `json:"status"`
				Headers  map[string]string `json:"headers"`
				Response struct {
					ID     string              `json:"id"`
					Output []common.RawMessage `json:"output"`
				} `json:"response"`
			}
			if !assert.NoError(t, common.Unmarshal(frame, &event)) {
				return
			}
			if event.Type == "error" && event.Status == http.StatusServiceUnavailable {
				if scenario.created || scenario.lostTool || scenario.name == "lost-terminal-indexed-output" {
					assert.Equal(t, "0", event.Headers["retry-after"])
				} else {
					assert.NotContains(t, event.Headers, "retry-after")
				}
				trace.waits.Add(1)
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

func (scenario codexScenario) exerciseCodexTurns(t *testing.T, gateway, token string, afterFirst func()) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	home := t.TempDir()
	retries := 2
	if scenario.shortRetry {
		retries = 1
	} else if scenario.unknown || scenario.lostTool || scenario.name == "lost-terminal-indexed-output" {
		retries = 5
	}
	provider := fmt.Sprintf(`model_providers.fixture={name="fixture",base_url="%s/v1",env_key="FIXTURE_TOKEN",wire_api="responses",supports_websockets=%t,stream_max_retries=%d}`, gateway, !scenario.httpOnly, retries)
	if scenario.first503 != "" {
		// Keep the client's own retry budget. Only the gateway changes transport.
		provider = fmt.Sprintf(`model_providers.fixture={name="fixture",base_url="%s/v1",env_key="FIXTURE_TOKEN",wire_api="responses",supports_websockets=true}`, gateway)
	}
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
				require.Equal(t, "completed", r.Params.Turn.Status)
				if scenario.first503 != "" && scenario.first503 != "observe" {
					assert.LessOrEqual(t, retryNotices, 1)
					allowOne := !scenario.signed && id == 3 || scenario.firstPostUnavailable && id == 4
					if !allowOne {
						assert.Zero(t, retryNotices)
					}
				}
				if scenario.created && scenario.later != (id == 4) {
					require.Zero(t, retryNotices, "a healthy turn must not be retried")
				}
				if scenario.done || scenario.progress || scenario.name == "lost-terminal-indexed-output" {
					require.LessOrEqual(t, retryNotices, 1)
					if id > 3 {
						require.Zero(t, retryNotices)
					}
				}
				return
			}
			if r.ID == id && method != "turn/start" {
				thread = r.Result.Thread.ID
				return
			}
		}
	}
	host := "fixture"
	if scenario.first503 != "" && !scenario.cold {
		host = "Codex Desktop"
	}
	call(1, "initialize", map[string]any{"clientInfo": map[string]string{"name": host, "version": "1.0"}, "capabilities": map[string]bool{"experimentalApi": true}})
	_, err = fmt.Fprintln(in, `{"method":"initialized"}`)
	require.NoError(t, err)
	start := map[string]any{"cwd": home, "modelProvider": "fixture", "model": "ws-billing", "ephemeral": true, "approvalPolicy": "never", "sandbox": "read-only"}
	if tools {
		start["dynamicTools"] = []any{map[string]any{"name": "fixture_lookup", "description": "fixture", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{}}}}
	}
	call(2, "thread/start", start)
	require.NotEmpty(t, thread)
	turns := 2
	if scenario.signed && scenario.later {
		turns = 3
	}
	for i := 1; i <= turns; i++ {
		call(2+i, "turn/start", map[string]any{"threadId": thread, "input": []any{map[string]string{"type": "text", "text": fmt.Sprintf("synthetic-user-%d", i)}}})
		if scenario.drift || scenario.reasoningStatus == "in_progress" {
			require.Equal(t, i+1, answers, "Codex received the original item and a regenerated answer")
		} else {
			require.Equal(t, i, answers, "client must see each answer exactly once")
		}
		if tools {
			require.Equal(t, 2, calls)
			if !scenario.unknown && !scenario.lostTool {
				return
			}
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
	for range 2 {
		request, err := http.NewRequest(http.MethodPost, f.gatewayURL+"/v1/responses", strings.NewReader(complete))
		require.NoError(t, err)
		request.Header.Set("Authorization", "Bearer sk-"+f.token.Key)
		request.Header.Set("Content-Type", "application/json")
		response, err := (&http.Client{Timeout: 3 * time.Second}).Do(request)
		require.NoError(t, err)
		body, err := io.ReadAll(response.Body)
		require.NoError(t, response.Body.Close())
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, response.StatusCode, "%s", body)
		assert.Contains(t, string(body), "response.completed")
		select {
		case <-f.httpDone:
		case <-time.After(3 * time.Second):
			t.Fatal("HTTP handler did not finish")
		}
	}
	assert.EqualValues(t, 2, generations.Load(), "an empty output has no restorable answer")
	assertCodexAccounting(t, f, 2)
}

// A client with only an event ID cannot restore the original output or
// switch to a Codex HTTP retry. Its exact create can run on the new socket.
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
	assert.Equal(t, "response.completed", response["type"])
	_ = ws.Close()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("retry did not finish")
	}
	assert.EqualValues(t, 2, f.connections.Load())
	assertResponsesWSAccounting(t, f, []int{1000, 1000})
}

// HTTP has already delivered a tool. The next connection still sees a
// stale session route. The result must survive that refusal and a later
// terminal loss without re-delivering the tool to the caller.
func TestResponsesHTTPToolThenStaleWSRoute(t *testing.T) {
	t.Setenv("TEST_RESPONSES_SQL_DSN", "")
	t.Setenv("TEST_RESPONSES_LOG_SQL_DSN", "")
	f := newResponsesWSBillingTest(t, `tier("input",p*2)`, func(ws *websocket.Conn, _ *http.Request) {
		_, msg, err := ws.ReadMessage()
		if !assert.NoError(t, err) {
			return
		}
		assert.Contains(t, string(msg), "synthetic-result")
		_ = ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseTryAgainLater, "session routing unavailable; please retry later"), time.Now().Add(time.Second))
	})
	require.NoError(t, model.DB.Model(f.token).Update("remain_quota", 100000).Error)
	if model.MembershipEnabled() {
		activateCodexMembership(t, f.user.Id)
	}
	var generations atomic.Int32
	f.httpUpstream = func(w http.ResponseWriter, r *http.Request) {
		n := generations.Add(1)
		data, err := io.ReadAll(r.Body)
		if !assert.NoError(t, err) {
			return
		}
		if n == 2 {
			assert.Equal(t, 1, strings.Count(string(data), "synthetic-result"))
			assert.Contains(t, string(data), "call_1")
		}
		writeCodexHTTPAnswer(t, w, n, n == 1, "response.completed")
	}
	const fields = `"model":"ws-billing","stream":true,"store":false,"client_metadata":{"session_id":"s","thread_id":"th","turn_id":"next"},"input":[{"role":"user","content":"continue"}`
	const tool = `,{"type":"function_call","name":"fixture_lookup","arguments":"{}","call_id":"call_1"}`
	const result = `,{"type":"function_call_output","call_id":"call_1","output":"synthetic-result"}`
	post := func(tail string) string {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, f.gatewayURL+"/v1/responses", strings.NewReader("{"+fields+tail+"]}"))
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer sk-"+f.token.Key)
		req.Header.Set("Content-Type", "application/json")
		res, err := (&http.Client{Timeout: 4 * time.Second}).Do(req)
		require.NoError(t, err)
		data, err := io.ReadAll(res.Body)
		require.NoError(t, res.Body.Close())
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, res.StatusCode)
		select {
		case <-f.httpDone:
		case <-time.After(3 * time.Second):
			t.Fatal("HTTP request did not settle")
		}
		require.Contains(t, string(data), "response.completed")
		return string(data)
	}
	require.Contains(t, post(""), "call_1")
	ack := post(tool)
	require.NotContains(t, ack, "output_item")
	require.NotContains(t, ack, "call_1")
	require.EqualValues(t, 1, generations.Load())
	require.NoError(t, f.client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create",`+fields+tool+result+"]}")))
	event := readResponsesWSTestEvent(t, f.client)
	require.Equal(t, "error", event["type"])
	require.NotEqualValues(t, http.StatusConflict, event["status"])
	f.closeAndWait(t)
	require.Contains(t, post(tool+result), "synthetic-reply-2")
	require.Contains(t, post(tool+result), "synthetic-reply-2")
	require.EqualValues(t, 2, generations.Load())
	assertCodexAccounting(t, f, 2)
}
