package wsmanager

import (
	"bufio"
	"context"
	"errors"
	"net"
	"os"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
)

// Deployment is local to one serving process. Channel policy broadcasts must
// never drain the newly selected slot or close an in-flight generation.
var Deployment DrainGate

const DrainSocket = "/tmp/newapi-websocket-drain.sock"

type DrainGate struct {
	mu           sync.Mutex
	draining     bool
	shutdownDone chan struct{} // non-nil once admission has permanently closed
	pending      int
	sessions     map[*ResponseSession]struct{}
	realtime     int
}

type phase uint8

const (
	idle phase = iota
	generating
	settling
	closing
)

type ResponseSession struct {
	gate    *DrainGate
	phase   phase
	restart func()
}

type drainStatus struct {
	Version  int `json:"version"`
	Idle     int `json:"idle"`
	Active   int `json:"active"`
	Settling int `json:"settling"`
	Closing  int `json:"closing"`
	Realtime int `json:"realtime"`
}

// Track responses from the upgrade, even before the first upstream dial.
// Unregister only after all workers (including detached settlement) return.
func (g *DrainGate) Track(restart func()) *ResponseSession {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.draining || g.shutdownDone != nil {
		return nil
	}
	if g.sessions == nil {
		g.sessions = make(map[*ResponseSession]struct{})
	}
	s := &ResponseSession{gate: g, restart: restart}
	g.sessions[s] = struct{}{}
	return s
}

func (s *ResponseSession) Leave() {
	s.gate.mu.Lock()
	defer s.gate.mu.Unlock()
	delete(s.gate.sessions, s)
	s.gate.notifyShutdownLocked()
}

// Admission and idle selection share the same lock. Exactly one wins.
func (s *ResponseSession) Begin() bool {
	s.gate.mu.Lock()
	defer s.gate.mu.Unlock()
	if s.gate.draining || s.gate.shutdownDone != nil || s.phase != idle {
		return false
	}
	s.phase = generating
	return true
}

func (s *ResponseSession) Settling() {
	s.gate.mu.Lock()
	defer s.gate.mu.Unlock()
	s.phase = settling
}

// Finish runs after accounting and the terminal write. A dropped controller
// connection reopens admission for turns that have not yet finished.
func (s *ResponseSession) Finish() (restart bool) {
	s.gate.mu.Lock()
	defer s.gate.mu.Unlock()
	if s.gate.draining || s.gate.shutdownDone != nil {
		s.phase = closing
		return true
	}
	s.phase = idle
	return false
}

// Realtime owns conversational/audio state for its entire lifetime. A quiet
// microphone or a gap between events is not a safe reconnect boundary.
func (g *DrainGate) BeginRealtime() (done func()) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.draining || g.shutdownDone != nil {
		return nil
	}
	g.realtime++
	return func() {
		g.mu.Lock()
		g.realtime--
		g.notifyShutdownLocked()
		g.mu.Unlock()
	}
}

func (s *ResponseSession) TrackSettlement() func() {
	return s.gate.TrackSettlement()
}

// TrackSettlement registers detached work before the owning Responses or
// Realtime request leaves, even if draining has already started.
func (g *DrainGate) TrackSettlement() func() {
	g.mu.Lock()
	g.pending++
	g.mu.Unlock()
	return func() {
		g.mu.Lock()
		g.pending--
		g.notifyShutdownLocked()
		g.mu.Unlock()
	}
}

// BeginShutdown closes admission synchronously. Existing handlers and their
// detached settlements drain alongside HTTP without a separate waiter goroutine.
func (g *DrainGate) BeginShutdown() <-chan struct{} {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.shutdownDone == nil {
		g.shutdownDone = make(chan struct{})
		g.restartIdleLocked()
		g.notifyShutdownLocked()
	}
	return g.shutdownDone
}

func (g *DrainGate) notifyShutdownLocked() {
	if g.shutdownDone == nil || len(g.sessions) != 0 || g.pending != 0 || g.realtime != 0 {
		return
	}
	select {
	case <-g.shutdownDone:
	default:
		close(g.shutdownDone)
	}
}

// Shutdown also covers hijacked connections, which net/http does not wait for.
func (g *DrainGate) Shutdown(ctx context.Context) error {
	done := g.BeginShutdown()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		// HTTP may have consumed the deadline after WebSockets already drained.
		select {
		case <-done:
			return nil
		default:
			return ctx.Err()
		}
	}
}

func (g *DrainGate) snapshot() drainStatus {
	g.mu.Lock()
	defer g.mu.Unlock()
	status := drainStatus{Version: 1, Realtime: g.realtime, Settling: g.pending}
	for s := range g.sessions {
		switch s.phase {
		case idle:
			status.Idle++
		case generating:
			status.Active++
		case settling:
			status.Settling++
		case closing:
			status.Closing++
		}
	}
	return status
}

func (g *DrainGate) start() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.draining || g.shutdownDone != nil {
		return false
	}
	g.draining = true
	g.restartIdleLocked()
	return true
}

func (g *DrainGate) restartIdleLocked() {
	for s := range g.sessions {
		if s.phase == idle {
			s.phase = closing
			// Bounded close writes must not serialize other connections.
			go s.restart()
		}
	}
}

// ServeDrain listens only on a private container socket. The controller
// holds an exclusive, renewable connection; EOF, timeout or crash releases it.
func (g *DrainGate) ServeDrain(path string) (*net.UnixListener, error) {
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	if err = os.Chmod(path, 0600); err != nil {
		l.Close()
		return nil, err
	}
	go func() {
		for {
			c, err := l.AcceptUnix()
			if err != nil {
				if !errors.Is(err, net.ErrClosed) {
					common.SysError("websocket drain listener stopped: " + err.Error())
				}
				return
			}
			go g.control(c)
		}
	}()
	return l, nil
}

func (g *DrainGate) control(c net.Conn) {
	defer c.Close()
	reader := bufio.NewReaderSize(c, 64)
	owner := false
	defer func() {
		if owner {
			g.mu.Lock()
			g.draining = false
			g.mu.Unlock()
		}
	}()
	for {
		if c.SetDeadline(time.Now().Add(15*time.Second)) != nil {
			return
		}
		line, err := reader.ReadSlice('\n')
		if err != nil {
			return
		}
		if !owner {
			if string(line) != "drain-v1\n" || !g.start() {
				return
			}
			owner = true
		} else if string(line) == "replace\n" {
			// The final owner retains admission until the replacement exits or
			// the socket closes. A slow Compose call must not expire a poll lease.
			if g.snapshot() != (drainStatus{Version: 1}) {
				return
			}
			if _, err := c.Write([]byte("ready\n")); err != nil {
				return
			}
			if c.SetReadDeadline(time.Time{}) != nil {
				return
			}
			_, _ = reader.ReadByte()
			return
		} else if string(line) != "status\n" {
			return
		}
		payload, err := common.Marshal(g.snapshot())
		if err != nil {
			return
		}
		if _, err = c.Write(append(payload, '\n')); err != nil {
			return
		}
	}
}
