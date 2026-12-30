package channel

import (
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestQualityDispatchHTTPRetryAndAtomicSettlement(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	oldDB, oldBatch, oldRedis, oldDialect := model.DB, common.BatchUpdateEnabled, common.RedisEnabled, common.MainDatabaseType()
	model.DB, common.BatchUpdateEnabled, common.RedisEnabled = db, false, false
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	t.Setenv("KKAI_QUALITY_ENABLED", "1")
	t.Setenv("WALLET_REFUND_TRACKING_ENABLED", "false")
	t.Setenv("KKAI_QUALITY_MODEL_ALIASES", "")
	t.Cleanup(func() {
		t.Setenv("KKAI_QUALITY_ENABLED", "0")
		require.NoError(t, model.InitQuality(db))
		sqlDB.Close()
		model.DB, common.BatchUpdateEnabled, common.RedisEnabled = oldDB, oldBatch, oldRedis
		common.SetMainDatabaseType(oldDialect)
	})
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Token{}))
	require.NoError(t, db.Migrator().CreateTable(model.QualityModels()...))
	require.NoError(t, db.Create(&model.QualitySettings{SettlementTime: "01:00", Version: 1}).Error)
	require.NoError(t, model.InitQuality(db))
	require.NoError(t, db.Create(&model.User{Id: 8, Username: "quality", Quota: 1_000_000}).Error)
	require.NoError(t, db.Create(&model.Token{Id: 9, UserId: 8, Key: "test-key", RemainQuota: 500}).Error)
	for _, key := range []string{"alpha", "beta"} {
		require.NoError(t, db.Create(&model.QualityPolicy{GroupKey: key, GroupUID: "uid-" + key}).Error)
	}
	t.Run("write_callback_after_response", func(t *testing.T) {
		for _, replay := range []bool{false, true} {
			id := "late"
			if replay {
				id = "replay"
			}
			o := model.QualityOrigin{UserID: 8, RequestID: id, BusinessKey: "relay:" + id, GroupKey: "alpha", Model: "gpt-5.4"}
			c, err := model.BeginQualityAttempt(o, "wallet", 0)
			require.NoError(t, err)
			ctx, finish := service.TraceQualityHTTP(t.Context(), c)
			trace := httptrace.ContextClientTrace(ctx)
			require.NotNil(t, trace)
			trace.WroteHeaders()
			if replay {
				trace.WroteRequest(httptrace.WroteRequestInfo{})
				trace.WroteHeaders()
			}
			require.NoError(t, finish())
			actual, err := model.FindQualityAttempt(o)
			require.NoError(t, err)
			require.Zero(t, actual.SentAtMS)
			trace.WroteRequest(httptrace.WroteRequestInfo{})
			actual, err = model.FindQualityAttempt(o)
			require.NoError(t, err)
			require.Positive(t, actual.SentAtMS)
			var proofs []model.QualityDispatchProof
			require.NoError(t, db.Where("charge_id=?", c.ChargeID).Find(&proofs).Error)
			if replay {
				require.Equal(t, "ambiguous_dispatch", actual.ReviewReason)
				require.Empty(t, proofs)
			} else {
				require.Empty(t, actual.ReviewReason)
				require.Len(t, proofs, 1)
				require.Equal(t, actual.SentAtMS, proofs[0].SentAtMS)
			}
		}
	})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/alpha" {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	service.InitHttpClient()
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}, UserId: 8, TokenId: 9, TokenKey: "test-key", RequestId: "local-retry", UsingGroup: "alpha", TokenGroup: "auto", OriginModelName: "gpt-5.4", ForcePreConsume: true, StartTime: time.Now().Add(-time.Hour)}
	info.UserSetting.BillingPreference = "wallet_only"
	require.Nil(t, service.PreConsumeBilling(ctx, 40, info))
	var lastSend int64
	for _, group := range []string{"alpha", "beta"} {
		info.ResetAttemptTiming()
		info.UsingGroup = group
		request, err := http.NewRequest(http.MethodPost, server.URL+"/"+group, strings.NewReader("test"))
		require.NoError(t, err)
		lastSend = time.Now().UnixMilli()
		response, err := doRequest(ctx, request, info)
		require.NoError(t, err)
		require.NoError(t, response.Body.Close())
	}
	require.NoError(t, service.SettleBilling(ctx, info, 30))
	var charge model.QualityCharge
	require.NoError(t, db.Where("request_id=?", info.RequestId).Take(&charge).Error)
	require.Equal(t, "uid-beta", charge.GroupUID)
	require.Equal(t, "settled", charge.State)
	require.Equal(t, 2, charge.Attempt)
	require.GreaterOrEqual(t, charge.SentAtMS, lastSend)
	require.EqualValues(t, 30, charge.ChargedQuota)
	require.NoError(t, model.CheckQualityChargeEvidence(db, charge))
	var token model.Token
	var payer model.User
	require.NoError(t, db.First(&token, 9).Error)
	require.NoError(t, db.First(&payer, 8).Error)
	require.Equal(t, 470, token.RemainQuota)
	require.EqualValues(t, 999970, payer.Quota)
}
