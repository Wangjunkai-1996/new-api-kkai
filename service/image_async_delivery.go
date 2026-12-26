package service

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/imagepricing"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/image_studio_setting"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// A draft is never an accounting event. Old workers ignore the extra execution
// field and see only staging objects until the entire delivery commits.
type imageDeliveryDraft struct {
	Accounting model.ImageGenerationAccountingPayload `json:"accounting"`
	Source     string                                 `json:"source"`
	Claim      string                                 `json:"claim"`
}

type imageDeliveryEnvelope struct {
	Version       int                    `json:"version"`
	ReservedQuota int                    `json:"reserved_quota"`
	Quote         ImageStudioQuoteClaims `json:"quote"`
	Draft         *imageDeliveryDraft    `json:"delivery_v1"`
}

func (pipeline *ImageAssetPipeline) ArchiveAsyncDelivery(c *gin.Context, generation model.KKAIImageGeneration, results []ImageRelayResult) (int, error) {
	ctx := c.Request.Context()
	id, fence, bound := ImageExecutionFenceFromContext(ctx)
	guard, ok := imageStudioBillingGuardFromContext(c)
	if !bound || id != generation.ID || !ok || !guard.billingPrepared || guard.billingCompleted || guard.accounting == nil ||
		guard.accounting.PricingSnapshot == nil || guard.accounting.GenerationID != id || guard.maxQuota != generation.ReservedQuota || guard.requestedOutputs != generation.RequestedCount ||
		len(results) < 1 || len(results) > generation.RequestedCount || generation.RequestedCount > dto.MaxImageN ||
		(guard.relayInfo.ImageOutputCount > 0 && guard.relayInfo.ImageOutputCount != len(results)) {
		return 0, ErrImageStudioQuoteStale
	}
	accounting, err := guard.deliveryAccounting(c, len(results), len(results))
	if err != nil {
		return 0, err
	}
	draft := imageDeliveryDraft{Accounting: *accounting, Source: generation.BillingSource, Claim: fmt.Sprintf("%x", sha256.Sum256([]byte(fence.LockedBy)))}
	if err := pipeline.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		execution, err := model.RequireImageExecutionFenceTx(tx, id, fence)
		if err != nil {
			return err
		}
		var fields map[string]common.RawMessage
		if execution.State != model.ImageGenerationExecutionDispatching || execution.DispatchChannelID != accounting.LogParams.ChannelId ||
			common.UnmarshalJsonStr(execution.Payload, &fields) != nil || fields == nil || fields["delivery_v1"] != nil {
			return ErrImageGenerationConflict
		}
		fields["delivery_v1"], err = common.Marshal(draft)
		if err != nil {
			return err
		}
		payload, err := common.Marshal(fields)
		if err != nil {
			return err
		}
		return tx.Model(execution).Updates(map[string]any{
			"payload": string(payload), "upstream_request_id": truncateImageGenerationField(accounting.UpstreamRequestID, 191),
			"updated_at": time.Now().Unix(),
		}).Error
	}); err != nil {
		return 0, err
	}

	var uploaded []model.KKAIImageAsset
	uncertain := false
	for i := range results {
		asset, err := pipeline.archiveResult(ctx, generation, i, results[i], true)
		results[i] = ImageRelayResult{}
		if err != nil {
			if asset.ID == 0 || ctx.Err() != nil {
				return 0, err
			}
			// A PUT error does not prove absence. Continue the remaining uploads
			// and let redelivery check all uncertain objects together.
			uncertain = true
		} else if asset.State == model.ImageAssetStateStaging {
			uploaded = append(uploaded, asset)
		}
	}
	if uncertain || len(uploaded) == 0 {
		return 0, model.ErrImageAccountingNotReady
	}
	return len(uploaded), completeImageExecution(ctx, pipeline.db, id, fence, "", nil, uploaded)
}

// RecoverImageDelivery only reads objects from the original dispatch. Never
// hold the funding or worker locks during storage I/O.
func RecoverImageDelivery(ctx context.Context, db *gorm.DB, execution *model.KKAIImageExecution, generation *model.KKAIImageGeneration, fence model.ImageExecutionFence) error {
	var envelope imageDeliveryEnvelope
	if common.UnmarshalJsonStr(execution.Payload, &envelope) != nil || envelope.Draft == nil {
		return CompleteImageExecution(ctx, db, generation.ID, fence, "")
	}
	draft := envelope.Draft
	count := draft.Accounting.OutputCount
	if count < 1 || count > generation.RequestedCount || count > dto.MaxImageN || !validImageStudioHash(draft.Claim) {
		return model.ErrImageAccountingNotReady
	}
	var assets []model.KKAIImageAsset
	if err := db.WithContext(ctx).Where("generation_id = ? AND state = ? AND deleted_at = 0", generation.ID, model.ImageAssetStateStaging).Order("id").Find(&assets).Error; err != nil {
		return err
	}
	if len(assets) == 0 || len(assets) > count {
		return model.ErrImageAccountingNotReady
	}
	readCtx, cancel := context.WithTimeout(ctx, ImageArchiveTimeout)
	defer cancel()
	store, err := ImageStudioR2AssetStore(readCtx)
	if err != nil {
		return model.ErrImageAccountingNotReady
	}
	var verified []model.KKAIImageAsset
	for _, asset := range assets {
		if !draft.matches(generation, asset) {
			return model.ErrImageAccountingNotReady
		}
		if asset.SHA256 == "" {
			continue // No PUT was prepared.
		}
		if !verifyImageOutput(readCtx, store, asset) {
			if time.Now().Unix() < execution.RecoveryDeadlineAt {
				return model.ErrImageAccountingNotReady
			}
			continue
		}
		verified = append(verified, asset)
	}
	if len(verified) == 0 {
		return model.ErrImageAccountingNotReady
	}
	return completeImageExecution(ctx, db, generation.ID, fence, "", nil, verified)
}

func (draft *imageDeliveryDraft) matches(g *model.KKAIImageGeneration, asset model.KKAIImageAsset) bool {
	return asset.GenerationID != nil && *asset.GenerationID == g.ID && asset.OwnerUserID == g.UserID &&
		asset.Kind == model.ImageAssetKindOutput && asset.Scope == model.ImageAssetScopeUser &&
		asset.Position >= 0 && asset.Position < draft.Accounting.OutputCount &&
		asset.ObjectKey == fmt.Sprintf("image-studio/users/%d/generations/%d/%s/%03d-original", g.UserID, g.ID, draft.Claim, asset.Position)
}

func verifyImageOutput(ctx context.Context, store ImageAssetStore, asset model.KKAIImageAsset) bool {
	if asset.SizeBytes <= 0 || asset.SizeBytes > image_studio_setting.Get().MaxOutputBytes || !validImageStudioHash(asset.SHA256) {
		return false
	}
	object, err := store.Get(ctx, asset.ObjectKey)
	if err != nil || object.Body == nil {
		return false
	}
	defer object.Body.Close()
	if object.ContentLength != asset.SizeBytes {
		return false
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(object.Body, asset.SizeBytes+1))
	return err == nil && n == asset.SizeBytes && fmt.Sprintf("%x", h.Sum(nil)) == asset.SHA256
}

// Called under the worker fence and capacity lock, in the same transaction as
// settlement. Any error rolls back publication, compensation and accounting.
func publishImageDelivery(ctx context.Context, tx *gorm.DB, execution *model.KKAIImageExecution, g *model.KKAIImageGeneration, outputs []model.KKAIImageAsset) error {
	var envelope imageDeliveryEnvelope
	if (execution.State != model.ImageGenerationExecutionDispatching && execution.State != model.ImageGenerationExecutionUnknown) ||
		common.UnmarshalJsonStr(execution.Payload, &envelope) != nil || envelope.Version != 1 || envelope.Draft == nil ||
		envelope.ReservedQuota != g.ReservedQuota || envelope.Draft.Source != g.BillingSource || g.BillingState != model.ImageGenerationBillingStateProcessing {
		return model.ErrImageAccountingNotReady
	}
	draft := envelope.Draft
	a := &draft.Accounting
	if a.GenerationID != g.ID || a.LogParams.ChannelId != execution.DispatchChannelID || a.LogParams.ModelName != g.Model ||
		a.LogParams.TokenId != g.TokenID || a.OutputCount < len(outputs) || a.OutputCount > g.RequestedCount || g.RequestedCount > dto.MaxImageN ||
		imagepricing.ValidateSnapshot(a.PricingSnapshot) != nil || a.PricingSnapshot.RequestedCount != g.RequestedCount {
		return model.ErrImageAccountingNotReady
	}
	info := &relaycommon.RelayInfo{ImagePricingSnapshot: envelope.Quote.ImagePricingSnapshot}
	if err := restoreImageMembership(tx, g, info); err != nil {
		if errors.Is(err, model.ErrImageBillingStateConflict) || errors.Is(err, model.ErrMembershipInvalidInput) {
			return model.ErrImageAccountingNotReady
		}
		return err
	}
	if info.ImagePricingSnapshot == nil || *a.PricingSnapshot != *info.ImagePricingSnapshot {
		return model.ErrImageAccountingNotReady
	}
	guard := imageStudioBillingGuard{maxQuota: g.ReservedQuota, relayInfo: info, accounting: a}
	accounting, err := guard.deliveryAccounting(nil, a.OutputCount, len(outputs))
	if err != nil {
		return model.ErrImageAccountingNotReady
	}
	for _, output := range outputs {
		var asset model.KKAIImageAsset
		if err := lockRowsForUpdate(tx).First(&asset, output.ID).Error; err != nil {
			return err
		}
		if !draft.matches(g, asset) || asset.DeletedAt != 0 || asset.SizeBytes <= 0 || !validImageStudioHash(asset.SHA256) || asset.State != model.ImageAssetStateStaging ||
			asset.ObjectKey != output.ObjectKey || asset.SizeBytes != output.SizeBytes || asset.SHA256 != output.SHA256 {
			return model.ErrImageAccountingNotReady
		}
		if err := publishImageOutput(ctx, tx, asset); err != nil {
			return err
		}
	}
	if err := DiscardNonReadySubmittingImageGenerationAssets(ctx, tx, g.ID); err != nil {
		return err
	}
	if err := model.PrepareImageGenerationAccounting(ctx, tx, g.ID, *accounting); err != nil {
		if errors.Is(err, model.ErrImageBillingInvalidRequest) || errors.Is(err, model.ErrImageBillingStateConflict) {
			return model.ErrImageAccountingNotReady
		}
		return err
	}
	return nil
}
