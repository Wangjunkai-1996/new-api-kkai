package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"

	"gorm.io/gorm"
)

const (
	KKAIOutboxTopicTaskBillingRecovery = model.KKAIOutboxTopicTaskBillingRecovery
	TaskBillingRecoveryDelay           = 10 * time.Minute
	taskBillingRecoveryPollInterval    = 5 * time.Minute
	taskReviewPollInterval             = 30 * time.Minute
)

type TaskBillingRecoveryPayload struct {
	TaskID     int64                                 `json:"task_id"`
	Acceptance *TaskBillingRecoveryAcceptanceReceipt `json:"acceptance,omitempty"`
}

type TaskBillingRecoveryAcceptanceReceipt struct {
	SubmissionInline bool                         `json:"submission_inline,omitempty"`
	PluginState      json.RawMessage              `json:"plugin_state,omitempty"`
	ResultURL        string                       `json:"result_url,omitempty"`
	ArchiveSource    string                       `json:"archive_source,omitempty"`
	ResultDiscarded  bool                         `json:"result_discarded,omitempty"`
	TieredSnapshot   *billingexpr.BillingSnapshot `json:"tiered_snapshot,omitempty"`
	UpstreamTaskID   string                       `json:"upstream_task_id"`
	RawResponse      json.RawMessage              `json:"raw_response"`
	ChannelID        int                          `json:"channel_id"`
	Status           model.TaskStatus             `json:"status"`
	Progress         string                       `json:"progress"`
	FailReason       string                       `json:"fail_reason,omitempty"`
	FinishTime       int64                        `json:"finish_time,omitempty"`
	OtherRatios      map[string]float64           `json:"other_ratios,omitempty"`
	TargetQuota      int                          `json:"target_quota"`
	CredentialDigest string                       `json:"credential_digest,omitempty"`
}

type TaskBillingRecoveryHandler struct{ workerID string }

func EnqueueTaskBillingRecovery(ctx context.Context, tx *gorm.DB, task *model.Task) error {
	if tx == nil || task == nil || task.ID <= 0 {
		return ErrKKAIOutboxInvalidConfiguration
	}
	recoveryAt := time.Unix(task.PrivateData.RecoveryAt, 0)
	if task.PrivateData.RecoveryAt <= 0 {
		recoveryAt = time.Now().Add(TaskBillingRecoveryDelay)
	}
	return EnqueueKKAIOutboxEvent(
		ctx,
		tx,
		model.TaskBillingRecoveryEventKey(task.ID),
		KKAIOutboxTopicTaskBillingRecovery,
		task.TaskID,
		recoveryAt,
		TaskBillingRecoveryPayload{TaskID: task.ID},
	)
}

func StoreTaskBillingRecoveryAcceptanceReceipt(ctx context.Context, taskID int64, receipt TaskBillingRecoveryAcceptanceReceipt) error {
	if taskID <= 0 || receipt.UpstreamTaskID == "" || receipt.TargetQuota < 0 ||
		(receipt.Status != model.TaskStatusSubmitted && receipt.Status != model.TaskStatusUnknown && receipt.Status != model.TaskStatusQueued && receipt.Status != model.TaskStatusInProgress && receipt.Status != model.TaskStatusSuccess && receipt.Status != model.TaskStatusFailure) {
		return model.ErrTaskBillingInvalidRequest
	}
	if ctx == nil {
		ctx = context.Background()
	}

	eventKey := model.TaskBillingRecoveryEventKey(taskID)
	return model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var event model.KKAIOutboxEvent
		if err := tx.Where("event_key = ? AND topic = ?", eventKey, KKAIOutboxTopicTaskBillingRecovery).First(&event).Error; err != nil {
			return err
		}
		payload := TaskBillingRecoveryPayload{}
		if err := common.UnmarshalJsonStr(event.Payload, &payload); err != nil {
			return err
		}
		if payload.TaskID != taskID {
			return model.ErrTaskBillingStateConflict
		}
		if stored := payload.Acceptance; stored != nil {
			// A valid receipt already owns the result, even if its historical
			// payload lacks a digest. Never replace its status or charge.
			err := model.ValidateTaskSubmissionReceiptTx(tx, taskID, model.TaskSubmissionAcceptance{
				ChannelID: stored.ChannelID, UpstreamTaskID: stored.UpstreamTaskID, CredentialDigest: stored.CredentialDigest,
			})
			if err == nil {
				if stored.UpstreamTaskID != receipt.UpstreamTaskID ||
					stored.ChannelID > 0 && receipt.ChannelID > 0 && stored.ChannelID != receipt.ChannelID ||
					stored.CredentialDigest != "" && receipt.CredentialDigest != "" && stored.CredentialDigest != receipt.CredentialDigest {
					return model.ErrTaskBillingStateConflict
				}
				return nil
			}
			if !errors.Is(err, model.ErrTaskBillingStateConflict) {
				return err
			}
		}
		err := model.ValidateTaskSubmissionReceiptTx(tx, taskID, model.TaskSubmissionAcceptance{
			UpstreamTaskID: receipt.UpstreamTaskID, ChannelID: receipt.ChannelID, CredentialDigest: receipt.CredentialDigest,
		})
		if err != nil {
			return err
		}
		if event.LockedAt != 0 || event.LockedBy != "" {
			return ErrKKAIOutboxLockLost
		}
		receipt.RawResponse = append(json.RawMessage(nil), receipt.RawResponse...)
		payload.Acceptance = &receipt
		encoded, err := common.Marshal(payload)
		if err != nil {
			return err
		}

		now := time.Now().Unix()
		update := tx.Model(&model.KKAIOutboxEvent{}).
			Where("id = ? AND payload = ? AND locked_at = ? AND locked_by = ?", event.ID, event.Payload, 0, "").
			Updates(map[string]any{
				"payload":      string(encoded),
				"status":       model.KKAIOutboxStatusPending,
				"attempts":     0,
				"available_at": now,
				"locked_at":    0,
				"locked_by":    "",
				"last_error":   "",
				"delivered_at": 0,
			})
		if update.Error != nil {
			return update.Error
		}
		if update.RowsAffected == 0 {
			return ErrKKAIOutboxLockLost
		}
		return nil
	})
}

func (h TaskBillingRecoveryHandler) Handle(ctx context.Context, event model.KKAIOutboxEvent) error {
	payload := TaskBillingRecoveryPayload{}
	if err := common.UnmarshalJsonStr(event.Payload, &payload); err != nil {
		return PermanentKKAIOutboxError(fmt.Errorf("invalid task billing recovery payload: %w", err))
	}
	if payload.TaskID <= 0 {
		return PermanentKKAIOutboxError(errors.New("invalid task billing recovery payload: task_id must be positive"))
	}
	var task model.Task
	if payload.Acceptance != nil {
		receipt := payload.Acceptance
		recoveredTask, recovered, err := model.RecoverTaskSubmissionAcceptance(ctx, payload.TaskID, model.TaskSubmissionAcceptance{
			PluginState:      receipt.PluginState,
			ResultURL:        receipt.ResultURL,
			ArchiveSource:    receipt.ArchiveSource,
			ResultDiscarded:  receipt.ResultDiscarded,
			SubmissionInline: receipt.SubmissionInline,
			TieredSnapshot:   receipt.TieredSnapshot,
			UpstreamTaskID:   receipt.UpstreamTaskID,
			TaskData:         receipt.RawResponse,
			ChannelID:        receipt.ChannelID,
			Status:           receipt.Status,
			Progress:         receipt.Progress,
			FailReason:       receipt.FailReason,
			FinishTime:       receipt.FinishTime,
			OtherRatios:      receipt.OtherRatios,
			TargetQuota:      receipt.TargetQuota,
			CredentialDigest: receipt.CredentialDigest,
		})
		if err != nil {
			if errors.Is(err, model.ErrTaskBillingStateConflict) {
				return PermanentKKAIOutboxError(err)
			}
			return err
		}
		if recoveredTask != nil {
			task = *recoveredTask
		}
		if !recovered {
			return PermanentKKAIOutboxError(errors.New("accepted task receipt conflicts with current task state"))
		}
	} else if err := model.DB.WithContext(ctx).First(&task, payload.TaskID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		return err
	}

	if task.HasUnconfirmedVideoWalletBilling() {
		return completeTaskBillingRecovery(ctx, task.ID)
	}

	// TargetQuota may be the submission quote. Replaying it against an
	// unknown member task just persists the same quote again.
	if task.PrivateData.MembershipBillingRequestID != "" &&
		(task.PrivateData.BillingState == model.TaskBillingStateAccepted || task.PrivateData.BillingState == model.TaskBillingStateAmbiguous) {
		switch task.Status {
		case model.TaskStatusFailure:
			return refundDurableTaskQuota(ctx, &task, task.FailReason)
		case model.TaskStatusUnknown:
			return h.reviewUnknownMembershipTask(ctx, &task)
		case model.TaskStatusSuccess:
			// Continue with the frozen terminal charge.
		default:
			return DeferKKAIOutboxUntil(time.Now().Add(taskBillingRecoveryPollInterval), model.ErrTaskAccountingNotReady)
		}
	}

	if task.PrivateData.TargetQuota != nil &&
		(task.PrivateData.BillingState == model.TaskBillingStateAccepted || task.PrivateData.BillingState == model.TaskBillingStateAmbiguous) &&
		task.Status != model.TaskStatusFailure {
		RecalculateTaskQuota(ctx, &task, *task.PrivateData.TargetQuota, "task settlement recovery")
		if task.PrivateData.TargetQuota != nil {
			return DeferKKAIOutboxUntil(time.Now().Add(taskBillingRecoveryPollInterval), errors.New("task settlement is still pending"))
		}
	}

	switch task.PrivateData.BillingState {
	case "", model.TaskBillingStateCompleted:
		return nil
	case model.TaskBillingStatePending:
		if err := failUnsubmittedTask(ctx, &task, "task submission stopped before billing reservation"); err != nil {
			return err
		}
		return completeTaskBillingRecovery(ctx, task.ID)
	case model.TaskBillingStateReserved:
		if err := refundDurableTaskQuota(ctx, &task, "task submission stopped before upstream acceptance"); err != nil {
			return err
		}
		return failUnsubmittedTask(ctx, &task, "task submission stopped before upstream acceptance")
	case model.TaskBillingStateDispatching:
		if task.Status == model.TaskStatusFailure {
			return refundDurableTaskQuota(ctx, &task, task.FailReason)
		}
		return finishAmbiguousTask(ctx, &task)
	case model.TaskBillingStateAmbiguous:
		if task.PrivateData.UpstreamTaskID == "" {
			return completeTaskBillingRecovery(ctx, task.ID)
		}
		return DeferKKAIOutboxUntil(time.Now().Add(taskBillingRecoveryPollInterval), errors.New("accepted task remains pollable"))
	case model.TaskBillingStateAccepted:
		switch task.Status {
		case model.TaskStatusFailure:
			return refundDurableTaskQuota(ctx, &task, task.FailReason)
		case model.TaskStatusSuccess:
			return completeTaskBillingRecovery(ctx, task.ID)
		default:
			return DeferKKAIOutboxUntil(time.Now().Add(taskBillingRecoveryPollInterval), errors.New("accepted task is not terminal"))
		}
	case model.TaskBillingStateRefunded:
		if task.PrivateData.MembershipBillingRequestID != "" || task.Status == model.TaskStatusSuccess || task.Status == model.TaskStatusFailure {
			return nil
		}
		return failUnsubmittedTask(ctx, &task, "task billing was refunded before submission completed")
	default:
		return PermanentKKAIOutboxError(fmt.Errorf("unknown task billing state %q", task.PrivateData.BillingState))
	}
}

func (h TaskBillingRecoveryHandler) reviewUnknownMembershipTask(ctx context.Context, task *model.Task) error {
	now := time.Now()
	due, candidate := task.VideoCompensationDueAt()
	if !candidate || !model.MembershipEnabled() {
		return DeferKKAIOutboxUntil(now.Add(taskReviewPollInterval), model.ErrTaskAccountingNotReady)
	}
	if now.Before(due) {
		return DeferKKAIOutboxUntil(due, model.ErrTaskAccountingNotReady)
	}
	control, err := refreshMembershipRecoveryControl(ctx)
	if err != nil {
		return err
	}
	if control.Mode != "apply" {
		return DeferKKAIOutboxUntil(now.Add(taskBillingRecoveryPollInterval), model.ErrMembershipRecoveryControl)
	}
	round, finish, err := beginMembershipRecoveryRound(ctx, control)
	if err != nil {
		return DeferKKAIOutboxUntil(now.Add(taskBillingRecoveryPollInterval), err)
	}
	defer finish()
	round, err = guardMembershipRecoveryWriter(round, h.workerID, control)
	if err == nil {
		err = model.CompensateUnconfirmedMembershipVideo(round, task.ID)
	}
	switch {
	case errors.Is(err, model.ErrTaskAccountingNotReady):
		return DeferKKAIOutboxUntil(now.Add(taskReviewPollInterval), err)
	case errors.Is(err, model.ErrMembershipRecoveryControl), errors.Is(err, model.ErrMembershipRecoveryFenceLost), errors.Is(err, context.Canceled):
		return DeferKKAIOutboxUntil(now.Add(taskBillingRecoveryPollInterval), err)
	default:
		return err
	}
}

func failUnsubmittedTask(ctx context.Context, task *model.Task, reason string) error {
	if task == nil || task.ID <= 0 {
		return model.ErrTaskBillingInvalidRequest
	}
	failedTask, won, err := model.FailTaskBeforeSubmission(ctx, task.ID, reason)
	if failedTask != nil {
		*task = *failedTask
	}
	if err != nil {
		return err
	}
	if !won {
		return DeferKKAIOutboxUntil(time.Now().Add(taskBillingRecoveryPollInterval), errors.New("task changed during billing recovery"))
	}
	return nil
}

func finishAmbiguousTask(ctx context.Context, task *model.Task) error {
	if task == nil || task.ID <= 0 {
		return model.ErrTaskBillingInvalidRequest
	}
	markedTask, marked, err := model.MarkTaskSubmissionAmbiguous(ctx, task.ID, model.TaskSubmissionAmbiguity{
		Reason: "task submission outcome is unknown",
	})
	if markedTask != nil {
		*task = *markedTask
	}
	if err != nil {
		return err
	}
	if !marked {
		return DeferKKAIOutboxUntil(time.Now().Add(taskBillingRecoveryPollInterval), errors.New("task changed during ambiguous recovery"))
	}
	return completeTaskBillingRecovery(ctx, task.ID)
}

func completeTaskBillingRecovery(ctx context.Context, taskID int64) error {
	err := model.CompleteTaskBillingRecovery(ctx, taskID)
	if errors.Is(err, model.ErrTaskAccountingNotReady) {
		return DeferKKAIOutboxUntil(time.Now().Add(taskBillingRecoveryPollInterval), err)
	}
	return err
}
