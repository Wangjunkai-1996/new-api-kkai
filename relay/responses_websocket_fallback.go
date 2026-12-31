package relay

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

// A handshake has no model or input. It can change transport only, never
// acquire the right to run the step. Require an actual matching create first.
const responsesHintTTL = 15 * time.Second

type responsesTurn struct {
	Session string `json:"session_id"`
	Thread  string `json:"thread_id"`
	Turn    string `json:"turn_id"`
}

func (m responsesTurn) key(c *gin.Context) string {
	user, token := c.GetInt("id"), c.GetInt("token_id")
	if user <= 0 || token <= 0 || m.Session == "" || m.Thread == "" || m.Turn == "" || len(m.Session) > 256 || len(m.Thread) > 256 || len(m.Turn) > 256 {
		return ""
	}
	b, err := common.Marshal([]any{c.GetInt64(string(constant.ContextKeyTenantID)), user, token, m.Session, m.Thread, m.Turn})
	if err != nil {
		return ""
	}
	return "ws:turn:" + common.GenerateHMAC(string(b))
}

func responsesFastFallback() bool {
	return common.RedisEnabled && common.RDB != nil && common.GetEnvOrDefaultBool("KKAI_RESPONSES_FAST_FALLBACK", false)
}

// The app-server uses its host application's name as originator. Match the
// actual protocol version and the echoed request identity on both handshakes.
func fallbackClient(c *gin.Context) string {
	if c.Request == nil || !responsesFastFallback() {
		return ""
	}
	client := inspectResponsesClient(c.Request.Header)
	if !client.allowed {
		return ""
	}
	return client.identity
}

// Keep the live allowlist and the passive handshake checks identical. Only
// fallbackClient may return an identity to the transport selection path.
type responsesClientCheck struct {
	version, identity            string
	allowed, originOK, requestOK bool
}

func inspectResponsesClient(h http.Header) responsesClientCheck {
	var check responsesClientCheck
	product, _, _ := strings.Cut(h.Get("User-Agent"), " ")
	origin, version, ok := strings.Cut(product, "/")
	if ok && len(h.Values("User-Agent")) == 1 {
		check.version = version
		check.allowed = version == "0.177.3" || version == "0.180.0-alpha.5.1"
		check.originOK = origin != "" && len(h.Values("Originator")) == 1 && origin == h.Get("Originator")
	}
	id := h.Get("X-Client-Request-Id")
	check.requestOK = len(h.Values("X-Client-Request-Id")) == 1 && id != "" && len(id) <= 256 && strings.TrimSpace(id) == id
	if check.originOK && check.requestOK {
		check.identity = common.GenerateHMAC("responses-handshake:" + product + ":" + id)
	}
	return check
}

func handshakeTurn(c *gin.Context) string {
	h := c.Request.Header
	for _, key := range []string{"Session-Id", "Thread-Id", "X-Codex-Turn-Metadata"} {
		if len(h.Values(key)) != 1 {
			return ""
		}
	}
	var meta struct {
		responsesTurn
		Kind string `json:"request_kind"`
	}
	raw := h.Get("X-Codex-Turn-Metadata")
	if len(raw) > 8192 || common.UnmarshalJsonStr(raw, &meta) != nil || meta.Kind != "turn" ||
		meta.Session != h.Get("Session-Id") || meta.Thread != h.Get("Thread-Id") {
		return ""
	}
	return meta.key(c)
}

// Track the first WS step and veto any second step in this turn. A tool
// batch, parallel model or later user input cannot inherit a pending hint.
// Never rebuild missing turn evidence from a duplicate request.
const claimResponsesTurn = `local claimed=redis.call('SET',KEYS[1],ARGV[1],'NX','PX',ARGV[2])
local turn=redis.pcall('GET',KEYS[2])
if not turn and claimed then
 local marker=ARGV[4]=='1' and KEYS[1] or 'multiple'
 redis.pcall('SET',KEYS[2],marker,'PX',ARGV[3])
elseif type(turn)=='string' and turn~='multiple' and turn~=KEYS[1] then
 local prefix=KEYS[1]..'|'..ARGV[5]..'|'
 if ARGV[4]~='1' or string.sub(turn,1,string.len(prefix))~=prefix then
  redis.call('DEL',KEYS[2])
  redis.pcall('SET',KEYS[2],'multiple','PX',ARGV[3])
 end
end
if claimed then return 1 end
return 0`

func (step *wsRetryStep) offerHTTP(ctx context.Context, value string) {
	if !step.ws || step.tools || step.hintClient == "" || step.turnKey == "" || step.redis == nil || len(step.input) == 0 {
		return
	}
	last, _ := step.input[len(step.input)-1].(map[string]any)
	if last["role"] != "user" || last["call_id"] != nil || (last["type"] != nil && last["type"] != "message") {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	const offer = `if redis.call('GET',KEYS[2])~=KEYS[1] or redis.call('GET',KEYS[1])~=ARGV[1] then return 0 end
local left=redis.call('PTTL',KEYS[1])-tonumber(ARGV[2])
if left<tonumber(ARGV[3]) then return 0 end
redis.call('SET',KEYS[2],KEYS[1]..'|'..ARGV[4]..'|'..ARGV[1],'PX',ARGV[3])
return 1`
	ok, err := step.redis.Eval(ctx, offer, []string{step.key, step.turnKey}, value, (wsClaimTTL - wsTakeoverTTL).Milliseconds(), responsesHintTTL.Milliseconds(), step.hintClient).Bool()
	if err == nil && ok {
		step.logRetry("ws", "http_hint_ready")
	}
}

// ConsumeResponsesHTTPHint runs after token authentication and before Upgrade.
// Redis trouble, a concurrent takeover, missing evidence or an unknown client
// leaves the normal WS route available. POST still needs a full, atomic claim.
func ConsumeResponsesHTTPHint(c *gin.Context) bool {
	if c.Request.Method != http.MethodGet || !websocket.IsWebSocketUpgrade(c.Request) {
		return false
	}
	if consumeFirst503(c) {
		return true
	}
	client := fallbackClient(c)
	if client == "" {
		return false
	}
	turn := handshakeTurn(c)
	if turn == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 100*time.Millisecond)
	defer cancel()
	marker, err := common.RDB.Get(ctx, turn).Result()
	if err != nil {
		return false
	}
	key, rest, ok := strings.Cut(marker, "|")
	if !ok || !strings.HasPrefix(key, "ws:step:") || len(key) != len("ws:step:")+64 {
		return false
	}
	id, value, ok := strings.Cut(rest, "|")
	if !ok || id != client || !(strings.HasPrefix(value, wsInterrupted) || strings.HasPrefix(value, wsDeltaProof+wsInterrupted)) {
		return false
	}
	const consume = `if redis.call('GET',KEYS[2])~=ARGV[1] or redis.call('GET',KEYS[1])~=ARGV[2] then return 0 end
local hint=redis.call('PTTL',KEYS[2])
local claim=redis.call('PTTL',KEYS[1])
if hint<=0 or hint>tonumber(ARGV[4]) or claim<=tonumber(ARGV[3]) or claim>tonumber(ARGV[5]) then return 0 end
return redis.call('DEL',KEYS[2])`
	hit, err := common.RDB.Eval(ctx, consume, []string{key, turn}, marker, value, (wsClaimTTL - wsTakeoverTTL).Milliseconds(), responsesHintTTL.Milliseconds(), wsClaimTTL.Milliseconds()).Bool()
	if err != nil || !hit {
		return false
	}
	(&wsRetryStep{key: key}).logRetry("ws", "http_hint_consumed")
	return true
}
