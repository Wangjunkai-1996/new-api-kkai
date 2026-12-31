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
	"github.com/redis/go-redis/v9"
)

// This hint selects a transport, never an execution. In particular a signed
// rejection leaves no step record; an interrupted tool request keeps its block.
// Don't turn either of those into a replay permission for a cold socket.
const wsQuietBlock = wsRetryBlocked + ":no-output:"

type first503Attempt struct {
	scope, turn, client, exclusion string
	generation                     string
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

// Match the whole Originator prefix, including spaces in a desktop host's
// display name. Never scan arbitrary UA suffixes for a supported version.
func first503Client(h http.Header) (string, string) {
	origin := h.Get("Originator")
	if len(h.Values("Originator")) != 1 || origin == "" || len(origin) > 128 || strings.TrimSpace(origin) != origin || strings.ContainsAny(origin, "/\t\r\n") {
		return "", "origin"
	}
	suffix, ok := strings.CutPrefix(h.Get("User-Agent"), origin+"/")
	if len(h.Values("User-Agent")) != 1 || !ok {
		return "", "product"
	}
	version, _, _ := strings.Cut(suffix, " ")
	switch version {
	case "0.177.3", "0.180.0-alpha.5.1", "0.180.0":
	default:
		return "", "version"
	}
	id := h.Get("X-Client-Request-Id")
	if len(h.Values("X-Client-Request-Id")) != 1 || id == "" || len(id) > 256 || strings.TrimSpace(id) != id {
		return "", "request_id"
	}
	return common.GenerateHMAC("responses-first503-client:" + origin + "/" + version + ":" + id), "eligible"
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
	if c.Request == nil || first503Mode() == "off" {
		return nil
	}
	turn := meta.key(c)
	if turn == "" {
		return nil
	}
	h := c.Request.Header
	a := &first503Attempt{scope: first503Scope(c, meta), turn: turn, generation: common.GenerateHMAC(owner)}
	a.client, a.exclusion = first503Client(h)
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
 -- A normal HTTP request without a WS predecessor has nothing to fence.
 if not prev and ARGV[4]~='1' then return 0 end
 local follow=redis.call('HGET',KEYS[3],'follow')
 redis.call('DEL',KEYS[4])
 redis.call('HDEL',KEYS[3],'follow')
 local generation=ARGV[6]
 local busy=redis.call('EXISTS',KEYS[5])==1
 if prev and string.match(prev,'^ws:step:%x+$') then
   local active=redis.call('GETRANGE',prev,0,#ARGV[7]-1)
   if active==ARGV[7] then
     redis.call('SET',KEYS[5],'1','PX',ARGV[3])
     busy=true
   end
 end
 if busy then generation='busy' end
 redis.call('HSET',KEYS[3],'generation',generation,'step',KEYS[1])
 redis.call('PEXPIRE',KEYS[3],ARGV[2])
 if not follow then return 0 end
 if follow~=KEYS[1] then return 1 end
 return 2
end
local tracked,follow=pcall(begin)
local function claim()
if KEYS[1]==KEYS[2] then
 if redis.call('SET',KEYS[1],ARGV[1],'NX','PX',ARGV[2]) then return 1 end
 return 0
end
` + claimResponsesTurn + `
end
return {claim(),tracked and follow or -1}`

func (step *wsRetryStep) claimWithFirst503(ctx context.Context) (bool, error) {
	a := step.first503
	legacy := step.turnKey
	if legacy == "" {
		legacy = step.key
	}
	result, err := step.redis.Eval(ctx, first503Guard, []string{step.key, legacy, a.scope, a.scope + ":offer", a.scope + ":busy"},
		step.owner, wsClaimTTL.Milliseconds(), wsTakeoverTTL.Milliseconds(), step.ws, step.hintClient, a.generation, wsRetryPending).Int64Slice()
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
	if a == nil || step.redis == nil {
		if first503Mode() != "off" {
			step.logFirst503("skip_untracked")
		}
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
	if kind == "signed" {
		if step.obs.published != "released" || step.recoveryClaim != "" || step.uncertain {
			step.logFirst503("skip_release")
			return nil
		}
		if step.tools {
			kind = "tools"
		}
	} else if step.receiptAge >= wsTakeoverTTL {
		step.logFirst503("skip_age")
		return nil
	} else if !strings.HasPrefix(expected, wsQuietBlock) {
		step.logFirst503("skip_receipt")
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	mode := first503Mode()
	if mode == "off" {
		return nil
	}
	record := strings.Join([]string{kind, a.turn, a.client, step.key, expected, mode}, "|")
	outcome, err := step.redis.Eval(ctx, first503Offer, []string{step.key, a.scope, a.scope + ":offer", "ws:first503:once:" + step.key},
		a.generation, expected, record, responsesHintTTL.Milliseconds(), wsTakeoverTTL.Milliseconds()).Text()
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
if redis.call('HGET',KEYS[2],'step')~=KEYS[3] then return 0 end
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

func consumeFirst503(c *gin.Context) bool {
	mode := first503Mode()
	if mode == "off" || !common.RedisEnabled || common.RDB == nil {
		return false
	}
	turn := handshakeTurn(c)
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
	client, reason := first503Client(h)
	if turn != fields[1] {
		step.logFirst503("other_turn")
		return false
	}
	if client == "" {
		step.logFirst503("retry_" + reason)
		return false
	}
	if client != fields[2] {
		step.logFirst503("other_client")
		return false
	}
	live := first503Enabled(mode, kind) && first503Enabled(fields[5], kind)
	ok, err := common.RDB.Eval(ctx, first503Consume, []string{offer, scope, step.key}, value, expected, responsesHintTTL.Milliseconds(), wsTakeoverTTL.Milliseconds(), live).Bool()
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
