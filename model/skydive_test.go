package model

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSkydiveRestrictedHold(t *testing.T) {
	require.NoError(t, DB.AutoMigrate(&SkydiveSession{}))
	truncateTables(t)
	user := User{Username: "skydive-scope", Group: "lab", Quota: 1200, Status: common.UserStatusEnabled}
	require.NoError(t, DB.Create(&user).Error)
	key := Token{UserId: user.Id, Key: "skydive-scope", RemainQuota: 900, Status: common.TokenStatusEnabled,
		ExpiredTime: time.Now().Add(time.Hour).Unix(), ModelLimitsEnabled: true, ModelLimits: "skydive"}
	require.NoError(t, DB.Create(&key).Error)
	scope := SkydiveScope{UserGroup: user.Group, Key: key.Key, ClientIP: "127.0.0.1"}
	const id = "46b7ecba-6d3d-49d5-aa30-34ead0981330"
	// These changes occur after authentication but before the wallet transaction.
	for _, mutation := range []struct {
		field           string
		value, original any
	}{
		{"key", "rotated", key.Key}, {"group", "other", ""}, {"expired_time", -1, key.ExpiredTime},
		{"model_limits_enabled", false, true}, {"model_limits", "skydive,text", "skydive"},
		{"unlimited_quota", true, false}, {"cross_group_retry", true, false}, {"allow_ips", "192.0.2.1", ""},
	} {
		require.NoError(t, DB.Model(&Token{}).Where("id = ?", key.Id).Update(mutation.field, mutation.value).Error)
		require.ErrorIs(t, ReserveSkydive(t.Context(), id, user.Id, key.Id, 600, scope), ErrTaskBillingInvalidRequest, mutation.field)
		require.NoError(t, DB.Model(&Token{}).Where("id = ?", key.Id).Update(mutation.field, mutation.original).Error)
	}
	require.NoError(t, DB.Model(&user).Update("group", "revoked").Error)
	require.ErrorIs(t, ReserveSkydive(t.Context(), id, user.Id, key.Id, 600, scope), ErrTaskBillingInvalidRequest)
	var count int64
	require.NoError(t, DB.Model(&SkydiveSession{}).Where("id = ?", id).Count(&count).Error)
	assert.Zero(t, count)
	require.NoError(t, DB.First(&user, user.Id).Error)
	require.NoError(t, DB.First(&key, key.Id).Error)
	assert.EqualValues(t, 1200, user.Quota)
	assert.Equal(t, 900, key.RemainQuota)
}

func TestSkydiveWallet(t *testing.T) {
	t.Setenv("WALLET_REFUND_TRACKING_ENABLED", "false")
	require.NoError(t, DB.AutoMigrate(&SkydiveSession{}))
	truncateTables(t)
	t.Cleanup(func() { DB.Exec("DELETE FROM skydive_sessions") })
	ctx := context.Background()
	u := User{Username: "sky-test", Quota: 1500, Status: common.UserStatusEnabled}
	require.NoError(t, DB.Create(&u).Error)
	token := Token{UserId: u.Id, Status: common.TokenStatusEnabled, Key: "test-skydive-wallet", RemainQuota: 900, ExpiredTime: time.Now().Add(time.Hour).Unix(), ModelLimitsEnabled: true, ModelLimits: "skydive"}
	require.NoError(t, DB.Create(&token).Error)
	id := "6c82486a-ebea-49fa-a455-1841467d1320"
	reserve := func(k string, rate int) error {
		return ReserveSkydive(ctx, k, u.Id, token.Id, rate, SkydiveScope{UserGroup: u.Group, Key: token.Key})
	}
	verify := func(balance int64, quota int) {
		var user User
		var tok Token
		require.NoError(t, DB.First(&user, u.Id).Error)
		require.NoError(t, DB.First(&tok, token.Id).Error)
		assert.Equal(t, balance, user.Quota)
		assert.Equal(t, quota, tok.RemainQuota)
		assert.Equal(t, 900-quota, tok.UsedQuota)
	}
	require.ErrorIs(t, reserve(id, 1600), ErrTaskBillingInsufficientWallet)
	require.ErrorIs(t, reserve(id, 1000), ErrTaskBillingInsufficientToken)
	verify(1500, 900)
	require.NoError(t, reserve(id, 600))
	verify(900, 300)
	assert.ErrorIs(t, reserve(id, 600), ErrTaskBillingStateConflict)
	require.NoError(t, MeterSkydive(ctx, id, 12349))
	assert.Error(t, MeterSkydive(ctx, id, 1000))
	_, _, err := FinishSkydive(ctx, id, 60001)
	require.Error(t, err)
	verify(900, 300)
	var wg sync.WaitGroup
	applied := make(chan bool, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, ok, e := FinishSkydive(ctx, id, 12349)
			assert.NoError(t, e)
			assert.Equal(t, 130, r.Charged)
			applied <- ok
		}()
	}
	wg.Wait()
	close(applied)
	n := 0
	for ok := range applied {
		if ok {
			n++
		}
	}
	assert.Equal(t, 1, n)
	verify(1370, 770)
	assert.Error(t, reserve(id, 600))
	verify(1370, 770)
	id2 := id[:35] + "1"
	require.NoError(t, reserve(id2, 600))
	_, ok, err := FinishSkydive(ctx, id2, 0)
	require.NoError(t, err)
	assert.True(t, ok)
	verify(1370, 770)
	id3 := id[:35] + "2"
	require.NoError(t, reserve(id3, 600))
	require.NoError(t, MeterSkydive(ctx, id3, 5001))
	require.NoError(t, DB.Model(&SkydiveSession{}).Where("id = ?", id3).Update("expires", 1).Error)
	require.NoError(t, ReapSkydive(ctx, u.Id))
	verify(1310, 710)
	_, ok, err = FinishSkydive(ctx, id3, 60000)
	assert.NoError(t, err)
	assert.False(t, ok)
	verify(1310, 710)
	var logs []Log
	require.NoError(t, DB.Where("user_id = ? AND model_name = ?", u.Id, "skydive").Order("id").Find(&logs).Error)
	require.Len(t, logs, 2)
	require.Equal(t, 130, logs[0].Quota)
	require.Equal(t, 60, logs[1].Quota)
	require.Equal(t, "skydive:"+id3, logs[1].RequestId)
}
func TestSkydiveBoundaries(t *testing.T) {
	for _, v := range [][2]int64{{0, 0}, {1, 17}, {1000, 17}, {1001, 33}, {59999, 1001}, {60000, 1001}} {
		q, e := (SkydiveSession{UsedMS: v[0], PerMinute: 1001}).cost()
		require.NoError(t, e)
		assert.EqualValues(t, v[1], q)
	}
	for _, v := range []SkydiveSession{{UsedMS: -1, PerMinute: 600}, {UsedMS: 60001, PerMinute: 600}, {UsedMS: 100, PerMinute: 1 << 40}} {
		_, e := v.cost()
		assert.Error(t, e)
	}
}

func TestSkydiveFunding(t *testing.T) {
	t.Setenv("WALLET_REFUND_TRACKING_ENABLED", "true")
	db := setupTopUpFinalizeTestDB(t)
	oldLog := LOG_DB
	LOG_DB = db
	t.Cleanup(func() { LOG_DB = oldLog })
	require.NoError(t, db.AutoMigrate(&Log{}, &Token{}, &SkydiveSession{}, &Task{}, &MembershipBillingRecord{}, &KKAIImageGeneration{}, &Midjourney{}))
	require.NoError(t, db.AutoMigrate(WalletRefundSchemaModels()...))
	require.NoError(t, InstallWalletRefundTrigger(db))
	owner := User{Username: "sky-funds", Status: common.UserStatusEnabled, Quota: 1000}
	require.NoError(t, db.Create(&owner).Error)
	require.NoError(t, db.Create(&WalletRefundFundingAccount{UserID: owner.Id, Ready: true}).Error)
	fund := WalletRefundFundingLot{UserID: owner.Id, SourceKind: "topup", SourceKey: "1", TopUpID: 1, CompletedAt: 5, TotalQuota: 1000, AvailableQuota: 1000, PriceNumerator: 1, PriceDenominator: 1, TermsVersion: WalletRefundTermsVersion}
	require.NoError(t, db.Create(&fund).Error)
	key := Token{Key: "sky-funds", UserId: owner.Id, Status: common.TokenStatusEnabled, RemainQuota: 600, ExpiredTime: time.Now().Add(time.Hour).Unix(), ModelLimitsEnabled: true, ModelLimits: "skydive"}
	require.NoError(t, db.Create(&key).Error)
	ctx := context.Background()
	id := "0af3816b-b3ef-49a9-a353-557eedc01ef8"
	require.NoError(t, ReserveSkydive(ctx, id, owner.Id, key.Id, 600, SkydiveScope{UserGroup: owner.Group, Key: key.Key}))
	require.NoError(t, db.First(&fund, fund.ID).Error)
	require.EqualValues(t, 600, fund.ReservedQuota)
	require.NoError(t, db.Model(&key).Update("status", common.TokenStatusExhausted).Error)
	_, applied, err := FinishSkydive(ctx, id, 12200)
	require.NoError(t, err)
	require.True(t, applied)
	require.NoError(t, db.First(&key, key.Id).Error)
	require.Equal(t, common.TokenStatusEnabled, key.Status)
	require.Equal(t, 470, key.RemainQuota)
	require.NoError(t, db.First(&owner, owner.Id).Error)
	require.EqualValues(t, 870, owner.Quota)
	require.NoError(t, db.First(&fund, fund.ID).Error)
	require.EqualValues(t, 0, fund.ReservedQuota)
	require.EqualValues(t, 870, fund.AvailableQuota)
	require.EqualValues(t, 130, fund.ConsumedQuota)
	id = id[:35] + "9"
	require.NoError(t, ReserveSkydive(ctx, id, owner.Id, key.Id, 470, SkydiveScope{UserGroup: owner.Group, Key: key.Key}))
	require.NoError(t, db.Model(&key).Update("status", common.TokenStatusDisabled).Error)
	_, _, err = FinishSkydive(ctx, id, 0)
	require.NoError(t, err)
	require.NoError(t, db.First(&key, key.Id).Error)
	require.Equal(t, common.TokenStatusDisabled, key.Status)
	require.Equal(t, 470, key.RemainQuota)
}

// A missing log sink must neither roll back a settled wallet nor lose the
// recovery marker. A late retry cannot create a second consume entry.
func TestSkydiveUsageRecovery(t *testing.T) {
	t.Setenv("WALLET_REFUND_TRACKING_ENABLED", "false")
	require.NoError(t, DB.AutoMigrate(&SkydiveSession{}))
	truncateTables(t)
	old := LOG_DB
	enabled := common.LogConsumeEnabled
	t.Cleanup(func() { common.LogConsumeEnabled = enabled })
	t.Cleanup(func() { LOG_DB = old; DB.Exec("DELETE FROM skydive_sessions") })
	ctx := context.Background()
	user := User{Username: "sky-usage", Group: "lab", Quota: 1200, Status: common.UserStatusEnabled}
	require.NoError(t, DB.Create(&user).Error)
	token := Token{Key: "usage-fixture", Name: "practice", UserId: user.Id, RemainQuota: 1200, ExpiredTime: time.Now().Add(time.Hour).Unix(), ModelLimitsEnabled: true, ModelLimits: "skydive", Status: common.TokenStatusEnabled}
	require.NoError(t, DB.Create(&token).Error)
	id := "5e7501eb-d4dd-434d-a3d2-9a366f5fc002"
	require.NoError(t, ReserveSkydive(ctx, id, user.Id, token.Id, 600, SkydiveScope{UserGroup: user.Group, Key: token.Key}))
	common.LogConsumeEnabled = false
	result, changed, err := FinishSkydive(ctx, id, 1001)
	require.NoError(t, err)
	require.True(t, changed && result.Closed && result.LogPending)
	require.Equal(t, 20, result.Charged)
	other := id[:35] + "3"
	require.ErrorIs(t, ReserveSkydive(ctx, other, user.Id, token.Id, 600, SkydiveScope{UserGroup: user.Group, Key: token.Key}), ErrTaskAccountingNotReady)
	require.ErrorIs(t, ReapSkydive(ctx, 0), ErrTaskAccountingNotReady)
	var count int64
	require.NoError(t, LOG_DB.Model(&Log{}).Where("request_id = ?", "skydive:"+id).Count(&count).Error)
	require.Zero(t, count)
	common.LogConsumeEnabled = true
	LOG_DB = nil
	require.ErrorIs(t, ReserveSkydive(ctx, other, user.Id, token.Id, 600, SkydiveScope{UserGroup: user.Group, Key: token.Key}), ErrTaskAccountingNotReady)
	require.ErrorIs(t, ReapSkydive(ctx, 0), ErrTaskAccountingNotReady)
	LOG_DB = old
	require.NoError(t, ReapSkydive(ctx, 0))
	// Model a separate log commit followed by an interrupted marker update.
	require.NoError(t, DB.Model(&result).Update("log_pending", true).Error)
	require.NoError(t, ReapSkydive(ctx, 0))
	require.NoError(t, DB.Where("id = ?", id).First(&result).Error)
	require.False(t, result.LogPending)
	var logs []Log
	require.NoError(t, LOG_DB.Where("request_id = ?", "skydive:"+id).Find(&logs).Error)
	require.Len(t, logs, 1)
	require.Equal(t, 20, logs[0].Quota)
	require.Equal(t, 2, logs[0].UseTime)
	require.Equal(t, "lab", logs[0].Group)
	require.Equal(t, "practice", logs[0].TokenName)
	require.NoError(t, DB.First(&user, user.Id).Error)
	require.EqualValues(t, 1180, user.Quota)
	require.EqualValues(t, 1, user.RequestCount)
	require.ErrorIs(t, ReserveSkydive(ctx, id, user.Id, token.Id, 600, SkydiveScope{UserGroup: user.Group, Key: token.Key}), ErrTaskBillingStateConflict)
}

func TestSkydiveCheckpointReplay(t *testing.T) {
	require.NoError(t, DB.AutoMigrate(&SkydiveSession{}))
	row := SkydiveSession{ID: "49af47f4-d612-4bf5-ba8a-41316b12c202", UserID: 3, TokenID: 11, UseGroup: "test", PerMinute: 600}
	t.Cleanup(func() { DB.Delete(&row) })
	ctx := context.Background()
	require.ErrorIs(t, MeterSkydive(ctx, row.ID, 0), ErrTaskBillingStateConflict)
	require.NoError(t, DB.Create(&row).Error)
	for _, ms := range []int64{0, 1, 5001, 5001, 60000, 60000} {
		require.NoError(t, MeterSkydive(ctx, row.ID, ms))
	}
	require.ErrorIs(t, MeterSkydive(ctx, row.ID, 59999), ErrTaskBillingStateConflict)
	require.ErrorIs(t, MeterSkydive(ctx, row.ID, 60001), ErrTaskBillingInvalidRequest)
	require.NoError(t, DB.Model(&row).Update("closed", true).Error)
	require.ErrorIs(t, MeterSkydive(ctx, row.ID, 60000), ErrTaskBillingStateConflict)
}

func TestSkydiveTimedOrdinaryKey(t *testing.T) {
	t.Setenv("WALLET_REFUND_TRACKING_ENABLED", "false")
	require.NoError(t, DB.AutoMigrate(&SkydiveSession{}))
	truncateTables(t)
	user := User{Username: "limited-key", Group: "lab", Quota: 1200, Status: common.UserStatusEnabled}
	require.NoError(t, DB.Create(&user).Error)
	key := Token{UserId: user.Id, Key: "ordinary", RemainQuota: 900, Status: common.TokenStatusEnabled, ExpiredTime: -1}
	require.NoError(t, DB.Create(&key).Error)
	scope := SkydiveScope{UserGroup: user.Group, Key: key.Key, ClientIP: "127.0.0.1", PinnedTokenID: key.Id}
	now := time.Now().Unix()
	const id = "5504e364-b267-4d7d-9ea1-a6488fa8cdcf"
	for _, deadline := range []int64{0, now, now + 90000} {
		scope.AdmissionUntil = deadline
		require.ErrorIs(t, ReserveSkydive(t.Context(), id, user.Id, key.Id, 600, scope), ErrTaskBillingInvalidRequest)
	}
	scope.AdmissionUntil = now + 120
	scope.PinnedTokenID++
	require.ErrorIs(t, ReserveSkydive(t.Context(), id, user.Id, key.Id, 600, scope), ErrTaskBillingInvalidRequest)
	scope.PinnedTokenID = key.Id
	for _, mutation := range []struct {
		field         string
		deny, restore any
	}{
		{"expired_time", now - 1, -1}, {"allow_ips", "192.0.2.1", ""}, {"unlimited_quota", true, false},
		{"cross_group_retry", true, false}, {"model_limits_enabled", true, false},
	} {
		require.NoError(t, DB.Model(&Token{}).Where("id = ?", key.Id).Update(mutation.field, mutation.deny).Error)
		require.ErrorIs(t, ReserveSkydive(t.Context(), id, user.Id, key.Id, 600, scope), ErrTaskBillingInvalidRequest, mutation.field)
		require.NoError(t, DB.Model(&Token{}).Where("id = ?", key.Id).Update(mutation.field, mutation.restore).Error)
	}
	require.NoError(t, ReserveSkydive(t.Context(), id, user.Id, key.Id, 600, scope))
	var after Token
	require.NoError(t, DB.First(&after, key.Id).Error)
	assert.Equal(t, 300, after.RemainQuota)
	r, _, err := FinishSkydive(t.Context(), id, 0)
	require.NoError(t, err)
	assert.True(t, r.Closed)
	assert.Zero(t, r.Charged)
	require.NoError(t, DB.First(&after, key.Id).Error)
	assert.Equal(t, 900, after.RemainQuota)
}
