package model

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestQualityWalletStandaloneTaskCorrections(t *testing.T) {
	for _, tc := range []string{"tracked", "reset_key", "missing_receipt", "wrong_owner", "missing_account", "tracking_off", "legacy"} {
		t.Run(tc, func(t *testing.T) {
			ctx := t.Context()
			db, _, _ := qualityRecoveryFixture(t, time.Now().Add(-time.Hour).UnixMilli(), tc != "legacy")
			require.NoError(t, db.AutoMigrate(&Task{}, &KKAIOutboxEvent{}, &Token{}))
			t.Setenv("KKAI_QUALITY_ENABLED", "0")
			require.NoError(t, InitQuality(db))
			require.False(t, QualityReady())
			task := Task{ID: 221, UserId: 17, Group: "default", Status: TaskStatusSuccess}
			require.NoError(t, db.Create(&task).Error)
			request := TaskBillingReservationRequest{Quota: 40, Source: "wallet", SkipToken: true}
			if tc == "reset_key" {
				request.SkipToken, request.TokenID = false, 42
				require.NoError(t, db.Create(&Token{Id: 42, UserId: 17, RemainQuota: 100}).Error)
			}
			_, err := ReserveTaskBilling(ctx, task.ID, request)
			require.NoError(t, err)
			require.NoError(t, CompleteTaskBillingRecovery(ctx, task.ID))
			var charges int64
			require.NoError(t, db.Model(&QualityCharge{}).Count(&charges).Error)
			require.Zero(t, charges)

			const key = "task:221"
			review := true
			switch tc {
			case "missing_receipt":
				require.NoError(t, db.Where("request_id=?", key).Delete(&WalletRefundUsage{}).Error)
			case "wrong_owner":
				require.NoError(t, db.Model(&WalletRefundUsage{}).Where("request_id=?", key).UpdateColumn("user_id", 18).Error)
			case "missing_account":
				require.NoError(t, db.Where("user_id=17").Delete(&WalletRefundFundingAccount{}).Error)
			case "tracking_off":
				t.Setenv("WALLET_REFUND_TRACKING_ENABLED", "false")
			default:
				review = false
			}
			if tc == "reset_key" {
				// Enough spend is still present for a blind credit to succeed.
				require.NoError(t, db.Model(&Token{}).Where("id=42").UpdateColumn("remain_quota", 200).Error)
			}
			_, err = AdjustTaskBilling(ctx, task.ID, 25)
			var user User
			if review {
				require.ErrorIs(t, err, ErrQualityReview)
				require.NoError(t, db.First(&user, 17).Error)
				assert.EqualValues(t, 60, user.Quota)
				var n int64
				require.NoError(t, db.Model(&QualityBusinessRefund{}).Count(&n).Error)
				assert.Zero(t, n)
				return
			}
			require.NoError(t, err)
			require.NoError(t, db.First(&user, 17).Error)
			assert.EqualValues(t, 75, user.Quota)
			if tc == "legacy" {
				return
			}
			for _, target := range []int{25, 10, 25, 10} {
				_, err = AdjustTaskBilling(ctx, task.ID, target)
				require.NoError(t, err)
			}
			require.NoError(t, db.First(&user, 17).Error)
			assert.EqualValues(t, 90, user.Quota)
			require.NoError(t, db.First(&task, task.ID).Error)
			assert.Equal(t, 10, task.Quota)
			var usage WalletRefundUsage
			require.NoError(t, db.Where("request_id=?", key).Take(&usage).Error)
			assert.EqualValues(t, 40, usage.FinalQuota)
			var lot WalletRefundFundingLot
			require.NoError(t, db.Where("source_key='fund'").Take(&lot).Error)
			assert.EqualValues(t, 90, lot.AvailableQuota)
			assert.EqualValues(t, 10, lot.ConsumedQuota)
			var rows []QualityBusinessRefund
			require.NoError(t, db.Where("charge_id=?", "async:"+key).Order("id").Find(&rows).Error)
			require.Len(t, rows, 2)
			for _, row := range rows {
				assert.EqualValues(t, 15, row.Quota)
				assert.Zero(t, row.KeyQuota)
				if tc == "reset_key" {
					assert.Equal(t, "limit_changed", row.KeyReviewReason)
				} else {
					assert.Empty(t, row.KeyReviewReason)
				}
			}
			if tc == "reset_key" {
				var token Token
				require.NoError(t, db.First(&token, 42).Error)
				assert.Equal(t, 200, token.RemainQuota)
				assert.Equal(t, 40, token.UsedQuota)
			}
		})
	}
}

func TestQualityWalletStandaloneBeforeEnrollment(t *testing.T) {
	ctx := t.Context()
	db, _, _ := qualityRecoveryFixture(t, time.Now().Add(-time.Hour).UnixMilli(), true)
	require.NoError(t, db.AutoMigrate(&Option{}, &KKAIOutboxEvent{}))
	require.NoError(t, db.Create(&Option{Key: WalletRefundEnrollmentOption, Value: "true"}).Error)
	require.NoError(t, db.Where("user_id=17").Delete(&WalletRefundFundingAccount{}).Error)
	require.NoError(t, db.Where("user_id=17").Delete(&WalletRefundFundingLot{}).Error)
	task := Task{ID: 221, UserId: 17, Group: "default", Status: TaskStatusSuccess}
	require.NoError(t, db.Create(&task).Error)
	_, err := ReserveTaskBilling(ctx, task.ID, TaskBillingReservationRequest{Quota: 40, Source: "wallet", SkipToken: true})
	require.NoError(t, err)
	require.NoError(t, CompleteTaskBillingRecovery(ctx, task.ID))
	_, err = AdjustTaskBilling(ctx, task.ID, 25)
	require.NoError(t, err)
	var row QualityBusinessRefund
	require.NoError(t, db.Where("charge_id='async:task:221'").Take(&row).Error)
	assert.EqualValues(t, 15, row.Quota)
	assert.Equal(t, "balance", row.AllocationKey)

	// An earlier refund proves the missing receipt was not a legacy debit.
	require.NoError(t, db.Where("request_id='task:221'").Delete(&WalletRefundUsage{}).Error)
	_, err = AdjustTaskBilling(ctx, task.ID, 10)
	require.ErrorIs(t, err, ErrQualityReview)
	var user User
	require.NoError(t, db.First(&user, 17).Error)
	assert.EqualValues(t, 75, user.Quota)
}
