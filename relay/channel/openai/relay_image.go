package openai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

	"github.com/MoeForge/moego/ojson"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

func observeOpenAIImageCount(ctx context.Context, info *relaycommon.RelayInfo, count int64, source string) {
	if info == nil || count <= 0 {
		return
	}
	requested := info.RequestedImageCount()
	if count > int64(requested) {
		logger.LogWarn(ctx, common.LogText("openai image output overdelivery: channel_id=%d source=%s requested=%d observed=%d max=%d", info.GetChannelID(), source, requested, count, dto.MaxImageN))
	}
}

func updateOpenAIImageCount(info *relaycommon.RelayInfo, count int64) {
	if info == nil || count <= 0 || count > int64(dto.MaxImageN) {
		return
	}
	info.ImageOutputCount = int(count)
	info.UpdateImageCount(count)
}

// OpenaiImageHandler handles non-streaming OpenAI image responses
// (generations/edits), returning the parsed usage for billing.
func OpenaiImageHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	defer service.CloseResponseBodyGracefully(resp)

	responseBody, err := service.ReadRelayResponseBody(c.Request.Context(), resp.Body)
	if err != nil {
		return nil, imageResponseReadError(err)
	}

	var usageResp dto.SimpleResponse
	err = common.Unmarshal(responseBody, &usageResp)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}

	if oaiError := usageResp.GetOpenAIError(); oaiError != nil {
		if policyErr := structuredPolicyError(oaiError); policyErr != nil {
			return nil, policyErr
		}
		if oaiError.Type != "" {
			if _, _, studio := service.ImageExecutionFenceFromContext(c.Request.Context()); studio || service.IsImageOutcomeGateway(resp) {
				return nil, service.ImageStudioGatewayError(c.Request.Context(), resp, responseBody, *oaiError)
			}
			return nil, types.WithOpenAIError(*oaiError, resp.StatusCode)
		}
	}
	if err := validateImageStudioOpenAIResponse(c, info, responseBody); err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusBadGateway)
	}

	if _, err := recordImageResponseOutputs(c.Request.Context(), info, responseBody); err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusBadGateway)
	}

	// 写入新的 response body
	service.IOCopyBytesGracefully(c, resp, responseBody)

	normalizeOpenAIUsage(&usageResp.Usage)
	applyUsagePostProcessing(info, &usageResp.Usage, responseBody)
	return &usageResp.Usage, nil
}

// openaiImageResponseCount counts billable images in an OpenAI-format image
// response body. An object-shaped data is one image when it carries url or
// b64_json. For arrays the count is the larger of the url-bearing and the
// b64_json-bearing entry counts: a standard response uses one response_format
// so this equals the entry count, an upstream that splits one image into a url
// entry and a b64_json entry bills once, and entries without any image payload
// bill nothing. A zero result leaves the requested quantity in place because
// UpdateImageCount ignores non-positive counts.
func openaiImageResponseCount(data ojson.Result) int64 {
	if data.IsObject() {
		if openaiImageDataHasField(data, "url") || openaiImageDataHasField(data, "b64_json") {
			return 1
		}
		return 0
	}
	if !data.IsArray() {
		return 0
	}
	var urls, b64s int64
	data.ForEach(func(_, item ojson.Result) bool {
		if openaiImageDataHasField(item, "url") {
			urls++
		}
		if openaiImageDataHasField(item, "b64_json") {
			b64s++
		}
		return true
	})
	return max(urls, b64s)
}

func recordImageResponseOutputs(ctx context.Context, info *relaycommon.RelayInfo, body []byte) (ojson.Result, error) {
	data := ojson.GetBytesNoCopy(body, "data")
	if info.GetChannelType() == constant.ChannelTypeSiliconFlow && !data.Exists() {
		images := ojson.GetBytesNoCopy(body, "images")
		return images, service.RecordImageOutputCount(info, int(openaiImageResponseCount(images)))
	}
	count := openaiImageResponseCount(data)
	observeOpenAIImageCount(ctx, info, count, "json_payload")
	updateOpenAIImageCount(info, count)
	return data, nil
}

// openaiImageDataHasField reports whether an image data entry carries a
// non-empty string value for field.
func openaiImageDataHasField(item ojson.Result, field string) bool {
	value := item.Get(field)
	return value.Type == ojson.String && value.Raw != `""`
}

// normalizeOpenAIUsage maps the OpenAI Images usage shape (input_tokens /
// output_tokens / input_tokens_details / output_tokens_details) onto the
// canonical prompt/completion fields. It is used only on the OpenAI image
// relay paths (generations/edits, streaming and non-streaming): the image
// API never returns prompt_tokens / completion_tokens, so the overwrite (=)
// semantics here are equivalent to the previous additive (+=) behavior while
// avoiding any future double-counting if both field sets are ever populated.
// Do not reuse this on chat/embedding paths without revisiting the overwrite
// semantics.
func normalizeOpenAIUsage(usage *dto.Usage) {
	if usage == nil {
		return
	}
	if usage.InputTokens != 0 {
		usage.PromptTokens = usage.InputTokens
	}
	if usage.OutputTokens != 0 {
		usage.CompletionTokens = usage.OutputTokens
	}
	if usage.InputTokensDetails != nil {
		usage.PromptTokensDetails.CachedTokens = usage.InputTokensDetails.CachedTokens
		usage.PromptTokensDetails.CachedCreationTokens = usage.InputTokensDetails.CachedCreationTokens
		usage.PromptTokensDetails.CacheWriteTokens = usage.InputTokensDetails.CacheWriteTokens
		usage.PromptTokensDetails.ImageTokens = usage.InputTokensDetails.ImageTokens
		usage.PromptTokensDetails.TextTokens = usage.InputTokensDetails.TextTokens
		usage.PromptTokensDetails.AudioTokens = usage.InputTokensDetails.AudioTokens
	}
	if usage.OutputTokensDetails != nil {
		usage.CompletionTokenDetails = *usage.OutputTokensDetails
	}
	if usage.TotalTokens == 0 {
		usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
	}
}

func OpenaiImageStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if resp == nil || resp.Body == nil {
		logger.LogError(c, common.LogText("invalid image stream response"))
		return nil, types.NewOpenAIError(fmt.Errorf("invalid response"), types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}

	contentType := strings.ToLower(resp.Header.Get("Content-Type"))
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return OpenaiImageHandler(c, info, resp)
	}
	if !strings.Contains(contentType, "text/event-stream") {
		return openaiImageJSONAsStreamHandler(c, info, resp)
	}
	// Reuse the shared streaming engine (helper.StreamScannerHandler) so the
	// image streaming path gets the same ping keepalive, streaming-timeout
	// watchdog, client-disconnect detection, panic recovery and goroutine
	// cleanup as every other relay stream. The scanner delivers only the
	// "data:" payload, so the SSE "event:" line is rebuilt from the JSON "type"
	// field (real OpenAI image events keep event == type).
	usage := &dto.Usage{}
	var lastStreamData []byte
	var completedImages int64
	var streamErr *types.NewAPIError
	var downstreamWriteFailed bool

	helper.StreamScannerHandler(c, resp, info, func(data string, sr *helper.StreamResult) {
		if upstreamErr := structuredPolicyStreamError(data); upstreamErr != nil {
			streamErr = upstreamErr
			sr.Stop(upstreamErr)
			return
		}
		raw := common.StringToByteSlice(data)
		if !json.Valid(raw) {
			err := fmt.Errorf("invalid JSON in upstream image stream")
			if completedImages == 0 {
				streamErr = newOpenAIImageJSONBridgeError(err, types.ErrorCodeBadResponseBody)
				sr.Stop(err)
				return
			}
			sr.Error(err)
			return
		}
		lastStreamData = raw
		var chunk struct {
			Usage dto.Usage `json:"usage"`
		}
		if err := common.Unmarshal(raw, &chunk); err == nil {
			normalizeOpenAIUsage(&chunk.Usage)
			if service.ValidUsage(&chunk.Usage) {
				usage = &chunk.Usage
			}
		}
		errorEvent := isOpenAIImageStreamErrorEvent(raw)
		if errorEvent {
			apiErr := openAIImageJSONBridgeUpstreamError(resp, raw)
			if completedImages == 0 {
				streamErr = apiErr
				sr.Stop(streamErr)
				return
			}
			// Keep completed images and usage. Upstream error frames can
			// carry private metadata even when an image was delivered.
			data = publicPartialImageStreamError(c, apiErr)
			partialErr := fmt.Errorf("upstream image generation ended after partial output")
			if service.IsImageOutcomeGateway(resp) {
				if err := writeOpenaiImageStreamChunk(c, "error", data); err != nil {
					downstreamWriteFailed = true
					sr.Stop(err)
					return
				}
				sr.Stop(partialErr)
				helper.Done(c)
				return
			}
			sr.Error(partialErr)
		}
		var eventType string
		if event := ojson.Get(data, "type"); event.Type == ojson.String {
			eventType = strings.TrimSpace(event.String())
		}
		if !errorEvent {
			completedImages += openAIImageStreamCompletedCount(data, eventType)
		}
		if err := writeOpenaiImageStreamChunk(c, eventType, data); err != nil {
			downstreamWriteFailed = true
			sr.Stop(err)
		}
	})
	observeOpenAIImageCount(c.Request.Context(), info, completedImages, "sse_completed_event")
	if streamErr != nil {
		return nil, streamErr
	}
	status := info.StreamStatus
	end := status.EndReason
	downstreamAborted := downstreamWriteFailed || end == relaycommon.StreamEndReasonClientGone ||
		end == relaycommon.StreamEndReasonPingFail
	if completedImages == 0 && !downstreamAborted {
		code := types.ErrorCodeEmptyResponse
		if end == relaycommon.StreamEndReasonScannerErr || end == relaycommon.StreamEndReasonTimeout ||
			end == relaycommon.StreamEndReasonPanic {
			code = types.ErrorCodeReadResponseBodyFailed
		}
		err := fmt.Errorf("upstream image stream ended without a completed image")
		status.RecordError(err.Error())
		return nil, newOpenAIImageJSONBridgeError(err, code)
	}

	// StreamScannerHandler consumes the upstream [DONE]; re-emit it so the
	// client still receives a terminal data: [DONE].
	if end == relaycommon.StreamEndReasonDone {
		helper.Done(c)
	}

	applyUsagePostProcessing(info, usage, lastStreamData)
	// A client-side abort can hide completed images, so retain the requested
	// quantity unless the count already observed is higher.
	if !downstreamAborted || completedImages > int64(info.RequestedImageCount()) {
		updateOpenAIImageCount(info, completedImages)
	}
	return usage, nil
}

func publicPartialImageStreamError(c *gin.Context, apiErr *types.NewAPIError) string {
	description := service.PublicImageErrorDescription(c, apiErr, false)
	if !description.Valid() {
		description = &types.ImageErrorDescription{Reason: types.ImageErrorUnknown}
	}
	message := service.ImageErrorMessage(c, description)
	if id := c.GetString(common.RequestIdKey); id != "" {
		message = common.MessageWithRequestId(message, id)
	}
	return common.GetJsonString(gin.H{
		"type": "error",
		"error": gin.H{
			"code":    description.Reason,
			"type":    "upstream_error",
			"message": message,
			"metadata": gin.H{
				"image_error": description,
			},
		},
	})
}

func openAIImageStreamCompletedCount(data, eventType string) int64 {
	switch eventType {
	case "image_generation.completed", "image_edit.completed":
	case "":
		if !isOpenAIImageJSONLegacyCompletion(common.StringToByteSlice(data), gjson.Get(data, "type")) {
			return 0
		}
	default:
		return 0
	}
	imageData := ojson.Get(data, "data")
	if imageData.IsArray() || imageData.IsObject() {
		return openaiImageResponseCount(imageData)
	}
	return openaiImageResponseCount(ojson.Parse(data))
}

// writeOpenaiImageStreamChunk rebuilds the SSE frame for an image stream chunk:
// it emits an "event:" line derived from the JSON "type" field (when present)
// followed by the verbatim "data:" payload, mirroring helper.ResponseChunkData.
func writeOpenaiImageStreamChunk(c *gin.Context, eventType, data string) error {
	if eventType != "" {
		return helper.ResponseChunkData(c, dto.ResponsesStreamResponse{Type: eventType}, data)
	}
	return helper.StringData(c, data)
}

// isOpenAIImageStreamErrorEvent detects upstream error chunks by JSON content
// only ("type" of error/upstream_error, or a non-empty "error" field). The SSE
// "event:" line is not available here: StreamScannerHandler delivers only the
// "data:" payload. A payload carrying just a "message" key is deliberately NOT
// treated as an error to avoid false positives.
func isOpenAIImageStreamErrorEvent(data []byte) bool {
	var payload struct {
		Type  string          `json:"type"`
		Error json.RawMessage `json:"error"`
	}
	if err := common.Unmarshal(data, &payload); err != nil {
		return false
	}
	payloadType := strings.ToLower(strings.TrimSpace(payload.Type))
	return payloadType == "error" || payloadType == "upstream_error" ||
		(len(payload.Error) > 0 && string(payload.Error) != "null")
}

func extractOpenAIImageStreamErrorMessage(data []byte) string {
	if len(data) == 0 || !json.Valid(data) {
		return "upstream image stream returned error event"
	}
	var payload struct {
		Message string          `json:"message"`
		Error   json.RawMessage `json:"error"`
	}
	if err := common.Unmarshal(data, &payload); err != nil {
		return "upstream image stream returned error event"
	}
	if msg := strings.TrimSpace(payload.Message); msg != "" {
		return msg
	}
	if len(payload.Error) > 0 {
		var nested struct {
			Message string `json:"message"`
		}
		if err := common.Unmarshal(payload.Error, &nested); err == nil {
			if msg := strings.TrimSpace(nested.Message); msg != "" {
				return msg
			}
		}
		if msg := strings.TrimSpace(common.JsonRawMessageToString(payload.Error)); msg != "" {
			return msg
		}
	}
	return "upstream image stream returned error event"
}

func openaiImageJSONAsStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	defer service.CloseResponseBodyGracefully(resp)

	responseBody, err := service.ReadRelayResponseBody(c.Request.Context(), resp.Body)
	if err != nil {
		return nil, imageResponseReadError(err)
	}

	// Only decode usage/error. Do not Unmarshal data[] into dto.ImageResponse —
	// b64_json values are large and would be copied into Go strings then
	// re-marshaled for each SSE event.
	var usageResp dto.SimpleResponse
	if err := common.Unmarshal(responseBody, &usageResp); err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	if oaiError := usageResp.GetOpenAIError(); oaiError != nil {
		if policyErr := structuredPolicyError(oaiError); policyErr != nil {
			return nil, policyErr
		}
		if oaiError.Type != "" {
			if _, _, studio := service.ImageExecutionFenceFromContext(c.Request.Context()); studio || service.IsImageOutcomeGateway(resp) {
				return nil, service.ImageStudioGatewayError(c.Request.Context(), resp, responseBody, *oaiError)
			}
			return nil, types.WithOpenAIError(*oaiError, resp.StatusCode)
		}
	}
	if err := validateImageStudioOpenAIResponse(c, info, responseBody); err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusBadGateway)
	}
	normalizeOpenAIUsage(&usageResp.Usage)
	applyUsagePostProcessing(info, &usageResp.Usage, responseBody)

	outputs, err := recordImageResponseOutputs(c.Request.Context(), info, responseBody)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusBadGateway)
	}

	helper.SetEventStreamHeaders(c)
	c.Status(http.StatusOK)

	created := ojson.GetBytes(responseBody, "created").Int()
	if created == 0 {
		created = time.Now().Unix()
	}
	if info != nil {
		info.SetFirstResponseTime()
	}

	validUsage := service.ValidUsage(&usageResp.Usage)
	var usageJSON []byte
	if validUsage {
		usageJSON, err = common.Marshal(usageResp.Usage)
		if err != nil {
			return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
		}
	}

	// ojson.Result.Array returns the element list for an array and a single
	// element for an object-shaped data. The results share memory with
	// responseBody, which stays unchanged here, so the fields are forwarded
	// without copying. Entries without url or b64_json carry no image and are
	// not forwarded.
	emitted := 0
	for _, image := range outputs.Array() {
		if !openaiImageDataHasField(image, "url") && !openaiImageDataHasField(image, "b64_json") {
			continue
		}
		payload := ojson.NewDocString(`{"type":"image_generation.completed"}`)
		if err := payload.Set("created_at", created); err != nil {
			return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
		}
		if validUsage {
			if err := payload.SetRawBytes("usage", usageJSON); err != nil {
				return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
			}
		}
		// The event keeps its field order with b64_json last. The Doc writes
		// the event once, so the large blob is copied only into the output.
		for _, field := range []string{"url", "revised_prompt", "b64_json"} {
			value := image.Get(field)
			if value.Type != ojson.String || value.Raw == `""` {
				continue
			}
			if err := payload.SetRaw(field, value.Raw); err != nil {
				return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
			}
		}
		if writeErr := helper.ResponseChunkData(c, dto.ResponsesStreamResponse{Type: "image_generation.completed"}, payload.String()); writeErr != nil {
			if info != nil && info.StreamStatus != nil {
				info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonClientGone, writeErr)
			}
			return &usageResp.Usage, nil
		}
		emitted++
	}
	if err := writeOpenaiImageStreamDone(c); err != nil {
		if info != nil && info.StreamStatus != nil {
			info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonClientGone, err)
		}
		return &usageResp.Usage, nil
	}
	if info != nil {
		info.ReceivedResponseCount += emitted
		if info.StreamStatus == nil {
			info.StreamStatus = relaycommon.NewStreamStatus()
		}
		info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonDone, nil)
	}
	return &usageResp.Usage, nil
}

func writeOpenaiImageStreamDone(c *gin.Context) error {
	return helper.StringData(c, "[DONE]")
}

func imageResponseReadError(err error) *types.NewAPIError {
	status := http.StatusInternalServerError
	code := types.ErrorCodeReadResponseBodyFailed
	if errors.Is(err, service.ErrImageStudioResponseTooLarge) {
		status = http.StatusBadGateway
		code = types.ErrorCodeBadResponseBody
	}
	return types.NewOpenAIError(err, code, status)
}

func validateImageStudioOpenAIResponse(
	c *gin.Context,
	info *relaycommon.RelayInfo,
	responseBody []byte,
) error {
	if c == nil || c.Request == nil {
		return service.ErrInvalidImageRelayResponse
	}
	if _, limited := service.ImageStudioResponseLimit(c.Request.Context()); !limited {
		return nil
	}
	requestedCount := 1
	if info != nil {
		if request, ok := info.Request.(*dto.ImageRequest); ok && request.N != nil {
			requestedCount = int(*request.N)
		}
	}
	data := gjson.GetBytes(responseBody, "data")
	if !data.Exists() || !data.IsArray() {
		return service.ErrInvalidImageRelayResponse
	}
	items := data.Array()
	if len(items) == 0 || requestedCount <= 0 || len(items) > requestedCount {
		return service.ErrInvalidImageRelayResponse
	}
	for _, item := range items {
		url := item.Get("url")
		base64 := item.Get("b64_json")
		hasURL := url.Type == gjson.String && strings.TrimSpace(url.String()) != ""
		hasBase64 := base64.Type == gjson.String && strings.TrimSpace(base64.String()) != ""
		if hasURL == hasBase64 {
			return service.ErrInvalidImageRelayResponse
		}
	}
	return nil
}
