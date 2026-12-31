package model

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func unconfirmedVideoFixture(t *testing.T, wallet bool) (*Task, *MembershipAccount, context.Context) {
	t.Helper()
	memberPrice := int64(50)
	if wallet {
		memberPrice = 120
	}
	task, account, request := membershipTaskFixture(t, memberPrice, 100)
	require.NoError(t, DB.AutoMigrate(&KKAIVideoTaskAsset{}, &Log{}, &MembershipBillingRecovery{}, &Option{}, &KKAIJobLease{}))
	oldLogs := LOG_DB
	LOG_DB = DB
	membershipRecoverySchema.Lock()
	oldCheck := membershipRecoverySchema.check
	membershipRecoverySchema.Unlock()
	RegisterMembershipBillingRecoverySchemaChecker(func(context.Context, *gorm.DB) error { return nil })
	t.Cleanup(func() {
		LOG_DB = oldLogs
		RegisterMembershipBillingRecoverySchemaChecker(oldCheck)
	})
	control := MembershipRecoveryControl{Mode: "apply", Generation: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}
	fence := MembershipRecoveryLeaderFence{Name: "newapi-background-writer", Holder: "worker", Fence: 1}
	require.NoError(t, DB.Create(&Option{Key: MembershipBillingRecoveryControlOption, Value: control.Mode + ":" + control.Generation}).Error)
	require.NoError(t, DB.Create(&KKAIJobLease{LeaseName: fence.Name, Holder: fence.Holder, Fence: fence.Fence, LeaseUntil: time.Now().Unix() + 300}).Error)
	ctx := WithMembershipRecoveryGuard(t.Context(), func(tx *gorm.DB) error {
		if err := RequireMembershipRecoveryControlTx(tx, control); err != nil {
			return err
		}
		return RequireMembershipRecoveryLeaderTx(tx, fence)
	})
	old := time.Now().Add(-3 * time.Hour).Unix()
	task.Action = constant.TaskActionImageToVideo
	task.PrivateData.RecoveryAt = old + 600
	require.NoError(t, DB.Save(task).Error)
	_, err := ReserveTaskBilling(ctx, task.ID, request)
	require.NoError(t, err)
	_, ok, err := ClaimTaskSubmission(ctx, task.ID, &TaskSubmissionAttempt{Action: task.Action, ChannelID: 1})
	require.NoError(t, err)
	require.True(t, ok)
	quote := 110
	task, ok, err = MarkTaskSubmissionAmbiguous(ctx, task.ID, TaskSubmissionAmbiguity{TargetQuota: &quote, StoppedWithoutAcceptance: true})
	require.NoError(t, err)
	require.True(t, ok)
	task.FinishTime, task.CreatedAt, task.SubmitTime = old, old, old
	require.NoError(t, DB.Save(task).Error)
	require.NoError(t, DB.Model(&MembershipBillingRecord{}).Where("request_id = ?", request.Membership.RequestID).Updates(map[string]any{"created_at": old, "review_started_at": old}).Error)
	payload, err := common.Marshal(TaskAccountingPayload{TaskID: task.ID})
	require.NoError(t, err)
	require.NoError(t, DB.Create(&KKAIOutboxEvent{EventKey: TaskBillingRecoveryEventKey(task.ID), Topic: KKAIOutboxTopicTaskBillingRecovery, AggregateID: task.TaskID, Payload: string(payload), Status: KKAIOutboxStatusPending}).Error)
	return task, account, ctx
}

func TestVideoCompensationReleasesOriginalFundingOnce(t *testing.T) {
	for _, source := range []string{MembershipSource, MembershipWalletSource} {
		t.Run(source, func(t *testing.T) {
			task, account, ctx := unconfirmedVideoFixture(t, source == MembershipWalletSource)
			require.Equal(t, source, task.PrivateData.BillingSource)
			require.NotNil(t, task.PrivateData.TargetQuota)
			require.NoError(t, DB.Model(&KKAIOutboxEvent{}).Where("topic = ?", KKAIOutboxTopicTaskAccounting).Update("available_at", time.Now().Add(time.Hour).Unix()).Error)
			require.ErrorIs(t, CompensateUnconfirmedMembershipVideo(t.Context(), task.ID), ErrMembershipRecoveryFenceLost)
			for range 2 {
				require.NoError(t, CompensateUnconfirmedMembershipVideo(ctx, task.ID))
			}
			record, err := GetMembershipBillingRecord(task.PrivateData.MembershipBillingRequestID)
			require.NoError(t, err)
			assert.Equal(t, "released", record.State)
			assert.Zero(t, record.ChargedQuota)
			assert.Positive(t, record.ReviewResolvedAt)
			assert.Contains(t, record.ReviewResolution, "auto-video-unconfirmed-2h")
			var stored Task
			require.NoError(t, DB.First(&stored, task.ID).Error)
			assert.EqualValues(t, TaskStatusUnknown, stored.Status)
			assert.Equal(t, TaskBillingStateRefunded, stored.PrivateData.BillingState)
			assert.Nil(t, stored.PrivateData.TargetQuota)
			assert.Equal(t, TaskAccountingStateCompleted, stored.PrivateData.AccountingState)
			var event KKAIOutboxEvent
			require.NoError(t, DB.Where("topic = ?", KKAIOutboxTopicTaskAccounting).First(&event).Error)
			assert.LessOrEqual(t, event.AvailableAt, time.Now().Unix())
			var user User
			require.NoError(t, DB.First(&user, task.UserId).Error)
			assert.EqualValues(t, 500, user.Quota)
			assert.Zero(t, user.UsedQuota)
			require.NoError(t, DB.First(account, account.ID).Error)
			assert.Zero(t, account.AmountReserved)
			assert.Zero(t, account.AmountUsed)
			var key Token
			require.NoError(t, DB.First(&key, task.PrivateData.TokenId).Error)
			assert.Equal(t, 1000, key.RemainQuota)
			assert.Zero(t, key.UsedQuota)
			_, accepted, err := RecoverTaskSubmissionAcceptance(ctx, task.ID, TaskSubmissionAcceptance{UpstreamTaskID: "late", Status: TaskStatusSuccess, TargetQuota: 20})
			require.NoError(t, err)
			assert.False(t, accepted)
		})
	}
}

func TestVideoCompensationPreservesEvidenceAndRollback(t *testing.T) {
	task, account, ctx := unconfirmedVideoFixture(t, false)
	requestID := task.PrivateData.MembershipBillingRequestID
	keepHold := func(t *testing.T) {
		t.Helper()
		require.ErrorIs(t, CompensateUnconfirmedMembershipVideo(ctx, task.ID), ErrTaskAccountingNotReady)
		record, err := GetMembershipBillingRecord(requestID)
		require.NoError(t, err)
		require.Equal(t, "reserved", record.State)
		require.Empty(t, record.ReviewResolution)
	}
	for _, tc := range []struct {
		name   string
		change func(*Task)
	}{
		{"recent", func(v *Task) { v.FinishTime = time.Now().Unix() }},
		{"active", func(v *Task) { v.PrivateData.BillingState = TaskBillingStateDispatching }},
		{"known job", func(v *Task) { v.PrivateData.UpstreamTaskID = "known" }},
		{"accepted without ID", func(v *Task) { v.PrivateData.BillingState = TaskBillingStateAccepted }},
		{"non-video", func(v *Task) { v.Action = constant.SunoActionMusic }},
		{"partial output", func(v *Task) { v.PrivateData.ArchiveSource = "asset" }},
		{"inline", func(v *Task) { v.PrivateData.SubmissionInline = true }},
		{"final usage", func(v *Task) { v.PrivateData.MembershipCompletionQuota = common.GetPointer(10) }},
		{"billing mismatch", func(v *Task) { v.Quota++ }},
		{"another financial revision", func(v *Task) { v.PrivateData.BillingRevision++ }},
		{"inconsistent token", func(v *Task) { v.PrivateData.TokenBilling = false }},
		{"charged", func(v *Task) { v.PrivateData.AccountingState = TaskAccountingStateStatsRecorded }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := *task
			tc.change(&v)
			require.NoError(t, DB.Save(&v).Error)
			keepHold(t)
		})
	}
	require.NoError(t, DB.Save(task).Error)
	duplicate := Task{TaskID: task.TaskID, UserId: task.UserId, Status: TaskStatusSuccess}
	require.NoError(t, DB.Create(&duplicate).Error)
	keepHold(t)
	require.NoError(t, DB.Delete(&duplicate).Error)
	ledger := func() *gorm.DB { return DB.Model(&MembershipBillingRecord{}).Where("request_id = ?", requestID) }
	require.NoError(t, ledger().Update("review_reason", "task_submission_outcome_unknown").Error)
	keepHold(t)
	require.NoError(t, ledger().Update("review_reason", videoSubmissionUnconfirmed).Error)
	link := KKAIVideoTaskAsset{TaskID: task.ID, Role: VideoTaskAssetRoleOutput, AssetID: 7}
	require.NoError(t, DB.Create(&link).Error)
	keepHold(t)
	require.NoError(t, DB.Delete(&link).Error)
	log := Log{RequestId: task.TaskID, UserId: task.UserId, Type: LogTypeConsume, Quota: 2}
	require.NoError(t, DB.Create(&log).Error)
	keepHold(t)
	require.NoError(t, DB.Delete(&log).Error)
	refund := Log{RequestId: taskBillingAuditRequestID(task.ID, task.PrivateData.BillingRevision), UserId: task.UserId, Type: LogTypeRefund, Quota: 2}
	require.NoError(t, DB.Create(&refund).Error)
	keepHold(t)
	require.NoError(t, DB.Delete(&refund).Error)
	audit := KKAIOutboxEvent{EventKey: taskBillingAuditEventKey(task.ID, 1), Topic: KKAIOutboxTopicTaskBillingAudit, AggregateID: task.TaskID, Status: KKAIOutboxStatusPending}
	require.NoError(t, DB.Create(&audit).Error)
	keepHold(t)
	require.NoError(t, DB.Delete(&audit).Error)
	var event KKAIOutboxEvent
	require.NoError(t, DB.Where("event_key = ?", TaskBillingRecoveryEventKey(task.ID)).First(&event).Error)
	original := event.Payload
	for _, payload := range []string{"{", `{"task_id":-1}`, original[:len(original)-1] + `,"acceptance":{"upstream_task_id":"seen"}}`} {
		require.NoError(t, DB.Model(&event).Update("payload", payload).Error)
		keepHold(t)
	}
	require.NoError(t, DB.Model(&event).Update("payload", original).Error)
	// Losing the writer fence just before commit must roll back money, the
	// terminal task and its audit together.
	calls := 0
	lost := WithMembershipRecoveryGuard(ctx, func(*gorm.DB) error {
		calls++
		if calls == 2 {
			return ErrMembershipRecoveryFenceLost
		}
		return nil
	})
	require.ErrorIs(t, CompensateUnconfirmedMembershipVideo(lost, task.ID), ErrMembershipRecoveryFenceLost)
	require.Equal(t, 2, calls)
	require.NoError(t, DB.First(account, account.ID).Error)
	assert.EqualValues(t, task.Quota, account.AmountReserved)
	r, err := GetMembershipBillingRecord(requestID)
	require.NoError(t, err)
	assert.Equal(t, "reserved", r.State)
	assert.Empty(t, r.ReviewResolution)
	require.NoError(t, DB.Model(&Option{}).Where(map[string]any{"key": MembershipBillingRecoveryControlOption}).Update("value", "paused:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb").Error)
	assert.ErrorIs(t, CompensateUnconfirmedMembershipVideo(ctx, task.ID), ErrMembershipRecoveryControl)
}

func TestVideoCompensationSeesConcurrentPostgresReceipt(t *testing.T) {
	if os.Getenv("TEST_AUTH_CACHE_POSTGRES_DSN") == "" {
		t.Skip("requires isolated PostgreSQL row locks")
	}
	task, account, ctx := unconfirmedVideoFixture(t, false)
	db, err := DB.DB()
	require.NoError(t, err)
	db.SetMaxOpenConns(3)
	submission := DB.Begin()
	require.NoError(t, submission.Error)
	defer submission.Rollback()
	require.NoError(t, ValidateTaskSubmissionReceiptTx(submission, task.ID, TaskSubmissionAcceptance{
		ChannelID: task.ChannelId, CredentialDigest: task.PrivateData.CredentialDigest, UpstreamTaskID: "late",
	}))
	payload, err := common.Marshal(map[string]any{"task_id": task.ID, "acceptance": map[string]string{"upstream_task_id": "late"}})
	require.NoError(t, err)
	require.NoError(t, submission.Model(&KKAIOutboxEvent{}).Where("event_key = ?", TaskBillingRecoveryEventKey(task.ID)).Update("payload", string(payload)).Error)
	started := make(chan struct{}, 1)
	guard := ctx.Value(membershipRecoveryGuardKey{}).(func(*gorm.DB) error)
	workerCtx := WithMembershipRecoveryGuard(ctx, func(tx *gorm.DB) error {
		if err := guard(tx); err != nil {
			return err
		}
		select {
		case started <- struct{}{}:
		default:
		}
		return nil
	})
	done := make(chan error, 1)
	go func() { done <- CompensateUnconfirmedMembershipVideo(workerCtx, task.ID) }()
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("recovery stopped before entering the transaction: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("worker did not enter the transaction")
	}
	require.NoError(t, submission.Commit().Error)
	require.ErrorIs(t, <-done, ErrTaskAccountingNotReady)
	require.NoError(t, DB.First(account, account.ID).Error)
	assert.EqualValues(t, task.Quota, account.AmountReserved)
}
