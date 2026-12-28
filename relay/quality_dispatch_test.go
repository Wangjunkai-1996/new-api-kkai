package relay

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/require"
)

func TestQualityResponsesSocketAndSDKDispatch(t *testing.T) {
	db := setupRelayChannelDB(t)
	t.Setenv("KKAI_QUALITY_ENABLED", "1")
	t.Setenv("KKAI_QUALITY_MODEL_ALIASES", "")
	previous := common.BatchUpdateEnabled
	common.BatchUpdateEnabled = false
	t.Cleanup(func() {
		common.BatchUpdateEnabled = previous
		t.Setenv("KKAI_QUALITY_ENABLED", "0")
		require.NoError(t, model.InitQuality(db))
	})
	require.NoError(t, db.Migrator().CreateTable(model.QualityModels()...))
	require.NoError(t, db.Create(&model.QualitySettings{SettlementTime: "01:00", Version: 1}).Error)
	require.NoError(t, model.InitQuality(db))
	require.NoError(t, db.Create(&model.QualityPolicy{GroupKey: "fast", GroupUID: "uid"}).Error)
	client, server, cleanup := newTestWebSocketPair(t)
	defer cleanup()
	s := &responsesWSSession{ctx: context.Background(), target: client}
	info := &relaycommon.RelayInfo{UserId: 3, IsPlayground: true, UsingGroup: "fast", OriginModelName: "gpt-5"}
	for _, requestID := range []string{"first", "another"} {
		info.RequestId = requestID
		a, err := service.BeginQualityDispatch(info)
		require.NoError(t, err)
		require.NotNil(t, a)
		before := time.Now().UnixMilli()
		require.NoError(t, s.writeCreate(a, []byte(`{"type":"response.create"}`)))
		_, _, err = server.ReadMessage()
		require.NoError(t, err)
		var c model.QualityCharge
		require.NoError(t, db.Take(&c, "request_id=?", requestID).Error)
		require.Equal(t, "uid", c.GroupUID)
		require.GreaterOrEqual(t, c.SentAtMS, before)
		require.Empty(t, c.ReviewReason)
	}
	// The SDK owns its HTTP request. The context still carries write
	// callbacks and a second successful write must not be assumed billable.
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	defer upstream.Close()
	info.RequestId = "sdk"
	ctx, finish, err := service.TraceQualitySDK(context.Background(), info)
	require.NoError(t, err)
	for range 2 {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, upstream.URL, http.NoBody)
		require.NoError(t, err)
		resp, err := upstream.Client().Do(req)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
	}
	finish()
	var sdk model.QualityCharge
	require.NoError(t, db.Take(&sdk, "request_id=?", "sdk").Error)
	require.Positive(t, sdk.SentAtMS)
	require.Equal(t, "ambiguous_dispatch", sdk.ReviewReason)
}
