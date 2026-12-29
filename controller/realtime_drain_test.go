package controller

import (
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/wsmanager"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func dialRealtimeForDrain(t *testing.T, token *model.Token) (*websocket.Conn, <-chan struct{}) {
	t.Helper()
	done := make(chan struct{})
	engine := gin.New()
	engine.GET("/v1/realtime", middleware.RequestId(), middleware.TokenAuth(), middleware.Distribute(), func(c *gin.Context) {
		defer close(done)
		Relay(c, types.RelayFormatOpenAIRealtime)
	})
	server := httptest.NewServer(engine)
	t.Cleanup(server.Close)
	ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/v1/realtime?model=ws-billing", http.Header{"Authorization": []string{"Bearer sk-" + token.Key}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = ws.Close() })
	return ws, done
}

// A closed Realtime connection must still prevent replacement until its
// detached work completes. Observe the same status as the deployment process.
func checkRealtimeDrain(t *testing.T, handlerDone <-chan struct{}, release func()) {
	t.Helper()
	select {
	case <-handlerDone:
	case <-time.After(4 * time.Second):
		t.Fatal("handler should finish before detached settlement")
	}
	listener, err := wsmanager.Deployment.ServeDrain("drain.sock")
	require.NoError(t, err)
	defer listener.Close()
	conn, err := net.Dial("unix", "drain.sock")
	require.NoError(t, err)
	defer func() {
		_ = conn.Close()
		require.Eventually(t, func() bool {
			done := wsmanager.Deployment.BeginRealtime()
			if done == nil {
				return false
			}
			done()
			return true
		}, time.Second, time.Millisecond)
	}()
	require.NoError(t, conn.SetDeadline(time.Now().Add(6*time.Second)))
	_, err = conn.Write([]byte("drain-v1\n"))
	require.NoError(t, err)
	var counts map[string]int
	require.NoError(t, common.DecodeJson(conn, &counts))
	assert.Zero(t, counts["realtime"])
	assert.Equal(t, 1, counts["settling"])
	release()
	require.Eventually(t, func() bool {
		if _, err := conn.Write([]byte("status\n")); err != nil {
			return false
		}
		var status map[string]int
		return common.DecodeJson(conn, &status) == nil && status["settling"] == 0
	}, 5*time.Second, 10*time.Millisecond)
}

func TestRealtimeDrainWaitsForWalletRefund(t *testing.T) {
	if model.MembershipEnabled() {
		t.Skip("legacy wallet")
	}
	t.Chdir(t.TempDir())
	f := newResponsesWSBillingTest(t, `tier("input",p*2+1000)`, func(*websocket.Conn, *http.Request) {})
	f.closeAndWait(t)
	var reject atomic.Bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reject.Store(true)
		http.Error(w, "busy", http.StatusServiceUnavailable)
	}))
	defer upstream.Close()
	require.NoError(t, model.DB.Model(f.channel).Update("base_url", upstream.URL).Error)
	require.NoError(t, model.DB.Model(f.user).Update("quota", 5000).Error)
	block := make(chan struct{})
	release := sync.OnceFunc(func() { close(block) })
	defer release()
	started := make(chan struct{})
	require.NoError(t, model.DB.Callback().Update().Before("gorm:update").Register("hold_realtime_refund", func(tx *gorm.DB) {
		if tx.Statement.Table == "users" && reject.CompareAndSwap(true, false) {
			close(started)
			<-block
		}
	}))
	_, done := dialRealtimeForDrain(t, f.token)
	select {
	case <-started:
	case <-time.After(4 * time.Second):
		t.Fatal("wallet refund did not start")
	}
	checkRealtimeDrain(t, done, release)
	var user model.User
	var token model.Token
	require.NoError(t, model.DB.First(&user, f.user.Id).Error)
	require.NoError(t, model.DB.First(&token, f.token.Id).Error)
	assert.EqualValues(t, 5000, user.Quota)
	assert.EqualValues(t, 3000, token.RemainQuota)
}

func TestRealtimeDrainWaitsForMembershipReceipt(t *testing.T) {
	if !model.MembershipEnabled() {
		t.Skip("requires membership")
	}
	t.Chdir(t.TempDir())
	require.NoError(t, os.WriteFile(".kkai-membership-charges", []byte("unavailable"), 0600))
	f := newResponsesWSBillingTest(t, `tier("input",p*2)`, func(ws *websocket.Conn, _ *http.Request) {
		for _, event := range []string{
			`{"type":"session.updated","session":{"turn_detection":null}}`,
			`{"type":"response.created","response":{"id":"member-turn"}}`,
		} {
			if _, _, err := ws.ReadMessage(); err != nil {
				return
			}
			if !assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(event))) {
				return
			}
		}
		assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.done","response":{"id":"member-turn","usage":{"total_tokens":10,"input_tokens":4,"output_tokens":6,"input_token_details":{"text_tokens":4},"output_token_details":{"text_tokens":6}}}}`)))
		_, _, _ = ws.ReadMessage()
	})
	f.closeAndWait(t)
	require.NoError(t, model.DB.Model(f.token).Update("remain_quota", 100000).Error)
	activateCodexMembership(t, f.user.Id)
	require.NoError(t, model.DB.AutoMigrate(&model.KKAIOutboxEvent{}))
	var offline atomic.Bool
	offline.Store(true)
	defer offline.Store(false)
	require.NoError(t, model.DB.Callback().Create().Before("gorm:create").Register("realtime_outage", func(tx *gorm.DB) {
		if offline.Load() && (tx.Statement.Table == (model.MembershipBillingRecord{}).TableName() || tx.Statement.Table == (model.KKAIOutboxEvent{}).TableName()) {
			tx.AddError(errors.New("write failed"))
		}
	}))
	client, done := dialRealtimeForDrain(t, f.token)
	require.NoError(t, client.WriteMessage(websocket.TextMessage, []byte(`{"type":"session.update","session":{"turn_detection":null}}`)))
	require.Equal(t, "session.updated", readResponsesWSTestEvent(t, client)["type"])
	require.NoError(t, client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create","response":{"max_output_tokens":10}}`)))
	require.Equal(t, "response.created", readResponsesWSTestEvent(t, client)["type"])
	terminal := readResponsesWSTestEvent(t, client)
	assert.Equal(t, "error", terminal["type"])
	checkRealtimeDrain(t, done, func() { offline.Store(false) })
	var records []model.KKAIOutboxEvent
	require.NoError(t, model.DB.Find(&records).Error)
	require.Len(t, records, 1)
	var receipt struct{ Charge model.MembershipRelayCharge }
	require.NoError(t, common.UnmarshalJsonStr(records[0].Payload, &receipt))
	assert.Equal(t, records[0].AggregateID, receipt.Charge.Quote.RequestID)
	assert.Equal(t, f.user.Id, receipt.Charge.Quote.UserID)
	assert.Equal(t, model.MembershipSource, receipt.Charge.Quote.Source)
	assert.Positive(t, receipt.Charge.Actual)
	var account model.MembershipAccount
	require.NoError(t, model.DB.First(&account).Error)
	assert.Zero(t, account.AmountReserved)
	assert.Zero(t, account.AmountUsed)
}
