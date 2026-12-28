package service

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCyberEscalationConcurrentKeysPostgres(t *testing.T) {
	dsn := os.Getenv("TEST_AUTH_CACHE_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("TEST_AUTH_CACHE_POSTGRES_DSN is required for concurrent row locks")
	}
	db, cleanup, err := openAuthCachePostgresTestDB(dsn)
	require.NoError(t, err)
	previous := common.MainDatabaseType()
	common.SetMainDatabaseType(common.DatabaseTypePostgreSQL)
	t.Cleanup(func() {
		common.SetMainDatabaseType(previous)
		assert.NoError(t, cleanup())
	})
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Token{}, &model.Channel{}, &model.KKAIPolicyIncident{}, &model.KKAIOutboxEvent{}))
	user, token, channel := seedRiskActionTargets(t, db, common.RoleCommonUser)
	other := model.Token{UserId: user.Id, Key: "second-key", Status: common.TokenStatusEnabled}
	alternate := model.Channel{Name: "alternate", Key: "second-provider", Status: common.ChannelStatusEnabled}
	require.NoError(t, db.Create(&other).Error)
	require.NoError(t, db.Create(&alternate).Error)
	action := NewRiskActionService(db)
	action.now = func() time.Time { return time.Unix(1_800_000_000, 0) }
	// Different channels and tokens must still contend on the same user.
	start := make(chan struct{})
	done := make(chan error, 10)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	for i := range 10 {
		input := upstreamClientPolicyCooldownInput(user, token, channel)
		if i%2 == 1 {
			input = upstreamClientPolicyCooldownInput(user, other, alternate)
		}
		input.cyberEscalation = true
		input.EventID = fmt.Sprintf("simultaneous-%d", i)
		go func() {
			<-start
			_, err := action.Apply(ctx, input)
			done <- err
		}()
	}
	close(start)
	for range 10 {
		assert.NoError(t, <-done)
	}
	var rows []model.KKAIPolicyIncident
	require.NoError(t, db.Order("id").Find(&rows).Error)
	require.Len(t, rows, 10)
	assert.True(t, rows[9].UserDisabled)
	for i, row := range rows[:9] {
		assert.False(t, row.UserDisabled)
		switch {
		case i < 2:
			assert.Equal(t, cyberKeyCooldown, row.ActionTaken)
		case i < 4:
			assert.Equal(t, cyberUserCooldown, row.ActionTaken)
		default:
			assert.Equal(t, cyberUserHour, row.ActionTaken)
		}
	}
	require.NoError(t, db.First(&user, user.Id).Error)
	assert.Equal(t, common.UserStatusDisabled, user.Status)
}
