package relay

import (
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/gin-gonic/gin"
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

// Parse one bounded product at the start of the UA. The release is part of
// the identity, not a capability list. Routing also requires authenticated
// scope, real Responses metadata and a matching, eligible failed step.
var responsesRelease = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z]+([.-][0-9A-Za-z]+)*)?(\+[0-9A-Za-z]+([.-][0-9A-Za-z]+)*)?$`)
var responsesLogVersion = regexp.MustCompile(`^[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}(-(alpha|beta|rc)\.[0-9]{1,3}(\.[0-9]{1,3})?)?$`)

type responsesClientCheck struct {
	version, identity, reason string
	uaClass, originClass      string
	requestOK                 bool
}

func inspectResponsesClient(h http.Header) responsesClientCheck {
	id := h.Get("X-Client-Request-Id")
	c := responsesClientCheck{version: "other", uaClass: "parsed", originClass: "matched",
		requestOK: len(h.Values("X-Client-Request-Id")) == 1 && id != "" && len(id) <= 256 && strings.TrimSpace(id) == id}
	origin := h.Get("Originator")
	product, rest, hasVersion := strings.Cut(h.Get("User-Agent"), "/")
	version, _, _ := strings.Cut(rest, " ")
	switch {
	case len(h.Values("User-Agent")) == 0:
		c.uaClass, c.version, c.reason = "missing", "missing", "ua_missing"
	case len(h.Values("User-Agent")) != 1:
		c.uaClass, c.reason = "multiple", "ua_multiple"
	case !hasVersion || product == "" || len(product) > 128 || strings.TrimSpace(product) != product || strings.ContainsAny(product, "\t\r\n"):
		c.uaClass, c.reason = "product_format", "product_format"
	case len(version) > 64 || !responsesRelease.MatchString(version):
		c.uaClass, c.reason = "version_format", "version"
	case responsesLogVersion.MatchString(version):
		c.version = version // never log arbitrary pre-release or build labels
	}
	switch {
	case len(h.Values("Originator")) == 0:
		c.originClass, c.reason = "missing", "origin"
	case len(h.Values("Originator")) != 1:
		c.originClass, c.reason = "multiple", "origin"
	case origin == "" || len(origin) > 128 || strings.TrimSpace(origin) != origin || strings.ContainsAny(origin, "/\t\r\n"):
		c.originClass, c.reason = "invalid", "origin"
	case c.reason == "" && origin != product:
		// Accept only formatting differences in the same ASCII product name.
		if !asciiProductEqual(origin, product) {
			c.originClass, c.reason = "mismatch", "product"
		} else {
			c.originClass = "normalized"
		}
	}
	if c.reason == "" && !c.requestOK {
		c.reason = "request_id"
	}
	if c.reason == "" {
		c.reason = "eligible"
		c.identity = common.GenerateHMAC("responses-first503-client:" + origin + "/" + version + ":" + id)
	}
	return c
}

func asciiProductEqual(a, b string) bool {
	for _, s := range []string{a, b} {
		for i := 0; i < len(s); i++ {
			if s[i] < 32 || s[i] > 126 {
				return false
			}
		}
	}
	return strings.EqualFold(strings.Join(strings.Fields(a), " "), strings.Join(strings.Fields(b), " "))
}

// Missing or inconsistent turn evidence cannot be repaired using a request
// ID: a single app-server can reuse that ID for multiple turns.
func inspectResponsesTurn(c *gin.Context) (string, string) {
	h := c.Request.Header
	if len(h.Values("X-Codex-Turn-Metadata")) == 0 {
		return "", "missing"
	}
	if len(h.Values("X-Codex-Turn-Metadata")) != 1 {
		return "", "multiple"
	}
	var meta struct {
		responsesTurn
		Kind string `json:"request_kind"`
	}
	raw := h.Get("X-Codex-Turn-Metadata")
	if len(raw) > 8192 || common.UnmarshalJsonStr(raw, &meta) != nil || meta.Kind != "turn" || meta.Turn == "" {
		return "", "invalid"
	}
	if len(h.Values("Session-Id")) != 1 || len(h.Values("Thread-Id")) != 1 || meta.Session != h.Get("Session-Id") || meta.Thread != h.Get("Thread-Id") {
		return "", "scope"
	}
	key := meta.key(c)
	if key == "" {
		return "", "invalid"
	}
	return key, "valid"
}
