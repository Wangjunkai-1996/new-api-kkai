package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

const (
	ImageGenerateSlotsTopic    = "image.generate.slots.v1"
	ImageAttemptIDHeader       = "X-KKai-Image-Attempt-Id"
	ImageAttemptProtocolHeader = "X-KKai-Image-Attempt-Protocol"

	ImageSlotQueued   = "queued"
	ImageSlotPending  = "pending"
	ImageSlotRejected = "rejected"
	ImageSlotFailed   = "failed"
	ImageSlotArchived = "archived"
)

// ImageSlotExecution extends the existing input payload without changing its version.
type ImageSlotExecution struct {
	Version   int                  `json:"version"`
	ChannelID int                  `json:"channel_id,omitempty"`
	Slots     []ImageExecutionSlot `json:"slots"`
}

type imageSlotAttemptContextKey struct{}

func ImageSlotChannelID(modelName string) int {
	for _, model := range strings.Split(common.GetEnvOrDefaultString("KKAI_IMAGE_SLOT_MODELS", ""), ",") {
		if modelName != "" && strings.TrimSpace(model) == modelName {
			return common.GetEnvOrDefault("KKAI_IMAGE_SLOT_CHANNEL_ID", 0)
		}
	}
	return 0
}

func ImageSlotGatewayOrigin() string {
	return common.GetEnvOrDefaultString("KKAI_IMAGE_OUTCOME_GATEWAY_ORIGIN", "http://sub2api-image:8080")
}

func WithImageSlotDispatch(ctx context.Context, position int) context.Context {
	return context.WithValue(ctx, imageSlotAttemptContextKey{}, position)
}

func IsImageSlotDispatch(ctx context.Context) bool {
	_, ok := ctx.Value(imageSlotAttemptContextKey{}).(int)
	return ok
}

// MarkImageSlotBeforeSend records the attempt as possibly submitted. Call it
// after request preparation, immediately before the HTTP transport.
func MarkImageSlotBeforeSend(req *http.Request, generationID int64, channelID int) error {
	req.Header.Del(ImageAttemptIDHeader)
	ctx := req.Context()
	position, ok := ctx.Value(imageSlotAttemptContextKey{}).(int)
	if !ok {
		return nil
	}
	boundID, fence, ok := ImageExecutionFenceFromContext(ctx)
	if !ok || boundID != generationID || !IsImageOutcomeGatewayRequest(req) {
		return ErrInvalidImageStudioSubmission
	}
	slot, err := BeginImageSlotAttempt(ctx, model.DB, generationID, fence, position, channelID)
	if err != nil {
		return err
	}
	req.Header.Set(ImageAttemptIDHeader, slot.AttemptID)
	return nil
}

type ImageExecutionSlot struct {
	State         string `json:"state"`
	AttemptID     string `json:"attempt_id,omitempty"`
	AttemptNumber int    `json:"attempt_number,omitempty"`
	AssetID       int64  `json:"asset_id,omitempty"`
}

func NewImageSlotExecution(count int) *ImageSlotExecution {
	if count < 1 || count > MaxImageStudioOutputs {
		return nil
	}
	execution := &ImageSlotExecution{Version: 1, Slots: make([]ImageExecutionSlot, count)}
	for i := range execution.Slots {
		execution.Slots[i].State = ImageSlotQueued
	}
	return execution
}

// BeginImageSlotAttempt atomically pins the channel and allocates a new attempt
// only for an unsent slot or one with a confirmed rejection.
func BeginImageSlotAttempt(ctx context.Context, db *gorm.DB, generationID int64, fence model.ImageExecutionFence, position, channelID int) (ImageExecutionSlot, error) {
	if channelID <= 0 {
		return ImageExecutionSlot{}, ErrInvalidImageStudioSubmission
	}
	return updateImageExecutionSlot(ctx, db, generationID, fence, position, channelID, func(_ *gorm.DB, slot ImageExecutionSlot) (ImageExecutionSlot, error) {
		if slot.State != ImageSlotQueued && slot.State != ImageSlotRejected {
			return slot, ErrImageGenerationConflict
		}
		id, err := uuid.NewRandom()
		if err != nil {
			return slot, err
		}
		return ImageExecutionSlot{State: ImageSlotPending, AttemptID: id.String(), AttemptNumber: slot.AttemptNumber + 1}, nil
	})
}

// RecordImageSlotResult requires evidence for the same persisted attempt. The
// caller may record rejected only when it has proof the provider never admitted
// that attempt. Unknown outcomes remain pending.
func RecordImageSlotResult(ctx context.Context, db *gorm.DB, generationID int64, fence model.ImageExecutionFence, position int, attemptID, state string, assetID int64) error {
	switch state {
	case ImageSlotArchived:
		if assetID <= 0 {
			return ErrInvalidImageStudioSubmission
		}
	case ImageSlotRejected, ImageSlotFailed:
		if assetID != 0 {
			return ErrInvalidImageStudioSubmission
		}
	default:
		return ErrInvalidImageStudioSubmission
	}
	_, err := updateImageExecutionSlot(ctx, db, generationID, fence, position, 0, func(tx *gorm.DB, slot ImageExecutionSlot) (ImageExecutionSlot, error) {
		if attemptID == "" || slot.AttemptID != attemptID {
			return slot, ErrImageGenerationConflict
		}
		if slot.State == state && slot.AssetID == assetID {
			return slot, nil
		}
		if slot.State != ImageSlotPending {
			return slot, ErrImageGenerationConflict
		}
		if state == ImageSlotArchived {
			var asset model.KKAIImageAsset
			err := tx.Select("id").Where("id = ? AND generation_id = ? AND position = ? AND kind = ? AND state = ? AND deleted_at = 0",
				assetID, generationID, position, model.ImageAssetKindOutput, model.ImageAssetStateReady).Take(&asset).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return slot, ErrImageGenerationConflict
			}
			if err != nil {
				return slot, err
			}
		}
		slot.State, slot.AssetID = state, assetID
		return slot, nil
	})
	return err
}

func updateImageExecutionSlot(ctx context.Context, db *gorm.DB, generationID int64, fence model.ImageExecutionFence, position, channelID int, update func(*gorm.DB, ImageExecutionSlot) (ImageExecutionSlot, error)) (ImageExecutionSlot, error) {
	var updated ImageExecutionSlot
	if db == nil || generationID <= 0 || position < 0 {
		return updated, ErrInvalidImageStudioSubmission
	}
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		execution, err := model.RequireImageExecutionFenceTx(tx, generationID, fence)
		if err != nil {
			return err
		}
		switch execution.State {
		case model.ImageGenerationExecutionPreparing, model.ImageGenerationExecutionDispatching, model.ImageGenerationExecutionUnknown:
		default:
			return ErrImageGenerationConflict
		}
		payload, err := readImageSlotExecution(execution.Payload)
		if err != nil {
			return err
		}
		now := time.Now().Unix()
		if channelID > 0 && (execution.ExecutionDeadlineAt <= now ||
			payload.SlotExecution.ChannelID != channelID ||
			(execution.DispatchChannelID != 0 && execution.DispatchChannelID != channelID)) {
			return ErrImageGenerationConflict
		}
		slots := payload.SlotExecution.Slots
		if position >= len(slots) {
			return ErrInvalidImageStudioSubmission
		}
		current := slots[position]
		updated, err = update(tx, current)
		if err != nil || updated == current {
			return err
		}
		slots[position] = updated
		// Preserve the stored input and quote exactly across slot writes, including
		// fields that this worker does not understand.
		var envelope map[string]json.RawMessage
		if err := common.UnmarshalJsonStr(execution.Payload, &envelope); err != nil {
			return err
		}
		encodedSlots, err := common.Marshal(payload.SlotExecution)
		if err != nil {
			return err
		}
		envelope["slot_execution"] = encodedSlots
		encoded, err := common.Marshal(envelope)
		if err != nil {
			return err
		}
		fields := map[string]any{"payload": string(encoded), "updated_at": now}
		if channelID > 0 && execution.DispatchChannelID == 0 {
			if err := model.MarkImageGenerationDispatching(ctx, tx, generationID); err != nil {
				return err
			}
			fields["dispatch_channel_id"] = channelID
			fields["state"] = model.ImageGenerationExecutionDispatching
			fields["dispatch_started_at"] = now
		}
		return tx.Model(execution).Updates(fields).Error
	})
	if err != nil {
		return ImageExecutionSlot{}, err
	}
	return updated, nil
}

func readImageSlotExecution(encoded string) (*ImageExecutionPayload, error) {
	var payload ImageExecutionPayload
	if common.UnmarshalJsonStr(encoded, &payload) != nil || payload.Version != 1 ||
		payload.SlotExecution == nil || payload.SlotExecution.Version != 1 ||
		len(payload.SlotExecution.Slots) < 1 || len(payload.SlotExecution.Slots) > MaxImageStudioOutputs ||
		len(payload.SlotExecution.Slots) != payload.Submission.RequestedCount {
		return nil, ErrInvalidImageStudioSubmission
	}
	return &payload, nil
}
