package controller

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	"github.com/QuantumNous/new-api/relay"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	relaytypes "github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/image_studio_setting"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func RegisterImageGenerationBackgroundJobs(registry *service.BackgroundJobRegistry, workerID string) error {
	processor := service.NewKKAIOutboxProcessor(model.DB, workerID+"-image-generation")
	if err := processor.Register(service.ImageGenerateTopic, runImageGenerationEvent); err != nil {
		return err
	}
	if err := processor.Register(service.ImageGenerateSlotsTopic, runImageGenerationEvent); err != nil {
		return err
	}
	return registry.Register(service.BackgroundJob{
		Name: "image-studio-generation", Interval: 2 * time.Second, RunOnStart: true, WritesData: true, RequiresLeaderLease: true,
		Run: func(ctx context.Context) error {
			return processor.RunConcurrent(ctx, 2*time.Second, func(ctx context.Context) (context.Context, func(), error) {
				if !image_studio_setting.Get().WorkerEnabled || !service.ImageAsyncSchemaReady(ctx, model.DB) {
					return ctx, nil, nil
				}
				finish, ok := service.BeginImageWorkerOperation()
				if !ok {
					return ctx, nil, nil
				}
				ctx, err := service.WithCurrentImageWorkerLease(ctx, workerID)
				if err != nil {
					finish()
					return ctx, nil, err
				}
				return ctx, finish, nil
			})
		},
	})
}

func runImageGenerationEvent(ctx context.Context, event model.KKAIOutboxEvent) (handlerErr error) {
	id, err := strconv.ParseInt(event.AggregateID, 10, 64)
	if err != nil || id <= 0 {
		return service.PermanentKKAIOutboxError(service.ErrInvalidImageStudioSubmission)
	}
	// An accepted generation must remain recoverable until settlement/refund
	// commits. Infrastructure failures must not exhaust the generic outbox budget.
	defer func() {
		if recover() != nil {
			handlerErr = errors.New("image execution interrupted unexpectedly")
		}
		if handlerErr != nil {
			// The generic outbox persists error text. Do not persist provider bodies,
			// object URLs or other raw transport errors in its retry audit.
			handlerErr = service.DeferKKAIOutboxUntil(time.Now().Add(15*time.Second), errors.New("image_execution_recovery_pending"))
		}
	}()
	fence, err := service.ImageWorkerFence(ctx, event)
	if err != nil {
		return err
	}
	execution, generation, err := service.AdoptImageExecution(ctx, model.DB, id, fence)
	if err != nil {
		return err
	}
	if execution.State == model.ImageGenerationExecutionDone {
		return nil
	}
	ctx = service.WithImageExecutionFence(ctx, id, fence)
	if event.Topic == service.ImageGenerateSlotsTopic {
		return runImageSlotExecution(ctx, generation, execution, fence)
	}
	if execution.State == model.ImageGenerationExecutionResultReady || execution.State == model.ImageGenerationExecutionDispatching || execution.State == model.ImageGenerationExecutionUnknown {
		// An interrupted request is never automatically submitted again, even if the
		// provider has not supplied a request ID or an API for retrieving its result.
		if err := service.CompleteImageExecution(ctx, model.DB, id, fence, ""); err == nil {
			return nil
		} else if !errors.Is(err, model.ErrImageAccountingNotReady) {
			return err
		}
		if execution.RecoveryDeadlineAt <= time.Now().Unix() {
			return service.CompleteImageExecution(ctx, model.DB, id, fence, "upstream_outcome_unknown")
		}
		if execution.State == model.ImageGenerationExecutionDispatching {
			if err := service.MarkImageExecutionUnknown(ctx, model.DB, id, fence, execution.UpstreamRequestID, ""); err != nil {
				return err
			}
		}
		return service.DeferKKAIOutboxUntil(time.Now().Add(15*time.Second), model.ErrImageAccountingNotReady)
	}
	if execution.ExecutionDeadlineAt == 0 || execution.ExecutionDeadlineAt <= time.Now().Unix() {
		return service.CompleteImageExecution(ctx, model.DB, id, fence, "image_queue_expired")
	}
	var payload service.ImageExecutionPayload
	if common.UnmarshalJsonStr(execution.Payload, &payload) != nil || payload.Version != 1 || payload.Submission.RelayRequest == nil || payload.Quote.ImagePricingSnapshot == nil {
		return service.CompleteImageExecution(ctx, model.DB, id, fence, "invalid_execution_payload")
	}
	runCtx, cancel := context.WithDeadline(ctx, time.Unix(execution.ExecutionDeadlineAt, 0))
	defer cancel()
	response := &imageWorkerResponse{header: make(http.Header)}
	err = executeAsyncImage(runCtx, ctx, generation, execution, &payload, fence, response, -1)
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	// Inspect the durable marker, never infer whether a POST escaped from an error
	// string. A marker written before I/O deliberately errs on the side of unknown.
	var stored model.KKAIImageExecution
	if readErr := model.DB.WithContext(ctx).First(&stored, "generation_id = ?", id).Error; readErr != nil {
		return readErr
	}
	failureCode := service.ClassifyImageGenerationError(err)
	switch stored.State {
	case model.ImageGenerationExecutionDone:
		return nil
	case model.ImageGenerationExecutionQueued, model.ImageGenerationExecutionPreparing:
		if failureCode == "" {
			failureCode = "image_prepare_failed"
		}
		return service.CompleteImageExecutionWithDescription(ctx, model.DB, id, fence, failureCode, response.imageError)
	case model.ImageGenerationExecutionResultReady:
		return service.CompleteImageExecution(ctx, model.DB, id, fence, "")
	default:
		if failureCode == service.ImageExecutionFailureProviderError {
			return service.CompleteImageExecutionWithDescription(ctx, model.DB, id, fence, failureCode, response.imageError)
		}
		if service.IsDefinitiveImageRateLimit(err) {
			completeErr := service.CompleteImageExecution(ctx, model.DB, id, fence, service.ImageExecutionFailureRateLimitRejected)
			if !errors.Is(completeErr, model.ErrImageAccountingNotReady) {
				return completeErr
			}
		}
		if err := service.MarkImageExecutionUnknownWithDescription(ctx, model.DB, id, fence, stored.UpstreamRequestID, failureCode, response.imageError); err != nil {
			return err
		}
		logger.LogWarn(ctx, "event=image_async_unknown generation_id=%d request_id=%q channel_id=%d code=upstream_outcome_pending", generation.ID, generation.RequestID, stored.DispatchChannelID)
		return service.DeferKKAIOutboxUntil(time.Now().Add(15*time.Second), errors.New("image provider outcome pending reconciliation"))
	}
}

type imageWorkerResponse struct {
	header     http.Header
	imageError *relaytypes.ImageErrorDescription
}

func (w *imageWorkerResponse) Header() http.Header         { return w.header }
func (w *imageWorkerResponse) Write(p []byte) (int, error) { return len(p), nil }
func (w *imageWorkerResponse) WriteHeader(int)             {}

func executeAsyncImage(runCtx, workerCtx context.Context, generation *model.KKAIImageGeneration, execution *model.KKAIImageExecution, payload *service.ImageExecutionPayload, fence model.ImageExecutionFence, response *imageWorkerResponse, slotPosition int) error {
	settings := image_studio_setting.Get()
	// Match an incoming server request: adapters append this path to their base URL.
	request, err := http.NewRequestWithContext(service.WithImageStudioResponseLimit(runCtx, settings.MaxResponseBytes), http.MethodPost, "/v1/images/generations", http.NoBody)
	if err != nil {
		return err
	}
	request.RemoteAddr = net.JoinHostPort(payload.ClientIP, "0")
	// Gin's constructor initializes its response wrapper; no HTTP listener is used.
	c, _ := gin.CreateTestContext(response)
	c.Request = request
	c.Set("id", generation.UserID)
	c.Set(common.RequestIdKey, generation.RequestID)
	if err := prepareAsyncImageContext(c, &payload.Submission); err != nil {
		return err
	}
	if err := service.SetImageStudioGenerationID(c, generation.ID); err != nil {
		return err
	}
	if err := service.SetImageStudioBillingGuard(c, payload.Quote.Quota); err != nil {
		return err
	}
	if err := service.SetTrustedImagePricingSnapshot(c, *payload.Quote.ImagePricingSnapshot); err != nil {
		return err
	}
	store, err := service.ImageStudioR2AssetStore(runCtx)
	if err != nil {
		return relaytypes.NewErrorWithStatusCode(err, "service_unavailable", http.StatusInternalServerError)
	}
	archives := make([]*service.FetchedImageArchive, 0, len(payload.AssetIDs))
	defer func() {
		for _, archive := range archives {
			archive.Remove()
		}
	}()
	defer common.CleanupBodyStorage(c)
	if payload.Submission.Mode == service.ImageStudioModeEdit {
		fetcher := service.NewHTTPImageArchiveFetcher(service.ImageStudioTempDirectory())
		for index, id := range payload.AssetIDs {
			var asset model.KKAIImageAsset
			if err := model.DB.WithContext(runCtx).Where("id = ? AND owner_user_id = ? AND kind = ? AND state = ? AND deleted_at = 0", id, generation.UserID, model.ImageAssetKindReference, model.ImageAssetStateReady).Take(&asset).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return relaytypes.NewErrorWithStatusCode(err, "invalid_image", http.StatusBadRequest)
				}
				return err
			}
			object, err := store.Get(runCtx, asset.ObjectKey)
			if err != nil {
				return relaytypes.NewErrorWithStatusCode(err, "service_unavailable", http.StatusInternalServerError)
			}
			archive, ingestErr := fetcher.Ingest(object.Body, asset.MIMEType, settings.MaxReferenceBytes, settings.MaxPixels)
			closeErr := object.Body.Close()
			if archive != nil {
				archives = append(archives, archive)
			}
			if ingestErr != nil || closeErr != nil {
				err := errors.Join(ingestErr, closeErr)
				switch {
				case errors.Is(ingestErr, service.ErrImageArchiveMIMERejected),
					errors.Is(ingestErr, service.ErrImageArchiveTooLarge),
					errors.Is(ingestErr, service.ErrImageArchivePixelsExceeded):
					return relaytypes.NewErrorWithStatusCode(err, "invalid_image", http.StatusBadRequest)
				case errors.Is(ingestErr, service.ErrImageTemporaryStorageUnavailable):
					return relaytypes.NewErrorWithStatusCode(err, "service_unavailable", http.StatusInternalServerError)
				default:
					return err
				}
			}
			if index >= len(payload.Submission.References) || archive.SHA256 != payload.Submission.References[index].SHA256 || archive.SizeBytes != payload.Submission.References[index].SizeBytes {
				return relaytypes.NewErrorWithStatusCode(service.ErrImageUploadConflict, "invalid_image", http.StatusBadRequest)
			}
		}
		if err := replaceImageStudioEditRelayBody(c, payload.Submission.RelayRequest, archives); err != nil {
			return err
		}
	} else if err := replaceImageStudioRelayBody(c, payload.Submission.RelayRequest); err != nil {
		return err
	}
	if slotPosition >= 0 {
		if err := prepareImageSlotSubmit(c, payload, slotPosition); err != nil {
			return err
		}
	} else if err := selectAsyncImageChannel(c, payload.Submission.Model); err != nil {
		return err
	}
	relayRequest, err := helper.GetAndValidateRequest(c, relaytypes.RelayFormatOpenAIImage)
	if err != nil {
		return err
	}
	info, err := relaycommon.GenRelayInfo(c, relaytypes.RelayFormatOpenAIImage, relayRequest, nil)
	if err != nil {
		return err
	}
	info.DurableImageExecution = true
	if err := service.PrepareImagePricing(c, info); err != nil {
		return err
	}
	meta := relayRequest.GetTokenCountMeta()
	tokens, err := service.EstimateRequestToken(c, meta, info)
	if err != nil {
		return err
	}
	info.SetEstimatePromptTokens(tokens)
	if _, err := helper.ModelPriceHelper(c, info, tokens, meta); err != nil {
		return err
	}
	if err := service.RestoreImageGenerationBilling(c, model.DB, generation, info, fence); err != nil {
		return err
	}
	if slotPosition >= 0 {
		if info.ImagePricingSnapshot != nil {
			// Restoring a membership reservation reloads the full batch quote.
			pricing := *info.ImagePricingSnapshot
			pricing.RequestedCount = 1
			info.ImagePricingSnapshot = &pricing
		}
		relayErr := relay.ImageHelper(c, info)
		perfmetrics.RecordRelayResult(c.Request.Context(), info, relayErr)
		if relayErr != nil {
			return relayErr
		}
		return nil
	}
	capture, err := newImageRelayCaptureWriter(c.Writer, service.ImageStudioTempDirectory(), settings.MaxResponseBytes)
	if err != nil {
		return err
	}
	defer capture.Remove()
	c.Writer = capture
	upstreamStarted := time.Now()
	relayErr := relay.ImageHelper(c, info)
	// Recovery only archives/settles the durable result; sample the actual
	// provider execution here so redelivery cannot count it again.
	perfmetrics.RecordRelayResult(c.Request.Context(), info, relayErr)
	closeErr := capture.Close()
	upstreamCode := "ok"
	errorClass, upstreamStatus := "none", 0
	statusCode := capture.Status()
	contentPolicyRejected := false
	if relayErr != nil || capture.err != nil || closeErr != nil || capture.Status() < 200 || capture.Status() >= 300 {
		upstreamCode = "upstream_failed"
		errorClass = "response_capture_failed"
	}
	if relayErr != nil {
		statusCode = relayErr.StatusCode
		upstreamStatus = relayErr.GetOriginalStatusCode()
		// Only a structured, explicit policy rejection proves this dispatch has
		// no deliverable result. Free-form messages and gateway 5xx do not.
		switch strings.ToLower(strings.TrimSpace(string(relayErr.GetOriginalErrorCode()))) {
		case "content_policy", "content_policy_violation":
			contentPolicyRejected = upstreamStatus == http.StatusOK || upstreamStatus >= 400 && upstreamStatus < 500
		}
		errorClass = "upstream_error"
		switch relayErr.GetErrorCode() {
		case relaytypes.ErrorCodeDoRequestFailed:
			errorClass = "transport_failed"
		case relaytypes.ErrorCodeReadResponseBodyFailed:
			errorClass = "response_read_failed"
		case relaytypes.ErrorCodeBadResponseBody, relaytypes.ErrorCodeEmptyResponse:
			errorClass = "invalid_response"
		}
		if contentPolicyRejected {
			errorClass = "content_policy"
		}
	}
	logger.LogInfo(c, fmt.Sprintf("event=image_async_upstream_finished generation_id=%d request_id=%q elapsed_ms=%d channel_id=%d code=%s status_code=%d upstream_status=%d error_class=%s", generation.ID, generation.RequestID, time.Since(upstreamStarted).Milliseconds(), c.GetInt("channel_id"), upstreamCode, statusCode, upstreamStatus, errorClass))
	if relayErr != nil {
		// The shared logger keeps a public summary and an independently sanitized
		// admin diagnostic; the original error still controls outcome and billing.
		service.ProcessChannelErrorAfterPolicy(c, *relaytypes.NewChannelError(info.ChannelId, info.ChannelType, c.GetString("channel_name"), info.ChannelIsMultiKey, info.ApiKey, false), relayErr, info, false)
		if contentPolicyRejected {
			return service.CompleteImageExecution(workerCtx, model.DB, generation.ID, fence, service.ImageExecutionFailureContentPolicy)
		}
		response.imageError = service.PublicImageErrorDescription(c, relayErr, false)
		return relayErr
	}
	if capture.err != nil || closeErr != nil {
		return errors.Join(capture.err, closeErr)
	}
	if capture.Status() < 200 || capture.Status() >= 300 {
		return errors.New("image provider returned an unsuccessful response")
	}
	_, prepared, capped := service.ImageStudioFinalQuota(c)
	if !prepared || capped {
		return service.ErrImageStudioQuoteStale
	}
	results, err := service.ParseImageRelayResponseFile(capture.Path(), settings.MaxResponseBytes, payload.Submission.RequestedCount)
	if err != nil {
		return err
	}
	archiveCtx, archiveCancel := context.WithTimeout(workerCtx, service.ImageArchiveTimeout)
	defer archiveCancel()
	c.Request = c.Request.WithContext(archiveCtx)
	pipeline, err := imageStudioAssetPipeline(c)
	if err != nil {
		return relaytypes.NewError(err, "archive_failed")
	}
	archiveStarted := time.Now()
	archive, archiveErr := pipeline.ArchiveGeneration(archiveCtx, *generation, results)
	readyCount, archiveCode := 0, "ok"
	if archive != nil {
		readyCount = archive.Ready
	}
	if archiveErr != nil || readyCount == 0 {
		archiveCode = "archive_incomplete"
	}
	logger.LogInfo(c, fmt.Sprintf("event=image_async_archive_finished generation_id=%d request_id=%q elapsed_ms=%d output_count=%d code=%s", generation.ID, generation.RequestID, time.Since(archiveStarted).Milliseconds(), readyCount, archiveCode))
	if archive == nil || archive.Ready == 0 {
		return relaytypes.NewError(errors.Join(archiveErr, errors.New("no image result was archived")), "archive_failed")
	}
	if archiveErr != nil || archive.Failed > 0 {
		if err := service.DiscardNonReadySubmittingImageGenerationAssets(archiveCtx, model.DB, generation.ID); err != nil {
			return err
		}
	}
	if err := service.PrepareImageStudioDeliveryBilling(c, len(results), archive.Ready); err != nil {
		return err
	}
	return service.CompleteImageExecution(archiveCtx, model.DB, generation.ID, fence, "")
}
