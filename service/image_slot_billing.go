package service

import (
	"context"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/imagepricing"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"gorm.io/gorm"
)

// PrepareImageSlotBatchBilling writes one receipt for the archived outputs.
// The receipt and result-ready state commit together under the worker fence.
func PrepareImageSlotBatchBilling(ctx context.Context, db *gorm.DB, generation *model.KKAIImageGeneration, payload *ImageExecutionPayload, fence model.ImageExecutionFence, readyCount int) error {
	if db == nil || generation == nil || generation.ID <= 0 || payload == nil || payload.SlotExecution == nil ||
		readyCount < 1 || readyCount > MaxImageStudioOutputs {
		return model.ErrImageBillingInvalidRequest
	}
	generationID := generation.ID
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		execution, err := model.RequireImageExecutionFenceTx(tx, generationID, fence)
		if err != nil {
			return err
		}
		if execution.State == model.ImageGenerationExecutionResultReady {
			accounting, err := model.GetImageGenerationAccounting(ctx, tx, generationID)
			if err != nil {
				return err
			}
			if accounting.OutputCount != readyCount {
				return model.ErrImageBillingStateConflict
			}
			return nil
		}
		if execution.DispatchChannelID <= 0 ||
			(execution.State != model.ImageGenerationExecutionDispatching && execution.State != model.ImageGenerationExecutionUnknown) {
			return model.ErrImageAccountingNotReady
		}
		storedPayload, err := readImageSlotExecution(execution.Payload)
		if err != nil {
			return err
		}
		var stored model.KKAIImageGeneration
		if err := tx.First(&stored, generationID).Error; err != nil {
			return err
		}
		if storedPayload.Submission.UserID != stored.UserID || storedPayload.Submission.TokenID != stored.TokenID ||
			len(storedPayload.SlotExecution.Slots) != stored.RequestedCount || storedPayload.ReservedQuota != stored.ReservedQuota ||
			(storedPayload.SlotExecution.ChannelID > 0 && storedPayload.SlotExecution.ChannelID != execution.DispatchChannelID) {
			return model.ErrImageBillingStateConflict
		}
		if err := requireArchivedImageSlots(tx, generationID, storedPayload.SlotExecution.Slots, readyCount, execution.RecoveryDeadlineAt > time.Now().Unix()); err != nil {
			return err
		}

		info := &relaycommon.RelayInfo{ImagePricingSnapshot: storedPayload.Quote.ImagePricingSnapshot}
		if stored.BillingSource == model.MembershipSource || stored.BillingSource == model.ImageMembershipWalletSource {
			var record model.MembershipBillingRecord
			if err := tx.First(&record, "request_id = ?", model.MembershipImageBillingKey(generationID)).Error; err != nil {
				return err
			}
			if record.State != "reserved" || record.Scope != model.MembershipBillingScopeImage ||
				record.UserID != stored.UserID || record.TokenID != stored.TokenID || record.ReservedQuota != int64(stored.ReservedQuota) ||
				(stored.BillingSource == model.MembershipSource && record.Source != model.MembershipSource) ||
				(stored.BillingSource == model.ImageMembershipWalletSource && record.Source != model.MembershipWalletSource) {
				return model.ErrImageBillingStateConflict
			}
			if err := ApplyMembershipReservation(info, &record); err != nil {
				return err
			}
		}
		snapshot := info.ImagePricingSnapshot
		if snapshot == nil || snapshot.Model != stored.Model || snapshot.RequestedCount != stored.RequestedCount {
			return ErrImageStudioQuoteStale
		}
		quota, err := imagepricing.CalculateQuotaStrict(snapshot, readyCount)
		if err != nil {
			return ErrImageStudioQuoteStale
		}
		charge := MembershipCharge(info, quota)
		if charge > stored.ReservedQuota {
			return ErrImageStudioQuoteStale
		}

		var user model.User
		if err := tx.Select("username").First(&user, stored.UserID).Error; err != nil {
			return err
		}
		other := model.NewLogOther()
		other.SetAdmin("image_outputs", map[string]int{"delivered": readyCount})
		accounting := model.ImageGenerationAccountingPayload{
			GenerationID: generationID, TargetQuota: charge, AssessedQuota: info.MembershipAssessedQuota,
			CountStatistics: true, Username: user.Username, NodeName: common.NodeName,
			OutputCount: readyCount, PricingSnapshot: snapshot, PricingActualCount: readyCount,
			LogParams: model.RecordConsumeLogParams{
				ChannelId: execution.DispatchChannelID, ModelName: stored.Model, Quota: charge,
				TokenId: stored.TokenID, Group: info.UsingGroup, Other: other,
			},
		}
		if err := model.PrepareImageGenerationAccounting(ctx, tx, generationID, accounting); err != nil {
			return err
		}
		return tx.Model(execution).Updates(map[string]any{
			"state": model.ImageGenerationExecutionResultReady, "updated_at": time.Now().Unix(),
		}).Error
	})
}

func requireArchivedImageSlots(tx *gorm.DB, generationID int64, slots []ImageExecutionSlot, expected int, canRecover bool) error {
	archived := 0
	for _, slot := range slots {
		if slot.State == ImageSlotArchived {
			archived++
		} else if slot.State == ImageSlotPending && canRecover {
			return model.ErrImageAccountingNotReady
		}
	}
	if archived != expected {
		return model.ErrImageAccountingNotReady
	}
	var assets []model.KKAIImageAsset
	if err := tx.Select("id", "position", "state").Where("generation_id = ? AND kind = ? AND state IN ? AND deleted_at = 0",
		generationID, model.ImageAssetKindOutput, []string{model.ImageAssetStateReady, model.ImageAssetStateStaging}).Find(&assets).Error; err != nil {
		return err
	}
	if len(assets) != expected {
		return model.ErrImageAccountingNotReady
	}
	for _, asset := range assets {
		if asset.State != model.ImageAssetStateReady || asset.Position < 0 || asset.Position >= len(slots) ||
			slots[asset.Position].State != ImageSlotArchived || slots[asset.Position].AssetID != asset.ID {
			return model.ErrImageAccountingNotReady
		}
	}
	return nil
}
