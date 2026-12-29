package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/types"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func postpaidTestInfo(user model.User, id string) *relaycommon.RelayInfo {
	return &relaycommon.RelayInfo{
		UserId: user.Id, RequestId: id, ChannelMeta: &relaycommon.ChannelMeta{}, UsingGroup: "gpt",
		IsPlayground: true, OriginModelName: "test-model", StartTime: time.Now(),
		PriceData:         types.PriceData{ModelRatio: 1, CompletionRatio: 1, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 0.2}},
		MembershipPricing: &types.MembershipPricing{MaximumBeforeGroup: 2000, QuotaPerUnit: common.QuotaPerUnit},
	}
}

func TestMembershipPostpaidTextLogsOnlyChargedQuota(t *testing.T) {
	ctx, user := setupMembershipServiceTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Log{}))
	oldDB, oldEnabled, oldExport := model.LOG_DB, common.LogConsumeEnabled, common.DataExportEnabled
	model.LOG_DB, common.LogConsumeEnabled, common.DataExportEnabled = model.DB, true, false
	t.Cleanup(func() {
		model.LOG_DB, common.LogConsumeEnabled, common.DataExportEnabled = oldDB, oldEnabled, oldExport
	})
	require.NoError(t, model.DB.Model(&model.MembershipAccount{}).Where("user_id = ?", user.Id).Update("amount_used", 99).Error)
	info := postpaidTestInfo(user, "one-left")
	require.Nil(t, PreConsumeBilling(ctx, 400, info))
	assert.Equal(t, model.MembershipSource, info.BillingSource)
	assert.Zero(t, info.FinalPreConsumedQuota)
	assert.Zero(t, info.Billing.GetPreConsumedQuota())
	assert.False(t, info.Billing.NeedsRefund())
	require.NoError(t, info.Billing.ReserveBeforeSubmit(500))
	_, cancel, err := PrepareMembershipDispatch(context.Background(), info)
	require.NoError(t, err)
	defer cancel()
	PostTextConsumeQuota(ctx, info, &dto.Usage{PromptTokens: 100, CompletionTokens: 20, TotalTokens: 120}, nil)
	var log model.Log
	require.NoError(t, model.LOG_DB.Take(&log).Error)
	assert.Equal(t, 1, log.Quota)
	assert.Contains(t, log.Other, `"platform_excess":11`)
	assert.Contains(t, log.Other, `"assessed":12`)
	assert.Contains(t, log.Other, `"charged":1`)
	r, err := model.GetMembershipBillingRecord(info.RequestId)
	require.NoError(t, err)
	assert.Zero(t, r.ReservedQuota)
	assert.EqualValues(t, 12, r.ActualQuota)
	assert.EqualValues(t, 1, r.ChargedQuota)
	assert.EqualValues(t, 11, r.ExcessQuota)
	assert.Empty(t, r.ReviewReason)
	require.NoError(t, model.DB.First(&user, user.Id).Error)
	assert.EqualValues(t, 1, user.UsedQuota)
	assert.EqualValues(t, 10000, user.Quota)
	eligible, err := model.ShouldUseMembershipBilling(user.Id)
	require.NoError(t, err)
	assert.False(t, eligible, "next request follows ordinary wallet billing")
}

func TestMembershipPostpaidRetryOnlyKnownUsage(t *testing.T) {
	ctx, user := setupMembershipServiceTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.KKAIOutboxEvent{}))
	missing := postpaidTestInfo(user, "missing-text")
	require.Nil(t, PreConsumeBilling(ctx, 400, missing))
	missing.SetEstimatePromptTokens(250)
	PostTextConsumeQuota(ctx, missing, nil, nil)
	missing.Billing.Refund(ctx)
	var count int64
	require.NoError(t, model.DB.Model(&model.MembershipBillingRecord{}).Count(&count).Error)
	assert.Zero(t, count)
	require.NoError(t, model.DB.Model(&model.KKAIOutboxEvent{}).Count(&count).Error)
	assert.Zero(t, count)
	info := postpaidTestInfo(user, "retry-known")
	key := model.Token{UserId: user.Id, Key: "key-not-for-retry-event", Status: common.TokenStatusEnabled, ExpiredTime: -1, RemainQuota: 800}
	require.NoError(t, model.DB.Create(&key).Error)
	info.TokenKey, info.TokenId, info.IsPlayground = key.Key, key.Id, false
	require.Nil(t, PreConsumeBilling(ctx, 400, info))
	info.MembershipHasBillableUsage = true
	failure := errors.New("ledger unavailable")
	require.NoError(t, model.DB.Callback().Create().Before("gorm:create").Register("fail_one_ledger", func(tx *gorm.DB) {
		if tx.Statement.Table == (model.MembershipBillingRecord{}).TableName() {
			tx.AddError(failure)
		}
	}))
	require.ErrorIs(t, SettleBilling(ctx, info, 35), failure)
	require.NoError(t, model.DB.Callback().Create().Remove("fail_one_ledger"))
	var event model.KKAIOutboxEvent
	require.NoError(t, model.DB.Take(&event).Error)
	assert.NotContains(t, event.Payload, key.Key)
	assert.Equal(t, membershipPostpaidTopic, event.Topic)
	self, err := model.GetMembershipSelf(user.Id)
	require.NoError(t, err)
	assert.Zero(t, self.Account.AmountUsed)
	assert.Zero(t, self.Account.AmountReserved)
	require.NoError(t, model.DB.First(&key, key.Id).Error)
	assert.Equal(t, 800, key.RemainQuota)
	noop := func(context.Context, model.KKAIOutboxEvent) error { return nil }
	worker, err := newKKAIOutboxRuntimeWorker(model.DB, "postpaid-test", kkaiOutboxRuntimeHandlers{
		membershipRelayCharge: retryMembershipCharge,
		taskBillingAudit:      noop, taskBillingCacheReconcile: noop, taskBillingRecovery: noop,
		taskAccounting: noop, riskActionCommitted: noop,
	})
	require.NoError(t, err)
	require.NoError(t, worker.ProcessOnce(context.Background()))
	require.NoError(t, model.DB.First(&event, event.ID).Error)
	require.Equal(t, model.KKAIOutboxStatusDelivered, event.Status)
	// Replaying a delivered event after a lost acknowledgement is safe.
	require.NoError(t, retryMembershipCharge(context.Background(), event))
	self, err = model.GetMembershipSelf(user.Id)
	require.NoError(t, err)
	assert.EqualValues(t, 35, self.Account.AmountUsed)
	assert.Zero(t, self.Account.AmountReserved)
	require.NoError(t, model.DB.First(&key, key.Id).Error)
	assert.Equal(t, 765, key.RemainQuota)
	assert.Equal(t, 35, key.UsedQuota)
	require.NoError(t, model.DB.First(&user, user.Id).Error)
	assert.Equal(t, 1, user.RequestCount)
	assert.EqualValues(t, 35, user.UsedQuota)
	assert.EqualValues(t, 10000, user.Quota)
}

// The SQLite fixture uses one connection. Run the same terminal race against
// separate connections on the supported row-locking engines as well.
func TestMembershipPostpaidRealConcurrentDebits(t *testing.T) {
	oldExport := common.DataExportEnabled
	common.DataExportEnabled = false
	t.Cleanup(func() { common.DataExportEnabled = oldExport })
	for _, dialect := range []string{"postgres", "mysql"} {
		t.Run(dialect, func(t *testing.T) {
			f := newMembershipRecoveryAcceptanceFixture(t, dialect, true, 1)
			var charges []model.MembershipRelayCharge
			for _, id := range []string{"one", "two", "three"} {
				quote, err := model.BeginMembershipRelayBilling(f.reservationInput(t, id, 0, 8_000_000))
				require.NoError(t, err)
				require.Equal(t, model.MembershipSource, quote.Source)
				charges = append(charges, model.MembershipRelayCharge{Quote: *quote, Actual: 600_000, ChannelID: f.channel.Id, Billable: true})
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			start := make(chan struct{})
			done := make(chan error, 6)
			for _, charge := range charges {
				for range 2 {
					go func() {
						receipt := membershipChargeRetry{Charge: charge, RequestHash: charge.Quote.RequestHash, Log: &model.ConsumeLogSnapshot{Params: model.RecordConsumeLogParams{ChannelId: charge.ChannelID, ModelName: "test-model", Other: model.NewLogOther()}, CreatedAt: common.GetTimestamp()}}
						<-start
						_, err := receipt.apply(ctx)
						done <- err
					}()
				}
			}
			close(start)
			for range 6 {
				assert.NoError(t, <-done)
			}
			var records []model.MembershipBillingRecord
			require.NoError(t, f.db.Find(&records).Error)
			require.Len(t, records, 3)
			var paid []int64
			for _, r := range records {
				assert.Equal(t, "settled", r.State)
				assert.Zero(t, r.ReservedQuota)
				assert.EqualValues(t, 600000, r.ChargedQuota+r.ExcessQuota)
				paid = append(paid, r.ChargedQuota)
			}
			assert.ElementsMatch(t, []int64{600000, 400000, 0}, paid)
			var logs []model.Log
			require.NoError(t, f.db.Where("type = ?", model.LogTypeConsume).Find(&logs).Error)
			require.Len(t, logs, 3)
			amounts := map[string]int64{}
			for _, entry := range logs {
				amounts[entry.RequestId] = int64(entry.Quota)
			}
			for _, record := range records {
				require.Contains(t, amounts, record.RequestID)
				assert.Equal(t, record.ChargedQuota, amounts[record.RequestID])
			}
			var key model.Token
			require.NoError(t, f.db.First(&key, f.tokens[0].Id).Error)
			assert.Zero(t, key.RemainQuota)
			assert.Equal(t, 1000000, key.UsedQuota)
			var user model.User
			require.NoError(t, f.db.First(&user, f.users[0].Id).Error)
			assert.EqualValues(t, 1000000, user.UsedQuota)
			assert.EqualValues(t, 1000000, user.Quota)
			assert.Equal(t, 3, user.RequestCount)
			require.NoError(t, f.db.First(&f.channel, f.channel.Id).Error)
			assert.EqualValues(t, 1000000, f.channel.UsedQuota)
			self, err := model.GetMembershipSelf(user.Id)
			require.NoError(t, err)
			require.NotNil(t, self.Account)
			assert.Equal(t, model.MembershipExhausted, self.Account.Status)
			assert.Zero(t, self.Account.Available())
		})
	}
}

func TestMembershipPostpaidNeedsNoRecoveryAndWalletPrepaymentStillCloses(t *testing.T) {
	user := setupMembershipRecoveryWorkerTest(t)
	ctx := context.Background()
	info := postpaidTestInfo(user, "request-without-hold")
	require.Nil(t, PreConsumeBilling(nil, 400, info))
	info.MembershipHasBillableUsage = true
	require.NoError(t, info.Billing.Settle(30))
	// Simulate an async operation holding the entire remainder.
	input, err := PrepareMembershipReservation(postpaidTestInfo(user, "async-hold"), 700)
	require.NoError(t, err)
	input.Scope = model.MembershipBillingScopeTask
	task, err := model.ReserveMembershipBilling(input)
	require.NoError(t, err)
	require.EqualValues(t, 70, task.ReservedQuota)
	require.NoError(t, model.DB.Model(task).Update("created_at", time.Now().Add(-3*time.Hour).Unix()).Error)
	prepayments := relayPrepayments{workerID: "recovery-worker"}
	require.NoError(t, prepayments.drainReservations(ctx))
	for _, table := range []any{&model.MembershipBillingScanProgress{}, &model.MembershipBillingRecovery{}} {
		var count int64
		require.NoError(t, model.DB.Model(table).Count(&count).Error)
		assert.Zero(t, count)
	}
	wallet := postpaidTestInfo(user, "wallet-fallback")
	require.Nil(t, PreConsumeBilling(nil, 400, wallet))
	require.Equal(t, model.MembershipWalletSource, wallet.BillingSource)
	require.False(t, wallet.MembershipPostpaid)
	require.NoError(t, model.DB.First(&user, user.Id).Error)
	require.EqualValues(t, 9600, user.Quota)
	require.NoError(t, model.DB.Model(&model.MembershipBillingRecord{}).Where("request_id = ?", wallet.RequestId).
		Update("created_at", time.Now().Add(-3*time.Hour).Unix()).Error)
	require.NoError(t, prepayments.drainReservations(ctx))
	walletRecord, err := model.GetMembershipBillingRecord(wallet.RequestId)
	require.NoError(t, err)
	assert.Equal(t, "released", walletRecord.State)
	require.NoError(t, model.DB.First(&user, user.Id).Error)
	assert.EqualValues(t, 10000, user.Quota)
	self, err := model.GetMembershipSelf(user.Id)
	require.NoError(t, err)
	assert.EqualValues(t, 30, self.Account.AmountUsed)
	assert.EqualValues(t, 70, self.Account.AmountReserved)
}

func TestMembershipPostpaidSkipsEstimatedTokens(t *testing.T) {
	old := common.LogConsumeEnabled
	common.LogConsumeEnabled = false
	t.Cleanup(func() { common.LogConsumeEnabled = old })
	for _, mode := range []string{"gemini", "local", "audio", "fixed"} {
		t.Run(mode, func(t *testing.T) {
			c, user := setupMembershipServiceTest(t)
			info := postpaidTestInfo(user, mode)
			if mode == "fixed" {
				info.PriceData.UsePrice = true
				info.PriceData.ModelPrice = 0.001
			}
			require.Nil(t, PreConsumeBilling(c, 400, info))
			usage := &dto.Usage{PromptTokens: 20, CompletionTokens: 1, TotalTokens: 21}
			if mode == "local" {
				usage = ResponseText2Usage(c, "ok", "test-model", 20)
			} else {
				usage.BillingUsage = dto.NewEstimatedGeminiChatBillingUsage(usage)
			}
			if mode == "audio" {
				PostAudioConsumeQuota(c, info, usage, nil)
			} else {
				PostTextConsumeQuota(c, info, usage, nil)
			}
			var account model.MembershipAccount
			require.NoError(t, model.DB.First(&account).Error)
			var count int64
			require.NoError(t, model.DB.Model(&model.MembershipBillingRecord{}).Count(&count).Error)
			if mode == "fixed" {
				assert.EqualValues(t, 50, account.AmountUsed)
				assert.EqualValues(t, 1, count)
			} else {
				assert.True(t, info.BillingOutcomeUnknown)
				assert.Zero(t, account.AmountUsed)
				assert.Zero(t, count)
			}
		})
	}
}

func TestMembershipPostpaidDurableConsumption(t *testing.T) {
	for _, mode := range []string{"repeated-terminal", "ledger-failure", "log-failure", "database-offline", "split-log-store"} {
		t.Run(mode, func(t *testing.T) {
			t.Chdir(t.TempDir())
			c, user := setupMembershipServiceTest(t)
			require.NoError(t, model.DB.AutoMigrate(&model.KKAIOutboxEvent{}, &model.Log{}))
			oldLog, oldEnabled, oldExport := model.LOG_DB, common.LogConsumeEnabled, common.DataExportEnabled
			model.LOG_DB, common.LogConsumeEnabled, common.DataExportEnabled = model.DB, true, false
			t.Cleanup(func() {
				model.LOG_DB, common.LogConsumeEnabled, common.DataExportEnabled = oldLog, oldEnabled, oldExport
			})
			if mode == "split-log-store" {
				db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "log.db")), &gorm.Config{})
				require.NoError(t, err)
				sqlDB, err := db.DB()
				require.NoError(t, err)
				t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
				require.NoError(t, db.AutoMigrate(&model.Log{}))
				model.LOG_DB = db
			}
			info := postpaidTestInfo(user, mode)
			c.Set(common.RequestIdKey, mode)
			require.Nil(t, PreConsumeBilling(c, 400, info))
			failed := mode == "ledger-failure" || mode == "log-failure" || mode == "database-offline"
			if failed {
				require.NoError(t, model.DB.Callback().Create().Before("gorm:create").Register("test_write_failure", func(tx *gorm.DB) {
					table := tx.Statement.Table
					if (mode == "log-failure" && table == "logs") || (mode != "log-failure" && table == (model.MembershipBillingRecord{}).TableName()) || (mode == "database-offline" && table == (model.KKAIOutboxEvent{}).TableName()) {
						tx.AddError(errors.New("simulated write failure"))
					}
				}))
			}
			usage := dto.Usage{PromptTokens: 100, CompletionTokens: 20, TotalTokens: 120}
			PostTextConsumeQuota(c, info, &usage, nil)
			assert.False(t, info.MembershipSettlementFailed)
			ctx := context.Background()
			if failed {
				var account model.MembershipAccount
				require.NoError(t, model.DB.First(&account).Error)
				assert.Zero(t, account.AmountUsed)
				assert.Zero(t, account.AmountReserved)
				var count int64
				require.NoError(t, model.DB.Model(&model.MembershipBillingRecord{}).Count(&count).Error)
				assert.Zero(t, count)
				if mode == "database-offline" {
					require.Error(t, restoreMembershipCharges(ctx))
					files, err := os.ReadDir(membershipChargeDir)
					require.NoError(t, err)
					require.Len(t, files, 1)
					stat, err := files[0].Info()
					require.NoError(t, err)
					assert.Equal(t, os.FileMode(0600), stat.Mode().Perm())
				}
				require.NoError(t, model.DB.Callback().Create().Remove("test_write_failure"))
			} else {
				PostTextConsumeQuota(c, info, &usage, nil)
			}
			noop := func(context.Context, model.KKAIOutboxEvent) error { return nil }
			worker, err := newKKAIOutboxRuntimeWorker(model.DB, "test-consume", kkaiOutboxRuntimeHandlers{
				membershipRelayCharge: retryMembershipCharge, membershipLog: deliverMembershipLog,
				taskBillingAudit: noop, taskBillingCacheReconcile: noop, taskBillingRecovery: noop, taskAccounting: noop, riskActionCommitted: noop,
			})
			require.NoError(t, err)
			registry := NewBackgroundJobRegistry()
			require.NoError(t, registerKKAIOutboxDeliveryJob(registry, worker))
			_, _, jobs := registry.partitionedJobs()
			require.Len(t, jobs, 1)
			for range 2 {
				require.NoError(t, jobs[0].Run(ctx))
			}
			if mode == "database-offline" {
				files, err := os.ReadDir(membershipChargeDir)
				require.NoError(t, err)
				assert.Empty(t, files)
			}
			var events []model.KKAIOutboxEvent
			require.NoError(t, model.DB.Find(&events).Error)
			if mode == "repeated-terminal" {
				require.Empty(t, events)
			} else {
				require.Len(t, events, 1)
				event := events[0]
				require.Equal(t, model.KKAIOutboxStatusDelivered, event.Status)
				if mode == "split-log-store" {
					require.NoError(t, deliverMembershipLog(ctx, event))
				} else {
					require.NoError(t, retryMembershipCharge(ctx, event))
				}
			}
			var logs []model.Log
			require.NoError(t, model.LOG_DB.Where("type = ?", model.LogTypeConsume).Find(&logs).Error)
			require.Len(t, logs, 1)
			assert.Equal(t, mode, logs[0].RequestId)
			assert.Equal(t, 12, logs[0].Quota)
			assert.Equal(t, 100, logs[0].PromptTokens)
			assert.Equal(t, 20, logs[0].CompletionTokens)
			assert.Contains(t, logs[0].Other, `"charged":12`)
			var account model.MembershipAccount
			require.NoError(t, model.DB.First(&account).Error)
			assert.EqualValues(t, 12, account.AmountUsed)
			require.NoError(t, model.DB.First(&user, user.Id).Error)
			assert.EqualValues(t, 10000, user.Quota)
			assert.EqualValues(t, 12, user.UsedQuota)
			assert.Equal(t, 1, user.RequestCount)
		})
	}
}
