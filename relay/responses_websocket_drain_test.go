package relay

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/wsmanager"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestResponsesWSDrainAfterSettlement(t *testing.T) {
	t.Chdir(t.TempDir())
	member := model.MembershipEnabled()
	f := newResponsesWSBillingFixture(t, member, 500000, 200000)
	f.useTokenPrice(t)
	s := f.session
	var gate wsmanager.DrainGate
	listener, err := gate.ServeDrain("drain.sock")
	require.NoError(t, err)
	defer listener.Close()
	s.deployment = gate.Track(s.restart)
	defer s.deployment.Leave()
	require.True(t, s.deployment.Begin())
	s.request = httptest.NewRequest(http.MethodGet, "/v1/responses", nil)
	// Hold the terminal after accounting, before it can be sent to the client.
	paid, send := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() { close(send) })
	s.runner = func(r *http.Request, id string, fn func(*gin.Context) *types.NewAPIError) *types.NewAPIError {
		apiErr := fn(f.context(r, id))
		close(paid)
		select {
		case <-send:
		case <-s.ctx.Done():
		}
		return apiErr
	}
	state := s.current
	s.workers.Go(func() {
		s.runRequest(state, []byte(`{"type":"response.create","model":"ws-wallet-cancel","input":"hello"}`), responsesWSCreateEvent{Type: "response.create"}, "", "drain-1")
	})
	require.NoError(t, f.upstream.SetReadDeadline(time.Now().Add(5*time.Second)))
	_, _, err = f.upstream.ReadMessage()
	require.NoError(t, err)
	c, err := net.Dial("unix", "drain.sock")
	require.NoError(t, err)
	defer c.Close()
	require.NoError(t, c.SetDeadline(time.Now().Add(5*time.Second)))
	_, err = c.Write([]byte("drain-v1\n"))
	require.NoError(t, err)
	var counts map[string]int
	require.NoError(t, common.DecodeJson(c, &counts))
	require.Equal(t, 1, counts["active"])
	const terminal = `{"type":"response.completed","response":{"id":"first","status":"completed","usage":{"input_tokens":80,"output_tokens":0,"total_tokens":80}}}`
	require.NoError(t, f.upstream.WriteMessage(websocket.TextMessage, []byte(terminal)))
	select {
	case <-paid:
	case <-time.After(5 * time.Second):
		t.Fatal("accounting did not finish")
	}
	_, err = c.Write([]byte("status\n"))
	require.NoError(t, err)
	require.NoError(t, common.DecodeJson(c, &counts))
	require.Equal(t, 1, counts["settling"])
	var user model.User
	require.NoError(t, f.database.First(&user, f.user.Id).Error)
	assert.Equal(t, 1, user.RequestCount)
	if member {
		assert.EqualValues(t, 500000, user.Quota)
		var charges []model.MembershipBillingRecord
		require.NoError(t, f.database.Find(&charges).Error)
		require.Len(t, charges, 1)
		assert.EqualValues(t, 40, charges[0].ChargedQuota)
		assert.Zero(t, charges[0].ReservedQuota)
	} else {
		assert.EqualValues(t, 499920, user.Quota)
	}
	select {
	case send <- struct{}{}:
	case <-s.ctx.Done():
		t.Fatal("client closed during settlement")
	}
	require.NoError(t, f.client.SetReadDeadline(time.Now().Add(3*time.Second)))
	_, msg, err := f.client.ReadMessage()
	require.NoError(t, err)
	assert.JSONEq(t, terminal, string(msg))
	_, _, err = f.client.ReadMessage()
	require.True(t, websocket.IsCloseError(err, websocket.CloseServiceRestart), "%v", err)
	<-state.done
	assert.False(t, s.tryReserveCurrent(&responsesWSCallState{}))
}

func TestResponsesWSDrainIncludesDetachedWalletRefund(t *testing.T) {
	if model.MembershipEnabled() {
		t.Skip("legacy wallet")
	}
	f := newResponsesWSBillingFixture(t, false, 5000, 0)
	var gate wsmanager.DrainGate
	f.session.deployment = gate.Track(f.session.restart)
	require.True(t, f.session.deployment.Begin())
	var reject atomic.Bool
	started, release := make(chan struct{}), make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	require.NoError(t, f.database.Callback().Update().Before("gorm:update").Register("hold_wallet_refund", func(tx *gorm.DB) {
		if tx.Statement.Table == "users" && reject.CompareAndSwap(true, false) {
			close(started)
			<-release
		}
	}))
	finished := f.start(t, "refund-before-drain")
	reject.Store(true)
	require.NoError(t, f.upstream.WriteMessage(websocket.TextMessage, []byte(`{"type":"error","status":400,"error":{"type":"invalid_request_error","message":"invalid input"}}`)))
	select {
	case <-started:
	case <-time.After(4 * time.Second):
		t.Fatal("refund did not start")
	}
	select {
	case apiErr := <-finished:
		require.NotNil(t, apiErr)
	case <-time.After(4 * time.Second):
		t.Fatal("refund should remain asynchronous")
	}
	f.session.deployment.Leave()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	assert.ErrorIs(t, gate.Shutdown(ctx), context.Canceled)
	close(release)
	wait, stop := context.WithTimeout(t.Context(), 4*time.Second)
	defer stop()
	require.NoError(t, gate.Shutdown(wait))
	var user model.User
	var token model.Token
	require.NoError(t, f.database.First(&user, f.user.Id).Error)
	require.NoError(t, f.database.First(&token, f.token.Id).Error)
	assert.EqualValues(t, 5000, user.Quota)
	assert.EqualValues(t, 5000, token.RemainQuota)
}
