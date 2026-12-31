package relay

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/redis/go-redis/v9"
)

// This hint selects a transport, never an execution. In particular a signed
// rejection leaves no step record; an interrupted tool request keeps its block.
// Don't turn either of those into a replay permission for a cold socket.
const wsQuietBlock = wsRetryBlocked + ":no-output:"

type first503Attempt struct {
	scope, turn, client, exclusion string
	generation                     string
	recovery                       bool
}

// Explicit deployment overrides win. The root option works on installations
// without an environment passthrough. Validate on read as well as on update.
func first503Mode() string {
	common.OptionMapRWMutex.RLock()
	mode, ok := common.OptionMap[common.ResponsesFirst503Option]
	common.OptionMapRWMutex.RUnlock()
	if !ok {
		mode = "observe"
	}
	mode = common.GetEnvOrDefaultString("KKAI_RESPONSES_FIRST_503", mode)
	if !common.ValidResponsesFirst503Mode(mode) {
		return "off"
	}
	return mode
}

// Isolate the latest eligible failure by authenticated session and thread.
// Unlike the original upgrade, a create on a reused connection has the current
// turn. The next GET must independently prove that very turn.
func first503Scope(c *gin.Context, m responsesTurn) string {
	m.Turn = "thread"
	k := m.key(c)
	if k == "" {
		return ""
	}
	return "ws:first503:" + common.GenerateHMAC(k)
}

func newFirst503Attempt(c *gin.Context, meta responsesTurn, owner string) *first503Attempt {
	if c.Request == nil || (first503Mode() == "off" && !responsesFastFallback()) {
		return nil
	}
	turn := meta.key(c)
	if turn == "" {
		return nil
	}
	a := &first503Attempt{scope: first503Scope(c, meta), turn: turn, generation: common.GenerateHMAC(owner)}
	// WS frames also run through an internal POST. Only step.ws at final
	// error delivery distinguishes them from ordinary HTTP.
	h := c.Request.Header
	client := inspectResponsesClient(h)
	a.client, a.exclusion = client.identity, client.reason
	if responsesFastFallback() {
		opening, _ := inspectResponsesTurn(c)
		a.recovery = opening == turn
	}
	// A warm socket may lack a turn header. Explicitly conflicting session
	// or thread headers must never be repaired by a client-supplied frame.
	for name, want := range map[string]string{"Session-Id": meta.Session, "Thread-Id": meta.Thread} {
		if values := h.Values(name); len(values) > 1 || len(values) == 1 && values[0] != want {
			a.client, a.exclusion = "", "scope"
		}
	}
	return a
}

// Executed in the same Redis turn as the ordinary claim. A new request,
// including a POST or a different model step, fences any late offer. Only
// opaque authenticated digests are stored. No extra round trip on a healthy
// create. Guard failures never replace the result of the execution claim.
const first503Guard = `
local function begin()
 local prev=redis.call('HGET',KEYS[3],'step')
 -- Keep the verified-recovery veto even for an HTTP-first turn.
 if not prev and ARGV[4]~='1' then
   if ARGV[5]=='1' then redis.call('SET',KEYS[2],'multiple','PX',ARGV[3]) end
   return 0
 end
 local follow=redis.call('HGET',KEYS[3],'follow')
 redis.call('DEL',KEYS[4])
 redis.call('HDEL',KEYS[3],'follow')
 -- Retain the exact owners we displaced. Only their own successful
 -- settlement can remove them. Old boolean keys stay vetoes until expiry.
 if prev and string.match(prev,'^ws:step:%x+$') then
   local prefix=redis.call('GETRANGE',prev,0,#ARGV[8]-1)
   if string.sub(prefix,1,#ARGV[7])==ARGV[7] and prefix~=ARGV[8] then
     local added=redis.pcall('SADD',KEYS[5],redis.call('GET',prev))
     if type(added)=='number' then redis.call('PEXPIRE',KEYS[5],ARGV[2]) end
   end
 end
 -- Verified interruptions also require a single model step in this turn.
 -- This is a veto only; the turn key never stores a transport hint.
 if ARGV[5]=='1' then
   local step=redis.call('GET',KEYS[2])
   if ARGV[4]~='1' or (step and step~=KEYS[1]) then
     redis.call('SET',KEYS[2],'multiple','PX',ARGV[3])
   -- The same script claims the step below. A retry must never
   -- reconstruct an expired or evicted single-step marker.
   elseif not step and redis.call('EXISTS',KEYS[1])==0 then
     redis.call('SET',KEYS[2],KEYS[1],'PX',ARGV[3])
   end
 end
 redis.call('HSET',KEYS[3],'generation',ARGV[6],'step',KEYS[1])
 redis.call('PEXPIRE',KEYS[3],ARGV[2])
 if not follow then return 0 end
 if follow~=KEYS[1] then return 1 end
 return 2
end
local tracked,follow=pcall(begin)
local claimed=redis.call('SET',KEYS[1],ARGV[1],'NX','PX',ARGV[2])
return {claimed and 1 or 0,tracked and follow or -1}`

func (step *wsRetryStep) claimWithFirst503(ctx context.Context) (bool, error) {
	a := step.first503
	keys := []string{step.key, a.turn, a.scope, a.scope + ":offer", a.scope + ":busy"}
	result, err := step.redis.Eval(ctx, first503Guard, keys, step.owner, wsClaimTTL.Milliseconds(),
		wsTakeoverTTL.Milliseconds(), step.ws, responsesFastFallback(), a.generation, wsRetryPending, wsRefusal).Int64Slice()
	if err != nil {
		return false, err
	}
	if len(result) != 2 {
		return false, errors.New("invalid Responses claim result")
	}
	switch result[1] {
	case -1:
		step.first503 = nil
		step.logFirst503("guard_unavailable")
	case 1:
		step.logFirst503("different_after_switch")
	case 2:
		if step.ws {
			step.logFirst503("ws_after_switch")
		} else if step.httpStream {
			step.logFirst503("post_arrived")
		} else {
			step.logFirst503("other_post")
		}
	}
	return result[0] == 1, nil
}

func (step *wsRetryStep) logFirst503(event string) {
	common.SysLog("responses_first503 event=" + event + step.traceFields() + " at_ms=" + strconv.FormatInt(time.Now().UnixMilli(), 10))
}

// A concurrent connection must not validate the shadow decision. Only the
// first create on this specific upgraded socket can confirm the prediction.
const first503ShadowKey = "responses_first503_expected"

func (state *responsesWSCallState) checkFirst503Frame(step *wsRetryStep) {
	if state.first503Expected == "" {
		return
	}
	expected := &wsRetryStep{key: state.first503Expected}
	if step == nil || expected.key != step.key {
		expected.logFirst503("different_step")
		return
	}
	expected.logFirst503("ws_again")
}

const first503Offer = `
if redis.call('HGET',KEYS[2],'generation')~=ARGV[1] then return 'overtaken' end
if redis.call('EXISTS',KEYS[5])==1 then
 local owners=redis.pcall('SCARD',KEYS[5])
 if type(owners)~='number' then return 'untracked_busy' end
 -- A legacy reader can retain a short refusal as a 30-minute owner.
 -- Repair only small sets and never remove an execution lease.
 if owners>32 then return 'busy' end
 for _,v in ipairs(redis.call('SMEMBERS',KEYS[5])) do
   if string.sub(v,1,#ARGV[8])==ARGV[8] then redis.call('SREM',KEYS[5],v) end
 end
 if redis.call('EXISTS',KEYS[5])==1 then return 'busy' end
end
if ARGV[6]=='1' then
 if redis.call('GET',KEYS[6])~=KEYS[1] or redis.call('PTTL',KEYS[6])<=0 then return 'ineligible' end
 if redis.call('PTTL',KEYS[1])<tonumber(ARGV[7]) then return 'too_late' end
end
local current=redis.call('GET',KEYS[1])
if (ARGV[2]=='' and current) or (ARGV[2]~='' and current~=ARGV[2]) then return 'changed' end
if not redis.call('SET',KEYS[4],'1','NX','PX',ARGV[5]) then return 'already_offered' end
redis.call('SET',KEYS[3],ARGV[3],'PX',ARGV[4])
return 'offered'`

type first503Candidate struct {
	step           *wsRetryStep
	kind, expected string
}

// Wait for the final public error. A plugin, cancellation or settlement
// failure can still change a provisional provider refusal before this point.
func (state *responsesWSCallState) first503OnError(ctx context.Context, status int) func() {
	candidate := state.first503
	if candidate == nil || status != http.StatusServiceUnavailable || state.stopRequested.Load() || ctx.Err() != nil {
		return nil
	}
	return candidate.step.offerFirst503(ctx, candidate.kind, candidate.expected)
}

func (step *wsRetryStep) offerFirst503(ctx context.Context, kind, expected string) func() {
	a := step.first503
	if !step.ws || !step.codex {
		return nil
	}
	mode := first503Mode()
	if kind == "recovery" {
		if !responsesFastFallback() || a == nil || !a.recovery || step.tools {
			return nil
		}
		mode = "recovery"
	} else if mode == "off" {
		return nil
	}
	if a == nil || step.redis == nil {
		step.logFirst503("skip_untracked")
		return nil
	}
	if a.client == "" {
		step.logFirst503("skip_" + a.exclusion)
		return nil
	}
	if step.tailCount != 0 || step.compactSummary || step.stopped || step.namedStream || len(step.input) == 0 || ctx.Err() != nil {
		step.logFirst503("skip_shape_or_stop")
		return nil
	}
	switch kind {
	case "signed":
		if step.obs.published != "released" || step.recoveryClaim != "" || step.uncertain {
			step.logFirst503("skip_release")
			return nil
		}
		if step.tools {
			kind = "tools"
		}
	case "recovery":
		last, _ := step.input[len(step.input)-1].(map[string]any)
		// resume already verified the complete input. The script compares
		// the exact receipt again rather than hashing a large input twice.
		if last["role"] != "user" || last["call_id"] != nil || (last["type"] != nil && last["type"] != "message") {
			return nil
		}
	case "regeneration":
		if step.receiptAge >= wsTakeoverTTL {
			step.logFirst503("skip_age")
			return nil
		}
		if !strings.HasPrefix(expected, wsQuietBlock) {
			step.logFirst503("skip_receipt")
			return nil
		}
	default:
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	record := strings.Join([]string{kind, a.turn, a.client, step.key, expected, mode}, "|")
	keys := []string{step.key, a.scope, a.scope + ":offer", "ws:first503:once:" + step.key, a.scope + ":busy", a.turn}
	outcome, err := step.redis.Eval(ctx, first503Offer, keys, a.generation, expected, record,
		responsesHintTTL.Milliseconds(), wsTakeoverTTL.Milliseconds(), kind == "recovery",
		(wsClaimTTL - wsTakeoverTTL + responsesHintTTL).Milliseconds(), wsRefusal).Text()
	if err != nil {
		outcome = "store_error"
	}
	step.logFirst503(kind + "_" + outcome)
	if outcome != "offered" {
		return nil
	}
	// If the socket is lost or stopped before the 503 is written, remove
	// only this exact hint. Never delete another attempt's reservation.
	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		const drop = `if redis.call('GET',KEYS[1])==ARGV[1] then return redis.call('DEL',KEYS[1]) end return 0`
		if err := step.redis.Eval(ctx, drop, []string{a.scope + ":offer"}, record).Err(); err != nil {
			step.logFirst503("withdraw_error")
		} else {
			step.logFirst503("withdrawn")
		}
	}
}

const first503Consume = `
if redis.call('GET',KEYS[1])~=ARGV[1] then return 0 end
local ttl=redis.call('PTTL',KEYS[1])
if ttl<=0 or ttl>tonumber(ARGV[3]) then return 0 end
local current=redis.call('GET',KEYS[3])
redis.call('DEL',KEYS[1])
if (ARGV[2]=='' and current) or (ARGV[2]~='' and current~=ARGV[2]) then return 0 end
if redis.call('HGET',KEYS[2],'step')~=KEYS[3] or redis.call('EXISTS',KEYS[4])==1 then return 0 end
if ARGV[6]=='1' then
 if redis.call('GET',KEYS[5])~=KEYS[3] or redis.call('PTTL',KEYS[5])<=0 then return 0 end
 if redis.call('PTTL',KEYS[3])<=tonumber(ARGV[7]) then return 0 end
end
if ARGV[5]=='1' then
 redis.call('HSET',KEYS[2],'follow',KEYS[3])
 redis.call('PEXPIRE',KEYS[2],ARGV[4])
end
return 1`

// A group may go live only if enabled both when offered and when consumed.
// This also fences old observation hints during a rolling configuration change.
func first503Enabled(mode, kind string) bool {
	if !common.ValidResponsesFirst503Mode(mode) {
		return false
	}
	switch kind {
	case "signed", "tools", "regeneration":
		left, right, _ := strings.Cut(mode, "+")
		return mode == "all" || left == kind || right == kind
	}
	return false
}

// ConsumeResponsesHTTPHint runs after authentication and before the only
// Upgrade. Selecting HTTP never authorizes execution or changes a receipt.
func ConsumeResponsesHTTPHint(c *gin.Context) bool {
	if c.Request.Method != http.MethodGet || !websocket.IsWebSocketUpgrade(c.Request) {
		return false
	}
	c.Set("responses_upgrade_ms", time.Now().UnixMilli())
	mode := first503Mode()
	if (mode == "off" && !responsesFastFallback()) || !common.RedisEnabled || common.RDB == nil {
		return false
	}
	turn, _ := inspectResponsesTurn(c)
	if turn == "" {
		return false
	}
	h := c.Request.Header
	scope := first503Scope(c, responsesTurn{Session: h.Get("Session-Id"), Thread: h.Get("Thread-Id")})
	if scope == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 100*time.Millisecond)
	defer cancel()
	offer := scope + ":offer"
	value, err := common.RDB.Get(ctx, offer).Result()
	if err != nil {
		if !errors.Is(err, redis.Nil) {
			common.SysLog("responses_first503 event=lookup_error")
		}
		return false
	}
	fields := strings.Split(value, "|")
	if len(fields) != 6 || !strings.HasPrefix(fields[3], "ws:step:") || len(fields[3]) != len("ws:step:")+64 {
		return false
	}
	kind, expected := fields[0], fields[4]
	switch kind {
	case "recovery":
		if !responsesFastFallback() || fields[5] != "recovery" || !strings.HasPrefix(strings.TrimPrefix(expected, wsDeltaProof), wsInterrupted) {
			return false
		}
	case "tools", "signed":
		if expected != "" {
			return false
		}
	case "regeneration":
		if !strings.HasPrefix(expected, wsQuietBlock) {
			return false
		}
	default:
		return false
	}
	step := &wsRetryStep{key: fields[3]}
	if mode == "off" && kind != "recovery" {
		return false
	}
	client := inspectResponsesClient(h)
	if turn != fields[1] {
		step.logFirst503("other_turn")
		return false
	}
	if client.identity == "" {
		step.logFirst503("retry_" + client.reason)
		return false
	}
	if client.identity != fields[2] {
		step.logFirst503("other_client")
		return false
	}
	live := kind == "recovery" || (first503Enabled(mode, kind) && first503Enabled(fields[5], kind))
	keys := []string{offer, scope, step.key, scope + ":busy", turn}
	ok, err := common.RDB.Eval(ctx, first503Consume, keys, value, expected, responsesHintTTL.Milliseconds(),
		wsTakeoverTTL.Milliseconds(), live, kind == "recovery", (wsClaimTTL - wsTakeoverTTL).Milliseconds()).Bool()
	if err != nil {
		step.logFirst503("consume_error")
		return false
	}
	if !ok {
		step.logFirst503("stale")
		return false
	}
	if !live {
		c.Set(first503ShadowKey, step.key)
		step.logFirst503(kind + "_would_switch")
		return false
	}
	step.logFirst503(kind + "_switch")
	return true
}
