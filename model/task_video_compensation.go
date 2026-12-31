package model

import (
	"bytes"
	"context"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const (
	KKAIOutboxTopicTaskBillingRecovery = "task.billing.recover.v1"
	videoSubmissionUnconfirmed         = "video_submission_stopped_without_acceptance"
	videoCompensationDelay             = 2 * time.Hour
)

// VideoCompensationDueAt is a scheduling hint. A target quote can be present
// even when the submit response never arrived. Only the locked review and
// evidence checks below can authorize a release.
func (task *Task) VideoCompensationDueAt() (time.Time, bool) {
	pd := &task.PrivateData
	// A member task's initial reservation is frozen. A second financial
	// revision, even with an unchanged amount, needs reconciliation.
	if !task.isVideoSubmission() || task.Status != TaskStatusUnknown || task.FinishTime <= 0 ||
		task.Progress != "100%" || pd.BillingRevision != 1 || !pd.AccountingRequired ||
		pd.BillingState != TaskBillingStateAmbiguous || pd.AccountingState != TaskAccountingStatePending ||
		pd.MembershipBillingRequestID == "" || pd.RecoveryAt <= 0 || task.Quota <= 0 ||
		pd.UpstreamTaskID != "" || task.GetResultURL() != "" || pd.ArchiveSource != "" ||
		pd.SubmissionInline || pd.ResultDiscarded || pd.ResponsesBackground || len(pd.VideoPosters) > 0 ||
		pd.MembershipCompletionQuota != nil || pd.CompletionCharge != nil || pd.MembershipAssessedQuota != 0 ||
		pd.MembershipExcessQuota != 0 || pd.PollFailures != 0 || task.StartTime != 0 {
		return time.Time{}, false
	}
	for _, data := range [][]byte{task.Data, pd.PluginState} {
		if len(data) != 0 && !bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
			return time.Time{}, false
		}
	}
	return time.Unix(max(task.FinishTime, task.CreatedAt, task.SubmitTime), 0).Add(videoCompensationDelay), true
}

// CompensateUnconfirmedMembershipVideo runs only under the recovery worker's
// control and leader fence. Lock order matches manual review. Receipt writers,
// pollers and task accounting all take the same task lock first.
func CompensateUnconfirmedMembershipVideo(ctx context.Context, taskID int64) error {
	if ctx == nil || taskID <= 0 {
		return ErrTaskBillingInvalidRequest
	}
	guard, _ := ctx.Value(membershipRecoveryGuardKey{}).(func(*gorm.DB) error)
	if guard == nil {
		return ErrMembershipRecoveryFenceLost
	}
	var result *MembershipBillingRecord
	err := membershipRecoveryTransaction(ctx, func(tx *gorm.DB) error {
		result = nil
		task, err := lockTaskBillingRow(tx, taskID)
		if err != nil {
			return err
		}
		pd := &task.PrivateData
		if pd.BillingState == TaskBillingStateRefunded || pd.BillingState == TaskBillingStateCompleted {
			return nil
		}
		now := time.Now()
		due, ok := task.VideoCompensationDueAt()
		if !ok || now.Before(due) || pd.RecoveryAt > now.Unix() || task.TaskID == "" ||
			pd.MembershipBillingRequestID != "task:"+task.TaskID {
			return ErrTaskAccountingNotReady
		}
		if _, _, err := lockMembershipUserTx(tx, task.UserId); err != nil {
			return err
		}
		var record MembershipBillingRecord
		if err := lockForUpdate(tx).First(&record, "request_id = ?", pd.MembershipBillingRequestID).Error; err != nil {
			return err
		}
		cutoff := now.Add(-videoCompensationDelay).Unix()
		if record.Scope != MembershipBillingScopeTask || record.State != "reserved" ||
			record.UserID != task.UserId || record.Source != pd.BillingSource ||
			(record.Source != MembershipSource && record.Source != MembershipWalletSource) ||
			record.ReservedQuota != int64(task.Quota) || record.TokenID != pd.TokenId ||
			record.TokenReserved != int64(pd.TokenQuota) || pd.TokenBilling != (record.TokenReserved > 0) ||
			record.ActualQuota != 0 || record.ChargedQuota != 0 || record.ExcessQuota != 0 ||
			record.CreatedAt <= 0 || record.CreatedAt > cutoff ||
			record.SettledAt != 0 || record.ReviewResolvedAt != 0 || record.ReviewResolution != "" ||
			record.ReviewChannelID != task.ChannelId || record.ReviewReason != videoSubmissionUnconfirmed ||
			record.ReviewStartedAt <= 0 || record.ReviewStartedAt > cutoff {
			return ErrTaskAccountingNotReady
		}
		if err := requireUnconfirmedVideoEvidenceTx(tx, task); err != nil {
			return err
		}
		input := MembershipBillingResolutionInput{
			RequestID: record.RequestID, OperationID: "auto-video-unconfirmed-2h",
			Action: "release", Reason: "Platform compensation after 2h without video acceptance or delivery evidence",
		}
		result, err = resolveTaskMembershipBillingReviewTx(tx, task, &record, input)
		if err != nil {
			return err
		}
		return saveMembershipReviewResolutionTx(tx, &record, result, input)
	})
	if err != nil || result == nil {
		return err
	}
	MembershipBillingAfterCommit(result)
	return nil
}

func requireUnconfirmedVideoEvidenceTx(tx *gorm.DB, task *Task) error {
	// Public task IDs are indexed but not unique. Do not resolve a shared
	// ledger if two local tasks could both claim it.
	var matches int64
	if err := tx.Model(&Task{}).Where("task_id = ? AND user_id = ?", task.TaskID, task.UserId).Count(&matches).Error; err != nil {
		return err
	}
	if matches != 1 {
		return ErrTaskAccountingNotReady
	}
	var event KKAIOutboxEvent
	err := tx.Select("payload").Where("event_key = ? AND topic = ? AND aggregate_id = ? AND status = ?",
		TaskBillingRecoveryEventKey(task.ID), KKAIOutboxTopicTaskBillingRecovery, task.TaskID, KKAIOutboxStatusPending).Take(&event).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrTaskAccountingNotReady
		}
		return err
	}
	var payload struct {
		TaskID     int64             `json:"task_id"`
		Acceptance common.RawMessage `json:"acceptance"`
	}
	if err := common.UnmarshalJsonStr(event.Payload, &payload); err != nil || payload.TaskID != task.ID || len(payload.Acceptance) != 0 {
		return ErrTaskAccountingNotReady
	}
	// An adjustment may already be durable while its log is still queued.
	var audits int64
	if err := tx.Model(&KKAIOutboxEvent{}).Where("aggregate_id = ? AND topic = ?", task.TaskID, KKAIOutboxTopicTaskBillingAudit).Count(&audits).Error; err != nil {
		return err
	}
	if audits != 0 {
		return ErrTaskAccountingNotReady
	}
	var outputs int64
	if err := tx.Model(&KKAIVideoTaskAsset{}).Where("task_id = ? AND role = ?", task.ID, VideoTaskAssetRoleOutput).Count(&outputs).Error; err != nil {
		return err
	}
	if outputs != 0 {
		return ErrTaskAccountingNotReady
	}
	if LOG_DB == nil {
		return errors.New("task billing log database unavailable")
	}
	logs := tx
	if LOG_DB != DB {
		logs = LOG_DB.WithContext(tx.Statement.Context)
	}
	ids := []string{task.TaskID, task.PrivateData.MembershipBillingRequestID, taskBillingAuditRequestID(task.ID, task.PrivateData.BillingRevision)}
	if exec := task.PrivateData.Execution; exec != nil && exec.RequestID != "" {
		ids = append(ids, exec.RequestID)
	}
	var receipts int64
	if err := logs.Model(&Log{}).Where("request_id IN ? AND user_id = ? AND type IN ?", ids, task.UserId, []int{LogTypeConsume, LogTypeRefund}).Count(&receipts).Error; err != nil {
		return err
	}
	if receipts != 0 {
		return ErrTaskAccountingNotReady
	}
	return nil
}
