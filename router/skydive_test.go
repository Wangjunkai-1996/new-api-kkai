package router

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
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

// The first connection is an unbuffered pipe. Let the handshake succeed,
// then stop reading to exercise the real WebSocket ready write deadline.
type skydivePipeListener struct {
	net.Listener
	first net.Conn
}

func (l *skydivePipeListener) Accept() (net.Conn, error) {
	if l.first != nil {
		conn := l.first
		l.first = nil
		return conn, nil
	}
	return l.Listener.Accept()
}

type skydiveReadyConn struct {
	net.Conn
	result chan error
}

func (c *skydiveReadyConn) Write(data []byte) (int, error) {
	n, err := c.Conn.Write(data)
	if bytes.Contains(data, []byte(`"kind":"ready"`)) {
		c.result <- err
	}
	return n, err
}

func TestSkydiveKeyToReceipt(t *testing.T) {
	setupRelayRouterTestDB(t)
	require.NoError(t, i18n.Init())
	require.NoError(t, model.DB.AutoMigrate(&model.SkydiveSession{}, &model.Log{}, &model.QuotaData{}))
	u := model.User{Username: "sky", Status: common.UserStatusEnabled, Group: "default", Quota: 2000}
	require.NoError(t, model.DB.Create(&u).Error)
	ids := map[string]string{}
	for k, limits := range map[string]string{"skyKey": "skydive", "otherKey": "skydive", "blockedKey": "text", "wideKey": "skydive,text"} {
		key := model.Token{UserId: u.Id, Key: k, Status: common.TokenStatusEnabled, ExpiredTime: time.Now().Add(time.Hour).Unix(), ModelLimitsEnabled: true, ModelLimits: limits, RemainQuota: 1500}
		require.NoError(t, model.DB.Create(&key).Error)
		ids[k] = strconv.Itoa(key.Id)
	}
	o := gin.New()
	SetRelayRouter(o)
	api := httptest.NewUnstartedServer(o)
	server, client := net.Pipe()
	ready := &skydiveReadyConn{server, make(chan error, 1)}
	api.Listener = &skydivePipeListener{api.Listener, ready}
	api.Start()
	defer api.Close()
	defer client.Close()
	var online atomic.Bool
	var legacy atomic.Bool
	var cooldown atomic.Bool
	lease := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer server-test", r.Header.Get("Authorization"))
		var body map[string]any
		assert.NoError(t, common.DecodeJson(r.Body, &body))
		if body["probe"] == true {
			assert.NotContains(t, body, "order_id")
			if cooldown.Load() {
				w.Header().Set("Retry-After", "37")
				w.WriteHeader(429)
				return
			}
			if legacy.Load() {
				w.Header().Set("X-KKAI-Skydive", "lease-v1")
			} else if online.Load() {
				w.Header().Set("X-KKAI-Skydive", "lease-v2")
			}
			w.WriteHeader(204)
			return
		}
		assert.Contains(t, body, "offer")
		assert.Contains(t, body, "order_id")
		w.Header().Set("X-KKAI-Lease-Ref", uuid.NewString())
		w.Header().Set("Content-Type", "application/x-ndjson")
		w.Write([]byte("{\"session\":{\"id\":\"demo\"},\"transport\":{\"sdp\":\"stub\"}}\n"))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer lease.Close()
	saved := http.DefaultTransport
	http.DefaultTransport = lease.Client().Transport
	defer func() { http.DefaultTransport = saved }()
	check := func(path, key string) int {
		req := httptest.NewRequest("GET", "/v1/skydive/"+path, nil)
		if key != "" {
			req.Header.Set("Authorization", "Bearer sk-"+key)
		}
		w := httptest.NewRecorder()
		o.ServeHTTP(w, req)
		if path == "config" && w.Code == http.StatusOK {
			assert.Equal(t, "opus-mono-20ms", w.Header().Get("X-KKAI-Skydive-Audio"))
			assert.Equal(t, []string{"submission-v1"}, w.Header().Values("X-KKAI-Skydive-Reports"))
		} else {
			assert.Empty(t, w.Header().Values("X-KKAI-Skydive-Reports"))
		}
		return w.Code
	}
	t.Setenv("KKAI_SKYDIVE_GROUP", "")
	assert.Equal(t, 404, check("config", "skyKey"))
	py, err := exec.LookPath("python3")
	require.NoError(t, err)
	f := filepath.Join(t.TempDir(), "test.py")
	require.NoError(t, os.WriteFile(f, []byte(`import json,os,sys
assert os.getenv('HOME') == '/var/empty' and 'KKAI_SKYDIVE_SERVICE_KEY' not in os.environ
if sys.argv[1:] == ["--check"]:
 print("lease-v1")
 sys.exit(0)
assert json.loads(input())['notes']
print('{"kind":"offer","offer":{"id":1}}',flush=True)
for line in sys.stdin:
 d=json.loads(line)
 if 'answer' in d:print('{"kind":"ready"}',flush=True)
 if d.get('text')=='check':print('{"kind":"computer.text","id":1,"value":"ok"}',flush=True)
`), 0600))
	t.Setenv("KKAI_SKYDIVE_PYTHON", py)
	t.Setenv("KKAI_SKYDIVE_WORKER", f)
	t.Setenv("KKAI_SKYDIVE_GROUP", "default")
	t.Setenv("KKAI_SKYDIVE_RECOVERY", "1")
	t.Setenv("KKAI_SKYDIVE_SERVICE_KEY", "server-test")
	t.Setenv("KKAI_SKYDIVE_LEASE_URL", lease.URL+"/backend-api/codex/skydive/lease")
	t.Setenv("KKAI_SKYDIVE_QUOTA_PER_MINUTE", "600")
	assert.Equal(t, 401, check("config", ""))
	for _, invalid := range []string{"", "0", "01", ids["skyKey"] + ",2"} {
		t.Setenv("KKAI_SKYDIVE_TOKEN_ID", invalid)
		assert.Equal(t, 404, check("config", "skyKey"))
	}
	for _, invalid := range []string{"blockedKey", "wideKey"} {
		t.Setenv("KKAI_SKYDIVE_TOKEN_ID", ids[invalid])
		assert.Equal(t, 403, check("config", invalid))
	}
	t.Setenv("KKAI_SKYDIVE_TOKEN_ID", ids["skyKey"])
	assert.Equal(t, 403, check("config", "otherKey"))
	require.Equal(t, 503, check("config", "skyKey"))
	online.Store(true)
	t.Setenv("KKAI_SKYDIVE_WORKER", f+".missing")
	require.Equal(t, 503, check("config", "skyKey"))
	t.Setenv("KKAI_SKYDIVE_WORKER", f)
	require.Equal(t, 200, check("config", "skyKey"))
	t.Run("temporary admission preserves ordinary key limits", func(t *testing.T) {
		t.Setenv("KKAI_SKYDIVE_ADMISSION_UNTIL", strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10))
		t.Setenv("KKAI_SKYDIVE_TOKEN_ID", ids["wideKey"])
		assert.Equal(t, 200, check("config", "wideKey"))
		assert.Equal(t, 403, check("config", "otherKey"))
		t.Setenv("KKAI_SKYDIVE_TOKEN_ID", ids["blockedKey"])
		assert.Equal(t, 403, check("config", "blockedKey"))
		t.Setenv("KKAI_SKYDIVE_TOKEN_ID", ids["skyKey"])
		for _, invalid := range []string{"", "0", "0123456789", strconv.FormatInt(time.Now().Unix(), 10), strconv.FormatInt(time.Now().Add(25*time.Hour).Unix(), 10)} {
			t.Setenv("KKAI_SKYDIVE_ADMISSION_UNTIL", invalid)
			assert.Equal(t, 404, check("config", "skyKey"))
		}
	})
	id := uuid.NewString()
	dialer := websocket.DefaultDialer
	dial := func(price string, profiles ...string) (*websocket.Conn, *http.Response) {
		header := http.Header{}
		header.Set("Authorization", "Bearer sk-skyKey")
		header.Set("Idempotency-Key", id)
		header.Set("X-KKAI-Quota-Per-Minute", price)
		for _, profile := range profiles {
			header.Add("X-KKAI-Client", profile)
		}
		ws, res, e := dialer.Dial("ws"+strings.TrimPrefix(api.URL, "http")+"/v1/skydive/connect", header)
		if e != nil {
			require.NotNil(t, res)
			res.Body.Close()
		}
		return ws, res
	}
	for _, profiles := range [][]string{{"unrecognized"}, {"windows-form-v1", "windows-form-v1"}} {
		_, invalid := dial("600", profiles...)
		require.Equal(t, 400, invalid.StatusCode)
		assert.Empty(t, invalid.Header.Values("X-KKAI-Unreserved"))
	}
	// Handshake errors must be final refusals, never debits awaiting a refund.
	for _, bad := range []struct{ name, value string }{
		{"Origin", ""}, {"Sec-WebSocket-Version", "12"}, {"Sec-WebSocket-Key", "c2hvcnQ="},
	} {
		req := httptest.NewRequest(http.MethodGet, "/v1/skydive/connect", nil)
		req.Header.Set("Authorization", "Bearer sk-skyKey")
		req.Header.Set("Idempotency-Key", uuid.NewString())
		req.Header.Set("X-KKAI-Quota-Per-Minute", "600")
		req.Header.Set("Connection", "Upgrade")
		req.Header.Set("Upgrade", "websocket")
		req.Header.Set("Sec-WebSocket-Version", "13")
		req.Header.Set("Sec-WebSocket-Key", "AAECAwQFBgcICQoLDA0ODw==")
		req.Header.Set(bad.name, bad.value)
		out := httptest.NewRecorder()
		o.ServeHTTP(out, req)
		assert.Equal(t, http.StatusBadRequest, out.Code, bad.name)
	}
	enabled := common.LogConsumeEnabled
	t.Cleanup(func() { common.LogConsumeEnabled = enabled })
	common.LogConsumeEnabled = false
	require.Equal(t, 503, check("config", "skyKey"))
	_, unlogged := dial("600")
	require.Equal(t, 503, unlogged.StatusCode)
	assert.Equal(t, []string{id}, unlogged.Header.Values("X-KKAI-Unreserved"))
	common.LogConsumeEnabled = enabled
	online.Store(false)
	_, unavailable := dial("600")
	require.Equal(t, 503, unavailable.StatusCode)
	assert.Equal(t, []string{id}, unavailable.Header.Values("X-KKAI-Unreserved"))
	online.Store(true)
	legacy.Store(true)
	_, outdated := dial("600")
	require.Equal(t, 503, outdated.StatusCode)
	assert.Equal(t, []string{id}, outdated.Header.Values("X-KKAI-Unreserved"))
	legacy.Store(false)
	cooldown.Store(true)
	require.Equal(t, 429, check("config", "skyKey"))
	_, limited := dial("600")
	require.Equal(t, 429, limited.StatusCode)
	assert.Equal(t, "37", limited.Header.Get("Retry-After"))
	assert.Equal(t, []string{id}, limited.Header.Values("X-KKAI-Unreserved"))
	cooldown.Store(false)
	_, repriced := dial("601")
	require.Equal(t, 409, repriced.StatusCode)
	assert.Equal(t, []string{id}, repriced.Header.Values("X-KKAI-Unreserved"))
	var quotesOnly int64
	require.NoError(t, model.DB.Model(&model.SkydiveSession{}).Count(&quotesOnly).Error)
	require.Zero(t, quotesOnly)
	// Only the isolated in-memory receipt table is unavailable here.
	require.NoError(t, model.DB.Migrator().DropTable(&model.SkydiveSession{}))
	_, lookupFailed := dial("601")
	require.Equal(t, 409, lookupFailed.StatusCode)
	assert.Empty(t, lookupFailed.Header.Values("X-KKAI-Unreserved"))
	_, reserveFailed := dial("600")
	require.Equal(t, 503, reserveFailed.StatusCode)
	assert.Empty(t, reserveFailed.Header.Values("X-KKAI-Unreserved"))
	require.NoError(t, model.DB.AutoMigrate(&model.SkydiveSession{}))

	dialer = &websocket.Dialer{HandshakeTimeout: 5 * time.Second, NetDialContext: func(context.Context, string, string) (net.Conn, error) {
		return client, nil
	}}
	blocked, connected := dial("600")
	require.Equal(t, 101, connected.StatusCode)
	require.NoError(t, blocked.WriteMessage(1, []byte(`{"notes":true,"control":false,"editor":false}`)))
	select {
	case err := <-ready.result:
		require.ErrorIs(t, err, os.ErrDeadlineExceeded)
	case <-time.After(5 * time.Second):
		t.Fatal("ready frame was never written")
	}
	var refund model.SkydiveSession
	require.Eventually(t, func() bool { return model.DB.Where("id = ?", id).First(&refund).Error == nil && refund.Closed }, 3*time.Second, 10*time.Millisecond)
	require.Zero(t, refund.UsedMS)
	require.Zero(t, refund.Charged)
	require.NoError(t, model.DB.First(&u, u.Id).Error)
	assert.EqualValues(t, 2000, u.Quota)
	var token model.Token
	require.NoError(t, model.DB.First(&token, refund.TokenID).Error)
	assert.Equal(t, 1500, token.RemainQuota)

	dialer = websocket.DefaultDialer
	id = uuid.NewString()
	ws, connected := dial("600")
	require.Equal(t, 101, connected.StatusCode)
	assert.Empty(t, connected.Header.Values("X-KKAI-Unreserved"))
	defer ws.Close()
	ws.SetReadDeadline(time.Now().Add(5 * time.Second))
	require.NoError(t, ws.WriteMessage(1, []byte(`{"notes":true,"control":false,"editor":false}`)))
	_, msg, e := ws.ReadMessage()
	require.NoError(t, e)
	require.JSONEq(t, `{"kind":"ready"}`, string(msg))
	_, busy := dial("600")
	assert.Equal(t, 409, busy.StatusCode)
	assert.Empty(t, busy.Header.Values("X-KKAI-Unreserved"))
	_, duplicate := dial("601")
	assert.Equal(t, 409, duplicate.StatusCode)
	assert.Empty(t, duplicate.Header.Values("X-KKAI-Unreserved"))
	cooldown.Store(true)
	_, retry := dial("600")
	assert.Equal(t, 503, retry.StatusCode)
	assert.Empty(t, retry.Header.Values("X-KKAI-Unreserved"))
	cooldown.Store(false)
	require.NoError(t, ws.WriteMessage(1, []byte(`{"text":"check"}`)))
	_, msg, e = ws.ReadMessage()
	require.NoError(t, e)
	assert.Contains(t, string(msg), "computer.text")
	ws.Close()
	var r model.SkydiveSession
	require.Eventually(t, func() bool { return model.DB.Where("id = ?", id).First(&r).Error == nil && r.Closed }, 3*time.Second, 10*time.Millisecond)
	assert.Equal(t, 200, check("sessions/"+id, "skyKey"))
	assert.Equal(t, 404, check("sessions/"+id, "otherKey"))
	t.Setenv("KKAI_SKYDIVE_TOKEN_ID", "")
	assert.Equal(t, 404, check("config", "skyKey"))
	assert.Equal(t, 200, check("sessions/"+id, "skyKey"))
	require.NoError(t, model.DB.First(&u, u.Id).Error)
	assert.EqualValues(t, 2000-r.Charged, u.Quota)
	assert.Equal(t, int((r.UsedMS+999)/1000)*10, r.Charged)
}

func TestSkydiveLastReceipt(t *testing.T) {
	setupRelayRouterTestDB(t)
	require.NoError(t, i18n.Init())
	t.Setenv("KKAI_SKYDIVE_GROUP", "default")
	t.Setenv("KKAI_SKYDIVE_RECOVERY", "")
	require.NoError(t, model.DB.AutoMigrate(&model.SkydiveSession{}, &model.Log{}))
	owner := model.User{Status: common.UserStatusEnabled, Group: "default", Username: "last-second", Quota: 600}
	require.NoError(t, model.DB.Create(&owner).Error)
	key := model.Token{Key: "lastReceipt", UserId: owner.Id, Status: common.TokenStatusEnabled, ExpiredTime: time.Now().Add(time.Hour).Unix(), ModelLimitsEnabled: true, ModelLimits: "skydive", RemainQuota: 600}
	require.NoError(t, model.DB.Create(&key).Error)
	id := uuid.NewString()
	require.NoError(t, model.ReserveSkydive(t.Context(), id, owner.Id, key.Id, 600, model.SkydiveScope{UserGroup: owner.Group, Key: key.Key}))
	_, changed, err := model.FinishSkydive(t.Context(), id, 60000)
	require.NoError(t, err)
	require.True(t, changed)
	router := gin.New()
	SetRelayRouter(router)
	get := func(path string, created ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "/v1/skydive/"+path, nil)
		r.Header.Set("Authorization", "Bearer sk-lastReceipt")
		for _, value := range created {
			r.Header.Add("X-KKAI-Receipt-Created", value)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w
	}
	require.Equal(t, 401, get("config").Code)
	path := "sessions/" + id
	old := strconv.FormatInt(time.Now().Unix()-180, 10)
	response := get(path, old)
	require.Equal(t, 200, response.Code)
	assert.Empty(t, response.Header().Values("X-KKAI-Unreserved"))
	require.Equal(t, "no-store", response.Header().Get("Cache-Control"))
	require.JSONEq(t, `{"id":"`+id+`","closed":true,"quota_per_minute":600,"used_ms":60000,"charged_quota":600}`, response.Body.String())
	missingID := uuid.NewString()
	missing := "sessions/" + missingID
	for _, values := range [][]string{
		nil, {""}, {"0"}, {"-1"}, {"+1"}, {"0" + old}, {"invalid"}, {"9223372036854775808"},
		{old, old}, {old + ", " + old}, {strconv.FormatInt(time.Now().Unix()-120, 10)}, {strconv.FormatInt(time.Now().Unix()+60, 10)},
	} {
		r := get(missing, values...)
		require.Equal(t, 404, r.Code)
		assert.Empty(t, r.Header().Values("X-KKAI-Unreserved"), "created=%q", values)
	}
	absent := get(missing, old)
	require.Equal(t, 404, absent.Code)
	assert.Equal(t, []string{missingID}, absent.Header().Values("X-KKAI-Unreserved"))
	assert.Equal(t, "no-store", absent.Header().Get("Cache-Control"))
	// Another key's receipt must be indistinguishable from a missing ID.
	other := model.Token{Key: "otherReceipt", UserId: owner.Id, Status: common.TokenStatusEnabled, ExpiredTime: time.Now().Add(time.Hour).Unix(), ModelLimitsEnabled: true, ModelLimits: "skydive", RemainQuota: 600}
	require.NoError(t, model.DB.Create(&other).Error)
	foreignID := uuid.NewString()
	require.NoError(t, model.DB.Create(&model.SkydiveSession{ID: foreignID, UserID: owner.Id, TokenID: other.Id, PerMinute: 600}).Error)
	foreign := get("sessions/"+foreignID, old)
	require.Equal(t, absent.Code, foreign.Code)
	assert.Equal(t, absent.Body.String(), foreign.Body.String())
	assert.Equal(t, []string{foreignID}, foreign.Header().Values("X-KKAI-Unreserved"))
	require.Equal(t, 403, get(path+"?extra=1").Code)
	update := func(data map[string]any) {
		require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", key.Id).Updates(data).Error)
	}
	update(map[string]any{"status": common.TokenStatusExhausted})
	require.Equal(t, 200, get(path).Code)
	update(map[string]any{"model_limits_enabled": true, "model_limits": "other"})
	require.Equal(t, 403, get(path).Code)
	update(map[string]any{"model_limits_enabled": false, "expired_time": 1})
	require.Equal(t, 403, get(path).Code)
	update(map[string]any{"expired_time": -1, "status": common.TokenStatusDisabled})
	require.Equal(t, 401, get(path).Code)
	update(map[string]any{"status": common.TokenStatusEnabled, "tenant_id": 55})
	require.Equal(t, 403, get(path).Code)
	update(map[string]any{"tenant_id": 0})
	t.Setenv("KKAI_SKYDIVE_GROUP", "different")
	denied := get(missing, old)
	require.Equal(t, 403, denied.Code)
	assert.Empty(t, denied.Header().Values("X-KKAI-Unreserved"))
	t.Setenv("KKAI_SKYDIVE_GROUP", "default")
	require.NoError(t, model.DB.Migrator().DropTable(&model.SkydiveSession{}))
	unavailable := get(missing, old)
	require.Equal(t, 503, unavailable.Code)
	assert.Empty(t, unavailable.Header().Values("X-KKAI-Unreserved"))
}
