package relay

import (
	"fmt"
	"io"
	"net/http"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	relaychannel "github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relay/requestplugin"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/gin-gonic/gin"
)

// PrepareResponsesRequest applies the same model, conversion and channel rules
// for HTTP and WebSocket requests. The caller closes closer after the attempt;
// passthrough bodies remain owned by the incoming request's BodyStorage.
// The returned adaptor retains route/conversion state for DoRequest/DoResponse.
func PrepareResponsesRequest(c *gin.Context, info *relaycommon.RelayInfo, req *dto.OpenAIResponsesRequest) (relaychannel.Adaptor, common.ReplayableBody, io.Closer, *types.NewAPIError) {
	info.InitChannelMeta(c)
	info.PersistentReasoning = false
	if info.RelayMode == relayconstant.RelayModeResponsesCompact && !common.SupportsResponsesCompact(info.ChannelType, info.ApiType) {
		return nil, nil, nil, types.NewErrorWithStatusCode(
			fmt.Errorf("unsupported endpoint %q for api type %d", "/v1/responses/compact", info.ApiType),
			types.ErrorCodeInvalidRequest,
			http.StatusBadRequest,
			types.ErrOptionWithSkipRetry(),
		)
	}

	passThrough := model_setting.GetGlobalSettings().PassThroughRequestEnabled || info.ChannelSetting.PassThroughBodyEnabled
	var request *dto.OpenAIResponsesRequest
	if passThrough && req != nil {
		// Only model mapping writes to this copy; the original body is sent verbatim.
		copy := *req
		request = &copy
	} else {
		var err error
		request, err = common.DeepCopy(req)
		if err != nil {
			return nil, nil, nil, types.NewError(fmt.Errorf("failed to copy responses request: %w", err), types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
		}
	}
	if err := helper.ModelMappedHelper(c, info, request); err != nil {
		return nil, nil, nil, types.NewError(err, types.ErrorCodeChannelModelMappedError, types.ErrOptionWithSkipRetry())
	}
	if err := helper.ApplyReasoningModelSuffix(c, info, request); err != nil {
		return nil, nil, nil, newConvertRequestFailedError(c, info, err)
	}

	adaptor := GetAdaptor(info.ApiType)
	if adaptor == nil {
		return nil, nil, nil, types.NewError(fmt.Errorf("invalid api type: %d", info.ApiType), types.ErrorCodeInvalidApiType, types.ErrOptionWithSkipRetry())
	}
	adaptor.Init(info)
	if passThrough {
		storage, err := common.GetBodyStorage(c)
		if err != nil {
			return nil, nil, nil, types.NewError(err, types.ErrorCodeReadRequestBodyFailed, types.ErrOptionWithSkipRetry())
		}
		var closer io.Closer
		checkPersistent := info.RelayMode == relayconstant.RelayModeResponses && dto.IsGPT63Astra(req.Model)
		filterImages := !responsesImageGenerationAllowedGroup(info.UsingGroup)
		if checkPersistent || filterImages || info.ResponsesCheckReplay != nil {
			jsonData, err := storage.Bytes()
			if err != nil {
				return nil, nil, nil, types.NewError(err, types.ErrorCodeReadRequestBodyFailed, types.ErrOptionWithSkipRetry())
			}
			if checkPersistent {
				info.PersistentReasoning = isAstraPersistentRequest(jsonData)
			}
			var filtered bool
			if filterImages {
				jsonData, filtered, err = enforceResponsesImageGenerationGroupPolicy(jsonData, info.UsingGroup)
				if err != nil {
					return nil, nil, nil, newResponsesImageGenerationPolicyError(err)
				}
			}
			if info.ResponsesCheckReplay != nil {
				if replacement, apiErr := info.ResponsesCheckReplay(jsonData); apiErr != nil {
					return nil, nil, nil, apiErr
				} else if replacement != nil {
					jsonData, filtered = replacement, true
				}
			}
			if filtered {
				storage, err = common.CreateBodyStorage(jsonData)
				if err != nil {
					return nil, nil, nil, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
				}
				closer = storage
			}
		}
		if apiErr := requestplugin.PassThrough(c, info, storage); apiErr != nil {
			if closer != nil {
				_ = closer.Close()
			}
			return nil, nil, nil, apiErr
		}
		body := common.NewReplayableBodyReader(storage)
		if closer == nil {
			closer = io.NopCloser(body)
		}
		return adaptor, body, closer, nil
	}

	convertedRequest, err := adaptor.ConvertOpenAIResponsesRequest(c, info, *request)
	if err != nil {
		return nil, nil, nil, newConvertRequestFailedError(c, info, err)
	}
	relaycommon.AppendRequestConversionFromRequest(info, convertedRequest)
	jsonData, err := common.Marshal(convertedRequest)
	if err != nil {
		return nil, nil, nil, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	jsonData, err = relaycommon.RemoveDisabledFields(jsonData, info.ChannelOtherSettings, info.ChannelSetting.PassThroughBodyEnabled)
	if err != nil {
		return nil, nil, nil, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	jsonData, apiErr := requestplugin.Outbound(c, info, jsonData)
	if apiErr != nil {
		return nil, nil, nil, apiErr
	}
	if len(info.ParamOverride) > 0 {
		jsonData, err = relaycommon.ApplyParamOverrideWithRelayInfo(jsonData, info)
		if err != nil {
			return nil, nil, nil, newAPIErrorFromParamOverride(err)
		}
	}
	if finalizer, ok := adaptor.(relaychannel.ResponsesRequestFinalizer); ok {
		jsonData, err = finalizer.FinalizeResponsesRequest(info, jsonData)
		if err != nil {
			return nil, nil, nil, newConvertRequestFailedError(c, info, err)
		}
	}
	if responsesImageGenerationPolicyApplies(info) {
		jsonData, _, err = enforceResponsesImageGenerationGroupPolicy(jsonData, info.UsingGroup)
		if err != nil {
			return nil, nil, nil, newResponsesImageGenerationPolicyError(err)
		}
	}
	if apiErr = requestplugin.Egress(c, info, jsonData); apiErr != nil {
		return nil, nil, nil, apiErr
	}
	if info.ResponsesCheckReplay != nil {
		if replacement, apiErr := info.ResponsesCheckReplay(jsonData); apiErr != nil {
			return nil, nil, nil, apiErr
		} else if replacement != nil {
			jsonData = replacement
		}
	}

	if info.RelayMode == relayconstant.RelayModeResponses {
		info.PersistentReasoning = isAstraPersistentRequest(jsonData)
	}
	logger.LogDebug(c, "requestBody: %s", jsonData)
	body, closer, err := relaycommon.NewOutboundJSONBody(jsonData)
	if err != nil {
		return nil, nil, nil, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	return adaptor, body, closer, nil
}

// Inspect the effective wire request after channel overrides. Codex can change
// effort between turns using configuration_update items in the input history.
func isAstraPersistentRequest(body []byte) bool {
	if !dto.IsGPT63Astra(ojson.GetBytesNoCopy(body, "model").String()) {
		return false
	}
	reasoning := ojson.GetBytesNoCopy(body, "reasoning")
	effort := reasoning.Get("effort").String()
	if persistent := reasoning.Get("experimental.persistent"); persistent.Exists() {
		return persistent.Get("deadline").String() == "24h" && (effort == "" || effort == "disabled")
	}
	if input := ojson.GetBytesNoCopy(body, "input"); input.IsArray() {
		input.ForEach(func(_, item ojson.Result) bool {
			if item.Get("type").String() == "configuration_update" {
				if value := item.Get("reasoning.effort"); value.Exists() {
					effort = value.String()
				}
			}
			return true
		})
	}
	return effort == "disabled"
}
