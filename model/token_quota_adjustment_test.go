package model

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupTokenQuotaAdjustmentModelTest(t *testing.T, remain, used int, status int) (User, Token) {
	t.Helper()
	truncateTables(t)
	resetBatchUpdateTestState(t)
	oldRedisEnabled := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = oldRedisEnabled })
	require.NoError(t, DB.AutoMigrate(&KKAIIdempotencyKey{}))
	require.NoError(t, DB.Exec("DELETE FROM kkai_idempotency_keys").Error)

	user := User{
		Username: "token-quota-adjust-" + common.GetRandomString(8),
		Password: "unused-password-hash",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
		Group:    "default",
		AffCode:  "token-quota-aff-" + common.GetRandomString(8),
		Quota:    9000000,
	}
	require.NoError(t, DB.Create(&user).Error)
	token := Token{
		UserId: user.Id, Key: "token-quota-key-" + common.GetRandomString(8),
		Name: "quota-adjustment", Status: status, ExpiredTime: -1,
		RemainQuota: remain, UsedQuota: used, Group: "default",
	}
	require.NoError(t, DB.Create(&token).Error)
	return user, token
}

func adjustTokenQuotaForTest(t *testing.T, user User, token Token, action string, quota int64, requestID string) (*TokenQuotaAdjustment, error) {
	t.Helper()
	return AdjustTokenQuota(context.Background(), TokenQuotaAdjustmentInput{
		UserID: user.Id, TenantID: user.TenantID, TokenID: token.Id,
		Action: action, Quota: quota, RequestID: requestID,
	})
}

func TestTokenQuotaAdjustmentRollbackPreservesTokenAndIdempotency(t *testing.T) {
	user, token := setupTokenQuotaAdjustmentModelTest(t, 100, 40, common.TokenStatusEnabled)
	const callbackName = "test:token_quota_adjustment_idempotency_failure"
	require.NoError(t, DB.Callback().Update().Before("gorm:update").Register(callbackName, func(tx *gorm.DB) {
		if tx.Statement.Table == "kkai_idempotency_keys" {
			tx.AddError(errors.New("injected idempotency write failure"))
		}
	}))
	t.Cleanup(func() { _ = DB.Callback().Update().Remove(callbackName) })

	_, err := adjustTokenQuotaForTest(t, user, token, "increase", 30, "rollback-1")
	require.Error(t, err)
	require.NoError(t, DB.Callback().Update().Remove(callbackName))
	var stored Token
	require.NoError(t, DB.First(&stored, token.Id).Error)
	assert.Equal(t, 100, stored.RemainQuota)
	assert.Equal(t, 40, stored.UsedQuota)
	var count int64
	require.NoError(t, DB.Model(&KKAIIdempotencyKey{}).Where("user_id = ? AND operation = ?", user.Id, tokenQuotaAdjustmentOperation).Count(&count).Error)
	assert.Zero(t, count)

	result, err := adjustTokenQuotaForTest(t, user, token, "increase", 30, "rollback-1")
	require.NoError(t, err)
	assert.False(t, result.Replayed)
	assert.Equal(t, int64(130), result.AfterQuota)
}

func TestTokenQuotaAdjustmentRepairsNegativeBalance(t *testing.T) {
	user, token := setupTokenQuotaAdjustmentModelTest(t, -20, 40, common.TokenStatusExhausted)
	for _, tc := range []struct {
		action string
		quota  int64
	}{
		{"increase", 19},
		{"decrease", 1},
	} {
		_, err := adjustTokenQuotaForTest(t, user, token, tc.action, tc.quota, "below-zero")
		require.ErrorIs(t, err, ErrTokenQuotaInsufficient)
	}
	stored := getTokenFromDB(t, token.Id)
	assert.Equal(t, -20, stored.RemainQuota)

	result, err := adjustTokenQuotaForTest(t, user, token, "increase", 20, "below-zero")
	require.NoError(t, err)
	want := TokenQuotaAdjustment{TokenID: token.Id, BeforeQuota: -20, ChangeQuota: 20, AfterQuota: 0}
	assert.Equal(t, want, *result)
	assert.Equal(t, common.TokenStatusExhausted, getTokenFromDB(t, token.Id).Status)

	_, err = adjustTokenQuotaForTest(t, user, token, "increase", 5, "positive")
	require.NoError(t, err)
	result, err = adjustTokenQuotaForTest(t, user, token, "increase", 20, "below-zero")
	require.NoError(t, err)
	want.Replayed = true
	assert.Equal(t, want, *result)
	stored = getTokenFromDB(t, token.Id)
	assert.Equal(t, 5, stored.RemainQuota)
	assert.Equal(t, common.TokenStatusEnabled, stored.Status)
	assert.Equal(t, 40, stored.UsedQuota)
}

func TestTokenQuotaAdjustmentConcurrentSameRequestAppliesOnce(t *testing.T) {
	user, token := setupTokenQuotaAdjustmentModelTest(t, 100, 40, common.TokenStatusEnabled)
	start := make(chan struct{})
	results := make([]*TokenQuotaAdjustment, 2)
	errorsSeen := make([]error, 2)
	var group sync.WaitGroup
	for i := range results {
		group.Add(1)
		go func(index int) {
			defer group.Done()
			<-start
			results[index], errorsSeen[index] = adjustTokenQuotaForTest(t, user, token, "increase", 30, "same-order")
		}(i)
	}
	close(start)
	group.Wait()
	for _, err := range errorsSeen {
		require.NoError(t, err)
	}
	assert.NotEqual(t, results[0].Replayed, results[1].Replayed)
	var stored Token
	require.NoError(t, DB.First(&stored, token.Id).Error)
	assert.Equal(t, 130, stored.RemainQuota)
	assert.Equal(t, 40, stored.UsedQuota)
}

func TestTokenQuotaAdjustmentConcurrentDifferentRequestsCannotOverspend(t *testing.T) {
	user, token := setupTokenQuotaAdjustmentModelTest(t, 100, 40, common.TokenStatusEnabled)
	start := make(chan struct{})
	errorsSeen := make([]error, 2)
	var group sync.WaitGroup
	for i := range errorsSeen {
		group.Add(1)
		go func(index int) {
			defer group.Done()
			<-start
			_, errorsSeen[index] = adjustTokenQuotaForTest(t, user, token, "decrease", 70, fmt.Sprintf("different-order-%d", index))
		}(i)
	}
	close(start)
	group.Wait()
	successes := 0
	insufficient := 0
	for _, err := range errorsSeen {
		if err == nil {
			successes++
		} else if errors.Is(err, ErrTokenQuotaInsufficient) {
			insufficient++
		} else {
			require.NoError(t, err)
		}
	}
	assert.Equal(t, 1, successes)
	assert.Equal(t, 1, insufficient)
	var stored Token
	require.NoError(t, DB.First(&stored, token.Id).Error)
	assert.Equal(t, 30, stored.RemainQuota)
	assert.Equal(t, 40, stored.UsedQuota)
}

func TestTokenQuotaAdjustmentPreservesPreConsumedUsage(t *testing.T) {
	user, token := setupTokenQuotaAdjustmentModelTest(t, 100, 40, common.TokenStatusEnabled)
	reserved, err := TryReserveTokenQuota(token.Id, token.Key, 20, false)
	require.NoError(t, err)
	require.True(t, reserved)
	result, err := adjustTokenQuotaForTest(t, user, token, "increase", 30, "after-reserve")
	require.NoError(t, err)
	assert.Equal(t, int64(80), result.BeforeQuota)
	assert.Equal(t, int64(110), result.AfterQuota)
	stored := getTokenFromDB(t, token.Id)
	assert.Equal(t, 110, stored.RemainQuota)
	assert.Equal(t, 60, stored.UsedQuota)

	result, err = adjustTokenQuotaForTest(t, user, token, "decrease", 70, "after-reserve-decrease")
	require.NoError(t, err)
	assert.Equal(t, int64(40), result.AfterQuota)
	stored = getTokenFromDB(t, token.Id)
	assert.Equal(t, 40, stored.RemainQuota)
	assert.Equal(t, 60, stored.UsedQuota)
}

func TestTokenQuotaAdjustmentOldSnapshotCannotRestoreExhaustedStatus(t *testing.T) {
	user, token := setupTokenQuotaAdjustmentModelTest(t, 0, 40, common.TokenStatusEnabled)
	stale := token
	result, err := adjustTokenQuotaForTest(t, user, token, "increase", 30, "recover-status")
	require.NoError(t, err)
	assert.Equal(t, int64(30), result.AfterQuota)
	require.ErrorIs(t, ValidateUserTokenRecord(&stale), ErrTokenInvalid)
	stored := getTokenFromDB(t, token.Id)
	assert.Equal(t, 30, stored.RemainQuota)
	assert.Equal(t, common.TokenStatusEnabled, stored.Status)
}

func TestTokenQuotaAdjustmentRejectsBatchUpdateMode(t *testing.T) {
	user, token := setupTokenQuotaAdjustmentModelTest(t, 100, 40, common.TokenStatusEnabled)
	common.BatchUpdateEnabled = true
	_, err := adjustTokenQuotaForTest(t, user, token, "increase", 30, "batch-disabled")
	require.ErrorIs(t, err, ErrTokenQuotaUnavailable)
	stored := getTokenFromDB(t, token.Id)
	assert.Equal(t, 100, stored.RemainQuota)
	assert.Equal(t, 40, stored.UsedQuota)
}

func TestTokenQuotaAdjustmentPostCommitCacheFailureCanReplay(t *testing.T) {
	user, token := setupTokenQuotaAdjustmentModelTest(t, 100, 40, common.TokenStatusEnabled)
	server := useUserCacheMiniRedis(t)
	_, err := GetTokenByKey(token.Key, true)
	require.NoError(t, err)
	const callbackName = "test:token_quota_adjustment_close_redis"
	require.NoError(t, DB.Callback().Update().After("gorm:update").Register(callbackName, func(tx *gorm.DB) {
		if tx.Statement.Table == "tokens" {
			server.Close()
		}
	}))
	t.Cleanup(func() { _ = DB.Callback().Update().Remove(callbackName) })

	_, err = adjustTokenQuotaForTest(t, user, token, "increase", 30, "cache-failure")
	require.Error(t, err)
	stored := getTokenFromDB(t, token.Id)
	assert.Equal(t, 130, stored.RemainQuota)

	require.NoError(t, server.Restart())
	require.NoError(t, common.RDB.Ping(context.Background()).Err())
	result, err := adjustTokenQuotaForTest(t, user, token, "increase", 30, "cache-failure")
	require.NoError(t, err)
	assert.True(t, result.Replayed)
	assert.Equal(t, int64(130), result.AfterQuota)
}
