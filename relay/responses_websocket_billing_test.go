package relay

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	appdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/wsmanager"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestResponsesWSWalletClientCancellationSettlesMeasuredUsage(t *testing.T) {
	if model.MembershipEnabled() {
		t.Skip("run with KKAI_MEMBERSHIP_ENABLED=false to exercise the legacy wallet")
	}
	runResponsesWSBilling(t, false, false)
}

func TestMembershipResponsesWSPostpaid(t *testing.T) {
	if !model.MembershipEnabled() {
		t.Skip("requires KKAI_MEMBERSHIP_ENABLED=true")
	}
	t.Run("client_gone_without_terminal", func(t *testing.T) { runResponsesWSBilling(t, true, false) })
	t.Run("confirmed_terminal", func(t *testing.T) { runResponsesWSBilling(t, true, true) })
}

type responsesWSBillingFixture struct {
	database         *gorm.DB
	user             model.User
	token            model.Token
	channel          model.Channel
	client, upstream *websocket.Conn
	session          *responsesWSSession
}

func newResponsesWSBillingFixture(t *testing.T, member bool, startingQuota int, memberQuota int64) *responsesWSBillingFixture {
	t.Helper()
	return newResponsesWSBillingFixtureWithNonce(t, member, startingQuota, memberQuota, "")
}

func newResponsesWSBillingFixtureWithNonce(t *testing.T, member bool, startingQuota int, memberQuota int64, nonce string) *responsesWSBillingFixture {
	t.Helper()
	database := setupRelayChannelDB(t)
	require.NoError(t, database.AutoMigrate(&model.User{}, &model.Token{}))
	previousRedis, previousBatch, previousLogs := common.RedisEnabled, common.BatchUpdateEnabled, common.LogConsumeEnabled
	previousCount, previousUnit := constant.CountToken, common.QuotaPerUnit
	previousTrust := operation_setting.GetQuotaSetting().TrustQuotaUSD
	previousPrices, previousGroups := ratio_setting.ModelPrice2JSONString(), ratio_setting.GroupRatio2JSONString()
	common.RedisEnabled, common.BatchUpdateEnabled, common.LogConsumeEnabled = false, false, false
	constant.CountToken, common.QuotaPerUnit = false, 500000
	operation_setting.GetQuotaSetting().TrustQuotaUSD = 0
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"ws-wallet-cancel":0.001}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"ws-wallet":1}`))
	t.Cleanup(func() {
		common.RedisEnabled, common.BatchUpdateEnabled, common.LogConsumeEnabled = previousRedis, previousBatch, previousLogs
		constant.CountToken, common.QuotaPerUnit = previousCount, previousUnit
		operation_setting.GetQuotaSetting().TrustQuotaUSD = previousTrust
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(previousPrices))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(previousGroups))
	})

	user := model.User{Username: "ws-wallet-cancel", Quota: int64(startingQuota), Status: common.UserStatusEnabled}
	require.NoError(t, database.Create(&user).Error)
	if member {
		require.NoError(t, database.AutoMigrate(append(model.MembershipModels(), &model.UserSubscription{}, &model.MembershipBillingRecovery{})...))
		catalog, err := model.PublishMembershipCatalog(model.MembershipCatalog{
			SalesEnabled: true,
			Tiers:        []model.MembershipTier{{ID: "gold", Name: "Gold", Style: "gold", Rank: 1, Currency: "USD", PriceMinor: 100, Quota: memberQuota, Enabled: true, Discounts: map[string]float64{"ws-wallet": 0.5}}},
			Groups:       []model.MembershipGroup{{Key: "ws-wallet", Published: true, Enabled: true}},
		}, 0, 1)
		require.NoError(t, err)
		order, err := model.CreateMembershipOrder(model.MembershipOrderInput{UserID: user.Id, TierID: "gold", ReleaseID: catalog.ReleaseID, Provider: model.PaymentProviderEpay, PaymentMethod: "alipay", TradeNo: "ws-order", ExpiresAt: common.GetTimestamp() + 300})
		require.NoError(t, err)
		_, err = model.CompleteMembershipPayment(model.MembershipPaymentInput{TradeNo: order.TradeNo, Provider: order.Provider, ReceiptID: "ws-payment", AmountMinor: 100, Currency: "USD", OneTime: true, Paid: true})
		require.NoError(t, err)
	}
	tokenQuota := startingQuota
	if member {
		tokenQuota = 500000 // Independent API key covers the complete quote, including potential fees.
	}
	token := model.Token{UserId: user.Id, Key: "ws-wallet-cancel", RemainQuota: tokenQuota, Status: common.TokenStatusEnabled}
	require.NoError(t, database.Create(&token).Error)
	channel := model.Channel{Name: "ws-wallet-cancel", Key: "upstream-key", Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled}
	channel.SetSetting(dto.ChannelSettings{ResponsesWebSocketEnabled: true})
	require.NoError(t, database.Create(&channel).Error)

	client, downstream, cleanupClient := newTestWebSocketPair(t)
	t.Cleanup(cleanupClient)
	target, upstream, cleanupTarget := newTestWebSocketPair(t)
	t.Cleanup(cleanupTarget)
	ctx, cancel := context.WithCancel(context.Background())
	state := &responsesWSCallState{inbox: make(chan responsesWSMessage), controls: make(chan responsesWSControl, 1), done: make(chan struct{})}
	session := &responsesWSSession{ctx: ctx, cancel: cancel, client: downstream, target: target, current: state,
		upstreamNonce: nonce,
		lockedModel:   "ws-wallet-cancel", lockedChannelID: channel.Id, lockedGroup: "ws-wallet", lockedKey: channel.Key,
		lockedContext: map[constant.ContextKey]any{
			constant.ContextKeyChannelId: channel.Id, constant.ContextKeyChannelType: channel.Type,
			constant.ContextKeyChannelKey: channel.Key, constant.ContextKeyChannelBaseUrl: channel.GetBaseURL(),
			constant.ContextKeyChannelHeaderOverride: channel.GetHeaderOverride(),
		}}
	session.startTargetReader(target)
	t.Cleanup(func() { session.shutdown(websocket.CloseNormalClosure, ""); session.workers.Wait() })

	return &responsesWSBillingFixture{database, user, token, channel, client, upstream, session}
}

func (f *responsesWSBillingFixture) context(request *http.Request, id string) *gin.Context {
	user, token, channel := f.user, f.token, f.channel
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = request
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(common.RequestIdKey, id)
	common.SetContextKey(c, constant.ContextKeyUserId, user.Id)
	common.SetContextKey(c, constant.ContextKeyTokenId, token.Id)
	common.SetContextKey(c, constant.ContextKeyTokenKey, token.Key)
	common.SetContextKey(c, constant.ContextKeyUsingGroup, "ws-wallet")
	common.SetContextKey(c, constant.ContextKeyUserGroup, "ws-wallet")
	// Keep asynchronous balance reminders from racing the test database teardown.
	common.SetContextKey(c, constant.ContextKeyUserSetting, dto.UserSetting{BillingPreference: "wallet_only", QuotaWarningEnabled: common.GetPointer(false)})
	service.GetChannelConstraints(c).AddPin(appdto.ChannelPin{ChannelId: channel.Id, Source: appdto.PinSourceToken, Rank: appdto.PinRankToken, RetryMode: appdto.PinRetrySingleAttempt})
	return c
}

func (f *responsesWSBillingFixture) start(t *testing.T, id string) <-chan *types.NewAPIError {
	t.Helper()
	_, finished := f.startCreate(t, id, `{"type":"response.create","model":"ws-wallet-cancel","input":"hello"}`)
	return finished
}

func (f *responsesWSBillingFixture) startCreate(t *testing.T, id, body string) (*gin.Context, <-chan *types.NewAPIError) {
	t.Helper()
	session, upstream := f.session, f.upstream
	state := session.current
	ctx := session.ctx
	create, _, err := normalizeResponsesWSTestMessage([]byte(body))
	require.NoError(t, err)
	c := f.context(httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(create.Body)).WithContext(ctx), id)
	finished := make(chan *types.NewAPIError, 1)
	go func() { finished <- session.runCall(c, state, create) }()

	require.NoError(t, upstream.SetReadDeadline(time.Now().Add(5*time.Second)))
	_, request, err := upstream.ReadMessage()
	if err != nil {
		select {
		case early := <-finished:
			require.Nil(t, early, "request ended before upstream dispatch")
		default:
		}
		require.NoError(t, err)
	}
	assert.Contains(t, string(request), `"type":"response.create"`)
	return c, finished
}

func runResponsesWSBilling(t *testing.T, member, completed bool) {
	t.Helper()
	const startingQuota, requestCharge = 5000, 500
	f := newResponsesWSBillingFixture(t, member, startingQuota, 7)
	database, user, token, client, upstream, cancel := f.database, f.user, f.token, f.client, f.upstream, f.session.cancel
	tokenQuota := token.RemainQuota
	finished := f.start(t, "ws-payment-test")
	var reserved model.User
	require.NoError(t, database.First(&reserved, user.Id).Error)
	if member {
		assert.EqualValues(t, startingQuota, reserved.Quota)
		var count int64
		require.NoError(t, database.Model(&model.MembershipBillingRecord{}).Count(&count).Error)
		assert.Zero(t, count)
		var account model.MembershipAccount
		require.NoError(t, database.First(&account).Error)
		assert.Zero(t, account.AmountUsed)
		assert.Zero(t, account.AmountReserved)
	} else {
		require.EqualValues(t, startingQuota-requestCharge, reserved.Quota, "the request must reserve real wallet funds before dispatch")
	}

	const delta = `{"type":"response.output_text.delta","delta":"billable output"}`
	require.NoError(t, upstream.WriteMessage(websocket.TextMessage, []byte(delta)))
	require.NoError(t, client.SetReadDeadline(time.Now().Add(5*time.Second)))
	_, output, err := client.ReadMessage()
	require.NoError(t, err)
	require.JSONEq(t, delta, string(output))
	// Cancellation after a measured delta is distinct from final usage.
	if completed {
		require.NoError(t, upstream.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.completed","response":{"id":"done","status":"completed","usage":{"input_tokens":4,"output_tokens":2,"total_tokens":6}}}`)))
	} else {
		cancel()
	}
	select {
	case apiErr := <-finished:
		if member && !completed {
			require.NotNil(t, apiErr)
			assert.Equal(t, http.StatusRequestTimeout, apiErr.StatusCode)
		} else {
			require.Nil(t, apiErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("websocket call did not finish")
	}
	var settled model.User
	require.NoError(t, database.First(&settled, user.Id).Error)
	if member {
		assert.EqualValues(t, startingQuota, settled.Quota)
		var account model.MembershipAccount
		require.NoError(t, database.First(&account).Error)
		assert.Zero(t, account.AmountReserved)
		var count int64
		require.NoError(t, database.Model(&model.MembershipBillingRecovery{}).Count(&count).Error)
		assert.Zero(t, count)
		var records []model.MembershipBillingRecord
		require.NoError(t, database.Find(&records).Error)
		debit := 0
		if completed {
			debit = 7
			require.Len(t, records, 1)
			assert.Equal(t, "settled", records[0].State)
			assert.EqualValues(t, requestCharge/2, records[0].ActualQuota)
			assert.EqualValues(t, debit, records[0].ChargedQuota)
			assert.EqualValues(t, requestCharge/2-debit, records[0].ExcessQuota)
		} else {
			assert.Empty(t, records)
		}
		assert.EqualValues(t, debit, account.AmountUsed)
		assert.EqualValues(t, debit, settled.UsedQuota)
		require.NoError(t, database.First(&token, token.Id).Error)
		assert.Equal(t, tokenQuota-debit, token.RemainQuota)
		assert.Equal(t, debit, token.UsedQuota)
		return
	}
	assert.EqualValues(t, startingQuota-requestCharge, settled.Quota)
	assert.EqualValues(t, requestCharge, settled.UsedQuota)
	assert.Equal(t, 1, settled.RequestCount)
	var chargedToken model.Token
	require.NoError(t, database.First(&chargedToken, token.Id).Error)
	assert.Equal(t, startingQuota-requestCharge, chargedToken.RemainQuota)
	assert.Equal(t, requestCharge, chargedToken.UsedQuota)
}

func (f *responsesWSBillingFixture) useTokenPrice(t *testing.T) {
	t.Helper()
	oldRatio := ratio_setting.ModelRatio2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(oldRatio)) })
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString("{}"))
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"ws-wallet-cancel":1}`))
}

func TestResponsesWSBillingBindsEveryTurn(t *testing.T) {
	member := model.MembershipEnabled()
	f := newResponsesWSBillingFixture(t, member, 500000, 200000)
	f.useTokenPrice(t)
	for i, id := range []string{"a", "b", "c"} {
		if i > 0 {
			state := &responsesWSCallState{inbox: make(chan responsesWSMessage), controls: make(chan responsesWSControl, 1), done: make(chan struct{})}
			require.True(t, f.session.tryReserveCurrent(state))
		}
		finished := f.start(t, "ws-"+id)
		if i == 2 {
			require.NoError(t, f.upstream.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.created","response":{"id":"a"}}`)))
		}
		created := fmt.Sprintf(`{"type":"response.created","response":{"id":"%s"}}`, id)
		require.NoError(t, f.upstream.WriteMessage(websocket.TextMessage, []byte(created)))
		require.NoError(t, f.client.SetReadDeadline(time.Now().Add(3*time.Second)))
		_, frame, err := f.client.ReadMessage()
		require.NoError(t, err)
		assert.JSONEq(t, created, string(frame))
		if i == 2 {
			for _, stale := range []string{"a", "b", "unrelated"} {
				require.NoError(t, f.upstream.WriteMessage(websocket.TextMessage, []byte(fmt.Sprintf(`{"type":"response.completed","response":{"id":"%s","usage":{"input_tokens":80,"output_tokens":0}}}`, stale))))
			}
		}
		require.NoError(t, f.upstream.WriteMessage(websocket.TextMessage, []byte(fmt.Sprintf(`{"type":"response.completed","response":{"id":"%s","usage":{"input_tokens":%d,"output_tokens":0}}}`, id, 80-i*20))))
		select {
		case e := <-finished:
			require.Nil(t, e)
		case <-time.After(3 * time.Second):
			t.Fatal("current response not settled")
		}
		f.session.stateMu.Lock()
		terminal := f.session.current.terminal
		close(f.session.current.done)
		f.session.current = nil
		f.session.stateMu.Unlock()
		require.NotNil(t, terminal)
		assert.Contains(t, string(terminal.body), `"id":"`+id+`"`)
	}
	var user model.User
	require.NoError(t, f.database.First(&user, f.user.Id).Error)
	assert.Equal(t, 3, user.RequestCount)
	if member {
		assert.EqualValues(t, 90, user.UsedQuota)
		assert.EqualValues(t, 500000, user.Quota)
		var account model.MembershipAccount
		require.NoError(t, f.database.First(&account).Error)
		assert.EqualValues(t, 90, account.AmountUsed)
		assert.Zero(t, account.AmountReserved)
	} else {
		assert.EqualValues(t, 180, user.UsedQuota)
		assert.EqualValues(t, 500000-180, user.Quota)
	}
}

func TestMembershipResponsesWSTerminalUsage(t *testing.T) {
	if !model.MembershipEnabled() {
		t.Skip("requires membership")
	}
	for _, tc := range []struct {
		name, kind, usage string
		failed            bool
		charge, rows      int64
	}{
		{"missing output", "response.completed", `{"input_tokens":80,"total_tokens":100}`, false, 0, 0},
		{"negative input", "response.completed", `{"input_tokens":-1,"output_tokens":8}`, false, 0, 0},
		{"explicit zero", "response.completed", `{"input_tokens":0,"output_tokens":0}`, false, 0, 1},
		{"failed with usage", "response.failed", `{"input_tokens":80,"output_tokens":0}`, true, 40, 1},
		{"error with usage", "response.error", `{"input_tokens":80,"output_tokens":0}`, true, 40, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newResponsesWSBillingFixture(t, true, 500000, 200000)
			f.useTokenPrice(t)
			finished := f.start(t, "ws-terminal-usage")
			event := fmt.Sprintf(`{"type":"%s","response":{"id":"a","usage":%s}}`, tc.kind, tc.usage)
			require.NoError(t, f.upstream.WriteMessage(websocket.TextMessage, []byte(event)))
			select {
			case e := <-finished:
				assert.Equal(t, tc.failed, e != nil)
			case <-time.After(3 * time.Second):
				t.Fatal("terminal did not finish")
			}
			var account model.MembershipAccount
			require.NoError(t, f.database.First(&account).Error)
			assert.Equal(t, tc.charge, account.AmountUsed)
			var count int64
			require.NoError(t, f.database.Model(&model.MembershipBillingRecord{}).Count(&count).Error)
			assert.Equal(t, tc.rows, count)
		})
	}
}

func TestMembershipResponsesWSTerminalRequiresDurableCharge(t *testing.T) {
	if !model.MembershipEnabled() {
		t.Skip("requires membership")
	}
	for _, blocked := range []bool{false, true} {
		t.Run(fmt.Sprintf("fallback-blocked-%t", blocked), func(t *testing.T) {
			t.Chdir(t.TempDir())
			if blocked {
				require.NoError(t, os.WriteFile(".kkai-membership-charges", []byte("unavailable"), 0600))
			}
			f := newResponsesWSBillingFixture(t, true, 500000, 200000)
			require.NoError(t, f.database.AutoMigrate(&model.KKAIOutboxEvent{}))
			var gate wsmanager.DrainGate
			f.session.deployment = gate.Track(f.session.restart)
			require.True(t, f.session.deployment.Begin())
			var offline atomic.Bool
			offline.Store(true)
			require.NoError(t, f.database.Callback().Create().Before("gorm:create").Register("terminal_failure", func(tx *gorm.DB) {
				if offline.Load() && (tx.Statement.Table == (model.MembershipBillingRecord{}).TableName() || tx.Statement.Table == (model.KKAIOutboxEvent{}).TableName()) {
					tx.AddError(fmt.Errorf("write failed"))
				}
			}))
			f.session.request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			f.session.runner = func(r *http.Request, id string, fn func(*gin.Context) *types.NewAPIError) *types.NewAPIError {
				return fn(f.context(r, id))
			}
			state := f.session.current
			f.session.workers.Go(func() {
				f.session.runRequest(state, []byte(`{"type":"response.create","model":"ws-wallet-cancel","input":"hello"}`), responsesWSCreateEvent{Type: "response.create"}, "", "terminal-outage")
			})
			require.NoError(t, f.upstream.SetReadDeadline(time.Now().Add(5*time.Second)))
			_, _, err := f.upstream.ReadMessage()
			require.NoError(t, err)
			require.NoError(t, f.upstream.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.completed","response":{"id":"first","usage":{"input_tokens":80,"output_tokens":0}}}`)))
			require.NoError(t, f.client.SetReadDeadline(time.Now().Add(5*time.Second)))
			_, terminal, err := f.client.ReadMessage()
			require.NoError(t, err)
			<-state.done
			f.session.deployment.Leave()
			if blocked {
				ctx, cancel := context.WithCancel(t.Context())
				cancel()
				assert.ErrorIs(t, gate.Shutdown(ctx), context.Canceled, "an unrecorded known debit must block replacement")
				offline.Store(false)
				wait, stop := context.WithTimeout(t.Context(), 5*time.Second)
				defer stop()
				require.NoError(t, gate.Shutdown(wait))
				var receipts []model.KKAIOutboxEvent
				require.NoError(t, f.database.Find(&receipts).Error)
				require.Len(t, receipts, 1)
				assert.Equal(t, "terminal-outage", receipts[0].AggregateID)
				assert.Contains(t, string(terminal), `"type":"error"`)
				assert.NotContains(t, string(terminal), "response.completed")
				assert.Equal(t, websocket.CloseInternalServerErr, state.closeCode)
			} else {
				assert.Contains(t, string(terminal), "response.completed")
				files, err := os.ReadDir(".kkai-membership-charges")
				require.NoError(t, err)
				assert.Len(t, files, 1)
			}
			var account model.MembershipAccount
			require.NoError(t, f.database.First(&account).Error)
			assert.Zero(t, account.AmountReserved)
			assert.Zero(t, account.AmountUsed)
		})
	}
}
