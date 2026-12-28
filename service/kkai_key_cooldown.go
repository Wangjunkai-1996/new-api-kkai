package service

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/gin-gonic/gin"
)

const (
	kkaiPolicyKeyCooldownKeyPrefix   = "kkai:policy:key-cooldown:v4:"
	kkaiPolicyKeyCooldownScopeDomain = "kkai-key-cooldown-scope-v4"
	kkaiPolicyKeyCooldownEventDomain = "kkai-key-cooldown-event-v1"
	kkaiPolicyKeyCooldownTimeout     = 150 * time.Millisecond
	kkaiPolicyKeyCooldownMaxStrike   = 1
	kkaiPolicyKeyCooldownMaxSeconds  = 3600
)

var kkaiPolicyEmergencyCooldowns = struct {
	sync.Mutex
	blockedUntil map[string]time.Time
	lastSweep    time.Time
}{blockedUntil: make(map[string]time.Time)}

type KKAIPolicyKeyCooldownState struct {
	Blocked      bool
	RetryAfter   int
	Strike       int
	BlockedUntil int64
}

type KKAIPolicyKeyCooldownStore interface {
	Check(context.Context, string) (KKAIPolicyKeyCooldownState, error)
	Record(context.Context, string, string, int) (KKAIPolicyKeyCooldownState, error)
}

func KKAIPolicyClientSessionID(c *gin.Context) string {
	if c == nil || c.Request == nil {
		return ""
	}
	for _, name := range []string{"session-id", "session_id", "conversation_id", "X-Session-Id", "X-OpenCode-Session", "X-Conversation-ID", "X-Claude-Code-Session-Id"} {
		value := strings.TrimSpace(c.GetHeader(name))
		if value == "" || len(value) > 255 || !utf8.ValidString(value) {
			continue
		}
		valid := true
		for _, char := range value {
			if char < 0x20 || char == 0x7f {
				valid = false
				break
			}
		}
		if valid {
			return value
		}
	}
	return ""
}

func KKAIPolicyKeyCooldownRedisKey(c *gin.Context) (string, bool) {
	if c == nil {
		return "", false
	}
	userID := common.GetContextKeyInt(c, constant.ContextKeyUserId)
	tokenID := common.GetContextKeyInt(c, constant.ContextKeyTokenId)
	if userID <= 0 || tokenID <= 0 {
		return "", false
	}
	// Both scopes share a Redis Cluster slot. Conversation headers are
	// forwarded for attribution only and never participate in these keys.
	user := common.GenerateHMAC(fmt.Sprintf("%s\x00user\x00%d", kkaiPolicyKeyCooldownScopeDomain, userID))
	token := common.GenerateHMAC(fmt.Sprintf("%s\x00token\x00%d\x00%d", kkaiPolicyKeyCooldownScopeDomain, userID, tokenID))
	return kkaiPolicyKeyCooldownKeyPrefix + "{" + user + "}:" + token, true
}

func userCooldownKey(key string) string {
	scope, _, _ := strings.Cut(key, "}:")
	return scope + "}:all"
}

func KKAIPolicyKeyCooldownEventDigest(eventID string) (string, bool) {
	eventID = strings.TrimSpace(eventID)
	if eventID == "" {
		return "", false
	}
	return common.GenerateHMAC(kkaiPolicyKeyCooldownEventDomain + "\x00event_id\x00" + eventID), true
}

func RecordKKAIPolicyKeyCooldown(c *gin.Context, store KKAIPolicyKeyCooldownStore, eventID string) (KKAIPolicyKeyCooldownState, error) {
	parent := context.Background()
	if c != nil && c.Request != nil {
		parent = context.WithoutCancel(c.Request.Context())
	}
	return recordKKAIPolicyKeyCooldown(parent, c, store, eventID, 60)
}

func recordKKAIPolicyKeyCooldown(parent context.Context, c *gin.Context, store KKAIPolicyKeyCooldownStore, eventID string, seconds int) (KKAIPolicyKeyCooldownState, error) {
	if c == nil {
		return KKAIPolicyKeyCooldownState{}, nil
	}
	key, ok := KKAIPolicyKeyCooldownRedisKey(c)
	if !ok {
		return KKAIPolicyKeyCooldownState{}, nil
	}
	if store == nil {
		return KKAIPolicyKeyCooldownState{}, ErrKKAIPolicyKeyCooldownUnavailable
	}
	eventDigest, ok := KKAIPolicyKeyCooldownEventDigest(eventID)
	if !ok {
		return KKAIPolicyKeyCooldownState{}, ErrKKAIPolicyKeyCooldownInvalidEvent
	}
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, kkaiPolicyKeyCooldownTimeout)
	defer cancel()
	return store.Record(ctx, key, eventDigest, seconds)
}

// RecordKKAIPolicyEmergencyKeyCooldown applies a one-minute process-local
// fallback for the same API key when Redis cannot record the cooldown.
func RecordKKAIPolicyEmergencyKeyCooldown(c *gin.Context, now time.Time) KKAIPolicyKeyCooldownState {
	return recordEmergencyCooldown(c, now, 60)
}

func recordEmergencyCooldown(c *gin.Context, now time.Time, seconds int) KKAIPolicyKeyCooldownState {
	if c == nil {
		return KKAIPolicyKeyCooldownState{}
	}
	key, ok := KKAIPolicyKeyCooldownRedisKey(c)
	if !ok {
		return KKAIPolicyKeyCooldownState{}
	}
	if now.IsZero() {
		now = time.Now()
	}
	if seconds > 60 {
		key = userCooldownKey(key)
	}
	blockedUntil := now.Add(time.Duration(seconds) * time.Second)

	kkaiPolicyEmergencyCooldowns.Lock()
	sweepExpiredKKAIPolicyEmergencyCooldowns(now)
	if existing := kkaiPolicyEmergencyCooldowns.blockedUntil[key]; existing.After(blockedUntil) {
		blockedUntil = existing
	} else {
		kkaiPolicyEmergencyCooldowns.blockedUntil[key] = blockedUntil
	}
	kkaiPolicyEmergencyCooldowns.Unlock()

	return kkaiPolicyEmergencyCooldownState(blockedUntil, now)
}

func CheckKKAIPolicyEmergencyKeyCooldown(key string, now time.Time) KKAIPolicyKeyCooldownState {
	if key == "" {
		return KKAIPolicyKeyCooldownState{}
	}
	if now.IsZero() {
		now = time.Now()
	}
	kkaiPolicyEmergencyCooldowns.Lock()
	sweepExpiredKKAIPolicyEmergencyCooldowns(now)
	blockedUntil, ok := kkaiPolicyEmergencyCooldowns.blockedUntil[key]
	if userUntil := kkaiPolicyEmergencyCooldowns.blockedUntil[userCooldownKey(key)]; userUntil.After(now) && userUntil.After(blockedUntil) {
		blockedUntil, ok = userUntil, true
	}
	if ok && !blockedUntil.After(now) {
		delete(kkaiPolicyEmergencyCooldowns.blockedUntil, key)
		ok = false
	}
	kkaiPolicyEmergencyCooldowns.Unlock()
	if !ok {
		return KKAIPolicyKeyCooldownState{}
	}
	return kkaiPolicyEmergencyCooldownState(blockedUntil, now)
}

func sweepExpiredKKAIPolicyEmergencyCooldowns(now time.Time) {
	if !kkaiPolicyEmergencyCooldowns.lastSweep.IsZero() &&
		now.Sub(kkaiPolicyEmergencyCooldowns.lastSweep) < time.Minute {
		return
	}
	for key, blockedUntil := range kkaiPolicyEmergencyCooldowns.blockedUntil {
		if !blockedUntil.After(now) {
			delete(kkaiPolicyEmergencyCooldowns.blockedUntil, key)
		}
	}
	kkaiPolicyEmergencyCooldowns.lastSweep = now
}

func kkaiPolicyEmergencyCooldownState(blockedUntil time.Time, now time.Time) KKAIPolicyKeyCooldownState {
	retryAfter := int((blockedUntil.Sub(now) + time.Second - 1) / time.Second)
	if retryAfter < 1 {
		retryAfter = 1
	}
	return KKAIPolicyKeyCooldownState{
		Blocked:      true,
		RetryAfter:   retryAfter,
		BlockedUntil: blockedUntil.UnixMilli(),
	}
}

func KKAIPolicyDefaultKeyCooldownStore() KKAIPolicyKeyCooldownStore {
	if !common.RedisEnabled || common.RDB == nil {
		return nil
	}
	return NewRedisKKAIPolicyKeyCooldownStore(common.RDB)
}
