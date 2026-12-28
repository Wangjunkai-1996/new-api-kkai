package router

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Optional desktop client + SDK media test. Both peers are restricted to 127.0.0.1.
func TestSkydiveWindowRTC(t *testing.T) {
	if os.Getenv("SKY_RTC_ROOT") == "" {
		t.Skip("isolated window client required")
	}
	t.Setenv("SKY_TEST_ROOT", os.Getenv("SKY_RTC_ROOT"))
	if os.Getenv("SKY_TEST_BOUND") == "1" {
		t.Setenv("KKAI_SKYDIVE_ADMISSION_UNTIL", strconv.FormatInt(time.Now().Unix()+240, 10))
	} else {
		t.Setenv("KKAI_SKYDIVE_RTC_LOCAL", "1")
	}
	require.Empty(t, os.Getenv("SKY_WINDOWS_CLIENT"))
	runMedia(t, "rtc", "")
}

func TestSkydiveVideoLoop(t *testing.T) {
	if os.Getenv("SKY_PROBE_ROOT") == "" {
		t.Skip("requires isolated AVC client and fixture")
	}
	t.Setenv("SKY_TEST_ROOT", os.Getenv("SKY_PROBE_ROOT"))
	t.Setenv("KKAI_SKYDIVE_H264_PROBE", "1")
	require.NotEmpty(t, os.Getenv("SKY_TEST_PYTHON"))
	require.Empty(t, os.Getenv("SKY_WINDOWS_CLIENT"))
	for _, mode := range []string{"badIDR", "h264"} {
		t.Run(mode, func(t *testing.T) { runMedia(t, mode, "") })
	}
}
func TestSkydiveMediaLoop(t *testing.T) { runMedia(t, "accept", "") }
func TestSkydiveAutoStop(t *testing.T)  { runMedia(t, "limit", "") }
func runMedia(t *testing.T, scenario, bridge string) {
	long, reject := scenario == "limit", scenario == "reject" || scenario == "throttle"
	clientBin := os.Getenv("SKY_WINDOWS_CLIENT")
	applied := scenario == "workshopApplied"
	workshop := scenario == "workshop" || applied
	voice := applied || scenario == "voice" || (scenario == "postgres" && clientBin != "")
	if (voice || workshop) && clientBin == "" {
		t.Skip("this fixture requires the desktop Go client test binary")
	}
	root, python := os.Getenv("SKY_TEST_ROOT"), os.Getenv("SKY_TEST_PYTHON")
	if root == "" || python == "" {
		t.Skip("set SKY_TEST_ROOT and SKY_TEST_PYTHON to run a desktop loop")
	}
	require.True(t, filepath.IsAbs(root) && filepath.IsAbs(python))
	require.NoError(t, i18n.Init())
	budget := 1500
	if long {
		budget = 600
	}
	u := model.User{Username: "skyLoop", Status: common.UserStatusEnabled, Group: "default", Quota: 2000}
	token := model.Token{Key: "skyLoopback", Status: common.TokenStatusEnabled, ExpiredTime: time.Now().Add(time.Hour).Unix(), ModelLimitsEnabled: true, ModelLimits: "skydive", RemainQuota: budget}
	if scenario == "postgres" {
		useSkyMigratedDB(t)
		require.NoError(t, model.DB.First(&u, 101).Error)
		require.NoError(t, model.DB.First(&token, 303).Error)
		require.EqualValues(t, 2000, u.Quota)
		require.Equal(t, budget, token.RemainQuota)
	} else {
		// The shared in-memory SQLite fixture disappears on the last connection close.
		t.Setenv("SQL_MAX_LIFETIME", "180")
		setupRelayRouterTestDB(t)
		require.NoError(t, model.DB.AutoMigrate(&model.SkydiveSession{}, &model.Log{}, &model.QuotaData{}))
		require.NoError(t, model.DB.Create(&u).Error)
		token.UserId = u.Id
		require.NoError(t, model.DB.Create(&token).Error)
	}
	timeout := 35 * time.Second
	if long {
		timeout = 74 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	done := make(chan map[string]int, 1)
	finished := make(chan struct{})
	var attempts atomic.Int32
	lease := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(io.LimitReader(r.Body, 300<<10))
		if !assert.NoError(t, err) {
			return
		}
		if bridge != "" {
			assert.NotContains(t, string(raw), `"order_id"`)
			if !assert.Equal(t, "/v1/realtime/sd", r.URL.Path) || !assert.Equal(t, "POST", r.Method) || !assert.Equal(t, "Bearer fixture-upstream", r.Header.Get("Authorization")) {
				return
			}
			raw = append(append([]byte(`{"model":"skydive","offer":`), raw...), '}')
		} else if !assert.Equal(t, "/backend-api/codex/skydive/lease", r.URL.Path) || !assert.Equal(t, "Bearer fake-internal", r.Header.Get("Authorization")) {
			return
		}
		if bridge == "" && string(raw) == `{"model":"skydive","probe":true}` {
			w.Header().Set("X-KKAI-Skydive", "lease-v2")
			w.WriteHeader(204)
			return
		}
		attempts.Add(1)
		if bridge == "" {
			w.Header().Set("X-KKAI-Lease-Ref", uuid.NewString())
		}
		var body struct {
			Model string
			Offer struct {
				Session   struct{ Type string }
				Transport struct{ Type string }
			}
		}
		if !assert.NoError(t, common.Unmarshal(raw, &body)) || !assert.Equal(t, "skydive", body.Model) || !assert.Equal(t, "skydive", body.Offer.Session.Type) || !assert.Equal(t, "webrtc", body.Offer.Transport.Type) {
			return
		}
		if reject {
			if scenario == "throttle" {
				w.Header().Set("Retry-After", "45")
				w.WriteHeader(429)
			} else {
				w.WriteHeader(503)
			}
			done <- map[string]int{"rejected": 1}
			return
		}
		p := exec.CommandContext(ctx, python, "-IBu", filepath.Join(root, "Worker", "peer.py"))
		p.Env = []string{"LANG=C.UTF-8", "PATH=/usr/bin:/bin", "HOME=/var/empty"}
		if clientBin != "" {
			p.Env = append(p.Env, "SKY_EXPECT_WINDOWS=1")
			if workshop {
				p.Env = append(p.Env, "SKY_EXPECT_WORKSHOP=1")
			}
			if applied {
				p.Env = append(p.Env, "SKY_EXPECT_APPLIED=1")
			}
			if voice {
				p.Env = append(p.Env, "SKY_EXPECT_VOICE=1")
			}
		}
		p.Stderr = os.Stderr
		in, e := p.StdinPipe()
		if !assert.NoError(t, e) {
			return
		}
		out, e := p.StdoutPipe()
		if !assert.NoError(t, e) {
			return
		}
		if !assert.NoError(t, p.Start()) {
			return
		}
		defer func() { in.Close(); assert.NoError(t, p.Wait()) }()
		if _, e = in.Write(append(raw, '\n')); !assert.NoError(t, e) {
			return
		}
		scanner := bufio.NewScanner(out)
		scanner.Buffer(nil, 300<<10)
		if !assert.True(t, scanner.Scan(), "no peer answer") {
			return
		}
		if bridge != "" {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Content-Length", strconv.Itoa(len(scanner.Bytes())))
			w.WriteHeader(201)
			w.Write(scanner.Bytes())
			w.(http.Flusher).Flush()
			select {
			case <-ctx.Done():
				return
			case <-finished:
			}
		} else {
			w.Header().Set("Content-Type", "application/x-ndjson")
			w.Write(append(scanner.Bytes(), '\n'))
			w.(http.Flusher).Flush()
			pulse := time.NewTicker(2 * time.Second)
			defer pulse.Stop()
			for r.Context().Err() == nil {
				select {
				case <-ctx.Done():
					return
				case <-r.Context().Done():
				case <-pulse.C:
					_, _ = io.WriteString(w, "{}\n")
					w.(http.Flusher).Flush()
				}
			}
		}
		in.Close()
		if !assert.True(t, scanner.Scan(), "missing frame counts") {
			return
		}
		var counts map[string]int
		if assert.NoError(t, common.Unmarshal(scanner.Bytes(), &counts)) {
			done <- counts
		}
	}))
	defer lease.Close()
	closeMedia := sync.OnceFunc(func() { close(finished) })
	defer closeMedia()
	address := lease.URL
	drain := func() {}
	if bridge != "" {
		address, drain = startSkyBridge(t, ctx, bridge, lease.URL)
		defer drain()
	}
	saved := http.DefaultTransport
	http.DefaultTransport = lease.Client().Transport
	defer func() { http.DefaultTransport = saved }()
	if scenario == "linkLoss" || scenario == "heartbeat" {
		http.DefaultTransport = skyTestLease{lease.Client().Transport, scenario}
	}
	entry := "loop_worker.py"
	if scenario == "workerExit" {
		entry = "exit_worker.py"
	}
	for k, v := range map[string]string{"GROUP": "default", "RECOVERY": "1", "QUOTA_PER_MINUTE": "600", "WORKER": filepath.Join(root, "Worker", entry), "PYTHON": python, "SERVICE_KEY": "fake-internal", "LEASE_URL": address + "/backend-api/codex/skydive/lease"} {
		t.Setenv("KKAI_SKYDIVE_"+k, v)
	}
	engine := gin.New()
	t.Setenv("KKAI_SKYDIVE_TOKEN_ID", strconv.Itoa(token.Id))
	SetRelayRouter(engine)
	var connects, lookups, quotes atomic.Int32
	settled := make(chan struct{}, 1)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if clientBin != "" && !assert.Equal(t, "Bearer sk-skyLoopback", r.Header.Get("Authorization")) {
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/v1/skydive/connect":
			if clientBin != "" {
				profile := "windows-form-v1"
				if workshop {
					profile = "windows-workshop-v1"
				}
				assert.Equal(t, []string{profile}, r.Header.Values("X-KKAI-Client"))
			}
			if connects.Add(1) != 1 {
				w.WriteHeader(409)
				return
			}
			defer func() { settled <- struct{}{} }()
		case "/v1/skydive/config":
			quotes.Add(1)
		default:
			prefix := "/v1/skydive/sessions/"
			if !assert.True(t, strings.HasPrefix(r.URL.Path, prefix)) || !assert.Equal(t, http.MethodGet, r.Method) {
				w.WriteHeader(404)
				return
			}
			n := lookups.Add(1)
			if scenario == "billRetry" {
				if n <= 2 {
					w.WriteHeader(503)
					return
				}
				if n == 3 {
					// Structurally valid, but not consistent with the accepted quote.
					invalid, _ := common.Marshal(gin.H{"id": strings.TrimPrefix(r.URL.Path, prefix), "quota_per_minute": 600, "used_ms": 1000, "charged_quota": 9999, "closed": true})
					w.Header().Set("Content-Type", "application/json")
					w.Write(invalid)
					return
				}
			}
		}
		engine.ServeHTTP(w, r)
	}))
	defer api.Close()
	destination := api.URL
	var missingPong atomic.Int32
	if scenario == "noPong" {
		proxy := skySilentProxy(t, api, &missingPong)
		defer proxy.Close()
		destination = proxy.URL
	}
	uapi, e := url.Parse(destination)
	require.NoError(t, e)
	client := func(mode string) error {
		bin := filepath.Join(root, "Mac", "loop-check")
		var args []string
		if clientBin != "" {
			require.True(t, filepath.IsAbs(clientBin))
			bin = clientBin
			args = []string{"-test.run=^TestKKAIChain$", "-test.v", "-test.timeout=78s"}
		}
		process := exec.CommandContext(ctx, bin, args...)
		process.Env = []string{"SKY_LOOPBACK_PORT=" + uapi.Port(), "PATH=/usr/bin:/bin", "SKY_SCENARIO=" + mode, "SKY_LOOP_DIR=" + root}
		out, err := process.CombinedOutput()
		t.Log(string(out))
		return err
	}
	if scenario == "postgres" && voice {
		e = client("voice")
	} else if scenario == "throttle" {
		e = client("reject")
	} else {
		e = client(scenario)
	}
	if scenario == "clientExit" {
		var abrupt *exec.ExitError
		require.ErrorAs(t, e, &abrupt)
		require.Equal(t, 73, abrupt.ExitCode())
	} else {
		require.NoError(t, e)
	}
	select {
	case <-settled:
	case <-time.After(5 * time.Second):
		t.Fatal("relay did not return after client exit")
	}
	drain()
	closeMedia()
	if scenario == "clientExit" {
		require.Zero(t, lookups.Load())
		require.NoError(t, client("resume"))
		require.EqualValues(t, 1, lookups.Load())
	}
	if scenario == "billRetry" {
		require.EqualValues(t, 4, lookups.Load())
	}
	require.EqualValues(t, 1, quotes.Load())
	require.EqualValues(t, 1, connects.Load())
	if scenario == "badIDR" {
		require.Zero(t, attempts.Load(), "a bad first frame must not open a lease")
		reject = true
	} else {
		require.EqualValues(t, 1, attempts.Load())
	}
	require.Positive(t, lookups.Load())
	if scenario != "badIDR" {
		select {
		case counts := <-done:
			t.Logf("synthetic media %v", counts)
			if reject {
				require.Equal(t, 1, counts["rejected"])
				break
			}
			if clientBin != "" {
				if applied {
					assert.Equal(t, 1, counts["succeeded"])
					assert.Equal(t, 1, counts["changed_frame"])
					assert.Zero(t, counts["failed"])
				} else {
					assert.Equal(t, 1, counts["failed"])
				}
				assert.Equal(t, 1, counts["proposals"])
				assert.Equal(t, 1, counts["windows"])
				assert.Positive(t, counts["stamped"])
			}
			if scenario == "rtc" {
				for _, k := range []string{"red", "blue", "tail", "mapped", "closed"} {
					assert.Equal(t, 1, counts[k], k)
				}
				assert.GreaterOrEqual(t, counts["video"], 30)
				assert.GreaterOrEqual(t, counts["audio"], 240)
			}
			if scenario == "h264" {
				for _, k := range []string{"video", "stamped", "slices", "pixels"} {
					assert.Equal(t, 96, counts[k], k)
				}
				assert.Equal(t, 1, counts["denied"])
				assert.Equal(t, 1, counts["stale"])
				assert.Equal(t, 1, counts["mapped"])
				assert.Equal(t, 1, counts["closed"])
			}
			assert.Positive(t, counts["audible"])
			if voice {
				assert.Equal(t, 1, counts["remote_closed"], "worker must close the WebRTC session on client stop")
				assert.Zero(t, counts["text"])
				assert.GreaterOrEqual(t, counts["audible"], 15)
				assert.GreaterOrEqual(t, counts["silence"], 30)
			} else {
				assert.Equal(t, 1, counts["text"])
			}
			assert.Positive(t, counts["video"])
			assert.Positive(t, counts["audio"])
		case <-time.After(3 * time.Second):
			t.Fatal("peer failed to disconnect")
		}
	}
	var bill model.SkydiveSession
	require.NoError(t, model.DB.Where("token_id = ?", token.Id).First(&bill).Error)
	require.True(t, bill.Closed)
	if reject {
		require.Zero(t, bill.UsedMS)
		require.Zero(t, bill.Charged)
	} else {
		require.Positive(t, bill.UsedMS)
	}
	if long {
		require.InDelta(t, 60000, bill.UsedMS, 150)
		require.Equal(t, 600, bill.Charged)
	}
	require.Equal(t, int((bill.UsedMS+999)/1000)*10, bill.Charged)
	require.NoError(t, model.DB.First(&u, u.Id).Error)
	require.NoError(t, model.DB.First(&token, token.Id).Error)
	require.EqualValues(t, 2000-bill.Charged, u.Quota)
	require.Equal(t, budget-bill.Charged, token.RemainQuota)
	require.Equal(t, bill.Charged, token.UsedQuota)
	var total int64
	require.NoError(t, model.DB.Model(&model.SkydiveSession{}).Count(&total).Error)
	require.EqualValues(t, 1, total)

	require.False(t, bill.LogPending)
	require.Positive(t, bill.SettledAt)
	var logs []model.Log
	require.NoError(t, model.LOG_DB.Where("model_name = ?", "skydive").Find(&logs).Error)
	if reject {
		require.Empty(t, logs)
		require.Zero(t, u.RequestCount)
	} else {
		require.Len(t, logs, 1)
		require.Equal(t, "skydive:"+bill.ID, logs[0].RequestId)
		require.Equal(t, token.Id, logs[0].TokenId)
		require.Equal(t, u.Id, logs[0].UserId)
		require.Equal(t, "default", logs[0].Group)
		require.Equal(t, bill.Charged, logs[0].Quota)
		require.EqualValues(t, (bill.UsedMS+999)/1000, logs[0].UseTime)
		require.EqualValues(t, bill.Charged, u.UsedQuota)
		require.Equal(t, 1, u.RequestCount)
		if !long {
			require.Less(t, bill.UsedMS, int64(10000))
		}
	}
	switch scenario {
	case "workerExit":
		require.InDelta(t, 2000, bill.UsedMS, 750)
	case "linkLoss":
		require.InDelta(t, 3500, bill.UsedMS, 1000)
	case "noPong":
		require.EqualValues(t, 1, missingPong.Load())
		require.InDelta(t, 6000, bill.UsedMS, 1000)
	case "heartbeat":
		require.InDelta(t, 6000, bill.UsedMS, 1000)
	}
	replay, appliedAgain, err := model.FinishSkydive(ctx, bill.ID, 60000)
	require.NoError(t, err)
	require.False(t, appliedAgain)
	require.Equal(t, bill.Charged, replay.Charged)
	require.Equal(t, bill.UsedMS, replay.UsedMS)
	t.Logf("SKY_WALLET order_ref=%s charge=%d wallet_delta=%d token_delta=%d logs=%d settlements=%d upstream_attempts=%d", model.SkydiveReference(bill.ID), bill.Charged, 2000-u.Quota, budget-token.RemainQuota, len(logs), total, attempts.Load())
	t.Logf("1 connect, %d receipt GETs, %d ms, charge %d, logs %d, wallet %d, key %d", lookups.Load(), bill.UsedMS, bill.Charged, len(logs), u.Quota, token.RemainQuota)
}

// Forward the real TLS handshake and SDP, then interrupt just the lease.
type skyTestLease struct {
	http.RoundTripper
	scenario string
}
type skyStall struct{ ctx context.Context }

func (s skyStall) Read([]byte) (int, error) { <-s.ctx.Done(); return 0, s.ctx.Err() }

type skyStream struct {
	io.Reader
	io.Closer
}

func (f skyTestLease) RoundTrip(r *http.Request) (*http.Response, error) {
	res, e := f.RoundTripper.RoundTrip(r)
	if e != nil || res.StatusCode != 200 {
		return res, e
	}
	body := res.Body
	if f.scenario == "linkLoss" {
		time.AfterFunc(3500*time.Millisecond, func() { _ = body.Close() })
	} else {
		line, e := bufio.NewReader(body).ReadBytes('\n')
		if e != nil {
			body.Close()
			return nil, e
		}
		res.Body = skyStream{io.MultiReader(bytes.NewReader(line), skyStall{r.Context()}), body}
	}
	return res, nil
}

// A local intermediary forwards text in both directions but withholds the
// client's ping reply. This exercises the Mac watchdog independently of
// the server's separate Sub2API lease and frame timers.
func skySilentProxy(t *testing.T, api *httptest.Server, pings *atomic.Int32) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/skydive/connect" {
			api.Config.Handler.ServeHTTP(w, r)
			return
		}
		h := http.Header{}
		for _, key := range []string{"Authorization", "Idempotency-Key", "X-KKAI-Quota-Per-Minute", "X-KKAI-Client"} {
			// Preserve absent optional profiles and duplicate header values.
			for _, value := range r.Header.Values(key) {
				h.Add(key, value)
			}
		}
		dst, res, err := websocket.DefaultDialer.DialContext(r.Context(), "ws"+strings.TrimPrefix(api.URL, "http")+r.URL.Path, h)
		if !assert.NoError(t, err) {
			if res != nil {
				res.Body.Close()
			}
			w.WriteHeader(503)
			return
		}
		defer dst.Close()
		upgrade := websocket.Upgrader{HandshakeTimeout: 2 * time.Second}
		src, err := upgrade.Upgrade(w, r, nil)
		if !assert.NoError(t, err) {
			return
		}
		defer src.Close()
		src.SetPingHandler(func(string) error { pings.Add(1); return nil })
		forward := func(from, to *websocket.Conn) {
			defer to.Close()
			for {
				kind, data, e := from.ReadMessage()
				if e != nil || kind != websocket.TextMessage {
					return
				}
				if to.WriteMessage(kind, data) != nil {
					return
				}
			}
		}
		go forward(dst, src)
		forward(src, dst)
	}))
}
