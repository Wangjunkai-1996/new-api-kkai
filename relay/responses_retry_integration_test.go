package relay

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/wsmanager"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestResponsesRetryToolBatchAndLostResult(t *testing.T) {
	server := miniredis.RunT(t)
	previous, enabled := common.RDB, common.RedisEnabled
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	common.RDB, common.RedisEnabled = client, true
	t.Cleanup(func() { common.RDB, common.RedisEnabled = previous, enabled; _ = client.Close() })
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Set("id", 18)
	c.Set("token_id", 13)
	const meta = `"model":"m","client_metadata":{"session_id":"sid","thread_id":"tid","turn_id":"turn"}`
	const a = `{"type":"function_call_output","call_id":"a","output":"synthetic","n":9007199254740992}`
	const b = `{"type":"function_call_output","call_id":"b","output":"synthetic"}`
	const instruction = `{"role":"developer","content":"continue"}`
	const batch = a + "," + b + "," + instruction
	msg := `{"type":"response.create",` + meta + `,"input":[` + batch + `]}`
	create, _, err := normalizeResponsesWSTestMessage([]byte(msg))
	require.NoError(t, err)
	first := responsesRetryStep(c, create)
	require.NotNil(t, first)
	prev, err := first.claim()
	require.NoError(t, err)
	require.Empty(t, prev)
	first.finish(true, false)
	server.FastForward(3 * time.Minute)
	for _, input := range []string{
		b + "," + a + "," + instruction,
		strings.Replace(batch, `"type":"function_call_output","call_id":"a"`, `"call_id":"a","type":"function_call_output"`, 1),
		`{"type":"function_call","call_id":"a"},` + batch + `,{"type":"function_call","call_id":"next"}`,
	} {
		body := []byte(`{` + meta + `,"stream":true,"input":[` + input + `]}`)
		done, apiErr := BeginResponsesHTTP(c, &relaycommon.RelayInfo{}, nil, body)
		require.Nil(t, done)
		require.NotNil(t, apiErr)
		assert.Equal(t, http.StatusConflict, apiErr.StatusCode)
	}
	for _, input := range []string{
		b + "," + instruction + "," + a,
		strings.Replace(batch, `"call_id":"a"`, `"call_id":"new"`, 1),
		strings.Replace(batch, "synthetic", "different", 1),
		strings.Replace(batch, "9007199254740992", "9007199254740993", 1),
	} {
		body := []byte(`{` + meta + `,"stream":true,"input":[` + input + `]}`)
		done, apiErr := BeginResponsesHTTP(c, &relaycommon.RelayInfo{}, nil, body)
		require.Nil(t, apiErr)
		require.NotNil(t, done)
		done()
	}
	assert.NotContains(t, server.Dump(), "synthetic")
	require.NoError(t, client.Close())

	done, apiErr := BeginResponsesHTTP(c, &relaycommon.RelayInfo{}, nil, []byte(msg))
	require.Nil(t, done)
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusServiceUnavailable, apiErr.StatusCode)
}

func TestResponsesWSWalletSettlementFailure(t *testing.T) {
	if model.MembershipEnabled() {
		t.Skip("requires wallet")
	}
	f := newResponsesWSBillingFixture(t, false, 500000, 0)
	f.useTokenPrice(t)
	var afterDispatch, failed atomic.Bool
	require.NoError(t, f.database.Callback().Update().Before("gorm:update").Register("fail_token_settlement", func(tx *gorm.DB) {
		if tx.Statement.Table == "tokens" && afterDispatch.Load() {
			failed.Store(true)
			tx.AddError(errors.New("injected token settlement failure"))
		}
	}))
	const meta = `"model":"ws-wallet-cancel","client_metadata":{"session_id":"wallet","thread_id":"thread","turn_id":"`
	prefix := `{"type":"response.create",` + meta + common.NewRequestId() + `"},"input":[{"role":"user","content":"question"}`
	const answer = `{"type":"message","role":"assistant","content":[{"type":"output_text","text":"answer"}]}`
	original, _, err := normalizeResponsesWSTestMessage([]byte(prefix + `]}`))
	require.NoError(t, err)
	c := f.context(httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(original.Body)), "wallet-failure")
	defer common.CleanupBodyStorage(c)
	done := make(chan *types.NewAPIError, 1)
	go func() { done <- f.session.runCall(c, f.session.current, original) }()
	require.NoError(t, f.upstream.SetReadDeadline(time.Now().Add(4*time.Second)))
	_, _, err = f.upstream.ReadMessage()
	require.NoError(t, err)
	afterDispatch.Store(true)
	require.NoError(t, f.upstream.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.completed","response":{"id":"resp_1","status":"completed","usage":{"input_tokens":80,"output_tokens":1,"total_tokens":81},"output":[`+answer+`]}}`)))
	select {
	case <-done:
	case <-time.After(4 * time.Second):
		t.Fatal("wallet settlement did not return")
	}
	require.True(t, failed.Load())
}

func TestResponsesHTTPFailedSettlementCannotRestoreSuccess(t *testing.T) {
	recoveryRedis(t)
	c, _ := recoveryContext()
	req := recoveryRequest(t, "wallet-failure", recoveryUser, false)
	req.Request.Stream = common.GetPointer(true)
	info := &relaycommon.RelayInfo{StreamStatus: relaycommon.NewStreamStatus()}
	done, apiErr := BeginResponsesHTTP(c, info, &req.Request, req.Body)
	require.Nil(t, apiErr)
	require.NotNil(t, done)
	info.ResponsesPossiblySent, info.BillingOutcomeUnknown = true, true
	info.StreamStatus.MarkCompleted()
	info.ResponsesCompleted([]byte(`{"type":"response.completed","response":{"id":"resp_1","status":"completed","output":[` + recoveryAnswer + `]}}`))
	done()
	retry := recoveryRequest(t, "wallet-failure", recoveryUser+","+recoveryAnswer, false)
	retry.Request.Stream = common.GetPointer(true)
	step := responsesRetryStep(c, retry)
	require.NotNil(t, step)
	prior, err := step.claim()
	require.NoError(t, err)
	require.NotEmpty(t, prior)
	terminal, _ := step.restore(prior)
	assert.Nil(t, terminal)
	assert.Empty(t, step.replay)
}

func TestResponsesRetryPartialWalletStreamRequiresFullInput(t *testing.T) {
	server := miniredis.RunT(t)
	previous, enabled := common.RDB, common.RedisEnabled
	common.RDB, common.RedisEnabled = redis.NewClient(&redis.Options{Addr: server.Addr()}), true
	t.Cleanup(func() { _ = common.RDB.Close(); common.RDB, common.RedisEnabled = previous, enabled })
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Set("id", 31)
	c.Set("token_id", 32)
	create, _, err := normalizeResponsesWSTestMessage([]byte(`{"type":"response.create","input":"question","model":"m","client_metadata":{"session_id":"s","thread_id":"t","turn_id":"partial"}}`))
	require.NoError(t, err)
	info := &relaycommon.RelayInfo{IsStream: true, StreamStatus: relaycommon.NewStreamStatus()}
	done, apiErr := BeginResponsesHTTP(c, info, &create.Request, create.Body)
	require.Nil(t, apiErr)
	require.NotNil(t, done)
	info.ResponsesPossiblySent = true
	info.ResponsesSettled = true
	info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonClientGone, context.Canceled)
	done()
	server.FastForward(3 * time.Minute)
	step := responsesRetryStep(c, create)
	require.NotNil(t, step)
	previousResult, err := step.claim()
	require.NoError(t, err)
	require.NotEmpty(t, previousResult)
	terminal, _ := step.restore(previousResult)
	assert.Nil(t, terminal)
	assert.Empty(t, step.replay)
}

func TestResponsesRetryCannotChargeRejectionFeeTwice(t *testing.T) {
	if model.MembershipEnabled() {
		t.Skip("requires wallet")
	}
	f := newResponsesWSBillingFixture(t, false, 500000, 0)
	settings := model_setting.GetGrokSettings()
	original := *settings
	t.Cleanup(func() { *settings = original })
	settings.ViolationDeductionEnabled = true
	settings.ViolationDeductionAmount = 25 / common.QuotaPerUnit
	body := []byte(`{"model":"m","input":"synthetic","client_metadata":{"session_id":"s","thread_id":"t","turn_id":"` + common.NewRequestId() + `"}}`)
	c := f.context(httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(body)), "rejected-fee")
	info := &relaycommon.RelayInfo{UserId: f.user.Id, TokenId: f.token.Id, TokenKey: f.token.Key, RequestId: "rejected-fee", StartTime: time.Now(), ChannelMeta: &relaycommon.ChannelMeta{ChannelId: f.channel.Id}}
	info.UserSetting.QuotaWarningEnabled = common.GetPointer(false)
	info.PriceData.GroupRatioInfo.GroupRatio = 1
	done, apiErr := BeginResponsesHTTP(c, info, nil, body)
	require.Nil(t, apiErr)
	require.NotNil(t, done)
	feeErr := types.NewErrorWithStatusCode(errors.New(service.ContentViolatesUsageMarker), types.ErrorCodeInvalidRequest, http.StatusBadRequest)
	require.NotNil(t, RefundFailedRequestBilling(c, info, feeErr))
	done()
	_, apiErr = BeginResponsesHTTP(c, &relaycommon.RelayInfo{}, nil, body)
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusConflict, apiErr.StatusCode)
	var user model.User
	require.NoError(t, f.database.First(&user, f.user.Id).Error)
	assert.EqualValues(t, 500000-25, user.Quota)
}

func TestResponsesRetryDisconnectedBeforeWrite(t *testing.T) {
	t.Run("confirmed", func(t *testing.T) { checkDisconnectedRefund(t, false) })
	if !model.MembershipEnabled() {
		t.Run("token refund failed", func(t *testing.T) { checkDisconnectedRefund(t, true) })
	}
}

func checkDisconnectedRefund(t *testing.T, failRefund bool) {
	t.Helper()
	member := model.MembershipEnabled()
	f := newResponsesWSBillingFixture(t, member, 500000, 200000)
	req, _, err := normalizeResponsesWSTestMessage([]byte(`{"type":"response.create","model":"ws-wallet-cancel","client_metadata":{"turn_id":"` + common.NewRequestId() + `","session_id":"st","thread_id":"th"},"input":[{"role":"user","content":"test"}]}`))
	require.NoError(t, err)
	c := f.context(httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(req.Body)), "disconnected-before-write")
	defer common.CleanupBodyStorage(c)
	var gate wsmanager.DrainGate
	f.session.deployment = gate.Track(f.session.restart)
	require.True(t, f.session.deployment.Begin())
	if failRefund {
		var updates atomic.Int32
		require.NoError(t, f.database.Callback().Update().Before("gorm:update").Register("fail_token_refund", func(tx *gorm.DB) {
			if tx.Statement.Table == "tokens" && updates.Add(1) == 2 {
				tx.AddError(errors.New("injected token refund failure"))
			}
		}))
	}
	f.session.closeTarget(websocket.CloseNormalClosure, "fixture")
	apiErr := f.session.runCall(c, f.session.current, req)
	f.session.deployment.Leave()
	wait, stop := context.WithTimeout(t.Context(), 4*time.Second)
	defer stop()
	require.NoError(t, gate.Shutdown(wait))
	require.NotNil(t, apiErr)
	require.Contains(t, apiErr.Error(), "not connected")
	var u model.User
	var key model.Token
	require.NoError(t, f.database.First(&u, f.user.Id).Error)
	require.NoError(t, f.database.First(&key, f.token.Id).Error)
	assert.EqualValues(t, 500000, u.Quota)
	if failRefund {
		require.Less(t, key.RemainQuota, 500000)
		finish, dup := BeginResponsesHTTP(c, &relaycommon.RelayInfo{}, &req.Request, req.Body)
		require.Nil(t, dup)
		require.NotNil(t, finish)
		finish()
		return
	}
	assert.EqualValues(t, 500000, key.RemainQuota)
	if member {
		var account model.MembershipAccount
		require.NoError(t, f.database.Where("user_id = ?", u.Id).First(&account).Error)
		assert.Zero(t, account.AmountReserved)
		assert.Zero(t, account.AmountUsed)
	}
	finish, apiErr := BeginResponsesHTTP(c, &relaycommon.RelayInfo{}, &req.Request, req.Body)
	require.Nil(t, apiErr)
	require.NotNil(t, finish)
	finish()
}
