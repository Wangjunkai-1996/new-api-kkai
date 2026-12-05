//go:build codexinterop

package controller

import (
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/kkaiattribution"
	relaychannel "github.com/QuantumNous/new-api/relay/channel"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
)

// Run together with Sub2's TestCodexInterprojectSub2. The shared directory
// contains only the ephemeral loopback URL and a completion flag.
func TestCodexInterprojectNewAPI(t *testing.T) {
	dir := os.Getenv("CODEXINTEROP_DIR")
	require.NotEmpty(t, dir, "set CODEXINTEROP_DIR to the shared temporary directory")
	t.Cleanup(func() {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "done"), nil, 0600))
	})
	var origin string
	require.Eventually(t, func() bool {
		raw, err := os.ReadFile(filepath.Join(dir, "origin"))
		if err == nil {
			origin = string(raw)
		}
		return err == nil
	}, 100*time.Second, 50*time.Millisecond, "Sub2 did not publish its loopback origin")
	endpoint, err := url.Parse(origin)
	require.NoError(t, err)
	addr, err := netip.ParseAddrPort(endpoint.Host)
	require.NoError(t, err)
	require.True(t, addr.Addr().IsLoopback())
	require.Equal(t, "http://"+addr.String(), origin)

	t.Setenv("TEST_RESPONSES_SQL_DSN", "")
	t.Setenv("TEST_RESPONSES_LOG_SQL_DSN", "")
	t.Cleanup(func() { require.NoError(t, relaychannel.InitInternalAttribution()) })
	t.Setenv(kkaiattribution.OriginsEnvironmentVariable, origin)
	t.Setenv(kkaiattribution.SecretEnvironmentVariable, "codexinterop-loopback-test-secret")
	t.Setenv(kkaiattribution.Sub2ResponsesOriginsEnvironmentVariable, origin)
	require.NoError(t, relaychannel.InitInternalAttribution())

	fixture := newResponsesWSBillingTest(t, `tier("request", fixed(0.001))`, func(*websocket.Conn, *http.Request) {
		t.Error("upstream WebSocket should connect to the separate Sub2 handler")
	})
	require.NoError(t, model.DB.Model(fixture.channel).Updates(map[string]any{"type": constant.ChannelTypeNewAPI, "base_url": origin}).Error)
	client := &http.Client{Timeout: 8 * time.Second}
	for i, stream := range []bool{false, true} {
		body := fmt.Sprintf(`{"model":"ws-billing","input":"synthetic request %d","stream":%t}`, i, stream)
		req, err := http.NewRequest(http.MethodPost, fixture.gatewayURL+"/v1/responses", strings.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer sk-"+fixture.token.Key)
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		require.NoError(t, err)
		raw, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, resp.StatusCode, string(raw))
		require.Contains(t, string(raw), fmt.Sprintf("resp_business_%d", i+1))
		require.Contains(t, string(raw), "yes")
		require.NotContains(t, string(raw), "resp_prewarm")
		require.NotContains(t, string(raw), "sub2_codex_prewarm_confirmed")
		if stream {
			require.Contains(t, string(raw), "response.completed")
		}
		select {
		case <-fixture.httpDone:
		case <-time.After(3 * time.Second):
			t.Fatal("HTTP settlement did not finish")
		}
	}
	assertResponsesWSAccounting(t, fixture, []int{500, 500})

	require.NoError(t, fixture.client.SetReadDeadline(time.Now().Add(10*time.Second)))
	turn := func(streamID string, payload map[string]any) string {
		t.Helper()
		payload["type"], payload["model"], payload["stream_id"] = "response.create", "ws-billing", streamID
		require.NoError(t, fixture.client.WriteJSON(payload))
		for {
			event := readResponsesWSTestEvent(t, fixture.client)
			require.NotContains(t, event, "sub2_codex_prewarm_confirmed")
			require.NotEqual(t, "error", event["type"], "%v", event)
			if event["type"] == "response.completed" {
				require.Equal(t, streamID, event["stream_id"])
				response, ok := event["response"].(map[string]any)
				require.True(t, ok)
				id, ok := response["id"].(string)
				require.True(t, ok)
				return id
			}
		}
	}
	prewarm := turn("warm_named", map[string]any{"input": "question", "generate": false})
	require.Equal(t, "resp_prewarm_3", prewarm)
	assertResponsesWSAccounting(t, fixture, []int{500, 500})
	result := turn("business_named", map[string]any{"input": []any{}, "previous_response_id": prewarm})
	require.Equal(t, "resp_business_3", result)
	fixture.closeAndWait(t)
	assertResponsesWSAccounting(t, fixture, []int{500, 500, 500})
	t.Logf("wallet=%d token=%d used=%d three consume logs", fixture.user.Quota, fixture.token.RemainQuota, fixture.token.UsedQuota)
}
