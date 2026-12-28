package controller

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"os"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

const skyH264Profile = "mac-h264-probe-v1"

// skydiveAccess sets the pinned ID and expiry only for the limited policy.
// Even there, ordinary quotes must not pay the probe startup cost.
func skyVideoEnabled(c *gin.Context) bool {
	if os.Getenv("KKAI_SKYDIVE_H264_PROBE") == "1" {
		return true
	}
	values := c.Request.Header.Values("X-KKAI-Client")
	return len(values) == 1 && values[0] == skyH264Profile && c.GetInt("token_id") > 0 &&
		c.GetInt("token_id") == c.GetInt("skydive_token_id") && c.GetInt64("skydive_until") > time.Now().Unix()
}

func skyProfileAllowed(profiles []string, video bool) bool {
	if len(profiles) == 0 {
		return true
	}
	if len(profiles) != 1 {
		return false
	}
	switch profiles[0] {
	case "windows-form-v1", "windows-workshop-v1":
		return true
	case skyH264Profile:
		return video
	}
	return false
}

// v1 is a read-only, ordered 12 Hz probe. Binary: uint32 BE sequence then
// one Annex B access unit. A discontinuity terminates the original order.
type skyVideoInput struct {
	next   uint32
	window time.Time
	count  int
}

func (s *skyVideoInput) parse(typ int, data []byte, first bool, now time.Time) (skyPacket, bool) {
	if typ == websocket.TextMessage {
		p, ok := skyInput(data, first)
		if !ok || p.image {
			return skyPacket{}, false
		}
		if first {
			var mode map[string]bool
			if common.Unmarshal(p.data, &mode) != nil || mode["notes"] || mode["control"] || mode["editor"] {
				return skyPacket{}, false
			}
		}
		return p, true
	}
	if first || typ != websocket.BinaryMessage || len(data) < 10 || len(data) > 4+128*1024 ||
		binary.BigEndian.Uint32(data) != s.next || !bytes.HasPrefix(data[4:], []byte{0, 0, 0, 1}) {
		return skyPacket{}, false
	}
	if now.Sub(s.window) >= time.Second {
		s.window, s.count = now, 0
	}
	if s.count >= 16 {
		return skyPacket{}, false
	}
	wire, err := common.Marshal(map[string]any{"seq": s.next, "h264": base64.StdEncoding.EncodeToString(data[4:])})
	s.next++
	s.count++
	return skyPacket{data: wire, video: true}, err == nil
}

// Ack only consumes the oldest outstanding frame. Retain its ingress time,
// never the later time of validation or delivery to the sender.
type skyVideoClock struct {
	pending []time.Time
	next    int
}

func (v *skyVideoClock) acknowledge(seq any, now time.Time) (time.Time, bool) {
	n, ok := seq.(float64)
	if !ok || n != float64(v.next) || len(v.pending) == 0 || now.Sub(v.pending[0]) > 3*time.Second {
		return time.Time{}, false
	}
	at := v.pending[0]
	v.pending = v.pending[1:]
	v.next++
	return at, true
}
