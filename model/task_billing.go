package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/billingexpr"

	"gorm.io/gorm"
)

const (
	TaskBillingSourceWallet       = "wallet"
	TaskBillingSourceSubscription = "subscription"

	TaskBillingStatePending     = "pending"
	TaskBillingStateReserved    = "reserved"
	TaskBillingStateDispatching = "dispatching"
	TaskBillingStateAccepted    = "accepted"
	TaskBillingStateAmbiguous   = "ambiguous"
	TaskBillingStateRefunded    = "refunded"
	TaskBillingStateCompleted   = "completed"
)

var (
	ErrTaskBillingInvalidRequest           = errors.New("invalid task billing request")
	ErrTaskBillingStateConflict            = errors.New("task billing state conflict")
	ErrTaskBillingInsufficientWallet       = errors.New("insufficient wallet quota")
	ErrTaskBillingNoActiveSubscription     = errors.New("no active subscription")
	ErrTaskBillingInsufficientSubscription = errors.New("insufficient subscription quota")
	ErrTaskBillingInsufficientToken        = errors.New("insufficient token quota")
	ErrTaskBillingRefundNotAllowed         = errors.New("task billing refund is not allowed")
	ErrLegacyTaskBillingHeld               = errors.New("legacy task billing is held after credit cutover")
)

type TaskBillingReservationRequest struct {
	Source     string
	Quota      int
	TokenID    int
	TokenKey   string
	SkipToken  bool
	Membership *MembershipReservationInput
}

type TaskSubmissionAttempt struct {
	Execution         *TaskExecutionSnapshot
	TieredSnapshot    *billingexpr.BillingSnapshot
	Platform          constant.TaskPlatform
	ChannelID         int
	ChannelType       int
	Group             string
	Action            string
	OriginModelName   string
	UpstreamModelName string
	Credential        string
	CredentialAccount string
	RequestPlugins    *TaskRequestPlugins
}

type TaskSubmissionAcceptance struct {
	RequestPolicy    json.RawMessage
	PluginState      []byte
	ResultURL        string
	ArchiveSource    string
	ResultDiscarded  bool
	SubmissionInline bool
	TieredSnapshot   *billingexpr.BillingSnapshot
	UpstreamTaskID   string
	TaskData         []byte
	ChannelID        int
	Status           TaskStatus
	Progress         string
	FailReason       string
	FinishTime       int64
	OtherRatios      map[string]float64
	TargetQuota      int
	CredentialDigest string
}

type TaskSubmissionAmbiguity struct {
	// Only the submitting transport can attest that it stopped without
	// observing acceptance. A recovery timer cannot establish this.
	StoppedWithoutAcceptance bool
	Reason                   string
	TargetQuota              *int
	ChannelID                int
	CredentialDigest         string
}

type TaskBillingMutation struct {
	Task                    *Task
	Applied                 bool
	PreviousQuota           int
	CurrentQuota            int
	SubscriptionAmountTotal int64
	SubscriptionAmountUsed  int64
	SubscriptionPlanID      int
	SubscriptionPlanTitle   string
	Membership              *MembershipBillingRecord
}

func ReserveTaskBilling(ctx context.Context, taskID int64, request TaskBillingReservationRequest) (*TaskBillingMutation, error) {
	if taskID <= 0 || request.Quota < 0 || request.Quota > math.MaxInt32 || (request.Source != TaskBillingSourceWallet && request.Source != TaskBillingSourceSubscription && request.Source != MembershipSource) {
		return nil, ErrTaskBillingInvalidRequest
	}
	if ctx == nil {
		ctx = context.Background()
	}

	mutation := &TaskBillingMutation{}
	err := MembershipTransaction(ctx, func(tx *gorm.DB) error {
		*mutation = TaskBillingMutation{}
		task, err := lockTaskBillingRow(tx, taskID)
		if err != nil {
			return err
		}
		if task.PrivateData.BillingState == "" {
			task.PrivateData.BillingState = TaskBillingStatePending
		}
		if task.PrivateData.BillingState != TaskBillingStatePending {
			if task.PrivateData.BillingState == TaskBillingStateRefunded {
				return ErrTaskBillingStateConflict
			}
			mutation.Task = task
			mutation.PreviousQuota = task.Quota
			mutation.CurrentQuota = task.Quota
			if task.PrivateData.MembershipBillingRequestID != "" {
				var record MembershipBillingRecord
				if err := tx.Where("request_id = ?", task.PrivateData.MembershipBillingRequestID).First(&record).Error; err != nil {
					return err
				}
				mutation.Membership = &record
				return nil
			}
			return loadTaskSubscriptionSnapshot(tx, mutation)
		}
		if request.Source == MembershipSource {
			return reserveTaskMembershipTx(tx, task, request, mutation)
		}
		effectiveQuota := request.Quota
		if request.Source == TaskBillingSourceSubscription && effectiveQuota <= 0 {
			effectiveQuota = 1
		}
		if billingContext := task.PrivateData.BillingContext; billingContext != nil && billingContext.MaxQuota != nil && effectiveQuota > *billingContext.MaxQuota {
			return fmt.Errorf("%w: quota %d exceeds max %d", ErrTaskBillingInvalidRequest, effectiveQuota, *billingContext.MaxQuota)
		}
		switch request.Source {
		case TaskBillingSourceWallet:
			if err := reserveRefundTrackedTask(tx, task, int64(effectiveQuota), effectiveQuota, "reserve"); err != nil {
				return err
			}
		case TaskBillingSourceSubscription:
			if err := reserveTaskSubscription(tx, task, effectiveQuota, mutation); err != nil {
				return err
			}
		}

		tokenQuota := 0
		if !request.SkipToken && request.TokenID > 0 && effectiveQuota > 0 {
			if err := reserveTaskToken(tx, task.UserId, request.TokenID, effectiveQuota); err != nil {
				return err
			}
			tokenQuota = effectiveQuota
			if request.Source == TaskBillingSourceWallet && task.TenantID == 0 && qualityFundingReady(tx) {
				var token Token
				if err := tx.Select("id", "user_id", "tenant_id", "used_quota", "remain_quota", "unlimited_quota").Take(&token, "id=? AND user_id=? AND tenant_id=0", request.TokenID, task.UserId).Error; err != nil {
					return err
				}
				if err := recordQualityKeyHold(tx, fmt.Sprintf("task:%d", task.ID), &token, int64(effectiveQuota)); err != nil {
					return err
				}
			}
		}

		if request.Source == TaskBillingSourceSubscription {
			if err := reserveQualityAsyncFundingTx(tx, QualityAsyncFunding{
				TenantID: task.TenantID, BusinessKey: fmt.Sprintf("task:%d", task.ID), UserID: task.UserId,
				SubscriptionID: task.PrivateData.SubscriptionId, Quota: int64(effectiveQuota),
				TokenID: request.TokenID, KeyChargedQuota: int64(tokenQuota),
			}); err != nil {
				return err
			}
		}
		task.Quota = effectiveQuota
		task.PrivateData.BillingSource = request.Source
		task.PrivateData.TokenId = request.TokenID
		task.PrivateData.TokenQuota = tokenQuota
		task.PrivateData.TokenBilling = !request.SkipToken && request.TokenID > 0
		task.PrivateData.BillingState = TaskBillingStateReserved
		if err := persistTaskBillingMutation(tx, task); err != nil {
			return err
		}
		mutation.Task = task
		mutation.Applied = true
		mutation.CurrentQuota = effectiveQuota
		return nil
	})
	if err != nil {
		return nil, err
	}
	if mutation.Task != nil {
		reconcileTaskBillingCacheAfterCommit(ctx, mutation.Task.ID)
	}
	MembershipBillingAfterCommit(mutation.Membership)
	return mutation, nil
}

func ClaimTaskSubmission(ctx context.Context, taskID int64, attempt *TaskSubmissionAttempt) (*Task, bool, error) {
	if taskID <= 0 {
		return nil, false, ErrTaskBillingInvalidRequest
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var claimedTask *Task
	claimed := false
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		task, err := lockTaskBillingRow(tx, taskID)
		if err != nil {
			return err
		}
		claimedTask = task
		if task.PrivateData.BillingState != TaskBillingStateReserved {
			return nil
		}
		if attempt != nil {
			task.PrivateData.Execution = attempt.Execution
			if task.PrivateData.BillingContext != nil {
				task.PrivateData.BillingContext.TieredSnapshot = attempt.TieredSnapshot
			}
			task.Platform = attempt.Platform
			task.ChannelId = attempt.ChannelID
			if attempt.Group != "" {
				task.Group = attempt.Group
			}
			task.Action = attempt.Action
			task.Properties.OriginModelName = attempt.OriginModelName
			task.Properties.UpstreamModelName = attempt.UpstreamModelName
			task.PrivateData.CredentialDigest = CredentialDigest(attempt.Credential)
			task.PrivateData.CredentialAccount = attempt.CredentialAccount
			task.PrivateData.RequestPlugins = attempt.RequestPlugins
			task.PrivateData.Key = ""
			if attempt.ChannelType == constant.ChannelTypeGemini || attempt.ChannelType == constant.ChannelTypeVertexAi {
				task.PrivateData.Key = attempt.Credential
			}
		}
		task.PrivateData.BillingState = TaskBillingStateDispatching
		if err := tx.Save(task).Error; err != nil {
			return err
		}
		claimed = true
		return nil
	})
	return claimedTask, claimed, err
}

func (task *Task) matchesSubmissionClaim(channelID int, digest string) bool {
	return task.ChannelId == channelID && task.PrivateData.CredentialDigest == digest
}

func ResetTaskSubmissionClaim(ctx context.Context, claimed *Task) error {
	if claimed == nil || claimed.ID <= 0 {
		return ErrTaskBillingInvalidRequest
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		task, err := lockTaskBillingRow(tx, claimed.ID)
		if err != nil {
			return err
		}
		if task.PrivateData.BillingState != TaskBillingStateDispatching {
			return fmt.Errorf("%w: cannot reset submission from %s", ErrTaskBillingStateConflict, task.PrivateData.BillingState)
		}
		if !task.matchesSubmissionClaim(claimed.ChannelId, claimed.PrivateData.CredentialDigest) {
			return ErrTaskBillingStateConflict
		}
		task.PrivateData.BillingState = TaskBillingStateReserved
		return tx.Save(task).Error
	})
}

func MarkTaskSubmissionAmbiguous(ctx context.Context, taskID int64, ambiguity TaskSubmissionAmbiguity) (*Task, bool, error) {
	if taskID <= 0 || (ambiguity.TargetQuota != nil && *ambiguity.TargetQuota < 0) {
		return nil, false, ErrTaskBillingInvalidRequest
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if ambiguity.Reason == "" {
		ambiguity.Reason = "task submission outcome is unknown"
	}

	var ambiguousTask *Task
	marked := false
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		task, err := lockTaskBillingRow(tx, taskID)
		if err != nil {
			return err
		}
		ambiguousTask = task
		if task.PrivateData.BillingState != TaskBillingStateDispatching &&
			task.PrivateData.BillingState != TaskBillingStateAmbiguous {
			return nil
		}
		if task.Status == TaskStatusSuccess || task.Status == TaskStatusFailure {
			return nil
		}
		if (ambiguity.ChannelID > 0 || ambiguity.CredentialDigest != "") &&
			!task.matchesSubmissionClaim(ambiguity.ChannelID, ambiguity.CredentialDigest) {
			return ErrTaskBillingStateConflict
		}

		if task.PrivateData.BillingState == TaskBillingStateDispatching {
			task.Status = TaskStatusUnknown
			task.Progress = "100%"
			task.FailReason = ambiguity.Reason
			task.FinishTime = time.Now().Unix()
		} else {
			if task.Status != TaskStatusUnknown {
				task.Status = TaskStatusUnknown
			}
			if task.Progress != "100%" {
				task.Progress = "100%"
			}
			if task.FailReason == "" {
				task.FailReason = ambiguity.Reason
			}
			if task.FinishTime == 0 {
				task.FinishTime = time.Now().Unix()
			}
		}
		task.PrivateData.BillingState = TaskBillingStateAmbiguous
		task.PrivateData.AccountingRequired = true
		if task.PrivateData.AccountingState == "" {
			task.PrivateData.AccountingState = TaskAccountingStatePending
		}
		if task.PrivateData.TargetQuota == nil && ambiguity.TargetQuota != nil {
			targetQuota := *ambiguity.TargetQuota
			task.PrivateData.TargetQuota = &targetQuota
		}
		if err := tx.Save(task).Error; err != nil {
			return err
		}
		reason := "task_submission_outcome_unknown"
		if ambiguity.StoppedWithoutAcceptance && task.isVideoSubmission() {
			reason = videoSubmissionUnconfirmed
		}
		if err := markTaskMembershipBillingUncertainTx(tx, task, reason); err != nil {
			return err
		}
		if err := enqueueTaskAccounting(tx, task); err != nil {
			return err
		}
		marked = true
		return nil
	})
	return ambiguousTask, marked, err
}

// An old receipt can acknowledge an existing result without changing it. New
// claims require the submitted channel and digest before accepting new data.
func (a TaskSubmissionAcceptance) matchesClaim(task *Task, replay bool) bool {
	upstreamID := task.PrivateData.UpstreamTaskID
	if upstreamID != "" && upstreamID != a.UpstreamTaskID || a.ChannelID > 0 && a.ChannelID != task.ChannelId {
		return false
	}
	digest := task.PrivateData.CredentialDigest
	if digest == "" {
		return a.CredentialDigest == "" || task.PrivateData.Key == "" || a.CredentialDigest == CredentialDigest(task.PrivateData.Key)
	}
	if a.CredentialDigest != "" {
		return task.matchesSubmissionClaim(a.ChannelID, a.CredentialDigest)
	}
	return replay && upstreamID != "" && a.ChannelID == task.ChannelId
}

// ValidateTaskSubmissionReceiptTx keeps the claim locked until the outbox
// receipt is stored, so a retry cannot rebind it between checking and writing.
func ValidateTaskSubmissionReceiptTx(tx *gorm.DB, taskID int64, acceptance TaskSubmissionAcceptance) error {
	task, err := lockTaskBillingRow(tx, taskID)
	if err != nil {
		return err
	}
	if task.PrivateData.BillingState == TaskBillingStateRefunded && task.PrivateData.UpstreamTaskID == "" ||
		!acceptance.matchesClaim(task, false) {
		return ErrTaskBillingStateConflict
	}
	return nil
}

func PersistTaskSubmissionAcceptance(ctx context.Context, taskID int64, acceptance TaskSubmissionAcceptance) (*Task, bool, error) {
	if taskID <= 0 || acceptance.UpstreamTaskID == "" || acceptance.TargetQuota < 0 ||
		!validTaskAcceptanceStatus(acceptance.Status) {
		return nil, false, ErrTaskBillingInvalidRequest
	}
	if ctx == nil {
		ctx = context.Background()
	}

	var acceptedTask *Task
	accepted := false
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		task, err := lockTaskBillingRow(tx, taskID)
		if err != nil {
			return err
		}
		acceptedTask = task
		if task.PrivateData.BillingState == TaskBillingStateAccepted {
			if task.PrivateData.UpstreamTaskID != acceptance.UpstreamTaskID {
				return nil
			}
			if !acceptance.matchesClaim(task, true) {
				return ErrTaskBillingStateConflict
			}
			accepted = true
			if acceptance.Status != TaskStatusUnknown || task.Status == TaskStatusSuccess || task.Status == TaskStatusFailure || task.Status == TaskStatusUnknown || !acceptance.matchesClaim(task, false) {
				return enqueueTaskAccounting(tx, task)
			}
		} else if task.PrivateData.BillingState != TaskBillingStateDispatching {
			return nil
		} else if !acceptance.matchesClaim(task, false) {
			return ErrTaskBillingStateConflict
		}

		applyTaskSubmissionAcceptance(task, acceptance)
		if err := tx.Save(task).Error; err != nil {
			return err
		}
		if err := enqueueTaskAccounting(tx, task); err != nil {
			return err
		}
		accepted = true
		return nil
	})
	return acceptedTask, accepted, err
}

func RecoverTaskSubmissionAcceptance(ctx context.Context, taskID int64, acceptance TaskSubmissionAcceptance) (*Task, bool, error) {
	if taskID <= 0 || acceptance.UpstreamTaskID == "" || acceptance.TargetQuota < 0 ||
		!validTaskAcceptanceStatus(acceptance.Status) {
		return nil, false, ErrTaskBillingInvalidRequest
	}
	if ctx == nil {
		ctx = context.Background()
	}

	var recoveredTask *Task
	recovered := false
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		task, err := lockTaskBillingRow(tx, taskID)
		if err != nil {
			return err
		}
		recoveredTask = task
		if task.PrivateData.BillingState == TaskBillingStateRefunded || task.PrivateData.BillingState == TaskBillingStateCompleted {
			if task.PrivateData.UpstreamTaskID != "" {
				recovered = acceptance.matchesClaim(task, true)
				return nil
			}
			if task.PrivateData.MembershipBillingRequestID != "" {
				return nil
			}
		}
		if task.PrivateData.UpstreamTaskID != "" {
			if !acceptance.matchesClaim(task, true) {
				return ErrTaskBillingStateConflict
			}
			recovered = task.PrivateData.BillingState == TaskBillingStateAccepted
			if recovered {
				return enqueueTaskAccounting(tx, task)
			}
			return nil
		}
		if task.Status == TaskStatusSuccess || task.Status == TaskStatusFailure || task.PrivateData.BillingState == TaskBillingStateRefunded {
			return nil
		}
		switch task.PrivateData.BillingState {
		case TaskBillingStateDispatching, TaskBillingStateAmbiguous, TaskBillingStateCompleted:
		default:
			return nil
		}

		if !acceptance.matchesClaim(task, false) {
			return ErrTaskBillingStateConflict
		}
		applyTaskSubmissionAcceptance(task, acceptance)
		if err := tx.Save(task).Error; err != nil {
			return err
		}
		if err := enqueueTaskAccounting(tx, task); err != nil {
			return err
		}
		recovered = true
		return nil
	})
	return recoveredTask, recovered, err
}

func validTaskAcceptanceStatus(status TaskStatus) bool {
	switch status {
	case TaskStatusSubmitted, TaskStatusQueued, TaskStatusInProgress, TaskStatusUnknown, TaskStatusSuccess, TaskStatusFailure:
		return true
	default:
		return false
	}
}

func applyTaskSubmissionAcceptance(task *Task, acceptance TaskSubmissionAcceptance) {
	task.PrivateData.RequestPolicy = append(json.RawMessage(nil), acceptance.RequestPolicy...)
	task.PrivateData.PluginState = append(json.RawMessage(nil), acceptance.PluginState...)
	task.PrivateData.ResultURL = acceptance.ResultURL
	task.PrivateData.ArchiveSource = acceptance.ArchiveSource
	task.PrivateData.ResultDiscarded = acceptance.ResultDiscarded
	task.PrivateData.SubmissionInline = acceptance.SubmissionInline
	task.PrivateData.UpstreamTaskID = acceptance.UpstreamTaskID
	if acceptance.CredentialDigest != "" {
		task.PrivateData.CredentialDigest = acceptance.CredentialDigest
	}
	if acceptance.ChannelID > 0 {
		task.ChannelId = acceptance.ChannelID
	}
	if task.PrivateData.BillingContext == nil {
		task.PrivateData.BillingContext = &TaskBillingContext{}
	}
	task.PrivateData.BillingContext.OtherRatios = cloneTaskBillingRatios(acceptance.OtherRatios)
	task.PrivateData.BillingContext.TieredSnapshot = acceptance.TieredSnapshot
	task.PrivateData.BillingState = TaskBillingStateAccepted
	task.PrivateData.AccountingRequired = true
	if task.PrivateData.AccountingState == "" {
		task.PrivateData.AccountingState = TaskAccountingStatePending
	}
	task.PrivateData.TargetQuota = common.GetPointer(acceptance.TargetQuota)
	if task.PrivateData.MembershipBillingRequestID != "" && acceptance.Status == TaskStatusSuccess {
		task.PrivateData.MembershipCompletionQuota = common.GetPointer(acceptance.TargetQuota)
	}
	if task.PrivateData.AccountingState == TaskAccountingStatePending {
		task.PrivateData.AccountingQuota = acceptance.TargetQuota
	}
	task.Data = append(json.RawMessage(nil), acceptance.TaskData...)
	if acceptance.ResultDiscarded {
		task.Data = nil
		task.PrivateData.PluginState = nil
		task.PrivateData.ResultURL = ""
	}
	task.Status = acceptance.Status
	task.Progress = acceptance.Progress
	task.FailReason = acceptance.FailReason
	task.FinishTime = acceptance.FinishTime
	if task.Status == TaskStatusFailure {
		task.PrivateData.Failure = NewTaskFailureSnapshot("generation", "", acceptance.FailReason, acceptance.TaskData)
		if execution := task.PrivateData.Execution; execution != nil {
			task.PrivateData.Failure.RequestID = execution.RequestID
		}
	}
}

func AdjustTaskBilling(ctx context.Context, taskID int64, targetQuota int) (*TaskBillingMutation, error) {
	return AdjustTaskBillingWithAudit(ctx, taskID, targetQuota, TaskBillingAuditRequest{
		Reason: "task billing settlement",
	})
}

func AdjustTaskBillingWithAudit(ctx context.Context, taskID int64, targetQuota int, audit TaskBillingAuditRequest) (*TaskBillingMutation, error) {
	if taskID <= 0 || targetQuota < 0 {
		return nil, ErrTaskBillingInvalidRequest
	}
	if ctx == nil {
		ctx = context.Background()
	}

	mutation := &TaskBillingMutation{}
	err := MembershipTransaction(ctx, func(tx *gorm.DB) error {
		*mutation = TaskBillingMutation{}
		task, err := lockTaskBillingRow(tx, taskID)
		if err != nil {
			return err
		}
		if task.PrivateData.MembershipBillingRequestID != "" {
			return settleTaskMembershipTx(tx, task, targetQuota, audit, mutation)
		}
		if charge := task.PrivateData.CompletionCharge; task.Status == TaskStatusSuccess && charge != nil {
			targetQuota = charge.Quota
			audit.Reason = charge.Reason
			audit.QuotaClamps = []*common.QuotaClamp{charge.Clamp}
			audit.TieredSnapshot = nil // The terminal CAS already stored the final usage.
		}
		if billingContext := task.PrivateData.BillingContext; billingContext != nil && billingContext.MaxQuota != nil && targetQuota > *billingContext.MaxQuota {
			targetQuota = *billingContext.MaxQuota
		}
		if audit.TieredSnapshot != nil && task.PrivateData.BillingContext != nil {
			task.PrivateData.BillingContext.TieredSnapshot = audit.TieredSnapshot
		}
		mutation.Task = task
		mutation.PreviousQuota = task.Quota
		mutation.CurrentQuota = task.Quota
		if task.PrivateData.BillingState == TaskBillingStateRefunded {
			return nil
		}

		fundingDelta := targetQuota - task.Quota
		tokenTarget := 0
		if task.PrivateData.TokenBilling {
			tokenTarget = targetQuota
		}
		tokenDelta := tokenTarget - task.PrivateData.TokenQuota
		if fundingDelta == 0 && tokenDelta == 0 {
			task.PrivateData.TargetQuota = nil
			if task.PrivateData.AccountingState == TaskAccountingStatePending {
				task.PrivateData.AccountingQuota = targetQuota
			}
			return tx.Save(task).Error
		}
		adjustment, err := qualityTaskAdjustmentTx(tx, task, targetQuota, tokenTarget)
		if err != nil {
			return err
		}
		switch adjustment {
		case taskAdjustmentReplayed:
			return nil
		case taskAdjustNormally:
			if err := adjustTaskFunding(tx, task, fundingDelta, "adjust"); err != nil {
				return err
			}
			if _, err = adjustTaskToken(tx, task, tokenDelta); err != nil {
				return err
			}
		case taskDifferenceRefunded, taskRefundCovered:
			// The correction already settled the funds and Key, if any.
		default:
			return ErrQualityReview
		}
		if fundingDelta > 0 && (task.PrivateData.AccountingState == TaskAccountingStateStatsRecorded ||
			task.PrivateData.AccountingState == TaskAccountingStateCompleted) {
			if err := recordTaskAccountingQuotaIncrease(tx, task, fundingDelta); err != nil {
				return err
			}
		}

		task.Quota = targetQuota
		task.PrivateData.TokenQuota = tokenTarget
		task.PrivateData.TargetQuota = nil
		if task.PrivateData.AccountingState == TaskAccountingStatePending {
			task.PrivateData.AccountingQuota = targetQuota
		}
		if err := persistTaskBillingMutation(tx, task); err != nil {
			return err
		}
		// A covered correction has its own zero-credit receipt. A second
		// refund log would incorrectly reduce reported spend again.
		if fundingDelta != 0 && adjustment != taskRefundCovered {
			logType := LogTypeConsume
			logQuota := fundingDelta
			if fundingDelta < 0 {
				logType = LogTypeRefund
				logQuota = -fundingDelta
			}
			if err := enqueueTaskBillingAudit(tx, task, TaskBillingAuditPayload{
				Operation:     TaskBillingAuditOperationSettlement,
				LogType:       logType,
				Quota:         logQuota,
				Reason:        audit.Reason,
				PreviousQuota: mutation.PreviousQuota,
				CurrentQuota:  targetQuota,
				QuotaClamps:   audit.QuotaClamps,
			}); err != nil {
				return err
			}
		}
		mutation.Applied = true
		mutation.CurrentQuota = targetQuota
		return nil
	})
	if err != nil {
		return nil, err
	}
	if mutation.Task != nil {
		reconcileTaskBillingCacheAfterCommit(ctx, mutation.Task.ID)
	}
	MembershipBillingAfterCommit(mutation.Membership)
	return mutation, nil
}

func RefundTaskBilling(ctx context.Context, taskID int64) (*TaskBillingMutation, error) {
	return RefundTaskBillingWithAudit(ctx, taskID, TaskBillingAuditRequest{
		Reason: "task billing refund",
	})
}

func RefundTaskBillingWithAudit(ctx context.Context, taskID int64, audit TaskBillingAuditRequest) (*TaskBillingMutation, error) {
	if taskID <= 0 {
		return nil, ErrTaskBillingInvalidRequest
	}
	if ctx == nil {
		ctx = context.Background()
	}

	mutation := &TaskBillingMutation{}
	err := MembershipTransaction(ctx, func(tx *gorm.DB) error {
		*mutation = TaskBillingMutation{}
		task, err := lockTaskBillingRow(tx, taskID)
		if err != nil {
			return err
		}
		mutation.Task = task
		mutation.PreviousQuota = task.Quota
		mutation.CurrentQuota = task.Quota
		previousState := task.PrivateData.BillingState
		if task.PrivateData.BillingState == TaskBillingStateRefunded {
			return nil
		}
		if !taskBillingRefundAllowed(task) {
			return ErrTaskBillingRefundNotAllowed
		}
		if task.PrivateData.MembershipBillingRequestID != "" {
			return releaseTaskMembershipTx(tx, task, mutation)
		}

		tokenDelta := -task.PrivateData.TokenQuota
		if err := refundTaskBillingTx(tx, task, audit.Reason); err != nil {
			return err
		}
		mutation.Applied = mutation.PreviousQuota != 0 || tokenDelta != 0 || previousState != TaskBillingStatePending
		mutation.CurrentQuota = 0
		return nil
	})
	if err != nil {
		return nil, err
	}
	if mutation.Task != nil {
		reconcileTaskBillingCacheAfterCommit(ctx, mutation.Task.ID)
	}
	MembershipBillingAfterCommit(mutation.Membership)
	return mutation, nil
}

func refundTaskBillingTx(tx *gorm.DB, task *Task, reason string) error {
	previousQuota := task.Quota
	if err := adjustTaskFunding(tx, task, -previousQuota, "release"); err != nil {
		return err
	}
	if _, err := adjustTaskToken(tx, task, -task.PrivateData.TokenQuota); err != nil {
		return err
	}
	task.Quota = 0
	task.PrivateData.TokenQuota = 0
	task.PrivateData.TokenBilling = false
	task.PrivateData.TargetQuota = nil
	task.PrivateData.BillingState = TaskBillingStateRefunded
	if err := captureQualityTaskTx(tx, task, true); err != nil {
		return err
	}
	if err := persistTaskBillingMutation(tx, task); err != nil {
		return err
	}
	if previousQuota == 0 {
		return nil
	}
	return enqueueTaskBillingAudit(tx, task, TaskBillingAuditPayload{
		Operation:     TaskBillingAuditOperationRefund,
		LogType:       LogTypeRefund,
		Quota:         previousQuota,
		Reason:        reason,
		PreviousQuota: previousQuota,
	})
}

func (task *Task) isVideoSubmission() bool {
	// Studio creates this marker even when the plugin leaves Action blank.
	return task.PrivateData.StudioSpecificationVersion > 0 || slices.Contains(constant.VideoTaskActions(), task.Action)
}

// HasUnconfirmedVideoWalletBilling also recognizes reservations closed by the
// old recovery worker without either a settlement or a refund.
func (task *Task) HasUnconfirmedVideoWalletBilling() bool {
	pd := &task.PrivateData
	return task.Status == TaskStatusUnknown && task.Quota > 0 &&
		(pd.BillingState == TaskBillingStateAmbiguous || pd.BillingState == TaskBillingStateCompleted) &&
		pd.BillingSource == TaskBillingSourceWallet && pd.MembershipBillingRequestID == "" &&
		pd.RecoveryAt > 0 && pd.TargetQuota == nil && pd.UpstreamTaskID == "" && pd.ResultURL == "" &&
		pd.ArchiveSource == "" && task.isVideoSubmission()
}

func TaskBillingRecoveryEventKey(taskID int64) string {
	return fmt.Sprintf("task-billing-recovery:%d", taskID)
}

func CompleteTaskBillingRecovery(ctx context.Context, taskID int64) error {
	if taskID <= 0 {
		return ErrTaskBillingInvalidRequest
	}
	if ctx == nil {
		ctx = context.Background()
	}
	refunded := false
	err := MembershipTransaction(ctx, func(tx *gorm.DB) error {
		refunded = false
		task, err := lockTaskBillingRow(tx, taskID)
		if err != nil {
			return err
		}
		if task.HasUnconfirmedVideoWalletBilling() {
			if task.PrivateData.RecoveryAt > time.Now().Unix() {
				return ErrTaskAccountingNotReady
			}
			// Receipt storage holds the same task lock. A worker with an older
			// event payload must not refund a submission with a saved receipt.
			var event KKAIOutboxEvent
			err := tx.Select("payload").Where("event_key = ?", TaskBillingRecoveryEventKey(taskID)).Take(&event).Error
			if err == nil {
				var payload struct {
					Acceptance *struct {
						UpstreamTaskID string `json:"upstream_task_id"`
					} `json:"acceptance"`
				}
				if err := common.UnmarshalJsonStr(event.Payload, &payload); err != nil {
					return err
				}
				if payload.Acceptance != nil && payload.Acceptance.UpstreamTaskID != "" {
					return ErrTaskAccountingNotReady
				}
			} else if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			const reason = "upstream video submission could not be confirmed"
			task.Status = TaskStatusFailure
			task.FailReason = reason
			if task.PrivateData.Failure == nil {
				task.PrivateData.Failure = NewTaskFailureSnapshot("submission", "submission_failure", reason, nil)
			}
			if task.PrivateData.AccountingState == TaskAccountingStatePending {
				// Preserve the precharge for the consume log. The refund is
				// written separately, regardless of which worker runs first.
				task.PrivateData.AccountingQuota = task.Quota
			}
			if err := refundTaskBillingTx(tx, task, reason); err != nil {
				return err
			}
			refunded = true
			return nil
		}
		if task.PrivateData.BillingState == TaskBillingStateRefunded || task.PrivateData.BillingState == TaskBillingStateCompleted {
			return nil
		}
		// A late acceptance may have arrived since recovery read an unknown
		// task. Continue from that accepted state on the next recovery pass.
		if task.PrivateData.BillingState == TaskBillingStateAccepted && task.Status != TaskStatusSuccess {
			return ErrTaskAccountingNotReady
		}
		if task.Status == TaskStatusSuccess && task.PrivateData.TargetQuota != nil {
			return ErrTaskAccountingNotReady
		}
		if task.PrivateData.MembershipBillingRequestID != "" {
			var record MembershipBillingRecord
			if err := tx.Where("request_id = ?", task.PrivateData.MembershipBillingRequestID).First(&record).Error; err != nil {
				return err
			}
			if record.State == "reserved" {
				return ErrTaskAccountingNotReady
			}
		}
		// Submissions outside the video refund rule may still receive a late
		// receipt. Settle the wallet here only after confirmed success.
		if task.Status == TaskStatusSuccess && task.PrivateData.BillingSource == TaskBillingSourceWallet && task.PrivateData.MembershipBillingRequestID == "" {
			if _, err := SetWalletRefundUsageTx(tx, task.UserId, fmt.Sprintf("task:%d", task.ID), int64(task.Quota), "settle"); err != nil {
				return err
			}
		}
		task.PrivateData.BillingState = TaskBillingStateCompleted
		if task.Status == TaskStatusSuccess {
			if err := captureQualityTaskTx(tx, task, false); err != nil {
				return err
			}
		}
		return tx.Save(task).Error
	})
	if err == nil && refunded {
		reconcileTaskBillingCacheAfterCommit(ctx, taskID)
	}
	return err
}

// UpdateWithStatusPreservingBilling applies poller-owned fields only when the
// complete previously observed snapshot is still current.
func (task *Task) UpdateWithStatusPreservingBilling(from TaskSnapshot) (bool, error) {
	if task == nil || task.ID <= 0 {
		return false, ErrTaskBillingInvalidRequest
	}
	won := false
	err := DB.Transaction(func(tx *gorm.DB) error {
		current, err := lockTaskBillingRow(tx, task.ID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if current.PrivateData.MembershipBillingRequestID != "" &&
			(current.PrivateData.BillingState == TaskBillingStateCompleted || current.PrivateData.BillingState == TaskBillingStateRefunded) {
			return nil
		}
		// Submission retries can rebind a row without changing its progress.
		if current.UserId != task.UserId || current.ChannelId != task.ChannelId || current.TaskID != task.TaskID ||
			current.Platform != task.Platform || current.GetUpstreamTaskID() != task.GetUpstreamTaskID() || current.PrivateData.Key != task.PrivateData.Key || current.PrivateData.CredentialDigest != task.PrivateData.CredentialDigest {
			return nil
		}
		if !current.Snapshot().Equal(from) || !from.Allows(task.Snapshot()) {
			return nil
		}
		if current.PrivateData.MembershipBillingRequestID != "" && current.Status == TaskStatusUnknown && task.Status != TaskStatusSuccess && task.Status != TaskStatusFailure {
			task.Status, task.FailReason = current.Status, current.FailReason
			if task.Progress == "100%" {
				task.Progress = current.Progress
			}
		}
		privateData := current.PrivateData
		if from.Status != TaskStatusSuccess && from.Status != TaskStatusFailure && task.Status == TaskStatusSuccess {
			var finalQuota *int
			if privateData.MembershipBillingRequestID != "" {
				finalQuota = task.PrivateData.MembershipCompletionQuota
				privateData.MembershipCompletionQuota = finalQuota
			} else if charge := task.PrivateData.CompletionCharge; privateData.BillingState != "" && charge != nil {
				privateData.CompletionCharge = charge
				finalQuota = &charge.Quota
			}
			if finalQuota != nil {
				privateData.TargetQuota = common.GetPointer(*finalQuota)
				if privateData.BillingContext != nil && task.PrivateData.BillingContext != nil {
					privateData.BillingContext.TieredSnapshot = task.PrivateData.BillingContext.TieredSnapshot
				}
			}
		}
		privateData.ResultURL = task.PrivateData.ResultURL
		privateData.ArchiveSource = task.PrivateData.ArchiveSource
		privateData.PluginState = task.PrivateData.PluginState
		if task.Status == TaskStatusFailure && privateData.Failure == nil {
			privateData.Failure = task.PrivateData.Failure
			if privateData.Failure == nil {
				privateData.Failure = NewTaskFailureSnapshot("generation", "", task.FailReason, task.Data)
			}
			if execution := privateData.Execution; execution != nil {
				privateData.Failure.RequestID = execution.RequestID
			}
		}
		task.PrivateData = privateData
		task.UpdatedAt = time.Now().Unix()
		result := tx.Model(&Task{}).
			Where("id = ? AND status = ?", task.ID, from.Status).
			Updates(map[string]any{
				"status":       task.Status,
				"progress":     task.Progress,
				"submit_time":  task.SubmitTime,
				"start_time":   task.StartTime,
				"finish_time":  task.FinishTime,
				"fail_reason":  task.FailReason,
				"private_data": task.PrivateData,
				"data":         task.Data,
				"updated_at":   task.UpdatedAt,
			})
		if result.Error != nil {
			return result.Error
		}
		won = result.RowsAffected > 0
		return nil
	})
	return won, err
}

// FailTaskBeforeSubmission terminalizes only states that cannot have an active
// upstream dispatcher. It intentionally leaves quota clearing to the refund transaction.
func FailTaskBeforeSubmission(ctx context.Context, taskID int64, reason string) (*Task, bool, error) {
	if taskID <= 0 {
		return nil, false, ErrTaskBillingInvalidRequest
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if reason == "" {
		reason = "task submission failed"
	}

	var failedTask *Task
	failed := false
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		task, err := lockTaskBillingRow(tx, taskID)
		if err != nil {
			return err
		}
		failedTask = task
		switch task.PrivateData.BillingState {
		case "", TaskBillingStatePending, TaskBillingStateReserved, TaskBillingStateRefunded:
		default:
			return nil
		}
		if task.Status == TaskStatusSuccess || task.Status == TaskStatusUnknown {
			return nil
		}
		if task.Status == TaskStatusFailure {
			failed = true
			return enqueueTaskAccounting(tx, task)
		}
		task.Status = TaskStatusFailure
		task.Progress = "100%"
		task.FinishTime = time.Now().Unix()
		task.FailReason = reason
		if err := tx.Save(task).Error; err != nil {
			return err
		}
		if err := enqueueTaskAccounting(tx, task); err != nil {
			return err
		}
		failed = true
		return nil
	})
	return failedTask, failed, err
}

func cloneTaskBillingRatios(ratios map[string]float64) map[string]float64 {
	if len(ratios) == 0 {
		return nil
	}
	cloned := make(map[string]float64, len(ratios))
	for key, ratio := range ratios {
		cloned[key] = ratio
	}
	return cloned
}

func lockTaskBillingRow(tx *gorm.DB, taskID int64) (*Task, error) {
	if err := ValidateTaskCreditEpoch(taskID); err != nil {
		return nil, err
	}
	var task Task
	if err := lockForUpdate(tx).Where("id = ?", taskID).First(&task).Error; err != nil {
		return nil, err
	}
	return &task, nil
}

// ValidateTaskCreditEpoch prevents immutable legacy task amounts from moving
// funds in the new currency, including an explicit retry of a settled task.
func ValidateTaskCreditEpoch(taskID int64) error {
	epoch, err := common.CurrentCreditEpoch()
	if err != nil || epoch == nil {
		return err
	}
	if _, exists := epoch.LegacyMaxIDs["tasks"]; !exists || taskID <= 0 {
		return common.ErrCreditEpochInvalid
	}
	if epoch.IsLegacy("tasks", taskID) {
		return ErrLegacyTaskBillingHeld
	}
	return nil
}

func reserveTaskWallet(tx *gorm.DB, userID int, quota int) error {
	if quota <= 0 {
		return nil
	}
	updated := tx.Model(&User{}).
		Where("id = ? AND quota >= ?", userID, quota).
		Update("quota", gorm.Expr("quota - ?", quota))
	if updated.Error != nil {
		return updated.Error
	}
	if updated.RowsAffected == 0 {
		return ErrTaskBillingInsufficientWallet
	}
	return nil
}

func reserveTaskSubscription(tx *gorm.DB, task *Task, quota int, mutation *TaskBillingMutation) error {
	now := common.GetTimestamp()
	var subscriptions []UserSubscription
	if err := lockForUpdate(tx).
		Where("user_id = ? AND status = ? AND end_time > ?", task.UserId, "active", now).
		Order("end_time asc, id asc").
		Find(&subscriptions).Error; err != nil {
		return err
	}
	if len(subscriptions) == 0 {
		return ErrTaskBillingNoActiveSubscription
	}
	for index := range subscriptions {
		subscription := &subscriptions[index]
		plan, err := getSubscriptionPlanByIdTx(tx, subscription.PlanId)
		if err != nil {
			return err
		}
		if err := maybeResetUserSubscriptionWithPlanTx(tx, subscription, plan, now); err != nil {
			return err
		}
		if subscription.AmountUsed < 0 || subscription.AmountUsed > math.MaxInt64-int64(quota) ||
			subscription.AmountTotal > 0 && subscription.AmountTotal-subscription.AmountUsed < int64(quota) {
			continue
		}
		subscription.AmountUsed += int64(quota)
		if err := tx.Save(subscription).Error; err != nil {
			return err
		}
		task.PrivateData.SubscriptionId = subscription.Id
		mutation.SubscriptionAmountTotal = subscription.AmountTotal
		mutation.SubscriptionAmountUsed = subscription.AmountUsed
		mutation.SubscriptionPlanID = subscription.PlanId
		mutation.SubscriptionPlanTitle = plan.Title
		return nil
	}
	return ErrTaskBillingInsufficientSubscription
}

func reserveTaskToken(tx *gorm.DB, userID int, tokenID int, quota int) error {
	var token Token
	if err := lockForUpdate(tx).Where("id = ? AND user_id = ?", tokenID, userID).First(&token).Error; err != nil {
		return err
	}
	if token.UsedQuota < 0 || token.UsedQuota > math.MaxInt-quota || token.RemainQuota < math.MinInt+quota ||
		!token.UnlimitedQuota && token.RemainQuota < quota {
		return ErrTaskBillingInsufficientToken
	}
	token.RemainQuota -= quota
	token.UsedQuota += quota
	token.AccessedTime = common.GetTimestamp()
	return tx.Save(&token).Error
}

func reserveRefundTrackedTask(tx *gorm.DB, task *Task, target int64, delta int, decision string) error {
	tracked, err := SetWalletRefundUsageTx(tx, task.UserId, fmt.Sprintf("task:%d", task.ID), target, decision)
	if err != nil || tracked {
		return err
	}
	return reserveTaskWallet(tx, task.UserId, delta)
}
func adjustTaskFunding(tx *gorm.DB, task *Task, delta int, decision string) error {
	if task.PrivateData.BillingSource == TaskBillingSourceWallet && task.PrivateData.BillingState != TaskBillingStatePending {
		tracked, err := SetWalletRefundUsageTx(tx, task.UserId, fmt.Sprintf("task:%d", task.ID), int64(task.Quota+delta), decision)
		if err != nil || tracked {
			return err
		}
	}
	if delta == 0 {
		return nil
	}
	if task.PrivateData.BillingSource == TaskBillingSourceSubscription {
		// A post-accounting increase updates the payer after the debit.
		// Lock it first so a concurrent wallet fallback cannot invert locks.
		if delta > 0 && (task.PrivateData.AccountingState == TaskAccountingStateStatsRecorded || task.PrivateData.AccountingState == TaskAccountingStateCompleted) {
			if err := lockForUpdate(tx).Select("id").Take(&User{}, task.UserId).Error; err != nil {
				return err
			}
		}
		var subscription UserSubscription
		if err := lockForUpdate(tx).Where("id = ?", task.PrivateData.SubscriptionId).First(&subscription).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) && task.PrivateData.BillingState != TaskBillingStateCompleted && qualityFundingReady(tx) {
				return decreaseDeletedAsyncHoldTx(tx, task.TenantID, fmt.Sprintf("task:%d", task.ID), task.UserId,
					task.PrivateData.SubscriptionId, task.PrivateData.TokenId, int64(task.Quota), int64(delta))
			}
			return err
		}
		if subscription.UserId != task.UserId {
			return ErrQualityReview
		}
		applied := int64(delta)
		if task.PrivateData.BillingState != TaskBillingStateCompleted {
			var err error
			applied, err = qualityAsyncSubscriptionDeltaTx(tx, &subscription, task.TenantID, fmt.Sprintf("task:%d", task.ID), task.UserId, int64(task.Quota), int64(delta))
			if err != nil {
				return err
			}
		}
		if subscription.AmountUsed < 0 || applied > math.MaxInt64-subscription.AmountUsed {
			return ErrTaskBillingInsufficientSubscription
		}
		newUsed := subscription.AmountUsed + applied
		if newUsed < 0 {
			newUsed = 0
		}
		if subscription.AmountTotal > 0 && newUsed > subscription.AmountTotal {
			return ErrTaskBillingInsufficientSubscription
		}
		subscription.AmountUsed = newUsed
		return tx.Save(&subscription).Error
	}
	if delta > 0 {
		updated := tx.Model(&User{}).
			Where("id = ? AND quota >= ?", task.UserId, delta).
			Update("quota", gorm.Expr("quota - ?", delta))
		if updated.Error != nil {
			return updated.Error
		}
		if updated.RowsAffected == 0 {
			return ErrTaskBillingInsufficientWallet
		}
		return nil
	}
	return increaseUserQuotaWithDB(tx, task.UserId, int64(-delta))
}

func adjustTaskToken(tx *gorm.DB, task *Task, delta int) (string, error) {
	if delta == 0 || task.PrivateData.TokenId <= 0 {
		return "", nil
	}
	var token Token
	query := lockForUpdate(tx).Where("id = ? AND user_id = ?", task.PrivateData.TokenId, task.UserId).First(&token)
	missing := errors.Is(query.Error, gorm.ErrRecordNotFound)
	if query.Error != nil && !missing {
		return "", query.Error
	}
	subscription := task.PrivateData.BillingSource == TaskBillingSourceSubscription && task.PrivateData.BillingState != TaskBillingStateCompleted
	wallet := task.TenantID == 0 && task.PrivateData.BillingSource == TaskBillingSourceWallet
	if (wallet || subscription) && qualityFundingReady(tx) {
		key := &token
		if missing {
			key = nil
		}
		apply, err := qualityAsyncTaskKeyTx(tx, task, key, int64(delta))
		if err != nil || !apply {
			return "", err
		}
	}
	if missing {
		return "", nil
	}
	if delta > 0 && (token.UsedQuota > math.MaxInt-delta || token.RemainQuota < math.MinInt+delta) {
		return "", ErrTaskBillingInsufficientToken
	}
	// Before dispatch, extra reservations still require available token quota.
	// Once dispatched, settlement must account for usage even if the owner
	// lowered the limit; a negative remainder records the overage.
	dispatched := task.PrivateData.BillingState == TaskBillingStateDispatching ||
		task.PrivateData.BillingState == TaskBillingStateAccepted ||
		task.PrivateData.BillingState == TaskBillingStateAmbiguous ||
		task.PrivateData.BillingState == TaskBillingStateCompleted
	checkLimit := !dispatched && delta > 0 && !token.UnlimitedQuota
	update := tx.Model(&Token{}).Where("id = ?", token.Id)
	if checkLimit {
		update = update.Where("remain_quota >= ? AND unlimited_quota = ?", delta, false)
	}
	update = update.Updates(map[string]any{
		"remain_quota":  gorm.Expr("remain_quota - ?", delta),
		"used_quota":    gorm.Expr("used_quota + ?", delta),
		"accessed_time": common.GetTimestamp(),
	})
	if update.Error != nil {
		return "", update.Error
	}
	if update.RowsAffected == 0 && checkLimit {
		return "", ErrTaskBillingInsufficientToken
	}
	return token.Key, nil
}

func taskBillingRefundAllowed(task *Task) bool {
	switch task.PrivateData.BillingState {
	case "", TaskBillingStatePending, TaskBillingStateReserved:
		return true
	case TaskBillingStateDispatching, TaskBillingStateAccepted:
		return task.Status == TaskStatusFailure
	case TaskBillingStateAmbiguous:
		return task.Status == TaskStatusFailure
	default:
		return false
	}
}

func loadTaskSubscriptionSnapshot(tx *gorm.DB, mutation *TaskBillingMutation) error {
	if mutation == nil || mutation.Task == nil || mutation.Task.PrivateData.BillingSource != TaskBillingSourceSubscription || mutation.Task.PrivateData.SubscriptionId <= 0 {
		return nil
	}
	var subscription UserSubscription
	if err := tx.Where("id = ?", mutation.Task.PrivateData.SubscriptionId).First(&subscription).Error; err != nil {
		return nil
	}
	mutation.SubscriptionAmountTotal = subscription.AmountTotal
	mutation.SubscriptionAmountUsed = subscription.AmountUsed
	mutation.SubscriptionPlanID = subscription.PlanId
	plan, err := getSubscriptionPlanByIdTx(tx, subscription.PlanId)
	if err == nil && plan != nil {
		mutation.SubscriptionPlanTitle = plan.Title
	}
	return nil
}

func TaskBillingRecoveryTime(now time.Time, delay time.Duration) int64 {
	if delay <= 0 {
		return now.Unix()
	}
	return now.Add(delay).Unix()
}
