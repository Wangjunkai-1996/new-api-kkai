package model

import (
	"context"
	"net"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

// A cache outage follows the money commit. The durable outbox must retry
// invalidation and notification only. Optional Redis is a disposable fixture
// on loopback, with a dedicated, otherwise empty, marked database.
func TestQualityCacheRecovery(t *testing.T) {
	db, fence, due := workerFaultFixture(t, 1)
	oldClient, oldEnabled := common.RDB, common.RedisEnabled
	t.Cleanup(func() { common.RDB, common.RedisEnabled = oldClient, oldEnabled })
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var live *redis.Client
	if raw := os.Getenv("QUALITY_REDIS_TEST_PORT"); raw != "" {
		port, err := strconv.Atoi(raw)
		require.NoError(t, err)
		require.True(t, port > 1024 && port < 65536)
		live = redis.NewClient(&redis.Options{Addr: net.JoinHostPort("127.0.0.1", raw), DB: 15, MaxRetries: -1, ContextTimeoutEnabled: true})
		defer live.Close()
		marker, err := live.Get(ctx, "kkai:quality:test-fixture").Result()
		require.NoError(t, err)
		require.Equal(t, "disposable", marker)
		size, err := live.DBSize(ctx).Result()
		require.NoError(t, err)
		require.EqualValues(t, 1, size)
		ok, err := live.SetNX(ctx, getUserCacheKey(17), "old", time.Minute).Result()
		require.NoError(t, err)
		require.True(t, ok)
	}
	down := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", MaxRetries: -1})
	require.NoError(t, down.Close())
	common.RDB, common.RedisEnabled = down, true
	require.ErrorIs(t, RunQualitySettlement(ctx, fence, due), redis.ErrClosed)
	checkWorkerAccounting(t, db, 1, 0)
	// A cancelled lease must not attempt more cache work.
	stopped, stop := context.WithCancel(ctx)
	stop()
	require.ErrorIs(t, refreshQualityRefundCacheContext(stopped, &QualityCharge{UserID: 17}), context.Canceled)
	common.RDB, common.RedisEnabled = live, live != nil
	require.NoError(t, RunQualitySettlement(ctx, fence, due+59999))
	checkWorkerAccounting(t, db, 1, 0)
	if live != nil {
		require.Equal(t, "old", live.Get(ctx, getUserCacheKey(17)).Val())
	}
	require.NoError(t, RunQualitySettlement(ctx, fence, due+60000))
	require.NoError(t, RunQualitySettlement(ctx, fence, due+60001))
	if live != nil {
		require.ErrorIs(t, live.Get(ctx, getUserCacheKey(17)).Err(), redis.Nil)
	}
	checkWorkerAccounting(t, db, 1, 1)
}
