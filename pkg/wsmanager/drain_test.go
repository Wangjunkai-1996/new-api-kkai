package wsmanager

import (
	"bufio"
	"context"
	"net"
	"os"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDrainOwnershipAndRecovery(t *testing.T) {
	t.Chdir(t.TempDir())
	var g DrainGate
	listener, err := g.ServeDrain("control.sock")
	require.NoError(t, err)
	defer listener.Close()
	info, err := os.Stat("control.sock")
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0600), info.Mode().Perm())
	connect := func() net.Conn {
		c, err := net.Dial("unix", "control.sock")
		require.NoError(t, err)
		t.Cleanup(func() { c.Close() })
		require.NoError(t, c.SetDeadline(time.Now().Add(3*time.Second)))
		_, err = c.Write([]byte("drain-v1\n"))
		require.NoError(t, err)
		return c
	}
	closed := make(chan struct{})
	idle := g.Track(func() { close(closed) })
	busy := g.Track(func() { t.Error("generation interrupted") })
	require.True(t, busy.Begin())
	end := g.BeginRealtime()
	require.NotNil(t, end)
	c := connect()
	var status drainStatus
	require.NoError(t, common.DecodeJson(c, &status))
	assert.Equal(t, drainStatus{Version: 1, Active: 1, Closing: 1, Realtime: 1}, status)
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("idle socket not notified")
	}
	require.False(t, idle.Begin())
	require.Nil(t, g.Track(func() {}))
	require.Nil(t, g.BeginRealtime())
	other := connect()
	require.Error(t, common.DecodeJson(other, &status))
	idle.Leave()
	end()
	busy.Settling()
	_, err = c.Write([]byte("status\n"))
	require.NoError(t, err)
	require.NoError(t, common.DecodeJson(c, &status))
	assert.Equal(t, drainStatus{Version: 1, Settling: 1}, status)
	// A rollback while the billed turn finishes must allow another turn.
	require.NoError(t, c.Close())
	require.Eventually(t, func() bool {
		done := g.BeginRealtime()
		if done == nil {
			return false
		}
		done()
		return true
	}, time.Second, time.Millisecond)
	assert.False(t, busy.Finish())
	require.True(t, busy.Begin())
	busy.Leave()
	assert.Equal(t, drainStatus{Version: 1}, g.snapshot())
}

func TestDrainWaitsForRealtimeSettlementStartedAfterDrain(t *testing.T) {
	var gate DrainGate
	leave := gate.BeginRealtime()
	require.NotNil(t, leave)
	require.True(t, gate.start())
	settled := gate.TrackSettlement()
	leave()
	assert.Equal(t, drainStatus{Version: 1, Settling: 1}, gate.snapshot())
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	assert.ErrorIs(t, gate.Shutdown(ctx), context.Canceled)
	settled()
	require.NoError(t, gate.Shutdown(ctx))
}

func TestShutdownStaysClosedAfterDeploymentLeaseEnds(t *testing.T) {
	var gate DrainGate
	leave := gate.BeginRealtime()
	require.NotNil(t, leave)
	controller, app := net.Pipe()
	defer controller.Close()
	released := make(chan struct{})
	go func() {
		defer close(released)
		gate.control(app)
	}()
	require.NoError(t, controller.SetDeadline(time.Now().Add(3*time.Second)))
	_, err := controller.Write([]byte("drain-v1\n"))
	require.NoError(t, err)
	var status drainStatus
	require.NoError(t, common.DecodeJson(controller, &status))
	assert.Equal(t, 1, status.Realtime)
	done := gate.BeginShutdown()
	require.NoError(t, controller.Close())
	select {
	case <-released:
	case <-time.After(3 * time.Second):
		t.Fatal("deployment lease was not released")
	}
	assert.Nil(t, gate.BeginRealtime())
	assert.Nil(t, gate.Track(func() {}))
	select {
	case <-done:
		t.Fatal("shutdown ignored a live Realtime session")
	default:
	}
	leave()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("shutdown did not complete when Realtime exited")
	}
}

func TestDrainAdmissionBoundary(t *testing.T) {
	for _, first := range []string{"admit", "drain"} {
		t.Run(first, func(t *testing.T) {
			var g DrainGate
			closed := make(chan struct{})
			s := g.Track(func() { close(closed) })
			defer s.Leave()
			if first == "admit" {
				require.True(t, s.Begin())
			}
			require.True(t, g.start())
			if first == "admit" {
				assert.Equal(t, 1, g.snapshot().Active)
				require.True(t, s.Finish())
				assert.Equal(t, 1, g.snapshot().Closing)
			} else {
				select {
				case <-closed:
				case <-time.After(time.Second):
					t.Fatal("idle close missing")
				}
			}
			assert.False(t, s.Begin())
		})
	}
}

func TestReplacementLeaseBlocksAdmissionUntilEOF(t *testing.T) {
	var gate DrainGate
	controller, app := net.Pipe()
	defer controller.Close()
	go gate.control(app)
	require.NoError(t, controller.SetDeadline(time.Now().Add(3*time.Second)))
	reader := bufio.NewReader(controller)
	_, err := controller.Write([]byte("drain-v1\n"))
	require.NoError(t, err)
	_, err = reader.ReadBytes('\n')
	require.NoError(t, err)
	_, err = controller.Write([]byte("replace\n"))
	require.NoError(t, err)
	ack, err := reader.ReadString('\n')
	require.NoError(t, err)
	require.Equal(t, "ready\n", ack)
	assert.Nil(t, gate.Track(func() {}))
	assert.Nil(t, gate.BeginRealtime())
	require.NoError(t, controller.Close())
	require.Eventually(t, func() bool {
		done := gate.BeginRealtime()
		if done == nil {
			return false
		}
		done()
		return true
	}, time.Second, time.Millisecond)
}
