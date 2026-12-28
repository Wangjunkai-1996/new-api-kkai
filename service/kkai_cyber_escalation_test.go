package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestCyberEscalationAcrossKeysAndManualReactivation(t *testing.T) {
	db := newRiskActionTestDB(t)
	user, token, channel := seedRiskActionTargets(t, db, common.RoleCommonUser)
	second := model.Token{UserId: user.Id, Key: "another-test-token", Status: common.TokenStatusEnabled}
	require.NoError(t, db.Create(&second).Error)
	srv := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: srv.Addr()})
	t.Cleanup(func() { require.NoError(t, client.Close()) })
	store := NewRedisKKAIPolicyKeyCooldownStore(client)
	action := NewRiskActionService(db)
	clock := time.Unix(1_800_000_000, 0)
	action.now = func() time.Time { return clock }
	guard := NewKKAIPolicyIncidentGuardWithKeyCooldown(action, store)
	guard.now = action.now
	apiErr := newUpstreamPolicyTestError("cyber_policy", types.ErrorCode("cyber_policy"), http.StatusForbidden)
	ch := *types.NewChannelError(channel.Id, 1, channel.Name, false, channel.Key, true)
	tokenKey, ok := KKAIPolicyKeyCooldownRedisKey(newKKAIPolicyCooldownTestContext(user.Id, token.Id, "different-chat"))
	require.True(t, ok)
	otherKey, ok := KKAIPolicyKeyCooldownRedisKey(newKKAIPolicyCooldownTestContext(user.Id, second.Id, ""))
	require.True(t, ok)
	// Each request is outside the previous cooldown. The tenth violation
	// spans two keys and several distinct 10-minute and 1-hour windows.
	for i, step := range []struct{ minute, seconds int }{
		{0, 60}, {2, 60}, {4, 600}, {15, 60}, {17, 3600},
		{80, 60}, {82, 60}, {84, 600}, {96, 60}, {98, 0},
	} {
		clock = time.Unix(1_800_000_000, 0).Add(time.Duration(step.minute) * time.Minute)
		srv.SetTime(clock)
		current := token
		if i%2 == 1 {
			current = second
		}
		ctx := newKKAIPolicyGuardTestContext(t)
		ctx.Set("id", user.Id)
		ctx.Set("token_id", current.Id)
		ctx.Set("token_key", current.Key)
		ctx.Set(common.RequestIdKey, fmt.Sprintf("incident-%d", i))
		ctx.Request.Header.Del("X-Session-Id")
		detected, err := guard.HandleAPIError(ctx, ch, apiErr)
		require.NoError(t, err)
		require.True(t, detected)
		message := KKAIPolicyMessageForCyber(ctx)
		if i == 9 {
			assert.Contains(t, message, "人工复核")
			assert.NotContains(t, message, "秒")
			break
		}
		require.Contains(t, message, fmt.Sprintf("%d 秒", step.seconds))
		assert.Contains(t, message, "账号封禁")
		for idx, key := range []string{tokenKey, otherKey} {
			state, err := store.Check(context.Background(), key)
			require.NoError(t, err)
			want := step.seconds
			if step.seconds == 60 && idx != i%2 {
				want = 0
			}
			require.Equal(t, want, state.RetryAfter, "incident %d, token %d", i+1, idx)
		}
	}
	var saved model.User
	require.NoError(t, db.First(&saved, user.Id).Error)
	require.Equal(t, common.UserStatusDisabled, saved.Status)
	assert.Greater(t, saved.AuthVersion, user.AuthVersion)
	var disabledTokens int64
	require.NoError(t, db.Model(&model.Token{}).Where("status = ?", common.TokenStatusDisabled).Count(&disabledTokens).Error)
	assert.Zero(t, disabledTokens)
	require.NoError(t, db.First(&channel, channel.Id).Error)
	assert.Equal(t, common.ChannelStatusEnabled, channel.Status)
	var incident model.KKAIPolicyIncident
	require.NoError(t, db.Where("user_disabled = ?", true).First(&incident).Error)
	var event model.KKAIOutboxEvent
	require.NoError(t, db.Where("aggregate_id = ?", incident.EventID).First(&event).Error)
	var invalidated, invalidatedTokens int
	handler := RiskActionOutboxHandler{
		LookupIncident:       func(context.Context, int64, string) (model.KKAIPolicyIncident, error) { return incident, nil },
		InvalidateUser:       func(id int) error { invalidated = id; return nil },
		InvalidateUserTokens: func(id int) error { invalidatedTokens = id; return nil },
		RefreshChannels:      func() { t.Fatal("must not disable channel") },
		Notify:               func(p riskActionOutboxPayload) error { assert.True(t, p.UserDisabled); return nil },
	}
	require.NoError(t, handler.Handle(context.Background(), event))
	assert.Equal(t, user.Id, invalidated)
	assert.Equal(t, user.Id, invalidatedTokens)
	// Model the existing admin enable operation without deleting audit history.
	require.NoError(t, db.Model(&saved).Update("status", common.UserStatusEnabled).Error)
	input := upstreamClientPolicyCooldownInput(user, token, channel)
	input.cyberEscalation = true
	input.EventID = "after-review"
	result, err := action.Apply(context.Background(), input)
	require.NoError(t, err)
	assert.Equal(t, 60, result.CooldownSeconds)
	assert.False(t, result.UserDisabled)
}

func TestCyberEscalationRollingBoundariesAndReplay(t *testing.T) {
	for _, tc := range []struct {
		name          string
		ages          []int
		role, seconds int
		skipped       bool
	}{
		{"ten minutes excluded", []int{600, 200}, common.RoleCommonUser, 60, false},
		{"one hour excluded", []int{3600, 2800, 1200, 601}, common.RoleCommonUser, 60, false},
		{"one day excluded", []int{86400, 80000, 70000, 60000, 50000, 40000, 30000, 20000, 10000}, common.RoleCommonUser, 60, false},
		{"privileged review", []int{86399, 80000, 70000, 60000, 50000, 40000, 30000, 20000, 10000}, common.RoleAdminUser, 3600, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := newRiskActionTestDB(t)
			user, token, channel := seedRiskActionTargets(t, db, tc.role)
			action := NewRiskActionService(db)
			now := int64(1_800_000_000)
			clock := now
			action.now = func() time.Time { return time.Unix(clock, 0) }
			input := upstreamClientPolicyCooldownInput(user, token, channel)
			// Identical stream metadata cannot opt in to user penalties.
			_, err := action.Apply(context.Background(), input)
			require.NoError(t, err)
			input.cyberEscalation = true
			for i, age := range tc.ages {
				clock = now - int64(age)
				input.EventID = fmt.Sprintf("guard-%d", i)
				_, err := action.Apply(context.Background(), input)
				require.NoError(t, err)
				replay, err := action.Apply(context.Background(), input)
				require.NoError(t, err)
				require.True(t, replay.Replayed)
			}
			clock = now
			input.EventID = "last"
			result, err := action.Apply(context.Background(), input)
			require.NoError(t, err)
			assert.Equal(t, tc.seconds, result.CooldownSeconds)
			assert.Equal(t, tc.skipped, result.UserDisableSkipped)
			assert.False(t, result.UserDisabled)
			require.NoError(t, db.First(&user, user.Id).Error)
			assert.Equal(t, common.UserStatusEnabled, user.Status)
		})
	}
}

func TestCyberEmergencyCooldownCoversEveryUserKey(t *testing.T) {
	now := time.Now()
	first := newKKAIPolicyCooldownTestContext(900007, 41, "first")
	other, _ := KKAIPolicyKeyCooldownRedisKey(newKKAIPolicyCooldownTestContext(900007, 42, ""))
	isolated, _ := KKAIPolicyKeyCooldownRedisKey(newKKAIPolicyCooldownTestContext(900008, 42, ""))
	recordEmergencyCooldown(first, now, 600)
	assert.Equal(t, 599, CheckKKAIPolicyEmergencyKeyCooldown(other, now.Add(time.Second)).RetryAfter)
	assert.False(t, CheckKKAIPolicyEmergencyKeyCooldown(isolated, now).Blocked)
	assert.False(t, CheckKKAIPolicyEmergencyKeyCooldown(other, now.Add(10*time.Minute)).Blocked)
}

func TestCyberEscalationRollsBackSuspensionOnOutboxFailure(t *testing.T) {
	db := newRiskActionTestDB(t)
	user, token, channel := seedRiskActionTargets(t, db, common.RoleCommonUser)
	input := upstreamClientPolicyCooldownInput(user, token, channel)
	input.cyberEscalation = true
	action := NewRiskActionService(db)
	for i := 1; i < 10; i++ {
		input.EventID = fmt.Sprintf("committed-%d", i)
		_, err := action.Apply(context.Background(), input)
		require.NoError(t, err)
	}
	fail := errors.New("outbox unavailable")
	require.NoError(t, db.Callback().Create().Before("gorm:create").Register("test:cyber-rollback", func(tx *gorm.DB) {
		if tx.Statement.Schema != nil && tx.Statement.Schema.Name == "KKAIOutboxEvent" {
			tx.AddError(fail)
		}
	}))
	input.EventID = "rolled-back"
	result, err := action.Apply(context.Background(), input)
	require.ErrorIs(t, err, fail)
	assert.False(t, result.UserDisabled)
	var saved model.User
	require.NoError(t, db.First(&saved, user.Id).Error)
	assert.Equal(t, common.UserStatusEnabled, saved.Status)
	assert.Equal(t, user.AuthVersion, saved.AuthVersion)
	var count int64
	require.NoError(t, db.Model(&model.KKAIPolicyIncident{}).Count(&count).Error)
	assert.EqualValues(t, 9, count)
}

func TestCyberPolicyRelayLogShowsSafeAction(t *testing.T) {
	db := imageErrorLogTestDB(t)
	ctx := newKKAIPolicyGuardTestContext(t)
	ctx.Request.URL.Path = "/v1/responses"
	ctx.Set("id", 7)
	apiErr := newUpstreamPolicyTestError("cyber_policy provider-private-detail", types.ErrorCode("cyber_policy"), http.StatusForbidden)
	ch := *types.NewChannelError(10, 1, "policy", false, "upstream-secret", true)
	guard := NewKKAIPolicyIncidentGuardWithKeyCooldown(&kkaiPolicyGuardTestApplier{}, &fakeKKAIPolicyKeyCooldownStore{})
	detected, err := guard.HandleAPIError(ctx, ch, apiErr)
	require.NoError(t, err)
	ProcessChannelErrorAfterPolicy(ctx, ch, apiErr, nil, detected)
	var log model.Log
	require.NoError(t, db.First(&log).Error)
	assert.Contains(t, log.Content, "status_code=403")
	assert.Contains(t, log.Content, "API Key 将冷却 60 秒")
	assert.Contains(t, log.Content, "账号封禁")
	assert.NotContains(t, log.Content, "provider-private-detail")
	assert.NotContains(t, log.Content, "upstream-secret")
}
