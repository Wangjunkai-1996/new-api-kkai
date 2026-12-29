package model

import (
	"context"
	"math"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMembershipPostpaidConcurrentSettlementPreservesTaskFunds(t *testing.T) {
	user, catalog := setupMembershipTest(t)
	_, account := buyMembershipTest(t, user.Id, catalog, "gold", "postpay")
	task := membershipReservation(t, user.Id, "task:async", 30, 40)
	task.Scope = MembershipBillingScopeTask
	hold, err := ReserveMembershipBilling(task)
	require.NoError(t, err)
	require.EqualValues(t, 30, hold.ReservedQuota)
	key := Token{UserId: user.Id, Key: "limited", RemainQuota: 200, Status: common.TokenStatusEnabled, ExpiredTime: -1}
	require.NoError(t, DB.Create(&key).Error)
	var charges []MembershipRelayCharge
	for _, id := range []string{"concurrent-a", "concurrent-b"} {
		input := membershipReservation(t, user.Id, id, 150, 170)
		input.SkipToken, input.TokenID, input.TokenKey = false, key.Id, key.Key
		quote, err := BeginMembershipRelayBilling(input)
		require.NoError(t, err)
		require.Equal(t, MembershipSource, quote.Source)
		require.Zero(t, quote.ReservedQuota)
		charges = append(charges, MembershipRelayCharge{Quote: *quote, Actual: 50, Billable: true})
	}
	var count int64
	require.NoError(t, DB.Model(&MembershipBillingRecord{}).Where("billing_scope = ?", MembershipBillingScopeRelay).Count(&count).Error)
	assert.Zero(t, count)
	require.NoError(t, DB.First(account, account.ID).Error)
	assert.EqualValues(t, 30, account.AmountReserved)
	assert.Zero(t, account.AmountUsed)
	require.NoError(t, DB.First(&key, key.Id).Error)
	assert.Equal(t, 200, key.RemainQuota)
	assert.Zero(t, key.UsedQuota)
	start := make(chan struct{})
	results := make(chan error, 4)
	// Each terminal can be delivered twice, including after a lost response.
	for _, charge := range charges {
		for range 2 {
			go func() { <-start; _, err := charge.Settle(context.Background()); results <- err }()
		}
	}
	close(start)
	for range 4 {
		require.NoError(t, <-results)
	}
	totals := []int64{}
	var excess int64
	for _, charge := range charges {
		r, err := GetMembershipBillingRecord(charge.Quote.RequestID)
		require.NoError(t, err)
		assert.Equal(t, "settled", r.State)
		assert.Zero(t, r.ReservedQuota)
		assert.Zero(t, r.TokenReserved)
		totals = append(totals, r.ChargedQuota)
		excess += r.ExcessQuota
	}
	assert.ElementsMatch(t, []int64{50, 20}, totals)
	assert.EqualValues(t, 30, excess)
	charges[0].Actual++
	_, err = charges[0].Settle(context.Background())
	require.ErrorIs(t, err, ErrMembershipConflict)
	require.NoError(t, DB.First(&key, key.Id).Error)
	assert.Equal(t, 130, key.RemainQuota)
	assert.Equal(t, 70, key.UsedQuota)
	require.NoError(t, DB.First(&user, user.Id).Error)
	assert.EqualValues(t, 500, user.Quota)
	assert.EqualValues(t, 70, user.UsedQuota)
	assert.EqualValues(t, 2, user.RequestCount)
	require.NoError(t, DB.First(account, account.ID).Error)
	assert.Zero(t, account.Available())
	assert.EqualValues(t, 30, account.AmountReserved)
	// The zero available balance falls back before dispatch. Its own wallet
	// reservation and refund still work while independent task funds are held.
	fallback, err := BeginMembershipRelayBilling(membershipReservation(t, user.Id, "wallet-only", 15, 23))
	require.NoError(t, err)
	assert.Equal(t, MembershipWalletSource, fallback.Source)
	assert.EqualValues(t, 23, fallback.ReservedQuota)
	require.NoError(t, DB.First(&user, user.Id).Error)
	assert.EqualValues(t, 477, user.Quota)
	_, err = ReleaseMembershipBilling(fallback.RequestID)
	require.NoError(t, err)
	require.NoError(t, DB.First(&user, user.Id).Error)
	assert.EqualValues(t, 500, user.Quota)
	settled, err := SettleMembershipBilling(task.RequestID, 27)
	require.NoError(t, err)
	assert.EqualValues(t, 27, settled.ChargedQuota)
	require.NoError(t, DB.First(account, account.ID).Error)
	assert.EqualValues(t, 3, account.Available())
	assert.Zero(t, account.AmountReserved)
}

func TestMembershipPostpaidKeepsOriginalPeriodAndFiniteKey(t *testing.T) {
	user, catalog := setupMembershipTest(t)
	_, old := buyMembershipTest(t, user.Id, catalog, "gold", "period-a")
	key := Token{UserId: user.Id, Key: "limited", RemainQuota: 12, Status: common.TokenStatusEnabled, ExpiredTime: -1}
	require.NoError(t, DB.Create(&key).Error)
	input := membershipReservation(t, user.Id, "period-end", 10, 11)
	input.SkipToken, input.TokenID, input.TokenKey = false, key.Id, key.Key
	quote, err := BeginMembershipRelayBilling(input)
	require.NoError(t, err)
	require.NoError(t, DB.Model(old).Update("expires_at", common.GetTimestamp()-1).Error)
	_, current := buyMembershipTest(t, user.Id, catalog, "gold", "period-b")
	require.NotEqual(t, old.ID, current.ID)
	settled, err := (MembershipRelayCharge{Quote: *quote, Actual: 20, Billable: true}).Settle(context.Background())
	require.NoError(t, err)
	assert.EqualValues(t, 12, settled.ChargedQuota)
	assert.EqualValues(t, 8, settled.ExcessQuota)
	require.NoError(t, DB.First(&key, key.Id).Error)
	assert.Zero(t, key.RemainQuota)
	assert.Equal(t, 12, key.UsedQuota)
	require.NoError(t, DB.First(old, old.ID).Error)
	assert.EqualValues(t, 12, old.AmountUsed)
	require.NoError(t, DB.First(current, current.ID).Error)
	assert.Zero(t, current.AmountUsed)
}

func TestMembershipPostpaidExhaustionBetweenQuotes(t *testing.T) {
	user, catalog := setupMembershipTest(t)
	_, _ = buyMembershipTest(t, user.Id, catalog, "gold", "overlap")
	first := membershipReservation(t, user.Id, "first", 10, 20)
	next := membershipReservation(t, user.Id, "next", 10, 20)
	quote, err := BeginMembershipRelayBilling(first)
	require.NoError(t, err)
	r, err := (MembershipRelayCharge{Quote: *quote, Actual: 150, Billable: true}).Settle(context.Background())
	require.NoError(t, err)
	assert.EqualValues(t, 100, r.ChargedQuota)
	assert.EqualValues(t, 50, r.ExcessQuota)
	fallback, err := BeginMembershipRelayBilling(next)
	require.NoError(t, err)
	assert.Equal(t, MembershipWalletSource, fallback.Source)
	assert.EqualValues(t, 20, fallback.ReservedQuota)
	require.NoError(t, DB.First(&user, user.Id).Error)
	assert.EqualValues(t, 480, user.Quota)
}

func TestMembershipPostpaidRetiredControlsStayPrivateAndInactive(t *testing.T) {
	setupMembershipTest(t)
	require.NoError(t, DB.AutoMigrate(&Option{}))
	rows := []Option{
		{Key: "MembershipPilotHoldUserIDs", Value: "*"},
		{Key: "MembershipStandardHoldAdmission", Value: "1"},
		{Key: "MembershipBillingPilotEarlyReleaseSpent", Value: "123"},
		{Key: "MembershipPilotEarlyReleaseUserIDs", Value: "1,2"},
		{Key: "MembershipBillingPilotHoldSpent", Value: "456"},
	}
	for _, row := range rows {
		require.NoError(t, DB.Create(&row).Error)
		require.Error(t, UpdateOption(row.Key, "1"))
	}
	other := Option{Key: "UnrelatedOption", Value: "enabled"}
	require.NoError(t, DB.Create(&other).Error)
	all, err := AllOption()
	require.NoError(t, err)
	var visible []Option
	for _, option := range all {
		visible = append(visible, *option)
	}
	assert.Contains(t, visible, other)
	for _, row := range rows {
		assert.NotContains(t, visible, row)
	}
}

func TestMembershipPostpaidFiniteKeyUsageCounterSaturates(t *testing.T) {
	user, catalog := setupMembershipTest(t)
	_, account := buyMembershipTest(t, user.Id, catalog, "gold", "finite-key")
	token := Token{UserId: user.Id, Key: "postpaid-finite", RemainQuota: 100, UsedQuota: math.MaxInt32 - 10, Status: common.TokenStatusEnabled}
	require.NoError(t, DB.Create(&token).Error)
	var charges []MembershipRelayCharge
	for _, id := range []string{"a", "b"} {
		input := membershipReservation(t, user.Id, id, 8, 8)
		input.TokenID, input.TokenKey, input.SkipToken = token.Id, token.Key, false
		q, err := BeginMembershipRelayBilling(input)
		require.NoError(t, err)
		charges = append(charges, MembershipRelayCharge{Quote: *q, Actual: 8, Billable: true})
	}
	for _, charge := range charges {
		for range 2 {
			result, err := charge.Settle(context.Background())
			require.NoError(t, err)
			assert.EqualValues(t, 8, result.ChargedQuota)
		}
	}
	require.NoError(t, DB.First(account, account.ID).Error)
	require.NoError(t, DB.First(&token, token.Id).Error)
	assert.EqualValues(t, 16, account.AmountUsed)
	assert.Equal(t, 84, token.RemainQuota)
	assert.Equal(t, math.MaxInt32, token.UsedQuota)
	input := membershipReservation(t, user.Id, "after-saturation", 8, 8)
	input.TokenID, input.TokenKey, input.SkipToken = token.Id, token.Key, false
	_, err := BeginMembershipRelayBilling(input)
	require.NoError(t, err)
	input = membershipReservation(t, user.Id, "over-budget", 85, 85)
	input.TokenID, input.TokenKey, input.SkipToken = token.Id, token.Key, false
	_, err = BeginMembershipRelayBilling(input)
	assert.ErrorIs(t, err, ErrTaskBillingInsufficientToken)
}

func TestMembershipPostpaidOverlappingTaskKeepsOriginalFunding(t *testing.T) {
	for _, tc := range []struct {
		name, source string
		sub, wallet  int64
		success      bool
		used, left   int64
		key          int
	}{
		{"member-commit", MembershipSource, 60, 70, true, 90, 500, 910},
		{"member-release", MembershipSource, 60, 70, false, 40, 500, 960},
		{"wallet-commit", MembershipWalletSource, 120, 150, true, 75, 450, 875},
		{"wallet-release", MembershipWalletSource, 120, 150, false, 75, 500, 925},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task, account, funding := membershipTaskFixture(t, tc.sub, tc.wallet)
			ctx := context.Background()
			input := membershipReservation(t, task.UserId, "sync-before-task", 80, 90)
			input.TokenID, input.TokenKey, input.SkipToken = funding.TokenID, funding.TokenKey, false
			q, err := BeginMembershipRelayBilling(input)
			require.NoError(t, err)
			r, err := ReserveTaskBilling(ctx, task.ID, funding)
			require.NoError(t, err)
			require.Equal(t, tc.source, r.Membership.Source)
			charge := MembershipRelayCharge{Quote: *q, Actual: 75, Billable: true}
			for range 2 {
				_, err = charge.Settle(ctx)
				require.NoError(t, err)
			}
			if tc.success {
				require.NoError(t, DB.Model(task).Update("status", TaskStatusSuccess).Error)
				for range 2 {
					_, err = AdjustTaskBilling(ctx, task.ID, 50)
					require.NoError(t, err)
				}
			} else {
				require.NoError(t, DB.Model(task).Update("status", TaskStatusFailure).Error)
				for range 2 {
					_, err = RefundTaskBilling(ctx, task.ID)
					require.NoError(t, err)
				}
			}
			var u User
			var k Token
			require.NoError(t, DB.First(&u, task.UserId).Error)
			require.NoError(t, DB.First(&k, funding.TokenID).Error)
			require.NoError(t, DB.First(account, account.ID).Error)
			assert.Equal(t, tc.used, account.AmountUsed)
			assert.Zero(t, account.AmountReserved)
			assert.Equal(t, tc.left, u.Quota)
			assert.Equal(t, tc.key, k.RemainQuota)
			assert.Equal(t, 1000-tc.key, k.UsedQuota)
		})
	}
}
