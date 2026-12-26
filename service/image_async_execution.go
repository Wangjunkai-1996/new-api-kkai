package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"gorm.io/gorm"
)

const (
	ImageExecutionFailureContentPolicy     = "upstream_content_policy"
	ImageExecutionFailureProviderError     = "image_provider_error"
	ImageExecutionFailureRateLimitRejected = "image_rate_limit_rejected"
)

// AdoptImageExecution never rewinds a dispatch. A new owner may finish durable
// output or reconcile an unknown result, but cannot send an already started POST.
func AdoptImageExecution(ctx context.Context, db *gorm.DB, generationID int64, fence model.ImageExecutionFence) (*model.KKAIImageExecution, *model.KKAIImageGeneration, error) {
	var execution *model.KKAIImageExecution
	var generation model.KKAIImageGeneration
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := model.LockImageStudioCapacityTx(tx); err != nil {
			return err
		}
		var existing model.KKAIImageExecution
		if err := tx.First(&existing, "generation_id = ?", generationID).Error; err != nil {
			return err
		}
		if existing.State == model.ImageGenerationExecutionDone {
			execution = &existing
			return nil
		}
		var err error
		execution, err = model.ClaimImageGenerationExecutionTx(tx, generationID, fence)
		if err != nil {
			return err
		}
		if err := tx.First(&generation, generationID).Error; err != nil {
			return err
		}
		if execution.State != model.ImageGenerationExecutionQueued && execution.State != model.ImageGenerationExecutionPreparing {
			return nil
		}
		now := time.Now()
		if execution.QueueDeadlineAt <= now.Unix() && execution.ExecutionDeadlineAt == 0 {
			return nil
		}
		if execution.ExecutionDeadlineAt == 0 {
			execution.ExecutionDeadlineAt = now.Add(ImageExecutionTimeout).Unix()
			execution.RecoveryDeadlineAt = now.Add(ImageExecutionTimeout + ImageArchiveTimeout + ImageRecoveryGrace).Unix()
		}
		execution.State = model.ImageGenerationExecutionPreparing
		execution.UpdatedAt = now.Unix()
		return tx.Save(execution).Error
	})
	return execution, &generation, err
}

func MarkImageExecutionUnknown(ctx context.Context, db *gorm.DB, generationID int64, fence model.ImageExecutionFence, upstreamID, failureCode string) error {
	return MarkImageExecutionUnknownWithDescription(ctx, db, generationID, fence, upstreamID, failureCode, nil)
}

func MarkImageExecutionUnknownWithDescription(ctx context.Context, db *gorm.DB, generationID int64, fence model.ImageExecutionFence, upstreamID, failureCode string, description *types.ImageErrorDescription) error {
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		execution, err := model.RequireImageExecutionFenceTx(tx, generationID, fence)
		if err != nil {
			return err
		}
		if execution.State != model.ImageGenerationExecutionDispatching && execution.State != model.ImageGenerationExecutionUnknown {
			return ErrImageGenerationConflict
		}
		if len(upstreamID) > 191 {
			upstreamID = upstreamID[:191]
		}
		now := time.Now().Unix()
		code := imageGenerationErrorCode(failureCode)
		if code != "" || description.Valid() {
			var generation model.KKAIImageGeneration
			if err := lockRowsForUpdate(tx).Where("id = ? AND status = ? AND deleted_at = 0", generationID, model.ImageGenerationStatusSubmitting).First(&generation).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrImageGenerationConflict
				}
				return err
			}
			updates := map[string]any{"updated_at": now}
			if code != "" {
				updates["error_code"] = code
			}
			if description.Valid() {
				updates["error_message"] = StoredImageErrorMessage(description, "")
			}
			if err := tx.Model(&generation).Updates(updates).Error; err != nil {
				return err
			}
		}
		return tx.Model(execution).Updates(map[string]any{"state": model.ImageGenerationExecutionUnknown, "upstream_request_id": upstreamID, "updated_at": now}).Error
	})
}

// CompleteImageExecution is shared by normal completion and crash recovery. A
// durable accounting intent and exactly its ready output set are required to pay.
func CompleteImageExecution(ctx context.Context, db *gorm.DB, generationID int64, fence model.ImageExecutionFence, failureCode string) error {
	return CompleteImageExecutionWithDescription(ctx, db, generationID, fence, failureCode, nil)
}

func CompleteImageExecutionWithDescription(ctx context.Context, db *gorm.DB, generationID int64, fence model.ImageExecutionFence, failureCode string, description *types.ImageErrorDescription) error {
	return completeImageExecution(ctx, db, generationID, fence, failureCode, description, nil)
}

func completeImageExecution(ctx context.Context, db *gorm.DB, generationID int64, fence model.ImageExecutionFence, failureCode string, description *types.ImageErrorDescription, outputs []model.KKAIImageAsset) error {
	var completed model.KKAIImageGeneration
	var mutation *model.ImageGenerationBillingMutation
	var unresolvedEvidence bool
	err := model.MembershipTransactionWithDB(ctx, db, func(tx *gorm.DB) error {
		mutation = nil
		unresolvedEvidence = false
		if err := model.LockImageStudioCapacityTx(tx); err != nil {
			return err
		}
		execution, err := model.RequireImageExecutionFenceTx(tx, generationID, fence)
		if err != nil {
			return err
		}
		var generation model.KKAIImageGeneration
		if err := tx.First(&generation, generationID).Error; err != nil {
			return err
		}
		if generation.Status != model.ImageGenerationStatusSubmitting {
			return ErrImageGenerationConflict
		}
		if len(outputs) > 0 {
			if err := publishImageDelivery(ctx, tx, execution, &generation, outputs); err != nil {
				return err
			}
		}
		accounting, accountingErr := model.GetImageGenerationAccounting(ctx, tx, generationID)
		var ready, staging int64
		if err := tx.Model(&model.KKAIImageAsset{}).Where("generation_id = ? AND state = ? AND deleted_at = 0", generationID, model.ImageAssetStateReady).Count(&ready).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.KKAIImageAsset{}).Where("generation_id = ? AND state = ? AND deleted_at = 0", generationID, model.ImageAssetStateStaging).Count(&staging).Error; err != nil {
			return err
		}
		canSettle := accountingErr == nil && ready > 0 && ready <= int64(generation.RequestedCount) && staging == 0 && accounting.OutputCount == int(ready)
		if accountingErr != nil && !errors.Is(accountingErr, gorm.ErrRecordNotFound) && !errors.Is(accountingErr, model.ErrImageBillingInvalidRequest) {
			return accountingErr
		}
		status, stage, code, message := model.ImageGenerationStatusSucceeded, "", "", ""
		quota, count := 0, 0
		if canSettle {
			mutation, err = model.SettleImageGenerationBillingTx(tx, generationID, accounting.TargetQuota, generation.Status)
			if err != nil {
				return err
			}
			quota, count = accounting.TargetQuota, int(ready)
			if count < generation.RequestedCount {
				status = model.ImageGenerationStatusPartial
			}
		} else {
			// A trusted rejection cannot erase contradictory delivery or accounting
			// evidence. Recovery may still settle it before the existing deadline.
			hasEvidence := ready > 0 || staging > 0 || !errors.Is(accountingErr, gorm.ErrRecordNotFound)
			if failureCode == "" || (failureCode == ImageExecutionFailureRateLimitRejected && hasEvidence) {
				return model.ErrImageAccountingNotReady
			}
			unresolvedEvidence = failureCode == "upstream_outcome_unknown" && hasEvidence
			if err := DiscardSubmittingImageGenerationAssets(ctx, tx, generationID); err != nil {
				return err
			}
			mutation, err = model.RefundImageGenerationBillingTx(tx, generationID, generation.Status)
			if err != nil {
				return err
			}
			status, stage, code, message = model.ImageGenerationStatusFailed, "prepare", failureCode, "image request could not be completed"
			if failureCode == ImageExecutionFailureContentPolicy {
				stage, message = "upstream", "image request was rejected by the provider content policy; reserved quota was refunded"
			} else if failureCode == ImageExecutionFailureProviderError {
				stage, code, message = "upstream", imageGenerationErrorCode(failureCode), "image provider rejected the request; reserved quota was refunded"
			} else if failureCode == ImageExecutionFailureRateLimitRejected {
				stage, code, message = "upstream", "image_rate_limited", "image provider rate limited the request"
			} else if execution.State == model.ImageGenerationExecutionDispatching || execution.State == model.ImageGenerationExecutionUnknown || execution.State == model.ImageGenerationExecutionResultReady {
				status, stage, message = model.ImageGenerationStatusUnknown, "reconcile", "image provider outcome could not be recovered; reserved quota was refunded"
			}
			terminalDescription := description
			if failureCode == "upstream_outcome_unknown" {
				if terminalDescription == nil {
					terminalDescription = readStoredImageError(generation.ErrorMessage)
				}
				if storedCode := imageGenerationErrorCode(generation.ErrorCode); storedCode != "" {
					code = storedCode
				}
			}
			message = StoredImageErrorMessage(terminalDescription, message)
		}
		if err := FinishImageGeneration(ctx, tx, generationID, status, count, quota, stage, code, message); err != nil {
			return err
		}
		done := map[string]any{"state": model.ImageGenerationExecutionDone, "updated_at": time.Now().Unix()}
		// Keep the reusable inputs, not a second copy of the accounting log.
		var fields map[string]common.RawMessage
		if common.UnmarshalJsonStr(execution.Payload, &fields) == nil && fields["delivery_v1"] != nil {
			delete(fields, "delivery_v1")
			encoded, err := common.Marshal(fields)
			if err != nil {
				return err
			}
			done["payload"] = string(encoded)
		}
		if err := tx.Model(execution).Updates(done).Error; err != nil {
			return err
		}
		completed = generation
		completed.Status, completed.SucceededCount, completed.ErrorCode = status, count, code
		return tx.Where("generation_id = ?", generationID).Delete(&model.KKAIImageGenerationReference{}).Error
	})
	if err == nil {
		model.MembershipBillingAfterCommit(mutation.MembershipRecord)
		if unresolvedEvidence {
			logger.LogWarn(ctx, "event=image_async_recovery_evidence_conflict generation_id=%d request_id=%q", completed.ID, completed.RequestID)
		}
		logger.LogInfo(ctx, fmt.Sprintf("event=image_async_completed generation_id=%d request_id=%q elapsed_ms=%d output_count=%d status=%s code=%s", completed.ID, completed.RequestID, time.Since(time.Unix(completed.CreatedAt, 0)).Milliseconds(), completed.SucceededCount, completed.Status, completed.ErrorCode))
	}
	return err
}
