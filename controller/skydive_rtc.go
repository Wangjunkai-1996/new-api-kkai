package controller

import (
	"net"
	"os"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
)

// A private candidate has no public ICE socket. This mode carries sealed
// datagrams inside the already authenticated order. Never enable direct ICE
// on a serving node or let the client choose a server-side destination.
const skyBoundProfile = "mac-rtc-bound-v2"

const skyInkProfile = "mac-rtc-ink-v1"

func skyBoundTransport(profile string) bool {
	return profile == skyBoundProfile || profile == skyInkProfile
}

func skyBoundAllowed(c *gin.Context) bool {
	values := c.Request.Header.Values("X-KKAI-Client")
	return len(values) == 1 && skyBoundTransport(values[0]) && c.GetInt("token_id") > 0 &&
		c.GetInt("token_id") == c.GetInt("skydive_token_id") && c.GetInt64("skydive_until") > time.Now().Unix()
}

const skyRTCProfile = "mac-rtc-local-v2"

// Only the standalone development server may accept this loopback transport.
// A serving deployment needs a provisioned relay and a separate admission policy.
func skyRTCAllowed(c *gin.Context) bool {
	host, _, err := net.SplitHostPort(c.Request.RemoteAddr)
	values := c.Request.Header.Values("X-KKAI-Client")
	return err == nil && net.ParseIP(host).IsLoopback() && len(values) == 1 && values[0] == skyRTCProfile &&
		os.Getenv("KKAI_SKYDIVE_RTC_LOCAL") == "1" && common.SchemaManagementMode == common.SchemaManagementRuntime &&
		os.Getenv(common.NodeRoleEnvironmentVariable) == "" && os.Getenv("NODE_TYPE") == "" && os.Getenv("NEWAPI_SKYDIVE_SERVICE_KEY_FILE") == ""
}

// The offer belongs to the original authenticated order. No renegotiation,
// media payloads, control grants, or second connection on the control socket.
func skyRTCInput(data []byte, first bool) (skyPacket, bool) {
	if len(data) > 20000 {
		return skyPacket{}, false
	}
	var m map[string]any
	if common.Unmarshal(data, &m) != nil {
		return skyPacket{}, false
	}
	if first {
		sdp, ok := m["rtc"].(string)
		if !ok || len(m) != 1 || len(sdp) < 64 || len(sdp) > 16384 {
			return skyPacket{}, false
		}
		m["control"], m["editor"], m["notes"] = false, false, false
	} else if n, ok := m["voice"].(float64); ok {
		if len(m) != 1 || n < 1 || n > 128 || n != float64(int(n)) {
			return skyPacket{}, false
		}
	} else if !validSkyInput(m, false) || m["image"] != nil || m["opus"] != nil || m["pcm"] != nil {
		return skyPacket{}, false
	}
	wire, err := common.Marshal(m)
	return skyPacket{data: wire}, err == nil
}

type skyRTCClock struct {
	answered bool
	seq      int
	voice    int
}

func (r *skyRTCClock) advance(event map[string]any, start, last, now time.Time) bool {
	n, ok := event["seq"].(float64)
	if !r.answered || start.IsZero() || now.Sub(last) > 3*time.Second || !ok || n <= float64(r.seq) || n > 1600 || n != float64(int(n)) {
		return false
	}
	voice, ok := event["voice"].(float64)
	if !ok || voice < float64(r.voice) || voice > 4096 || voice != float64(int(voice)) {
		return false
	}
	r.voice = int(voice)
	r.seq = int(n)
	return true
}
