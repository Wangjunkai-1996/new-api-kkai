package openai

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func qualityRealtimeLedger(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	conn.SetMaxOpenConns(1)
	old, engine, oldBatch, oldRedis := model.DB, common.MainDatabaseType(), common.BatchUpdateEnabled, common.RedisEnabled
	model.DB, common.BatchUpdateEnabled, common.RedisEnabled = db, false, false
	common.SetMainDatabaseType(common.DatabaseType("sqlite"))
	t.Setenv("KKAI_QUALITY_ENABLED", "1")
	t.Setenv("WALLET_REFUND_TRACKING_ENABLED", "false")
	t.Setenv("KKAI_QUALITY_MODEL_ALIASES", "")
	t.Cleanup(func() {
		t.Setenv("KKAI_QUALITY_ENABLED", "0")
		require.NoError(t, model.InitQuality(db))
		model.DB, common.BatchUpdateEnabled, common.RedisEnabled = old, oldBatch, oldRedis
		common.SetMainDatabaseType(engine)
		require.NoError(t, conn.Close())
	})
	require.NoError(t, db.AutoMigrate(append(model.QualityModels(), &model.User{}, &model.Token{})...))
	require.NoError(t, db.Create(&model.QualitySettings{SettlementTime: "01:00", Version: 1}).Error)
	require.NoError(t, db.Create(&model.QualityPolicy{GroupUID: "test", GroupKey: "g1", Mode: "covered"}).Error)
	require.NoError(t, db.Create(&model.User{Id: 17, Username: "websocket", Quota: 100}).Error)
	require.NoError(t, db.Create(&model.Token{Id: 5, UserId: 17, RemainQuota: 100, Key: "test"}).Error)
	require.NoError(t, model.InitQuality(db))
	return db
}

func TestQualityFundingRealtimeDuplicateAndRounding(t *testing.T) {
	db := qualityRealtimeLedger(t)
	client, downstream := newRealtimeWebSocketPair(t)
	target, upstream := newRealtimeWebSocketPair(t)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodGet, "/v1/realtime", nil)
	info := &relaycommon.RelayInfo{
		UserId: 17, TokenId: 5, RequestId: "ws", UsingGroup: "g1", OriginModelName: "gpt-realtime", RelayFormat: types.RelayFormatOpenAIRealtime,
		ClientWs: client, TargetWs: target, ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gpt-realtime"},
	}
	info.PriceData.ModelRatio = 0.5
	info.PriceData.GroupRatioInfo.GroupRatio = 1
	origin := model.QualityOrigin{UserID: 17, TokenID: 5, RequestID: "ws", BusinessKey: "relay:ws", GroupKey: "g1", Model: "gpt-realtime", Realtime: true}
	parent, _, err := model.StartQualityReservation(origin, "wallet", 10)
	require.NoError(t, err)
	require.NotNil(t, parent)
	type result struct {
		err   *types.NewAPIError
		usage *dto.RealtimeUsage
	}
	finished := make(chan result, 1)
	go func() {
		e, u := OpenaiRealtimeHandler(ctx, info)
		finished <- result{e, u}
	}()
	const start = `{"type":"response.create","response":{}}`
	const usage = `"usage":{"total_tokens":3,"input_tokens":3,"input_token_details":{"text_tokens":3}}`
	membershipRealtimeExchange(t, downstream, upstream, start)
	membershipRealtimeExchange(t, upstream, downstream, `{"type":"response.done","event_id":"a","response":{"id":"one",`+usage+`}}`)
	membershipRealtimeExchange(t, downstream, upstream, start)
	require.NoError(t, upstream.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.done","event_id":"replay","response":{"id":"one",`+usage+`}}`)))
	next := membershipRealtimeExchange(t, upstream, downstream, `{"type":"response.done","event_id":"b","response":{"id":"two",`+usage+`}}`)
	require.Contains(t, string(next), `"two"`)
	require.NoError(t, upstream.Close())
	select {
	case r := <-finished:
		require.Nil(t, r.err)
		require.Equal(t, 6, r.usage.TotalTokens)
	case <-time.After(5 * time.Second):
		t.Fatal("websocket did not drain")
	}
	var turns []model.QualityCharge
	require.NoError(t, db.Where("business_key LIKE ?", "realtime:%").Order("business_key").Find(&turns).Error)
	require.Len(t, turns, 2)
	require.ElementsMatch(t, []int64{2, 1}, []int64{turns[0].ChargedQuota, turns[1].ChargedQuota})
	for _, c := range turns {
		require.Positive(t, c.SentAtMS)
		require.NoError(t, model.CheckQualityChargeEvidence(db, c))
	}
	closed, err := model.SettleQualityReservation(parent.ChargeID, 3, origin)
	require.NoError(t, err)
	require.Zero(t, closed.ChargedQuota)
	var user model.User
	var key model.Token
	require.NoError(t, db.First(&user, 17).Error)
	require.NoError(t, db.First(&key, 5).Error)
	require.EqualValues(t, 97, user.Quota)
	require.Equal(t, 97, key.RemainQuota)
	require.Equal(t, 3, key.UsedQuota)
}

func TestQualityFundingRealtimeAnonymousReplay(t *testing.T) {
	db := qualityRealtimeLedger(t)
	client, downstream := newRealtimeWebSocketPair(t)
	target, upstream := newRealtimeWebSocketPair(t)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodGet, "/v1/realtime", nil)
	info := &relaycommon.RelayInfo{UserId: 17, TokenId: 5, RequestId: "anon", UsingGroup: "g1", OriginModelName: "gpt-realtime", RelayFormat: types.RelayFormatOpenAIRealtime, ClientWs: client, TargetWs: target, ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gpt-realtime"}}
	info.PriceData.ModelRatio = 1
	info.PriceData.GroupRatioInfo.GroupRatio = 1
	info.UserSetting.QuotaWarningEnabled = common.GetPointer(false)
	info.UserSetting.BillingPreference = "wallet_only"
	info.ForcePreConsume = true
	require.Nil(t, service.PreConsumeBilling(ctx, 10, info))
	finished := make(chan *dto.RealtimeUsage, 1)
	go func() {
		_, u := OpenaiRealtimeHandler(ctx, info)
		finished <- u
	}()
	membershipRealtimeExchange(t, downstream, upstream, `{"type":"response.create","response":{}}`)
	const done = `{"type":"response.done","response":{"usage":{"total_tokens":3,"input_tokens":3,"input_token_details":{"text_tokens":3}}}}`
	for range 2 {
		require.NoError(t, upstream.WriteMessage(websocket.TextMessage, []byte(done)))
	}
	require.NoError(t, upstream.Close())
	select {
	case usage := <-finished:
		require.NotNil(t, usage)
		require.Equal(t, 3, usage.TotalTokens)
		require.NoError(t, service.SettleBilling(ctx, info, usage.TotalTokens))
	case <-time.After(5 * time.Second):
		t.Fatal("anonymous replay did not drain")
	}
	var turns []model.QualityCharge
	require.NoError(t, db.Where("business_key LIKE ?", "realtime:%").Find(&turns).Error)
	require.Len(t, turns, 1)
	require.Equal(t, "review", turns[0].State)
	require.ErrorIs(t, model.CheckQualityChargeEvidence(db, turns[0]), model.ErrQualityReview)
	var payer model.User
	require.NoError(t, db.First(&payer, 17).Error)
	require.EqualValues(t, 97, payer.Quota)
	t.Logf("proof anonymous frames=2 charged_turns=%d state=%s reason=%s wallet=%d", len(turns), turns[0].State, turns[0].ReviewReason, payer.Quota)
}

func TestQualityFundingMembershipRealtime(t *testing.T) {
	t.Setenv("KKAI_QUALITY_ENABLED", "1")
	t.Setenv("KKAI_QUALITY_MODEL_ALIASES", `{"member-realtime-test":true}`)
	t.Setenv("WALLET_REFUND_TRACKING_ENABLED", "false")
	oldBatch := common.BatchUpdateEnabled
	common.BatchUpdateEnabled = false
	t.Cleanup(func() { common.BatchUpdateEnabled = oldBatch })
	downstream, upstream, done := startMembershipRealtimeTest(t)
	db := model.DB
	t.Cleanup(func() {
		t.Setenv("KKAI_QUALITY_ENABLED", "0")
		require.NoError(t, model.InitQuality(db))
	})
	require.NoError(t, db.Migrator().CreateTable(model.QualityModels()...))
	require.NoError(t, db.Create(&model.QualitySettings{SettlementTime: "01:00", Version: 1}).Error)
	require.NoError(t, db.Create(&model.QualityPolicy{GroupUID: "ws-fixture", GroupKey: "member-test-group", Mode: "off"}).Error)
	require.NoError(t, model.InitQuality(db))
	membershipRealtimeExchange(t, downstream, upstream, `{"type":"session.update","session":{"turn_detection":null}}`)
	membershipRealtimeExchange(t, upstream, downstream, `{"type":"session.updated","session":{"turn_detection":null}}`)
	for _, turn := range []struct{ id, usage string }{
		{"first", `{"total_tokens":200,"input_tokens":190,"output_tokens":10,"input_token_details":{"text_tokens":190},"output_token_details":{"text_tokens":10}}`},
		{"second", `{"total_tokens":10,"input_tokens":4,"output_tokens":6,"input_token_details":{"text_tokens":4},"output_token_details":{"text_tokens":6}}`},
	} {
		membershipRealtimeExchange(t, downstream, upstream, `{"type":"response.create","response":{"max_output_tokens":10}}`)
		if turn.id == "second" {
			// A replay racing the second authorization cannot consume its
			// budget or attach the first response to the new request ID.
			require.NoError(t, upstream.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.created","response":{"id":"first"}}`)))
			require.NoError(t, upstream.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.done","response":{"id":"first","usage":{"total_tokens":15,"input_tokens":15,"output_tokens":0,"input_token_details":{"text_tokens":15}}}}`)))
		}
		forwarded := membershipRealtimeExchange(t, upstream, downstream, `{"type":"response.created","response":{"id":"`+turn.id+`"}}`)
		require.Contains(t, string(forwarded), turn.id)
		membershipRealtimeExchange(t, upstream, downstream, `{"type":"response.done","response":{"id":"`+turn.id+`","usage":`+turn.usage+`}}`)
		if turn.id == "first" {
			require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"member-test-group":2}`))
		}
	}
	require.NoError(t, upstream.Close())
	require.Nil(t, <-done)
	var records []model.MembershipBillingRecord
	require.NoError(t, db.Order("request_id").Find(&records).Error)
	require.Len(t, records, 2)
	require.Equal(t, model.MembershipSource, records[0].Source)
	require.Equal(t, model.MembershipWalletSource, records[1].Source)
	require.EqualValues(t, 20, records[1].ChargedQuota)
	for _, r := range records {
		var charge model.QualityCharge
		require.NoError(t, db.Where("business_key=?", "membership:"+r.RequestID).Take(&charge).Error)
		require.Equal(t, r.Source, charge.Source)
		require.Equal(t, r.ChargedQuota, charge.ChargedQuota)
		require.Positive(t, charge.ChargedQuota)
		require.Positive(t, charge.SentAtMS)
		require.NoError(t, model.CheckQualityChargeEvidence(db, charge))
		t.Logf("proof member_ws source=%s assessed=%d charged=%d sent_ms=%d", r.Source, r.ActualQuota, charge.ChargedQuota, charge.SentAtMS)
	}
	var user model.User
	require.NoError(t, db.First(&user, 777).Error)
	require.EqualValues(t, 9980, user.Quota)
}

func TestQualityRealtimeMixedAudioDoesNotAssignManualSend(t *testing.T) {
	db := qualityRealtimeLedger(t)
	client, downstream := newRealtimeWebSocketPair(t)
	target, upstream := newRealtimeWebSocketPair(t)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodGet, "/v1/realtime", nil)
	info := &relaycommon.RelayInfo{UserId: 17, TokenId: 5, RequestId: "mixed", UsingGroup: "g1", OriginModelName: "gpt-realtime", RelayFormat: types.RelayFormatOpenAIRealtime, ClientWs: client, TargetWs: target, ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gpt-realtime"}}
	info.PriceData.ModelRatio = 1
	info.PriceData.GroupRatioInfo.GroupRatio = 1
	info.UserSetting.QuotaWarningEnabled = common.GetPointer(false)
	info.UserSetting.BillingPreference = "wallet_only"
	info.ForcePreConsume = true
	require.Nil(t, service.PreConsumeBilling(ctx, 10, info))
	finished := make(chan *dto.RealtimeUsage, 1)
	go func() {
		_, u := OpenaiRealtimeHandler(ctx, info)
		finished <- u
	}()
	membershipRealtimeExchange(t, downstream, upstream, `{"type":"input_audio_buffer.append","audio":"AAAA"}`)
	membershipRealtimeExchange(t, downstream, upstream, `{"type":"response.create","response":{}}`)
	for _, id := range []string{"vad", "manual"} {
		membershipRealtimeExchange(t, upstream, downstream, `{"type":"response.done","response":{"id":"`+id+`","usage":{"total_tokens":3,"input_tokens":3,"input_token_details":{"text_tokens":3}}}}`)
	}
	require.NoError(t, upstream.Close())
	select {
	case usage := <-finished:
		require.NotNil(t, usage)
		require.Equal(t, 6, usage.TotalTokens)
		require.NoError(t, service.SettleBilling(ctx, info, usage.TotalTokens))
	case <-time.After(5 * time.Second):
		t.Fatal("mixed session did not drain")
	}
	var turns []model.QualityCharge
	require.NoError(t, db.Where("business_key LIKE ?", "realtime:%").Find(&turns).Error)
	require.Len(t, turns, 2)
	for _, turn := range turns {
		require.Equal(t, "review", turn.State)
		require.Zero(t, turn.SentAtMS)
		require.EqualValues(t, 3, turn.ChargedQuota)
	}
	var user model.User
	require.NoError(t, db.First(&user, 17).Error)
	require.EqualValues(t, 94, user.Quota)
}

func TestQualityRealtimeAutoRouteKeepsReservedLedger(t *testing.T) {
	t.Run("covered_to_uncovered", func(t *testing.T) { testRealtimeRouteChange(t, false) })
	t.Run("legacy_to_covered", func(t *testing.T) { testRealtimeRouteChange(t, true) })
}

func testRealtimeRouteChange(t *testing.T, legacy bool) {
	db := qualityRealtimeLedger(t)
	client, downstream := newRealtimeWebSocketPair(t)
	target, upstream := newRealtimeWebSocketPair(t)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodGet, "/v1/realtime", nil)
	info := &relaycommon.RelayInfo{UserId: 17, TokenId: 5, RequestId: "route-change", TokenGroup: "auto", UsingGroup: "g1", OriginModelName: "gpt-realtime", RelayFormat: types.RelayFormatOpenAIRealtime, ClientWs: client, TargetWs: target, ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gpt-realtime"}}
	info.PriceData.ModelRatio = 1
	info.PriceData.GroupRatioInfo.GroupRatio = 1
	info.UserSetting.QuotaWarningEnabled = common.GetPointer(false)
	info.UserSetting.BillingPreference = "wallet_only"
	info.ForcePreConsume = true
	info.TokenKey = "test"
	if legacy {
		info.UsingGroup = "uncovered"
		t.Setenv("KKAI_QUALITY_ENABLED", "0")
		require.NoError(t, model.InitQuality(db))
		require.Nil(t, service.PreConsumeBilling(ctx, 2, info))
		t.Setenv("KKAI_QUALITY_ENABLED", "1")
		require.NoError(t, model.InitQuality(db))
		info.UsingGroup = "g1"
	} else {
		require.Nil(t, service.PreConsumeBilling(ctx, 10, info))
		info.UsingGroup = "uncovered"
	}
	info.RetryIndex = 1
	finished := make(chan *dto.RealtimeUsage, 1)
	go func() {
		_, u := OpenaiRealtimeHandler(ctx, info)
		finished <- u
	}()
	membershipRealtimeExchange(t, downstream, upstream, `{"type":"response.create","response":{}}`)
	const done = `{"type":"response.done","response":{"id":"once","usage":{"total_tokens":3,"input_tokens":3,"input_token_details":{"text_tokens":3}}}}`
	membershipRealtimeExchange(t, upstream, downstream, done)
	require.NoError(t, upstream.WriteMessage(websocket.TextMessage, []byte(done)))
	require.NoError(t, upstream.Close())
	select {
	case usage := <-finished:
		require.NotNil(t, usage)
		require.Equal(t, 3, usage.TotalTokens)
		require.NoError(t, service.SettleBilling(ctx, info, usage.TotalTokens))
	case <-time.After(5 * time.Second):
		t.Fatal("uncovered reroute did not drain")
	}
	var turns []model.QualityCharge
	require.NoError(t, db.Where("business_key LIKE 'realtime:%'").Find(&turns).Error)
	if legacy {
		require.Empty(t, turns)
		var gap model.QualityBillingReceipt
		require.NoError(t, db.Take(&gap, "business_key=?", "relay:route-change").Error)
		require.False(t, gap.Atomic)
		require.EqualValues(t, 3, gap.ChargedQuota)
	} else {
		require.Len(t, turns, 1)
		require.EqualValues(t, 3, turns[0].ChargedQuota)
		require.Empty(t, turns[0].GroupUID)
		require.ErrorIs(t, model.CheckQualityChargeEvidence(db, turns[0]), model.ErrQualityReview)
	}
	var user model.User
	var token model.Token
	require.NoError(t, db.First(&user, 17).Error)
	require.NoError(t, db.First(&token, 5).Error)
	require.EqualValues(t, 97, user.Quota)
	require.Equal(t, 97, token.RemainQuota)
	require.Equal(t, 3, token.UsedQuota)
}
