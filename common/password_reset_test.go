package common

import (
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPasswordResetAcrossRedisClients(t *testing.T) {
	server := miniredis.RunT(t)
	a := redis.NewClient(&redis.Options{Addr: server.Addr()})
	b := redis.NewClient(&redis.Options{Addr: server.Addr()})
	prev, enabled := RDB, RedisEnabled
	t.Cleanup(func() {
		RDB, RedisEnabled = prev, enabled
		_ = a.Close()
		_ = b.Close()
	})
	RDB, RedisEnabled = a, true
	const scope = "tenant:42:user@example.org"
	require.NoError(t, StorePasswordResetCode(scope, "old-token"))
	require.NoError(t, StorePasswordResetCode(scope, "new-token"))
	RDB = b
	for _, tc := range []struct {
		key, code string
		want      bool
	}{
		{"user@example.org", "new-token", false},
		{scope, "old-token", false},
		{scope, "new-token", true},
		{scope, "new-token", false},
	} {
		ok, err := ConsumePasswordResetCode(tc.key, tc.code)
		require.NoError(t, err)
		assert.Equal(t, tc.want, ok)
	}
	require.NoError(t, StorePasswordResetCode(scope, "expiring-token"))
	server.FastForward(time.Duration(VerificationValidMinutes) * time.Minute)
	ok, err := ConsumePasswordResetCode(scope, "expiring-token")
	require.NoError(t, err)
	assert.False(t, ok)
	require.NoError(t, b.Close())
	require.Error(t, StorePasswordResetCode(scope, "unavailable"))
	ok, err = ConsumePasswordResetCode(scope, "unavailable")
	require.Error(t, err)
	assert.False(t, ok)
	assert.False(t, VerifyCodeWithKey(scope, "unavailable", PasswordResetPurpose))
}
