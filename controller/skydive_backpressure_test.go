package controller

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
)

// The media worker stops draining stdin after ready. Larger-than-pipe
// writes must not block processing stdout or the frame watchdog.
func TestSkydiveWorkerBackpressure(t *testing.T) {
	python, err := exec.LookPath("python3")
	require.NoError(t, err)
	lease := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-ndjson")
		w.Header().Set("X-KKAI-Lease-Ref", uuid.NewString())
		_, _ = w.Write([]byte("{\"session\":{\"id\":\"fixture\"},\"transport\":{}}\n"))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer lease.Close()
	saved := http.DefaultTransport
	http.DefaultTransport = lease.Client().Transport
	defer func() { http.DefaultTransport = saved }()
	t.Setenv("KKAI_SKYDIVE_PYTHON", python)
	t.Setenv("KKAI_SKYDIVE_SERVICE_KEY", "synthetic")
	t.Setenv("KKAI_SKYDIVE_LEASE_URL", lease.URL)
	for _, tc := range []struct {
		name, action string
		max          time.Duration
	}{
		{"worker_failure", "time.sleep(0.5)\nprint('{\"kind\":\"lost\"}')", 2500 * time.Millisecond},
		{"frame_expiry", "", 4800 * time.Millisecond},
		// The third frame sits in the Go queue during the slow first write.
		// Never reset the billing clock to the time at which it is dequeued.
		{"late_drain", `time.sleep(2.3)
for _ in range(3):
 assert 'image' in json.loads(sys.stdin.readline())
print('{"kind":"lost"}')`, 4200 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stub := filepath.Join(t.TempDir(), "stub.py")
			code := `import sys,json,time
assert json.loads(sys.stdin.readline())['notes']
print('{"kind":"offer","offer":{}}')
assert 'answer' in json.loads(sys.stdin.readline())
print('{"kind":"ready"}')
` + tc.action + "\ntime.sleep(10)\n"
			require.NoError(t, os.WriteFile(stub, []byte(code), 0600))
			t.Setenv("KKAI_SKYDIVE_WORKER", stub)
			ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
			defer cancel()
			result := make(chan int64, 1)
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				ws, e := (&websocket.Upgrader{}).Upgrade(w, r, nil)
				if e != nil {
					t.Error("upgrade failed")
					return
				}
				defer ws.Close()
				result <- serveSkydive(ctx, ws, uuid.NewString(), "")
			}))
			defer api.Close()
			client, _, err := websocket.DefaultDialer.DialContext(ctx, "ws"+strings.TrimPrefix(api.URL, "http"), nil)
			require.NoError(t, err)
			defer client.Close()
			until, _ := ctx.Deadline()
			require.NoError(t, client.SetReadDeadline(until))
			require.NoError(t, client.SetWriteDeadline(until))
			require.NoError(t, client.WriteJSON(map[string]bool{"notes": true, "control": false, "editor": false}))
			var event struct{ Kind string }
			require.NoError(t, client.ReadJSON(&event))
			require.Equal(t, "ready", event.Kind)
			before := time.Now()
			require.NoError(t, client.WriteJSON(map[string]string{"image": strings.Repeat("x", 1<<20)}))
			require.NoError(t, client.WriteJSON(map[string]string{"image": "more-than-ten"}))
			require.NoError(t, client.WriteJSON(map[string]string{"image": "queued-image-data"}))
			require.NoError(t, client.ReadJSON(&event))
			require.Equal(t, "lost", event.Kind)
			require.Less(t, time.Since(before), tc.max)
			select {
			case ms := <-result:
				require.Less(t, ms, int64(2000), "a stalled pipe must not refresh the frame clock")
				if tc.name == "frame_expiry" {
					require.Zero(t, ms, "no image write completed")
				}
				if tc.name == "late_drain" {
					require.Less(t, ms, int64(800), "queued data must retain its original timestamp")
				}
			case <-ctx.Done():
				t.Fatal("blocked worker cleanup")
			}
		})
	}
}
