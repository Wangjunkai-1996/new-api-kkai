package router

import (
	"net/url"
	"os"
	"regexp"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestSkydiveMigratedLoop(t *testing.T) {
	if os.Getenv("SKY_MIGRATED_DSN") == "" {
		t.Skip("launched by the local migration owner only")
	}
	bin := os.Getenv("SKY_SUB2_FIXTURE")
	require.NotEmpty(t, bin)
	runMedia(t, "postgres", bin)
	cache := common.RDB
	fence := "token:fence:" + common.GenerateHMAC("skyLoopback")
	require.EqualValues(t, 1, cache.Exists(t.Context(), fence).Val())
	loaded, err := model.GetUserCache(101)
	require.NoError(t, err)
	key, err := model.GetTokenByKey("skyLoopback", false)
	require.NoError(t, err)
	var bill model.SkydiveSession
	require.NoError(t, model.DB.First(&bill).Error)
	require.EqualValues(t, 2000-bill.Charged, loaded.Quota)
	require.EqualValues(t, 1500-bill.Charged, key.RemainQuota)
	t.Log("Redis token fence, refreshed user and token agree with PostgreSQL")
}

func useSkyMigratedDB(t *testing.T) {
	t.Helper()
	raw, addr, password := os.Getenv("SKY_MIGRATED_DSN"), os.Getenv("SKY_REDIS_ADDR"), os.Getenv("SKY_REDIS_PASS")
	u, err := url.Parse(raw)
	require.NoError(t, err)
	require.True(t, u.Scheme == "postgres" && u.Hostname() == "127.0.0.1" && u.Port() != "" && u.Path == "/postgres" && regexp.MustCompile("^search_path=kkai_image_test_[0-9]+&sslmode=disable$").MatchString(u.RawQuery))
	require.Regexp(t, "^127[.]0[.]0[.]1:[0-9]+$", addr)
	require.True(t, len(password) == 48)
	t.Setenv("SQL_DSN", raw)
	t.Setenv("LOG_SQL_DSN", "")
	gin.SetMode(gin.TestMode)
	common.IsMasterNode = false
	require.False(t, common.CanRunRuntimeAutoMigrate())
	require.NoError(t, model.InitDB())
	require.NoError(t, model.InitLogDB())
	pool, err := model.DB.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = pool.Close() })
	var schema string
	require.NoError(t, model.DB.Raw("SELECT current_schema()").Scan(&schema).Error)
	require.Equal(t, u.Query().Get("search_path"), schema)
	common.RedisEnabled = true
	common.RDB = redis.NewClient(&redis.Options{Addr: addr, Password: password, MaxRetries: -1})
	t.Cleanup(func() { _ = common.RDB.Close() })
	require.NoError(t, common.RDB.Ping(t.Context()).Err())
	require.EqualValues(t, 0, common.RDB.DBSize(t.Context()).Val())
}
