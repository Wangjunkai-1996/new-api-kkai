package controller

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/image_studio_setting"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

var errImageSlotPending = errors.New("image attempt awaiting recovery")

type imageAttemptStatus struct {
	State string          `json:"state"`
	Data  []dto.ImageData `json:"data"`
}

func runImageSlotExecution(ctx context.Context, generation *model.KKAIImageGeneration, execution *model.KKAIImageExecution, fence model.ImageExecutionFence) error {
	id := generation.ID
	if execution.State == model.ImageGenerationExecutionResultReady {
		return service.CompleteImageExecution(ctx, model.DB, id, fence, "")
	}
	var payload service.ImageExecutionPayload
	if common.UnmarshalJsonStr(execution.Payload, &payload) != nil || payload.Version != 1 ||
		payload.SlotExecution == nil || payload.SlotExecution.Version != 1 ||
		len(payload.SlotExecution.Slots) != generation.RequestedCount || payload.Submission.RelayRequest == nil ||
		payload.Quote.ImagePricingSnapshot == nil {
		return service.CompleteImageExecution(ctx, model.DB, id, fence, "invalid_execution_payload")
	}
	if execution.ExecutionDeadlineAt == 0 {
		return service.CompleteImageExecution(ctx, model.DB, id, fence, "image_queue_expired")
	}
	ready, unresolved := 0, false
	for position, slot := range payload.SlotExecution.Slots {
		switch slot.State {
		case service.ImageSlotArchived:
			ready++
		case service.ImageSlotFailed:
		case service.ImageSlotPending:
			state, err := recoverImageSlot(ctx, generation, payload.SlotExecution.ChannelID, position, slot, fence, execution.RecoveryDeadlineAt)
			if err != nil {
				return err
			}
			if state == service.ImageSlotArchived {
				ready++
			}
			unresolved = unresolved || state == service.ImageSlotPending
			payload.SlotExecution.Slots[position].State = state
		case service.ImageSlotQueued, service.ImageSlotRejected:
		default:
			return service.ErrImageGenerationConflict
		}
	}
	// Give every untouched position a first chance before replaying a confirmed
	// rejection. A pending result never blocks another position's first attempt.
	nextPosition := -1
	for position, slot := range payload.SlotExecution.Slots {
		if slot.State == service.ImageSlotQueued {
			nextPosition = position
			break
		}
		if slot.State == service.ImageSlotRejected && (nextPosition == -1 ||
			slot.AttemptNumber < payload.SlotExecution.Slots[nextPosition].AttemptNumber) {
			nextPosition = position
		}
	}
	if nextPosition >= 0 && time.Now().Unix() < execution.ExecutionDeadlineAt {
		runCtx, cancel := context.WithDeadline(ctx, time.Unix(execution.ExecutionDeadlineAt, 0))
		one := payload
		request := *payload.Submission.RelayRequest
		request.N = common.GetPointer(uint(1))
		request.Stream = common.GetPointer(false)
		one.Submission.RelayRequest = &request
		pricing := *payload.Quote.ImagePricingSnapshot
		pricing.RequestedCount = 1
		one.Quote.ImagePricingSnapshot = &pricing
		response := &imageWorkerResponse{header: make(http.Header)}
		err := executeAsyncImage(runCtx, ctx, generation, execution, &one, fence, response, nextPosition)
		cancel()
		if err != nil {
			// Preparation failures leave the slot eligible for dispatch. Transport
			// failures leave a pending ID. The next claim reads the durable state.
			return err
		}
		return errImageSlotPending
	}
	if unresolved && time.Now().Unix() < execution.RecoveryDeadlineAt {
		return errImageSlotPending
	}
	if err := service.DiscardNonReadySubmittingImageGenerationAssets(ctx, model.DB, id); err != nil {
		return err
	}
	if ready == 0 {
		code := service.ImageExecutionFailureProviderError
		if unresolved {
			code = "upstream_outcome_unknown"
		} else if execution.DispatchChannelID == 0 {
			code = "image_prepare_failed"
		}
		return service.CompleteImageExecution(ctx, model.DB, id, fence, code)
	}
	if err := service.PrepareImageSlotBatchBilling(ctx, model.DB, generation, &payload, fence, ready); err != nil {
		return err
	}
	return service.CompleteImageExecution(ctx, model.DB, id, fence, "")
}

func loadImageSlotChannel(ctx context.Context, id int) (*model.Channel, error) {
	var channel model.Channel
	if id <= 0 {
		return nil, service.ErrInvalidImageStudioSubmission
	}
	if err := model.DB.WithContext(ctx).First(&channel, id).Error; err != nil {
		return nil, err
	}
	if channel.Type != constant.ChannelTypeOpenAI && channel.Type != constant.ChannelTypeSub2API ||
		channel.ChannelInfo.IsMultiKey || channel.Key == "" ||
		strings.TrimRight(channel.GetBaseURL(), "/") != service.ImageSlotGatewayOrigin() {
		return nil, service.ErrInvalidImageStudioSubmission
	}
	return &channel, nil
}

func prepareImageSlotSubmit(c *gin.Context, payload *service.ImageExecutionPayload, position int) error {
	ctx := c.Request.Context()
	channel, err := loadImageSlotChannel(ctx, payload.SlotExecution.ChannelID)
	if err != nil {
		return err
	}
	group := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
	if channel.Status != common.ChannelStatusEnabled || !model.IsChannelEnabledForGroupModel(group, payload.Submission.Model, channel.Id) {
		return service.ErrInvalidImageStudioSubmission
	}
	if err := middleware.SetupContextForSelectedChannel(c, channel, payload.Submission.Model); err != nil {
		return err
	}
	// An older gateway returns an unmarked 404. Keep the slot queued
	// until all layers understand attempt deduplication.
	probe, err := uuid.NewRandom()
	if err != nil {
		return err
	}
	if _, err := queryImageSlot(ctx, channel, probe.String()); err != nil {
		return err
	}
	c.Request = c.Request.WithContext(service.WithImageSlotDispatch(ctx, position))
	return nil
}

func recoverImageSlot(ctx context.Context, generation *model.KKAIImageGeneration, channelID, position int, slot service.ImageExecutionSlot, fence model.ImageExecutionFence, recoveryDeadline int64) (string, error) {
	var asset model.KKAIImageAsset
	err := model.DB.WithContext(ctx).Where("generation_id = ? AND position = ? AND kind = ? AND state = ? AND deleted_at = 0",
		generation.ID, position, model.ImageAssetKindOutput, model.ImageAssetStateReady).Take(&asset).Error
	if err == nil {
		return service.ImageSlotArchived, service.RecordImageSlotResult(ctx, model.DB, generation.ID, fence, position, slot.AttemptID, service.ImageSlotArchived, asset.ID)
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return "", err
	}
	deadline := time.Unix(recoveryDeadline, 0)
	if !time.Now().Before(deadline) {
		return service.ImageSlotPending, nil
	}
	recoveryCtx, cancelRecovery := context.WithDeadline(ctx, deadline)
	defer cancelRecovery()
	channel, err := loadImageSlotChannel(recoveryCtx, channelID)
	if err != nil {
		return service.ImageSlotPending, nil
	}
	status, err := queryImageSlot(recoveryCtx, channel, slot.AttemptID)
	if err != nil {
		return service.ImageSlotPending, nil
	}
	var state string
	switch status.State {
	case "unsubmitted":
		state = service.ImageSlotRejected
	case "failed":
		state = service.ImageSlotFailed
	case "ready":
		archiveCtx, cancel := context.WithTimeout(recoveryCtx, service.ImageArchiveTimeout)
		defer cancel()
		pipeline, err := service.NewRuntimeImageAssetPipeline(archiveCtx, model.DB)
		if err != nil {
			return service.ImageSlotPending, nil
		}
		asset, err = pipeline.ArchiveImageSlot(archiveCtx, *generation, position, service.ImageRelayResult{Base64: status.Data[0].B64Json})
		if err != nil || asset.State != model.ImageAssetStateReady {
			return service.ImageSlotPending, nil
		}
		state = service.ImageSlotArchived
	default:
		return service.ImageSlotPending, nil
	}
	return state, service.RecordImageSlotResult(ctx, model.DB, generation.ID, fence, position, slot.AttemptID, state, asset.ID)
}

func queryImageSlot(ctx context.Context, channel *model.Channel, attemptID string) (imageAttemptStatus, error) {
	status := imageAttemptStatus{State: "pending"}
	id, err := uuid.Parse(attemptID)
	if err != nil || id.Version() != 4 || attemptID != id.String() {
		return status, service.ErrInvalidImageStudioSubmission
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	endpoint, err := url.Parse(service.ImageSlotGatewayOrigin())
	if err != nil || endpoint.User != nil || endpoint.Host == "" || endpoint.Path != "" ||
		(endpoint.Scheme != "http" && endpoint.Scheme != "https") || endpoint.RawQuery != "" || endpoint.Fragment != "" {
		return status, service.ErrInvalidImageStudioSubmission
	}
	endpoint.Path = "/v1/images/attempts/" + attemptID
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return status, err
	}
	request.Header.Set("Authorization", "Bearer "+channel.Key)
	client := *service.GetHttpClient()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(request)
	if err != nil {
		return status, errImageSlotPending
	}
	defer resp.Body.Close()
	if resp.Header.Get(service.ImageAttemptProtocolHeader) != "1" {
		return status, errImageSlotPending
	}
	if resp.StatusCode == http.StatusNotFound {
		return status, nil
	}
	if resp.StatusCode != http.StatusOK {
		return status, errImageSlotPending
	}
	maxBytes := image_studio_setting.Get().MaxResponseBytes
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil || int64(len(body)) > maxBytes || common.UnmarshalStrict(body, &status) != nil {
		return imageAttemptStatus{}, errImageSlotPending
	}
	switch status.State {
	case "pending", "unsubmitted", "failed":
		if len(status.Data) == 0 {
			return status, nil
		}
	case "ready":
		if len(status.Data) == 1 && status.Data[0].B64Json != "" && status.Data[0].Url == "" {
			return status, nil
		}
	}
	return imageAttemptStatus{}, errImageSlotPending
}
