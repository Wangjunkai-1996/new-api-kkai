package common

import (
	"fmt"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
)

// ResponsesTiming is local to one POST. Stream callbacks and keepalive
// writers may run on other goroutines. None of these times affect billing.
type ResponsesTiming struct {
	Arrival, Reading, Read, Parsed, Routed, Guard, Decided time.Time
	FirstOutput                                            atomic.Pointer[time.Time]
	Bytes                                                  int
	// Successful flushes and observed cancellation, not client acknowledgements.
	LastWriteMS, LastPingMS, ClientGoneMS atomic.Int64
}

const ResponsesTimingKey = "responses_http_timing"

func ResponsesTimingFor(c *gin.Context) *ResponsesTiming {
	value, _ := c.Get(ResponsesTimingKey)
	timing, _ := value.(*ResponsesTiming)
	return timing
}

// Report adjacent intervals. Missing markers (for example, a task bridge
// without the normal distributor) are unknown, never a zero-latency sample.
func (t *ResponsesTiming) Fields() string {
	if t == nil {
		return ""
	}
	ms := func(a, b time.Time) int64 {
		if a.IsZero() || b.Before(a) {
			return -1
		}
		return b.Sub(a).Milliseconds()
	}
	size := "lt64k"
	switch {
	case t.Bytes >= 4<<20:
		size = "ge4m"
	case t.Bytes >= 1<<20:
		size = "1m_4m"
	case t.Bytes >= 64<<10:
		size = "64k_1m"
	}
	var first time.Time
	if at := t.FirstOutput.Load(); at != nil {
		first = *at
	}
	sinceArrival := func(at int64) int64 {
		if t.Arrival.IsZero() || at == 0 || at < t.Arrival.UnixMilli() {
			return -1
		}
		return at - t.Arrival.UnixMilli()
	}
	return fmt.Sprintf(" body=%s pre_read_ms=%d read_ms=%d parse_ms=%d route_ms=%d validate_ms=%d guard_ms=%d to_output_ms=%d total_output_ms=%d last_write_ms=%d last_ping_ms=%d client_gone_ms=%d",
		size, ms(t.Arrival, t.Reading), ms(t.Reading, t.Read), ms(t.Read, t.Parsed), ms(t.Parsed, t.Routed),
		ms(t.Routed, t.Guard), ms(t.Guard, t.Decided), ms(t.Decided, first), ms(t.Arrival, first),
		sinceArrival(t.LastWriteMS.Load()), sinceArrival(t.LastPingMS.Load()), sinceArrival(t.ClientGoneMS.Load()))
}
