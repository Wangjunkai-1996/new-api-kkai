package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/pkg/wsmanager"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestShutdownDrainsWebSocketsDuringHTTPStream(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.(http.Flusher).Flush()
		select {
		case <-release:
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
		case <-r.Context().Done():
		}
	}))
	defer server.Close()
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL, nil)
	require.NoError(t, err)
	response, err := server.Client().Do(req)
	require.NoError(t, err)
	defer response.Body.Close()

	var gate wsmanager.DrainGate
	restart := make(chan struct{})
	idle := gate.Track(func() { close(restart) })
	turn := gate.Track(func() { t.Error("active turn interrupted") })
	require.True(t, turn.Begin())
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		shutdownRequestHandlers(ctx, server.Config, &gate)
	}()
	select {
	case <-restart:
	case <-ctx.Done():
		t.Fatal("idle WebSocket was not notified while HTTP was draining")
	}
	idle.Leave()
	assert.Nil(t, gate.BeginRealtime())
	assert.Nil(t, gate.Track(func() {}))
	turn.Settling()
	settled := turn.TrackSettlement()
	assert.True(t, turn.Finish())
	turn.Leave()
	drained := gate.BeginShutdown()
	select {
	case <-drained:
		t.Fatal("WebSocket shutdown ignored detached settlement")
	default:
	}
	settled()
	select {
	case <-drained:
	case <-ctx.Done():
		t.Fatal("WebSocket shutdown waited for the unrelated HTTP stream")
	}
	select {
	case <-finished:
		t.Fatal("shutdown returned while the HTTP stream was active")
	default:
	}
	close(release)
	body, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	assert.Equal(t, "data: [DONE]\n\n", string(body))
	select {
	case <-finished:
	case <-ctx.Done():
		t.Fatal("shutdown did not finish after both transports drained")
	}
}
