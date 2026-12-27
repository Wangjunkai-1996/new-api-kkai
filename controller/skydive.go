package controller

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"
)

// Disabled until billing recovery, a dedicated group and the isolated worker are provisioned.
func skydiveAccess(c *gin.Context) int {
	c.Header("Cache-Control", "no-store")
	group := os.Getenv("KKAI_SKYDIVE_GROUP")
	rate, err := strconv.Atoi(os.Getenv("KKAI_SKYDIVE_QUOTA_PER_MINUTE"))
	u, e := url.Parse(os.Getenv("KKAI_SKYDIVE_LEASE_URL"))
	if err != nil || rate < 60 || rate > 1_000_000_000 || group == "" || os.Getenv("KKAI_SKYDIVE_RECOVERY") != "1" || common.BatchUpdateEnabled ||
		e != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "/backend-api/codex/skydive/lease" ||
		os.Getenv("KKAI_SKYDIVE_SERVICE_KEY") == "" || !filepath.IsAbs(os.Getenv("KKAI_SKYDIVE_PYTHON")) || !filepath.IsAbs(os.Getenv("KKAI_SKYDIVE_WORKER")) {
		c.AbortWithStatus(404)
		return 0
	}
	rawLimits, _ := c.Get("token_model_limit")
	limits, _ := rawLimits.(map[string]bool)
	if c.GetInt("id") < 1 || c.GetInt("token_id") < 1 || c.Request.URL.RawQuery != "" ||
		common.GetContextKeyInt64(c, constant.ContextKeyUserTenantID) != model.PlatformTenantID ||
		common.GetContextKeyString(c, constant.ContextKeyUsingGroup) != group ||
		c.GetBool("token_model_limit_enabled") && !limits["skydive"] {
		c.AbortWithStatus(403)
		return 0
	}
	return rate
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
	if db.Select("quota").First(&u, c.GetInt("id")).Error != nil || db.Select("remain_quota", "unlimited_quota").Where("user_id = ?", c.GetInt("id")).First(&token, c.GetInt("token_id")).Error != nil {
		c.AbortWithStatus(503)
		return
	}
	if u.Quota < int64(rate) || !token.UnlimitedQuota && token.RemainQuota < rate {
		c.AbortWithStatus(402)
		return
	}
	if !skyReady(ctx) {
		c.AbortWithStatus(http.StatusServiceUnavailable)
		return
	}
	c.JSON(200, gin.H{"seconds": 60, "quota_per_minute": rate})
}
func SkydiveReceipt(c *gin.Context) {
	id := c.Param("id")
	parsed, err := uuid.Parse(id)
	if err != nil || parsed.String() != id || parsed.Version() != 4 || c.GetInt("id") < 1 || c.GetInt("token_id") < 1 {
		c.AbortWithStatus(404)
		return
	}
	var r model.SkydiveSession
	if model.DB.WithContext(c.Request.Context()).Where("id = ? AND user_id = ? AND token_id = ?", c.Param("id"), c.GetInt("id"), c.GetInt("token_id")).First(&r).Error != nil {
		c.AbortWithStatus(404)
		return
	}
	c.JSON(200, r)
}

func SkydiveConnect(c *gin.Context) {
	rate := skydiveAccess(c)
	if rate == 0 {
		return
	}
	id := c.GetHeader("Idempotency-Key")
	parsed, err := uuid.Parse(id)
	if err != nil || id != parsed.String() || parsed.Version() != 4 || !websocket.IsWebSocketUpgrade(c.Request) || c.GetHeader("Origin") != "" {
		c.AbortWithStatus(400)
		return
	}
	if c.GetHeader("X-KKAI-Quota-Per-Minute") != strconv.Itoa(rate) {
		c.AbortWithStatus(409)
		return
	}
	// This optional profile only narrows the available actions. It cannot grant access.
	profiles := c.Request.Header.Values("X-KKAI-Client")
	if len(profiles) > 1 || len(profiles) == 1 && profiles[0] != "windows-form-v1" {
		c.AbortWithStatus(400)
		return
	}
	windowsForm := len(profiles) == 1
	uid, tid := c.GetInt("id"), c.GetInt("token_id")
	ctx, cancel := context.WithTimeout(c.Request.Context(), 95*time.Second)
	defer cancel()
	if !skyReady(ctx) {
		c.AbortWithStatus(http.StatusServiceUnavailable)
		return
	}
	if err = model.ReserveSkydive(ctx, id, uid, tid, rate); err != nil {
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
	used = serveSkydive(ctx, ws, id, windowsForm)
}

func skyLease(ctx context.Context, offer any, answer chan<- []byte, stop context.CancelFunc) {
	defer stop()
	body, err := common.Marshal(gin.H{"model": "skydive", "offer": offer})
	if err != nil {
		return
	}
	res, err := skyPost(ctx, body)
	if err != nil {
		return
	}
	defer res.Body.Close()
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
	data  []byte
	image bool
}

func skyInput(data []byte, first bool) (skyPacket, bool) {
	var m map[string]any
	if common.Unmarshal(data, &m) != nil || !validSkyInput(m, first) {
		return skyPacket{}, false
	}
	wire, err := common.Marshal(m)
	return skyPacket{wire, m["image"] != nil}, err == nil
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
	if len(m) == 2 {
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
	if v, ok := m["text"].(string); ok {
		return v != "" && len([]rune(v)) <= 1000
	}
	if v, ok := m["image"].(string); ok {
		return len(v) > 10 && len(v) <= 2150000
	}
	return false
}

func serveSkydive(parent context.Context, ws *websocket.Conn, id string, windowsForm bool) (used int64) {
	ctx, stop := context.WithCancel(parent)
	defer stop()
	cmd := exec.CommandContext(ctx, os.Getenv("KKAI_SKYDIVE_PYTHON"), "-IBu", os.Getenv("KKAI_SKYDIVE_WORKER"))
	cmd.Env = []string{"LANG=C.UTF-8", "PATH=/usr/bin:/bin"}
	if windowsForm {
		cmd.Env = append(cmd.Env, "KKAI_WINDOWS_FORM_V1=1")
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
	ws.SetReadLimit(2200000)
	queue := make(chan skyPacket, 4)
	events := make(chan []byte)
	go func() {
		defer stop()
		first := true
		tick := time.Now()
		count, size := 0, 0
		for {
			typ, data, e := ws.ReadMessage()
			if e != nil || typ != websocket.TextMessage {
				return
			}
			packet, valid := skyInput(data, first)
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
			if count > 140 || size > 14<<20 {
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
	toPipe := make(chan []byte)
	go func() {
		defer stop()
		for {
			select {
			case data := <-toPipe:
				// Never let a line break create a second operation in the stdio protocol.
				if bytes.IndexAny(data, "\r\n") >= 0 {
					return
				}
				if _, e := input.Write(append(data, '\n')); e != nil {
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
	terminal := "error"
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
	deadline := time.NewTimer(30 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	checkpoint := int64(0)
	for {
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
		case packet := <-queue:
			if !start.IsZero() && time.Since(start) >= 60*time.Second {
				return
			}
			// Only actual frames count as a continued connection.
			if packet.image {
				last = time.Now()
			}
			select {
			case toPipe <- packet.data:
			case <-deadline.C:
				return
			case <-ctx.Done():
				return
			}
		case data := <-answer:
			negotiated = true
			select {
			case toPipe <- data:
			case <-deadline.C:
				return
			case <-ctx.Done():
				return
			}
		case data, ok := <-events:
			if !ok {
				return
			}
			var event map[string]any
			if common.Unmarshal(data, &event) != nil {
				return
			}
			switch event["kind"] {
			case "offer":
				if offered || event["offer"] == nil {
					return
				}
				offered = true
				go skyLease(ctx, event["offer"], answer, stop)
				continue
			case "ready":
				if !negotiated || !start.IsZero() {
					return
				}
				start = time.Now()
				last = start
				deadline.Reset(60 * time.Second)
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
			_ = ws.SetWriteDeadline(time.Now().Add(time.Second))
			if ws.WriteMessage(websocket.TextMessage, data) != nil {
				return
			}
		}
	}
}
