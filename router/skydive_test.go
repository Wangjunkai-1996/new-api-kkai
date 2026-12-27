package router

import (
	"bufio"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestSkydiveKeyToReceipt(t *testing.T) {
	setupRelayRouterTestDB(t)
	require.NoError(t, i18n.Init())
	require.NoError(t, model.DB.AutoMigrate(&model.SkydiveSession{}, &model.Log{}, &model.QuotaData{}))
	u := model.User{Username: "sky", Status: common.UserStatusEnabled, Group: "default", Quota: 2000}
	require.NoError(t, model.DB.Create(&u).Error)
	for _, k := range []string{"skyKey", "otherKey", "blockedKey"} {
		require.NoError(t, model.DB.Create(&model.Token{UserId: u.Id, Key: k, Status: common.TokenStatusEnabled, ExpiredTime: -1, RemainQuota: 1500, ModelLimitsEnabled: k == "blockedKey", ModelLimits: "text"}).Error)
	}
	o := gin.New()
	SetRelayRouter(o)
	api := httptest.NewServer(o)
	defer api.Close()
	var online atomic.Bool
	lease := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer server-test", r.Header.Get("Authorization"))
		d, err := bufio.NewReader(r.Body).ReadString('}')
		assert.NoError(t, err)
		if strings.Contains(d, "probe") {
			if online.Load() {
				w.Header().Set("X-KKAI-Skydive", "lease-v1")
			}
			w.WriteHeader(204)
			return
		}
		assert.Contains(t, d, "offer")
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
		return w.Code
	}
	t.Setenv("KKAI_SKYDIVE_GROUP", "")
	assert.Equal(t, 404, check("config", "skyKey"))
	py, err := exec.LookPath("python3")
	require.NoError(t, err)
	f := filepath.Join(t.TempDir(), "test.py")
	require.NoError(t, os.WriteFile(f, []byte(`import json,sys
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
	assert.Equal(t, 403, check("config", "blockedKey"))
	require.Equal(t, 503, check("config", "skyKey"))
	online.Store(true)
	t.Setenv("KKAI_SKYDIVE_WORKER", f+".missing")
	require.Equal(t, 503, check("config", "skyKey"))
	t.Setenv("KKAI_SKYDIVE_WORKER", f)
	require.Equal(t, 200, check("config", "skyKey"))
	id := uuid.NewString()
	dial := func(price string, profiles ...string) (*websocket.Conn, int) {
		header := http.Header{}
		header.Set("Authorization", "Bearer sk-skyKey")
		header.Set("Idempotency-Key", id)
		header.Set("X-KKAI-Quota-Per-Minute", price)
		for _, profile := range profiles {
			header.Add("X-KKAI-Client", profile)
		}
		ws, res, e := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(api.URL, "http")+"/v1/skydive/connect", header)
		if e != nil {
			require.NotNil(t, res)
			res.Body.Close()
		}
		return ws, res.StatusCode
	}
	for _, profiles := range [][]string{{"unrecognized"}, {"windows-form-v1", "windows-form-v1"}} {
		_, status := dial("600", profiles...)
		require.Equal(t, 400, status)
	}
	online.Store(false)
	_, unavailable := dial("600")
	require.Equal(t, 503, unavailable)
	online.Store(true)
	var quotesOnly int64
	require.NoError(t, model.DB.Model(&model.SkydiveSession{}).Count(&quotesOnly).Error)
	require.Zero(t, quotesOnly)
	_, status := dial("601")
	assert.Equal(t, 409, status)
	ws, code := dial("600")
	require.Equal(t, 101, code)
	defer ws.Close()
	ws.SetReadDeadline(time.Now().Add(5 * time.Second))
	require.NoError(t, ws.WriteMessage(1, []byte(`{"notes":true,"control":false,"editor":false}`)))
	_, msg, e := ws.ReadMessage()
	require.NoError(t, e)
	require.JSONEq(t, `{"kind":"ready"}`, string(msg))
	_, busy := dial("600")
	assert.Equal(t, 409, busy)
	require.NoError(t, ws.WriteMessage(1, []byte(`{"text":"check"}`)))
	_, msg, e = ws.ReadMessage()
	require.NoError(t, e)
	assert.Contains(t, string(msg), "computer.text")
	ws.Close()
	var r model.SkydiveSession
	require.Eventually(t, func() bool { return model.DB.Where("id = ?", id).First(&r).Error == nil && r.Closed }, 3*time.Second, 10*time.Millisecond)
	assert.Equal(t, 200, check("sessions/"+id, "skyKey"))
	assert.Equal(t, 404, check("sessions/"+id, "otherKey"))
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
	key := model.Token{Key: "lastReceipt", UserId: owner.Id, Status: common.TokenStatusEnabled, ExpiredTime: -1, RemainQuota: 600}
	require.NoError(t, model.DB.Create(&key).Error)
	id := uuid.NewString()
	require.NoError(t, model.ReserveSkydive(t.Context(), id, owner.Id, key.Id, 600))
	_, changed, err := model.FinishSkydive(t.Context(), id, 60000)
	require.NoError(t, err)
	require.True(t, changed)
	router := gin.New()
	SetRelayRouter(router)
	get := func(path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "/v1/skydive/"+path, nil)
		r.Header.Set("Authorization", "Bearer sk-lastReceipt")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w
	}
	require.Equal(t, 401, get("config").Code)
	path := "sessions/" + id
	response := get(path)
	require.Equal(t, 200, response.Code)
	require.Equal(t, "no-store", response.Header().Get("Cache-Control"))
	require.JSONEq(t, `{"id":"`+id+`","closed":true,"quota_per_minute":600,"used_ms":60000,"charged_quota":600}`, response.Body.String())
	require.Equal(t, 404, get("sessions/"+uuid.NewString()).Code)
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
	require.Equal(t, 403, get(path).Code)
}
