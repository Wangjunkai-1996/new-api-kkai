package controller

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"
)

// Disabled until billing recovery, a dedicated group and the isolated worker are provisioned.
func skydiveAccess(c *gin.Context) int {
	c.Header("Cache-Control", "no-store")
	group := os.Getenv("KKAI_SKYDIVE_GROUP")
	allowed := os.Getenv("KKAI_SKYDIVE_TOKEN_ID")
	tid, parseErr := strconv.Atoi(allowed)
	rate, err := strconv.Atoi(os.Getenv("KKAI_SKYDIVE_QUOTA_PER_MINUTE"))
	u, e := url.Parse(os.Getenv("KKAI_SKYDIVE_LEASE_URL"))
	if parseErr != nil || tid <= 0 || strconv.Itoa(tid) != allowed || group == service.CustomTokenGroup || service.IsAutoGroup(group) ||
		err != nil || rate < 60 || rate > 1_000_000_000 || group == "" || os.Getenv("KKAI_SKYDIVE_RECOVERY") != "1" || common.BatchUpdateEnabled ||
		e != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "/backend-api/codex/skydive/lease" ||
		!skyServiceConfigured() || !filepath.IsAbs(os.Getenv("KKAI_SKYDIVE_PYTHON")) || !filepath.IsAbs(os.Getenv("KKAI_SKYDIVE_WORKER")) {
		c.AbortWithStatus(404)
		return 0
	}
	if deadline, ok := os.LookupEnv("KKAI_SKYDIVE_ADMISSION_UNTIL"); ok {
		until, parseErr := strconv.ParseInt(deadline, 10, 64)
		now := time.Now().Unix()
		if parseErr != nil || len(deadline) != 10 || strconv.FormatInt(until, 10) != deadline || until <= now || until > now+86400 {
			c.AbortWithStatus(http.StatusNotFound)
			return 0
		}
		c.Set("skydive_until", until)
		c.Set("skydive_token_id", tid)
	}
	rawLimits, _ := c.Get("token_model_limit")
	limits, _ := rawLimits.(map[string]bool)
	limited := c.GetBool("token_model_limit_enabled")
	modelsAllowed := limited && len(limits) == 1 && limits["skydive"]
	if c.GetInt64("skydive_until") != 0 {
		modelsAllowed = !limited || limits["skydive"]
	}
	if c.GetInt("id") < 1 || c.GetInt("token_id") != tid || c.Request.URL.RawQuery != "" ||
		common.GetContextKeyInt64(c, constant.ContextKeyUserTenantID) != model.PlatformTenantID ||
		common.GetContextKeyString(c, constant.ContextKeyUsingGroup) != group ||
		!modelsAllowed || c.GetBool("token_unlimited_quota") {
		c.AbortWithStatus(403)
		return 0
	}
	return rate
}

func skyScope(c *gin.Context) model.SkydiveScope {
	return model.SkydiveScope{
		UserGroup:  common.GetContextKeyString(c, constant.ContextKeyUserGroup),
		TokenGroup: common.GetContextKeyString(c, constant.ContextKeyTokenGroup),
		Key:        c.GetString("token_key"), ClientIP: c.ClientIP(),
		AdmissionUntil: c.GetInt64("skydive_until"), PinnedTokenID: c.GetInt("skydive_token_id"),
	}
}

func SkydiveConfig(c *gin.Context) {
	rate := skydiveAccess(c)
	if rate == 0 {
		return
	}
	ctx := c.Request.Context()
	if model.ReapSkydive(ctx, c.GetInt("id")) != nil {
		c.AbortWithStatus(503)
		return
	}
	var u model.User
	var token model.Token
	db := model.DB.WithContext(ctx)
	if db.Select("id", "status", "group", "tenant_id", "quota").First(&u, c.GetInt("id")).Error != nil || db.Where("user_id = ?", c.GetInt("id")).First(&token, c.GetInt("token_id")).Error != nil {
		c.AbortWithStatus(503)
		return
	}
	if !skyScope(c).Allows(&u, &token) {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	if u.Quota < int64(rate) || token.RemainQuota < rate {
		c.AbortWithStatus(402)
		return
	}
	if status := skyReadiness(ctx, c.Writer.Header()); status != http.StatusNoContent {
		c.AbortWithStatus(status)
		return
	}
	// Existing PCM clients can ignore this additive transport capability.
	c.Header("X-KKAI-Skydive-Audio", "opus-mono-20ms")
	if skyBoundAllowed(c) && skyVideoReady(ctx, c.GetHeader("X-KKAI-Client")) {
		c.Header("X-KKAI-Skydive-Video", c.GetHeader("X-KKAI-Client"))
	} else if skyRTCAllowed(c) && skyVideoReady(ctx, skyRTCProfile) {
		c.Header("X-KKAI-Skydive-Video", skyRTCProfile)
	} else if skyVideoEnabled(c) && skyVideoReady(ctx, skyH264Profile) {
		c.Header("X-KKAI-Skydive-Video", skyH264Profile)
	}
	// SDK submission acknowledgements are independent of the audio codec.
	c.Header("X-KKAI-Skydive-Reports", "submission-v1")
	c.JSON(200, gin.H{"seconds": 60, "quota_per_minute": rate})
}

// A missing receipt is meaningful only for this user and key on the writer.
func skyReceiptForKey(c *gin.Context, id string) (model.SkydiveSession, bool, error) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
	defer cancel()
	var r model.SkydiveSession
	res := model.DB.WithContext(ctx).Where("id = ? AND user_id = ? AND token_id = ?", id, c.GetInt("id"), c.GetInt("token_id")).Limit(1).Find(&r)
	return r, res.RowsAffected == 1, res.Error
}

// Never issue a negative receipt on a reservation error or an ambiguous commit.
// A repeated connect can fail preflight after its original order was created.
func skyRejectBeforeReserve(c *gin.Context, id string, status int) {
	if _, found, err := skyReceiptForKey(c, id); err == nil && !found {
		c.Header("X-KKAI-Unreserved", id)
	} else if status == http.StatusTooManyRequests {
		// Older desktop clients treat 429 as final. Preserve an existing or
		// uncertain order so that the client continues to look it up.
		status = http.StatusServiceUnavailable
	}
	c.AbortWithStatus(status)
}

func SkydiveReceipt(c *gin.Context) {
	id := c.Param("id")
	parsed, err := uuid.Parse(id)
	if err != nil || parsed.String() != id || parsed.Version() != 4 || c.GetInt("id") < 1 || c.GetInt("token_id") < 1 {
		c.AbortWithStatus(404)
		return
	}
	r, found, err := skyReceiptForKey(c, id)
	if err != nil {
		c.AbortWithStatus(http.StatusServiceUnavailable)
		return
	}
	if !found {
		// Allow for the 95 s relay deadline and 120 s hold expiry before
		// clearing a locally pending request after an uncertain handshake.
		if values := c.Request.Header.Values("X-KKAI-Receipt-Created"); len(values) == 1 {
			created, e := strconv.ParseInt(values[0], 10, 64)
			if e == nil && created > 0 && strconv.FormatInt(created, 10) == values[0] && created <= time.Now().Unix()-180 {
				c.Header("X-KKAI-Unreserved", id)
			}
		}
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	c.JSON(200, r)
}

// A 400/403 from the upgrade is treated by the desktop client as a final
// rejection. Check the native client's handshake before reserving quota.
func skyHandshakeValid(r *http.Request) bool {
	h := r.Header
	if r.Method != http.MethodGet || !websocket.IsWebSocketUpgrade(r) || len(h.Values("Origin")) != 0 {
		return false
	}
	versions, keys := h.Values("Sec-WebSocket-Version"), h.Values("Sec-WebSocket-Key")
	if len(versions) != 1 || versions[0] != "13" || len(keys) != 1 || len(keys[0]) != 24 {
		return false
	}
	nonce, err := base64.StdEncoding.DecodeString(keys[0])
	return err == nil && len(nonce) == 16
}

func SkydiveConnect(c *gin.Context) {
	rate := skydiveAccess(c)
	if rate == 0 {
		return
	}
	id := c.GetHeader("Idempotency-Key")
	parsed, err := uuid.Parse(id)
	if err != nil || len(c.Request.Header.Values("Idempotency-Key")) != 1 || id != parsed.String() || parsed.Version() != 4 || !skyHandshakeValid(c.Request) {
		c.AbortWithStatus(400)
		return
	}
	if c.GetHeader("X-KKAI-Quota-Per-Minute") != strconv.Itoa(rate) {
		skyRejectBeforeReserve(c, id, http.StatusConflict)
		return
	}
	// This optional profile only narrows the available actions. It cannot grant access.
	profiles := c.Request.Header.Values("X-KKAI-Client")
	if !skyBoundAllowed(c) && !skyRTCAllowed(c) && !skyProfileAllowed(profiles, skyVideoEnabled(c)) {
		c.AbortWithStatus(400)
		return
	}
	profile := c.GetHeader("X-KKAI-Client")
	uid, tid := c.GetInt("id"), c.GetInt("token_id")
	ctx, cancel := context.WithTimeout(c.Request.Context(), 95*time.Second)
	defer cancel()
	if status := skyReadiness(ctx, c.Writer.Header()); status != http.StatusNoContent {
		skyRejectBeforeReserve(c, id, status)
		return
	}
	if (profile == skyH264Profile || profile == skyRTCProfile || skyBoundTransport(profile)) && !skyVideoReady(ctx, profile) {
		skyRejectBeforeReserve(c, id, http.StatusServiceUnavailable)
		return
	}
	if err = model.ReserveSkydive(ctx, id, uid, tid, rate, skyScope(c)); err != nil {
		switch {
		case errors.Is(err, model.ErrTaskBillingInsufficientWallet), errors.Is(err, model.ErrTaskBillingInsufficientToken):
			c.AbortWithStatus(402)
		case errors.Is(err, model.ErrTaskBillingStateConflict):
			c.AbortWithStatus(409)
		case errors.Is(err, model.ErrTaskBillingInvalidRequest):
			c.AbortWithStatus(403)
		default:
			c.AbortWithStatus(503)
		}
		return
	}
	var used int64
	defer func() {
		settle, done := context.WithTimeout(context.Background(), 5*time.Second)
		defer done()
		r, ok, e := model.FinishSkydive(settle, id, used)
		if e != nil {
			common.SysError("skydive: settlement pending recovery")
			return
		}
		if ok && r.Charged > 0 {
			common.SetContextKey(c, constant.ContextKeyConsumeLog, &model.RecordConsumeLogParams{ModelName: "skydive", TokenId: tid, TokenName: c.GetString("token_name"), Group: common.GetContextKeyString(c, constant.ContextKeyUsingGroup), Quota: r.Charged, UseTimeSeconds: int((r.UsedMS + 999) / 1000), IsStream: true, Content: "Skydive " + id})
		}
	}()
	upgrader := websocket.Upgrader{HandshakeTimeout: 5 * time.Second}
	ws, err := upgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		return
	}
	defer ws.Close()
	used = serveSkydive(ctx, ws, id, profile)
}

func skyLease(ctx context.Context, id string, offer any, answer chan<- []byte, stop context.CancelFunc) {
	defer stop()
	body, err := common.Marshal(gin.H{"model": "skydive", "offer": offer, "order_id": id})
	if err != nil {
		return
	}
	res, err := skyPost(ctx, body)
	if err != nil {
		common.SysError("skydive.lease.unconfirmed order_ref=" + model.SkydiveReference(id))
		return
	}
	defer res.Body.Close()
	ref, err := uuid.Parse(res.Header.Get("X-KKAI-Lease-Ref"))
	if err != nil || ref.Version() != 4 || ref.String() != res.Header.Get("X-KKAI-Lease-Ref") || len(res.Header.Values("X-KKAI-Lease-Ref")) != 1 {
		common.SysError("skydive.lease.unconfirmed order_ref=" + model.SkydiveReference(id))
		return
	}
	audit := gin.H{"order_ref": model.SkydiveReference(id), "lease_ref": ref.String(), "http_status": res.StatusCode, "provider_session_ref": ""}
	defer func() {
		if line, e := common.Marshal(audit); e == nil {
			common.SysLog("skydive.lease " + string(line))
		}
	}()
	if res.StatusCode != 200 || !strings.HasPrefix(res.Header.Get("Content-Type"), "application/x-ndjson") {
		return
	}
	s := bufio.NewScanner(res.Body)
	s.Buffer(nil, 300<<10)
	if !s.Scan() {
		return
	}
	var v map[string]any
	if common.Unmarshal(s.Bytes(), &v) != nil || v["session"] == nil || v["transport"] == nil {
		return
	}
	session, _ := v["session"].(map[string]any)
	provider, _ := session["id"].(string)
	if provider == "" {
		return
	}
	audit["provider_session_ref"] = model.SkydiveReference(provider)
	msg, err := common.Marshal(gin.H{"answer": v})
	if err != nil {
		return
	}
	watchdog := time.AfterFunc(6*time.Second, stop)
	defer watchdog.Stop()
	select {
	case answer <- msg:
	case <-ctx.Done():
		return
	}
	for s.Scan() {
		if s.Text() != "{}" {
			return
		}
		watchdog.Reset(6 * time.Second)
	}
}

// Only a single, known client operation may enter the worker. In particular
// answer, offer, ready, billed time and action events never come from a client.
type skyPacket struct {
	data       []byte
	image      bool
	video      bool
	audio      bool
	receivedAt time.Time
}

func skyInput(data []byte, first bool) (skyPacket, bool) {
	var m map[string]any
	if common.Unmarshal(data, &m) != nil || !validSkyInput(m, first) {
		return skyPacket{}, false
	}
	wire, err := common.Marshal(m)
	return skyPacket{data: wire, image: m["image"] != nil, audio: m["pcm"] != nil || m["opus"] != nil}, err == nil
}

func validSkyInput(m map[string]any, first bool) bool {
	if first {
		if len(m) != 3 {
			return false
		}
		for _, k := range []string{"notes", "control", "editor"} {
			if _, ok := m[k].(bool); !ok {
				return false
			}
		}
		return m["notes"] != true || m["control"] == false && m["editor"] == false
	}
	if len(m) == 2 || len(m) == 3 && m["report"] == true {
		n, ok := m["result"].(float64)
		_, b := m["ok"].(bool)
		return ok && b && n > 0 && n < 1e7 && float64(int(n)) == n
	}
	if len(m) != 1 {
		return false
	}
	if m["mute"] == true {
		return true
	}
	if v, ok := m["pcm"].(string); ok {
		return len(v) == 2560
	}
	if v, ok := m["opus"].(string); ok {
		// Single mono 20 ms frame. Reject multiplexing, padding, and other
		// durations before they reach the media worker (RFC 6716 section 3).
		if len(v) < 4 || len(v) > 1700 || strings.ContainsAny(v, "\r\n") {
			return false
		}
		packet, err := base64.StdEncoding.Strict().DecodeString(v)
		if err != nil || len(packet) < 2 || len(packet) > 1275 || packet[0]&7 != 0 {
			return false
		}
		switch packet[0] >> 3 {
		case 1, 5, 9, 13, 15, 19, 23, 27, 31:
			return true
		}
		return false
	}
	if v, ok := m["text"].(string); ok {
		return v != "" && len([]rune(v)) <= 1000
	}
	if v, ok := m["image"].(string); ok {
		return len(v) > 10 && len(v) <= 2150000
	}
	return false
}

func serveSkydive(parent context.Context, ws *websocket.Conn, id, profile string) (used int64) {
	ctx, stop := context.WithCancel(parent)
	defer stop()
	cmd := exec.CommandContext(ctx, os.Getenv("KKAI_SKYDIVE_PYTHON"), "-IBu", os.Getenv("KKAI_SKYDIVE_WORKER"))
	// Let the worker close its WebRTC peer on SIGTERM before forcing exit.
	// Waiting here never extends metered time.
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = time.Second
	cmd.Env = skyWorkerEnv()
	bound := skyBoundTransport(profile)
	rtc := profile == skyRTCProfile || bound
	probe := profile == skyH264Profile || rtc
	if bound {
		cmd.Env = skyBoundEnv(cmd.Env, profile)
	} else if rtc {
		cmd.Env = append(cmd.Env, "KKAI_SKYDIVE_RTC_LOCAL=1")
	}
	if probe {
		cmd.Env = append(cmd.Env, "KKAI_SKYDIVE_H264_PROBE=1")
	} else if profile != "" {
		cmd.Env = append(cmd.Env, "KKAI_WINDOWS_FORM_V1=1")
		if profile == "windows-workshop-v1" {
			cmd.Env = append(cmd.Env, "KKAI_WINDOWS_WORKSHOP_V1=1")
		}
	}
	cmd.Dir = "/"
	input, err := cmd.StdinPipe()
	if err != nil {
		return 0
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		return 0
	}
	if cmd.Start() != nil {
		return 0
	}
	defer func() { stop(); _ = input.Close(); _ = cmd.Wait() }()
	if rtc {
		ws.SetReadLimit(20000)
	} else if probe {
		ws.SetReadLimit(4 + 128*1024)
	} else {
		ws.SetReadLimit(2200000)
	}
	// Only store timings and counts. Do not log media, command text, or
	// WebSocket payloads, including close reasons and Ping data.
	origin := time.Now()
	var firstPing, pingCount, closeAt atomic.Int64
	var normalClose atomic.Bool
	pong := ws.PingHandler()
	ws.SetPingHandler(func(data string) error {
		firstPing.CompareAndSwap(0, time.Since(origin).Milliseconds())
		pingCount.Add(1)
		return pong(data)
	})
	onClose := ws.CloseHandler()
	ws.SetCloseHandler(func(code int, text string) error {
		normalClose.Store(code == websocket.CloseNormalClosure)
		closeAt.Store(time.Since(origin).Milliseconds())
		return onClose(code, text)
	})
	queue := make(chan skyPacket, 4)
	events := make(chan []byte)
	go func() {
		defer stop()
		first := true
		var video skyVideoInput
		tick := time.Now()
		count, size := 0, 0
		for {
			typ, data, e := ws.ReadMessage()
			if e != nil || (!probe && typ != websocket.TextMessage) {
				return
			}
			received := time.Now()
			var packet skyPacket
			var valid bool
			if bound && !first && typ == websocket.BinaryMessage {
				if len(data) < 12 || len(data) > 2048 {
					return
				}
				packet.data, e = common.Marshal(map[string]string{"datagram": base64.StdEncoding.EncodeToString(data)})
				valid = e == nil
			} else if rtc {
				if typ != websocket.TextMessage {
					return
				}
				packet, valid = skyRTCInput(data, first)
			} else if probe {
				packet, valid = video.parse(typ, data, first, received)
			} else {
				packet, valid = skyInput(data, first)
			}
			packet.receivedAt = received
			if !valid {
				return
			}
			if time.Since(tick) >= time.Second {
				tick = time.Now()
				count = 0
				size = 0
			}
			count++
			size += len(data)
			if (bound && (count > 480 || size > 512<<10)) || (!bound && (count > 140 || size > 14<<20)) {
				return
			}
			first = false
			select {
			case queue <- packet:
			case <-ctx.Done():
				return
			}
		}
	}()
	// At most one outstanding line. The buffer is free whenever we accept
	// another packet, so a slow worker cannot stall the event loop.
	toPipe := make(chan []byte, 1)
	written := make(chan struct{})
	go func() {
		defer stop()
		for {
			select {
			case data := <-toPipe:
				// Never let a line break create a second operation in the stdio protocol.
				if bytes.IndexAny(data, "\r\n") >= 0 {
					return
				}
				line := append(data, '\n')
				if n, e := input.Write(line); e != nil || n != len(line) {
					return
				}
				select {
				case written <- struct{}{}:
				case <-ctx.Done():
					return
				}
			case <-ctx.Done():
				return
			}
		}
	}()
	go func() {
		defer close(events)
		s := bufio.NewScanner(output)
		s.Buffer(nil, 350<<10)
		for s.Scan() {
			select {
			case events <- bytes.Clone(s.Bytes()):
			case <-ctx.Done():
				return
			}
		}
	}()
	var start, last time.Time
	var videoClock skyVideoClock
	var rtcClock skyRTCClock
	terminal := "error"
	var images, audio int
	var maxWrite time.Duration
	var pending skyPacket
	var writingSince time.Time
	defer func() {
		if start.IsZero() {
			return
		}
		outcome := terminal
		if closeAt.Load() > 0 && terminal == "error" {
			outcome = "peer_close"
			if normalClose.Load() {
				outcome = "peer_normal_close"
			}
		}
		stats := gin.H{
			"order_ref": model.SkydiveReference(id), "terminal": outcome,
			"ready_ms": start.Sub(origin).Milliseconds(), "first_ping_ms": firstPing.Load(),
			"pings": pingCount.Load(), "close_ms": closeAt.Load(),
			"audio_frames": audio, "images": images, "max_pipe_ms": maxWrite.Milliseconds(),
		}
		if pending.data != nil {
			stats["pending_pipe_ms"] = time.Since(writingSince).Milliseconds()
		}
		if line, err := common.Marshal(stats); err == nil {
			common.SysLog("skydive.media " + string(line))
		}
	}()
	// Report a bounded, sanitized outcome, never the worker's diagnostic payload.
	// Keep the final socket write outside the measured interval.
	defer func() {
		stop()
		if start.IsZero() && terminal != "timeout" {
			return
		}
		if terminal == "error" && used == model.SkydiveMaxMS {
			terminal = "ended"
		}
		body, err := common.Marshal(gin.H{"kind": terminal})
		if err == nil {
			_ = ws.SetWriteDeadline(time.Now().Add(400 * time.Millisecond))
			_ = ws.WriteMessage(websocket.TextMessage, body)
		}
	}()
	defer func() {
		if !start.IsZero() {
			end := time.Now()
			if !last.IsZero() && end.Sub(last) > 2*time.Second {
				end = last
			}
			used = min(int64(model.SkydiveMaxMS), max(int64(0), end.Sub(start).Milliseconds()))
		}
	}()
	answer := make(chan []byte)
	offered, negotiated := false, false
	handshakeUntil := time.Now().Add(30 * time.Second)
	deadline := time.NewTimer(time.Until(handshakeUntil))
	defer deadline.Stop()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	checkpoint := int64(0)
	for {
		// Stop taking input while a write is outstanding. Keep handling
		// deadlines, worker output and cancellation under backpressure.
		packets, answers := queue, answer
		if pending.data != nil {
			packets, answers = nil, nil
		}
		select {
		case <-ctx.Done():
			return
		case <-deadline.C:
			if start.IsZero() {
				terminal = "timeout"
			}
			return
		case <-tick.C:
			if start.IsZero() {
				continue
			}
			if time.Since(last) > 3*time.Second {
				terminal = "lost"
				return
			}
			ms := time.Since(start).Milliseconds()
			if ms >= model.SkydiveMaxMS {
				return
			}
			if ms-checkpoint >= 5000 {
				dbctx, cancel := context.WithTimeout(ctx, time.Second)
				e := model.MeterSkydive(dbctx, id, max(int64(0), last.Sub(start).Milliseconds()))
				cancel()
				if e != nil {
					return
				}
				checkpoint = ms
			}
		case packet := <-packets:
			if !start.IsZero() && time.Since(start) >= 60*time.Second {
				return
			}
			if packet.video {
				if len(videoClock.pending) >= 4 || start.IsZero() && len(videoClock.pending) != 0 {
					return
				}
				videoClock.pending = append(videoClock.pending, packet.receivedAt)
			}
			pending = packet
			writingSince = time.Now()
			toPipe <- packet.data
		case data := <-answers:
			negotiated = true
			pending = skyPacket{data: data}
			writingSince = time.Now()
			toPipe <- data
		case <-written:
			maxWrite = max(maxWrite, time.Since(writingSince))
			if pending.audio {
				audio++
			}
			if pending.image {
				images++
			}
			// Credit only fully written images, using the original read time.
			// Dequeuing an old image must not make an expired stream live again.
			if !start.IsZero() && pending.image {
				if time.Since(last) > 3*time.Second {
					terminal = "lost"
					return
				}
				if pending.receivedAt.After(last) {
					last = pending.receivedAt
				}
			}
			pending = skyPacket{}
		case data, ok := <-events:
			if !ok {
				return
			}
			var event map[string]any
			if common.Unmarshal(data, &event) != nil {
				return
			}
			if probe {
				switch event["kind"] {
				case "computer.move", "computer.click", "computer.scroll":
					return
				case "rtc_answer":
					if !rtc || rtcClock.answered || offered || !start.IsZero() {
						return
					}
					rtcClock.answered = true
				case "rtc_frame":
					if !rtc || !rtcClock.advance(event, start, last, time.Now()) {
						return
					}
					images++
					audio = rtcClock.voice
					last = time.Now()
				case "voice_ready", "voice_gap":
					if !rtc || start.IsZero() {
						return
					}
				case "video_accepted":
					if rtc {
						return
					}
					if start.IsZero() || time.Since(last) > 3*time.Second {
						return
					}
					at, valid := videoClock.acknowledge(event["seq"], time.Now())
					if !valid {
						return
					}
					last = at
					images++
					continue
				case "ready":
					// Frame zero is decoded and packetized before this event.
					if event["video"] != profile || (rtc && !rtcClock.answered) || (!rtc && len(videoClock.pending) != 1) {
						return
					}
					videoClock.pending = nil
					videoClock.next = 1
					images++
				}
			}
			switch event["kind"] {
			case "offer":
				if offered || event["offer"] == nil {
					return
				}
				offered = true
				go skyLease(ctx, id, event["offer"], answer, stop)
				continue
			case "ready":
				if !negotiated || !start.IsZero() || ctx.Err() != nil {
					return
				}
			case "rtc_datagram":
				if !bound || !rtcClock.answered || len(data) > 3000 {
					return
				}
			case "rtc_answer", "rtc_frame", "voice_ready", "voice_gap":
				if !rtc {
					return
				}
			case "video_keyframe":
				if !probe || start.IsZero() || time.Since(start) >= 60*time.Second {
					return
				}
			case "computer.ink", "computer.annotations.clear":
				if profile != skyInkProfile || start.IsZero() || time.Since(start) >= 60*time.Second {
					return
				}
			case "computer.text", "computer.label", "computer.move", "computer.click", "computer.scroll", "label", "received", "withdraw", "unsupported":
				if start.IsZero() || time.Since(start) >= 60*time.Second {
					return
				}
			case "lost", "timeout":
				terminal = event["kind"].(string)
				return
			case "error", "ended":
				// Worker EOF or an early "ended" is not a full minute.
				return
			default:
				return
			}
			writeUntil := time.Now().Add(time.Second)
			if start.IsZero() && handshakeUntil.Before(writeUntil) {
				writeUntil = handshakeUntil
			}
			_ = ws.SetWriteDeadline(writeUntil)
			if ws.WriteMessage(websocket.TextMessage, data) != nil {
				return
			}
			if event["kind"] == "ready" {
				// Failed and blocked ready writes must never start the meter.
				if ctx.Err() != nil {
					return
				}
				sent := time.Now()
				if !sent.Before(handshakeUntil) {
					terminal = "timeout"
					return
				}
				start = sent
				last = start
				deadline.Reset(60 * time.Second)
			}
		}
	}
}
