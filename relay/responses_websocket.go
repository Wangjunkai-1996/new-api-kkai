package relay

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	appconstant "github.com/QuantumNous/new-api/constant"
	appdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	appmodel "github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/pkg/kkaiattribution"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	"github.com/QuantumNous/new-api/pkg/wsmanager"
	"github.com/QuantumNous/new-api/pkg/wsttft"
	relaychannel "github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relay/requestplugin"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

	"github.com/MoeForge/moego/ojson"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

const responsesWSEventTypeResponseCreate = "response.create"
const responsesWSWriteTimeout = 30 * time.Second
const responsesWSClientPingInterval = 30 * time.Second

// ResponsesWSRequestRunner executes the existing authentication and rate-limit
// middleware around one complete request, without a second HTTP connection.
type ResponsesWSRequestRunner func(*http.Request, string, func(*gin.Context) *types.NewAPIError) *types.NewAPIError

// ResponsesWSErrorSanitizer applies the application public-error contract before forwarding upstream failures.
type ResponsesWSErrorSanitizer func(*gin.Context, *types.NewAPIError) (int, types.OpenAIError)

var errResponsesWSGroupRemoved = errors.New("this connection's group is no longer available. Please reconnect to use the updated groups")

type responsesWSCreateEvent struct {
	Type     string            `json:"type"`
	EventID  string            `json:"event_id,omitempty"`
	StreamID common.RawMessage `json:"stream_id,omitempty"`
	Generate common.RawMessage `json:"generate,omitempty"`
	Request  common.RawMessage `json:"response,omitempty"`
}

type responsesWSCreateRequest struct {
	Request  dto.OpenAIResponsesRequest
	Body     []byte
	Generate common.RawMessage
	StreamID string
	EventID  string
}

type responsesWSErrorEvent struct {
	Type       string             `json:"type"`
	Status     int                `json:"status"`
	EventID    string             `json:"event_id,omitempty"`
	StreamID   string             `json:"stream_id,omitempty"`
	ResponseID string             `json:"response_id,omitempty"`
	Error      *types.OpenAIError `json:"error"`
}

type responsesWSMessage struct {
	kind          int
	body          []byte
	err           error
	receivedAt    time.Time
	sub2Ms        *int64
	interruptible bool
}

// responsesWSControl is a client control event whose
// envelope the read loop already parsed.
type responsesWSControl struct {
	body              []byte
	eventID, streamID string
	interruptID       string
}

// Only the request worker reads or changes billing state. Socket readers pass
// bounded messages to it; cancellation never performs an independent refund.
type responsesWSCallState struct {
	result           ResponsesResult
	inbox            chan responsesWSMessage
	controls         chan responsesWSControl
	stopRequested    atomic.Bool
	retryImmediately bool
	first503         *first503Candidate
	first503Expected string
	done             chan struct{}
	terminal         *responsesWSMessage
	// Guarded by stateMu. Validate the target before occupying the single
	// control slot so a stale interrupt cannot crowd out the current one.
	interruptID, interruptStream string
	// A nonzero closeCode ends the connection after this request.
	closeCode   int
	closeReason string
}

type responsesWSSession struct {
	sanitize       ResponsesWSErrorSanitizer
	ctx            context.Context
	cancel         context.CancelFunc
	client         *websocket.Conn
	runner         ResponsesWSRequestRunner
	request        *http.Request
	requestID      string
	shadow         *responsesWSShadow
	nextEventIndex int
	workers        sync.WaitGroup
	closeOnce      sync.Once

	clientWriteMu sync.Mutex
	targetWriteMu sync.Mutex
	connectionMu  sync.Mutex
	target        *websocket.Conn
	unregister    func()
	stateMu       sync.Mutex
	current       *responsesWSCallState
	deployment    *wsmanager.ResponseSession

	// clientWriteBudget is guarded by clientWriteMu.
	clientWriteBudget helper.StreamWriteBudget

	// These fields belong to the serial request worker and describe the actual
	// established connection. Per-request token/user data is never stored here.
	completedResponses map[string]bool
	// Only a verified warmup or a settled response on this socket can
	// extend the history proof. No input or answer text is retained.
	historyParent, historyDigest string
	// Owned by the serial request worker. Count warmups, never controls.
	upstreamNonce   string
	upstreamCreates int
	lockedModel     string
	lockedChannelID int
	lockedGroup     string
	lockedKey       string
	lockedKeyIndex  int
	lockedContext   map[appconstant.ContextKey]any
	lockedRoute     dto.AdvancedCustomRoute
}

func ResponsesWebSocketHelper(c *gin.Context, client *websocket.Conn, runner ResponsesWSRequestRunner, sanitize ResponsesWSErrorSanitizer) *types.NewAPIError {
	ctx, cancel := context.WithCancel(c.Request.Context())
	s := &responsesWSSession{ctx: ctx, cancel: cancel, client: client, runner: runner, sanitize: sanitize,
		request: c.Request.Clone(ctx), requestID: c.GetString(common.RequestIdKey)}
	s.shadow = observeResponsesHandshake(c)
	first503Expected := c.GetString(first503ShadowKey)
	if s.requestID == "" {
		s.requestID = common.NewRequestId()
	}
	maxMB := appconstant.MaxRequestBodyMB
	if maxMB <= 0 {
		maxMB = 128
	}
	client.SetReadLimit(int64(maxMB) << 20)
	s.deployment = wsmanager.Deployment.Track(s.restart)
	if s.deployment == nil {
		s.restart()
		return nil
	}
	defer s.deployment.Leave()
	s.workers.Go(func() { s.keepClientAlive(responsesWSClientPingInterval) })
	defer func() {
		// Unless an earlier shutdown ended the read, the client closed or left.
		// Gorilla already answered a client close frame, so this tells the upstream.
		s.shutdown(websocket.CloseNormalClosure, "")
		s.workers.Wait()
	}()

	for {
		_, message, err := client.ReadMessage()
		if err != nil {
			return nil
		}
		envelope, streamID, err := parseResponsesWSEnvelope(message)
		eventType := envelope.Type
		if err != nil {
			s.sendError(envelope.EventID, streamID, newResponsesWSInvalidRequestError(err))
			continue
		}
		if eventType != responsesWSEventTypeResponseCreate {
			// Controls are owned by the active request too. In particular a cancel
			// arriving during authentication must not precede its upstream create.
			if eventType == "response.interrupt" {
				control, err := parseResponsesWSInterrupt(message, streamID)
				if err != nil {
					s.sendError(envelope.EventID, streamID, newResponsesWSInvalidRequestError(err))
					continue
				}
				// Duplicates and late interrupts are no-ops. In particular a
				// terminal racing this read must not fail the next generation.
				s.stateMu.Lock()
				if state := s.current; state != nil && state.interruptID == control.interruptID &&
					(streamID == "" || streamID == state.interruptStream) {
					state.stopRequested.Store(true)
					select {
					case state.controls <- control:
						state.interruptID = ""
					default:
					}
				}
				s.stateMu.Unlock()
				continue
			}
			state := s.getCurrent()
			if eventType != "response.cancel" || state == nil {
				s.sendError(envelope.EventID, streamID, newResponsesWSInvalidRequestError(fmt.Errorf("unsupported websocket event %q", eventType)))
				continue
			}
			state.stopRequested.Store(true)
			select {
			case state.controls <- responsesWSControl{body: message, eventID: envelope.EventID, streamID: streamID}:
			case <-state.done:
			case <-s.ctx.Done():
				return nil
			default:
				s.sendError(envelope.EventID, streamID, newResponsesWSInvalidRequestError(errors.New("a response control event is already pending")))
			}
			continue
		}
		state := &responsesWSCallState{inbox: make(chan responsesWSMessage), controls: make(chan responsesWSControl, 1), done: make(chan struct{})}
		if !s.tryReserveCurrent(state) {
			if s.ctx.Err() != nil {
				return nil
			}
			s.sendError(envelope.EventID, streamID, responsesInProgress())
			continue
		}
		state.first503Expected, first503Expected = first503Expected, ""
		requestID := fmt.Sprintf("%s-ws-%d", s.requestID, s.nextEventIndex)
		s.nextEventIndex++
		s.workers.Go(func() { s.runRequest(state, message, envelope, streamID, requestID) })
	}
}

// Keep the public WebSocket alive between turns and during quiet generations.
// Control frames stay on the client hop and never enter the upstream event
// stream or reset the model's response timeout.
func (s *responsesWSSession) keepClientAlive(interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-ticker.C:
			// A large response in flight has its own write budget. Skip
			// this tick so a ping cannot cut that write short.
			if !s.clientWriteMu.TryLock() {
				continue
			}
			deadline := s.clientWriteBudget.Deadline(time.Now(), 0)
			err := s.client.WriteControl(websocket.PingMessage, nil, deadline)
			s.clientWriteMu.Unlock()
			if err != nil {
				s.shutdown(websocket.CloseInternalServerErr, "client ping failed")
				return
			}
		}
	}
}

func (s *responsesWSSession) runRequest(state *responsesWSCallState, message []byte, envelope responsesWSCreateEvent, streamID string, requestID string) {
	create, parseErr := normalizeResponsesWSCreateEvent(message, envelope, streamID)
	state.result.request = responsesRequestTag(requestID)
	var apiErr *types.NewAPIError
	var upstreamURLs []string
	defer func() {
		if recovered := recover(); recovered != nil {
			apiErr = types.NewError(fmt.Errorf("responses websocket request panic: %v", recovered), types.ErrorCodeBadResponse, types.ErrOptionWithSkipRetry())
			state.closeCode = websocket.CloseInternalServerErr
		}
		// Finish the middleware count before publishing the terminal event. Hold
		// admission while writing it so an immediate next create cannot race
		// the current request's release. A failing request also shuts down
		// before that release, so a concurrent upstream close cannot report it
		// as a normal closure; shutdown itself takes neither lock.
		outgoing := state.terminal
		var withdraw func()
		if apiErr != nil && outgoing == nil {
			if body, err := buildResponsesWSErrorPayload(envelope.EventID, streamID, apiErr, upstreamURLs...); err == nil {
				if state.retryImmediately && apiErr.StatusCode == http.StatusServiceUnavailable && !state.stopRequested.Load() {
					if hinted, err := ojson.SetBytes(body, "headers.retry-after", "0"); err == nil {
						body = hinted
					}
				}
				outgoing = &responsesWSMessage{kind: websocket.TextMessage, body: s.publicMessage(nil, body)}
				withdraw = state.first503OnError(s.ctx, apiErr.StatusCode)
			}
		}
		s.clientWriteMu.Lock()
		s.stateMu.Lock()
		if outgoing != nil {
			state.result.write = "failed"
			if err := s.client.SetWriteDeadline(s.clientWriteBudget.Deadline(time.Now(), len(outgoing.body))); err != nil {
				state.closeCode = websocket.CloseInternalServerErr
			} else if err := s.client.WriteMessage(outgoing.kind, outgoing.body); err != nil {
				state.closeCode = websocket.CloseInternalServerErr
			} else {
				state.result.write = "accepted"
				if !state.stopRequested.Load() && s.ctx.Err() == nil {
					withdraw = nil
				}
			}
		}
		if state.closeCode != 0 {
			s.shutdown(state.closeCode, state.closeReason)
		}
		s.current = nil
		if s.deployment != nil && s.deployment.Finish() {
			s.restart()
		}
		close(state.done)
		s.stateMu.Unlock()
		s.clientWriteMu.Unlock()
		if withdraw != nil {
			withdraw()
		}
		state.result.emit("ws", apiErr, state.stopRequested.Load(), 0)
	}()
	request := s.request.Clone(s.ctx)
	request.Body = io.NopCloser(bytes.NewReader(message))
	request.ContentLength = int64(len(message))
	request.Header.Set("Content-Type", "application/json")
	apiErr = s.runner(request, requestID, func(c *gin.Context) *types.NewAPIError {
		if parseErr != nil {
			return newResponsesWSInvalidRequestError(parseErr)
		}
		c.Request.Body = io.NopCloser(bytes.NewReader(create.Body))
		c.Request.ContentLength = int64(len(create.Body))
		err := s.runCall(c, state, create)
		upstreamURLs = common.UpstreamAddresses(c)
		if err != nil && s.sanitize != nil {
			status, public := s.sanitize(c, err)
			return types.WithOpenAIError(public, status, types.ErrOptionWithSkipRetry())
		}
		return err
	})
	if apiErr != nil && (apiErr.StatusCode == http.StatusUnauthorized || apiErr.StatusCode == http.StatusForbidden) {
		state.closeCode = websocket.ClosePolicyViolation
	}
}

func (s *responsesWSSession) runCall(c *gin.Context, state *responsesWSCallState, create responsesWSCreateRequest) (apiErr *types.NewAPIError) {
	policy := service.RequestPolicy(c)
	modelName := create.Request.Model
	started := time.Now()
	var info *relaycommon.RelayInfo
	billingPrepared := false
	var accumulator *service.ResponsesUsageAccumulator
	var requestDone <-chan struct{}
	dispatched, rejected := false, false
	bound := s.lockedChannelID != 0
	var signedNotSent bool
	var confirmedInterrupt bool
	var retryStep *wsRetryStep
	defer func() {
		if dispatched {
			state.result.attempts = 1
		}
		state.result.capture(info)
	}()
	defer func() {
		if retryStep != nil {
			if dispatched {
				retryStep.attempt = kkaiattribution.WSAttemptTag(kkaiattribution.WSInterruptField(s.upstreamNonce), s.upstreamCreates)
			}
			retryStep.uncertain = info != nil && info.ResponsesBillingUncertain()
			if info != nil && retryStep.codex && state.terminal == nil {
				retryStep.partial = info.ResponsesBoundary.Risk
			}
			settled := apiErr == nil && info != nil && info.ResponsesSettled && !retryStep.uncertain &&
				state.terminal != nil && info.StreamStatus != nil && info.StreamStatus.ResponseOutcome() == string(relaycommon.ResponseOutcomeCompleted)
			retainClaim := info != nil && (info.ResponsesPossiblySent || retryStep.uncertain)
			// A stop queued just as the upstream disconnected can lose the
			// select race. It must still veto an automatic second generation.
			retryStep.stopped = state.stopRequested.Load()
			if info != nil && (info.ResponsesRefundFailed || info.MembershipSettlementFailed) {
				retryStep.interrupted = false
			}
			sent := (dispatched && !rejected) || retainClaim
			if s.shadow != nil && retryStep.codex && ((!sent && retryStep.recoveryClaim == "") || signedNotSent) {
				retryStep.observation = s.shadow.observe(c, &create.Request, bound, signedNotSent, s.ctx.Err() != nil)
			}
			retryStep.finish(sent, settled, state.terminal)
			if signedNotSent && !sent && !settled && state.terminal == nil {
				state.first503 = &first503Candidate{step: retryStep, kind: "signed"}
			}
			if settled && retryStep.codex {
				s.historyParent, s.historyDigest = retryStep.completedHistory(state.terminal.body)
			}
		}
	}()
	var ingressSteps []relaycommon.RequestPluginStep
	var ingressRecord []relaycommon.RequestPluginRecord
	// stopErr is the error the client gets for a response a request plugin
	// stopped while checking its text.
	var stopErr *types.NewAPIError
	defer func() {
		if recovered := recover(); recovered != nil {
			apiErr = types.NewError(fmt.Errorf("responses websocket call panic: %v", recovered), types.ErrorCodeBadResponse, types.ErrOptionWithSkipRetry())
			state.closeCode = websocket.CloseInternalServerErr
		}
		if state.closeCode != 0 {
			// Stop possible generation before any accounting or policy I/O can
			// block; the client error can still be written by runRequest.
			s.closeTarget(state.closeCode, state.closeReason)
		}
		if info == nil && modelName != "" {
			info = &relaycommon.RelayInfo{OriginModelName: modelName, UsingGroup: common.GetContextKeyString(c, appconstant.ContextKeyUsingGroup), StartTime: started}
			info.SetRequestPluginIngress(ingressSteps, ingressRecord)
		}
		// User steering is neither an upstream failure nor a completed
		// answer. Keep actual failures (including bad receipts) visible.
		if !confirmedInterrupt || apiErr != nil {
			perfmetrics.RecordRelayResult(c.Request.Context(), info, apiErr)
		}
		// Settlement already marks the request policy successful, and nothing
		// reads a termination decision after this point on the WebSocket path,
		// so neither policy record belongs here.
		if info != nil && billingPrepared {
			if s.deployment != nil {
				s.deployment.Settling()
			}
			if rejected && !info.MembershipPostpaid && info.MembershipBillingRequestID != "" && info.MembershipBillingRequestID == info.RequestId {
				if err := appmodel.ClearMembershipBillingRejectedAttempt(info.MembershipBillingRequestID, info.ChannelId); err != nil {
					rejected = false
					info.BillingOutcomeUnknown = true
					state.closeCode = websocket.CloseInternalServerErr
					apiErr = types.NewError(err, types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
				}
			}
			if apiErr != nil && info.HasDurableBilling() && dispatched && !rejected {
				if accumulator != nil && accumulator.HasReportedUsage() {
					service.CaptureFailedRequestUsage(c, info, accumulator.Finish(), apiErr)
				} else {
					info.BillingOutcomeUnknown = true
				}
			}
			if apiErr != nil && state.terminal != nil {
				service.RecordPolicyFailure(c, info.ChannelId, apiErr, service.PolicyDecision{Action: "stop", Reason: "upstream_failure", Source: "upstream"})
				service.ProcessChannelError(c, *types.NewChannelError(info.ChannelId, info.ChannelType, c.GetString("channel_name"), info.ChannelIsMultiKey, info.ApiKey, c.GetBool("auto_ban")), apiErr, info)
			}
			apiErr = RefundFailedRequestBilling(c, info, apiErr)
			if info.MembershipSettlementFailed {
				// Do not acknowledge a successful response without a durable receipt.
				state.terminal = nil
				state.closeCode = websocket.CloseInternalServerErr
				apiErr = types.NewError(errors.New("membership settlement unavailable"), types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
			}
		}
		// The request plugins' report hooks get the response once it settled.
		requestplugin.Report(c, types.RelayFormatOpenAIResponses, info, ingressRecord, cmp.Or(apiErr, stopErr))
	}()
	if modelName == "" {
		return newResponsesWSInvalidRequestError(errors.New("model is required"))
	}
	if s.lockedModel != "" && modelName != s.lockedModel {
		return newResponsesWSInvalidRequestError(fmt.Errorf("responses websocket connection is locked to model %q", s.lockedModel))
	}
	common.SetContextKey(c, appconstant.ContextKeyOriginalModel, modelName)
	common.SetContextKey(c, appconstant.ContextKeyRequestStartTime, time.Now())
	// As on HTTP, the request plugins' ingress reads the create before the
	// model access and channel checks; a changed body is decoded again.
	changed, ingressSteps, ingressRecord, ingressErr := requestplugin.SocketIngress(c, types.RelayFormatOpenAIResponses)
	if ingressErr != nil {
		ingress := &relaycommon.RelayInfo{}
		ingress.SetRequestPluginIngress(ingressSteps, ingressRecord)
		service.RecordRelayErrorLog(c, 0, ingressErr, ingress)
		return ingressErr
	}
	if changed {
		if apiErr = reloadResponsesWSCreate(c, &create); apiErr != nil {
			return apiErr
		}
	}
	if apiErr = checkResponsesWSModelAccess(c, modelName); apiErr != nil {
		return apiErr
	}
	step := responsesRetryStep(c, create)
	state.result.step = step
	state.checkFirst503Frame(step)
	if step != nil {
		step.ws = true
		if s.lockedChannelID != 0 && step.first503 != nil {
			step.first503.recovery = false
		}
		previous, err := step.claim()
		if err != nil {
			return retryStoreUnavailable()
		}
		if previous != "" {
			if s.shadow != nil && step.codex {
				step.observation = s.shadow.observe(c, &create.Request, s.lockedChannelID != 0, false, s.ctx.Err() != nil)
			}
			if apiErr := step.resume(c.Request.Context(), previous, create, state); apiErr != nil {
				return apiErr
			}
		}
		if state.terminal != nil {
			state.result.restored = true
			if step.replay != nil {
				if err := s.writeClient(websocket.TextMessage, step.replay); err != nil {
					state.terminal = nil
					state.result.write = "failed"
					return types.NewError(err, types.ErrorCodeBadResponse, types.ErrOptionWithSkipRetry())
				}
				step.logRetry("ws", "output_written")
			}
			return nil
		}
		if step.parent != "" && step.parent == s.historyParent {
			step.historyDigest = s.historyDigest
		}
		retryStep = step
	}
	service.GetChannelConstraints(c).AddFilter(appdto.ChannelFilter{Kind: appdto.FilterRequestPath, RequestPath: c.Request.URL.Path})

	if s.lockedChannelID != 0 {
		if apiErr = s.restoreConnectionContext(c, modelName); apiErr != nil {
			if errors.Is(apiErr, errResponsesWSGroupRemoved) {
				state.closeReason = errResponsesWSGroupRemoved.Error()
			}
			return apiErr
		}
		info = relaycommon.GenRelayInfoResponses(c, &create.Request)
		info.ResponsesRetryGuard = retryStep != nil
		if retryStep != nil {
			info.ResponsesCheckReplay = retryStep.checkReplay
		}
		if s.deployment != nil {
			info.TrackWSSettlement = s.deployment.TrackSettlement
		}
		info.IsStream = true
		info.SetRequestPluginIngress(ingressSteps, ingressRecord)
		common.SetContextKey(c, appconstant.ContextKeyIsStream, true)
		if apiErr = PrepareRequestBilling(c, info, nil); apiErr != nil {
			return apiErr
		}
		billingPrepared = true
		var payload []byte
		payload, apiErr = buildResponsesWSCreatePayload(c, info, create.Request, create.Generate, create.StreamID)
		if apiErr != nil {
			recordResponsesWSPluginError(c, info, apiErr)
			return apiErr
		}
		qualityAttempt, qualityErr := service.BeginQualityDispatch(info)
		if qualityErr != nil {
			return types.NewError(qualityErr, types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
		}
		if info.PersistentReasoning || (!info.MembershipPostpaid && info.MembershipBillingRequestID != "" && info.MembershipBillingRequestID == info.RequestId) {
			dispatchCtx, cancel, dispatchErr := service.PrepareMembershipDispatch(s.ctx, info)
			if dispatchErr != nil {
				return types.NewError(dispatchErr, types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
			}
			stopDeadline := s.closeUpstreamOnDeadline(dispatchCtx)
			defer func() {
				if !stopDeadline() {
					state.closeCode = websocket.CloseInternalServerErr
				}
				cancel()
			}()
			requestDone, dispatched = dispatchCtx.Done(), true
		}
		dispatched = true
		if err := s.writeCreate(qualityAttempt, payload); err != nil {
			rejected = errors.Is(err, errResponsesWSNotWritten)
			state.closeCode = websocket.CloseInternalServerErr
			return types.NewError(err, types.ErrorCodeBadResponse, types.ErrOptionWithSkipRetry())
		}
	} else {
		retry := &service.RetryParam{Ctx: c, TokenGroup: common.GetContextKeyString(c, appconstant.ContextKeyUsingGroup), ModelName: modelName, RequestPath: c.Request.URL.Path, Retry: common.GetPointer(0)}
		for ; retry.GetRetry() <= common.RetryTimes; retry.IncreaseRetry() {
			var channel *appmodel.Channel
			channel, apiErr = selectResponsesWSChannel(c, modelName, retry)
			if apiErr != nil {
				return apiErr
			}
			service.AppendUsedChannel(c, channel.Id)
			if info == nil {
				info = relaycommon.GenRelayInfoResponses(c, &create.Request)
				info.ResponsesRetryGuard = retryStep != nil
				if retryStep != nil {
					info.ResponsesCheckReplay = retryStep.checkReplay
				}
				if s.deployment != nil {
					info.TrackWSSettlement = s.deployment.TrackSettlement
				}
				info.IsStream = true
				info.SetRequestPluginIngress(ingressSteps, ingressRecord)
				common.SetContextKey(c, appconstant.ContextKeyIsStream, true)
				if apiErr = PrepareRequestBilling(c, info, nil); apiErr != nil {
					return apiErr
				}
				billingPrepared = true
			} else {
				if apiErr = PrepareRetryPrice(c, info); apiErr != nil {
					return apiErr
				}
				if apiErr = service.PrepareTieredBillingForSelectedGroup(c, info); apiErr != nil {
					return apiErr
				}
			}
			info.RetryIndex = retry.GetRetry()
			policy.BeginAttempt(channel, info.UsingGroup)
			var payload []byte
			payload, apiErr = buildResponsesWSCreatePayload(c, info, create.Request, create.Generate, create.StreamID)
			if apiErr != nil {
				recordResponsesWSPluginError(c, info, apiErr)
				return apiErr
			}
			adaptor := GetAdaptor(info.ApiType)
			adaptor.Init(info)
			target, dialErr := relaychannel.DoWssRequest(adaptor, c, info, nil)
			if dialErr != nil {
				apiErr = service.NormalizeViolationFeeError(types.NewError(dialErr, types.ErrorCodeDoRequestFailed))
				service.ResetStatusCode(apiErr, c.GetString("status_code_mapping"))
				info.LastError = apiErr
				service.ProcessKKAIPolicyAPIError(c, *types.NewChannelError(channel.Id, channel.Type, channel.Name, channel.ChannelInfo.IsMultiKey, info.ApiKey, channel.GetAutoBan()), apiErr)
				decision := service.DecideRelayRetry(c, apiErr, common.RetryTimes-retry.GetRetry())
				service.RecordPolicyFailure(c, channel.Id, apiErr, decision)
				service.ProcessChannelError(c, *types.NewChannelError(channel.Id, channel.Type, channel.Name, channel.ChannelInfo.IsMultiKey, info.ApiKey, channel.GetAutoBan()), apiErr, info)
				if decision.Action == "retry" {
					if retry.TokenGroup == service.CustomTokenGroup {
						LockRetryGroup(retry, info)
						retry.ExcludedChannelIDs = append(retry.ExcludedChannelIDs, channel.Id)
					}
					continue
				}
				return apiErr
			}
			s.upstreamNonce = info.ResponsesWSNonce
			if !s.setTarget(target) {
				return types.NewError(context.Canceled, types.ErrorCodeBadResponse, types.ErrOptionWithSkipRetry())
			}
			qualityAttempt, qualityErr := service.BeginQualityDispatch(info)
			if qualityErr != nil {
				return types.NewError(qualityErr, types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
			}
			if info.PersistentReasoning || (!info.MembershipPostpaid && info.MembershipBillingRequestID != "" && info.MembershipBillingRequestID == info.RequestId) {
				dispatchCtx, cancel, dispatchErr := service.PrepareMembershipDispatch(s.ctx, info)
				if dispatchErr != nil {
					return types.NewError(dispatchErr, types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
				}
				stopDeadline := s.closeUpstreamOnDeadline(dispatchCtx)
				defer func() {
					if !stopDeadline() {
						state.closeCode = websocket.CloseInternalServerErr
					}
					cancel()
				}()
				requestDone, dispatched = dispatchCtx.Done(), true
			}
			dispatched = true
			if err := s.writeCreate(qualityAttempt, payload); err != nil {
				rejected = errors.Is(err, errResponsesWSNotWritten)
				state.closeCode = websocket.CloseInternalServerErr
				return types.NewError(err, types.ErrorCodeBadResponse, types.ErrOptionWithSkipRetry())
			}
			s.lockedModel, s.lockedChannelID, s.lockedGroup = modelName, channel.Id, info.UsingGroup
			s.connectionMu.Lock()
			s.lockedKey, s.lockedKeyIndex = info.ApiKey, info.ChannelMultiKeyIndex
			s.connectionMu.Unlock()
			s.lockedRoute, _ = connectionOtherSettings(c, channel).AdvancedCustom.MatchPathForModel(c.Request.URL.Path, modelName)
			s.lockedContext = make(map[appconstant.ContextKey]any)
			for _, key := range []appconstant.ContextKey{
				appconstant.ContextKeyChannelId, appconstant.ContextKeyChannelName, appconstant.ContextKeyChannelType,
				appconstant.ContextKeyChannelCreateTime, appconstant.ContextKeyChannelSetting, appconstant.ContextKeyChannelOtherSetting,
				appconstant.ContextKeyChannelParamOverride, appconstant.ContextKeyChannelHeaderOverride, appconstant.ContextKeyChannelOrganization,
				appconstant.ContextKeyChannelAutoBan, appconstant.ContextKeyChannelModelMapping, appconstant.ContextKeyChannelStatusCodeMapping,
				appconstant.ContextKeyChannelIsMultiKey, appconstant.ContextKeyChannelMultiKeyIndex, appconstant.ContextKeyChannelKey, appconstant.ContextKeyChannelBaseUrl,
				appconstant.ContextKeyUpstreamRequestOrigin, appconstant.ContextKeyProviderPlugin,
			} {
				if value, ok := c.Get(string(key)); ok {
					s.lockedContext[key] = value
				}
			}
			s.registerChannelClose(channel.Id)
			s.startTargetReader(target)
			apiErr = nil
			break
		}
		if apiErr != nil {
			return apiErr
		}
	}

	if dispatched && retryStep != nil {
		retryStep.obs.dispatch = "ws_written"
	}
	logInterrupt := func(outcome string) {
		attempt := kkaiattribution.WSAttemptTag(kkaiattribution.WSInterruptField(s.upstreamNonce), s.upstreamCreates)
		common.SysLog("responses_interrupt outcome=" + outcome + retryStep.traceFields() + " attempt=" + attempt)
	}
	// The request plugins' reply check reads the text of the response before
	// the client gets it; without a reply or report instance the events go
	// out untouched.
	socket := requestplugin.ResponsesSocket(c, info, func(message []byte) {
		if err := s.writeClient(websocket.TextMessage, message); err != nil {
			s.shutdown(websocket.CloseInternalServerErr, "")
		}
	})
	// terminalOf is the event that ends the response for the client: the
	// reply check reads the rest of the text first, and a response it
	// stopped ends with the error instead.
	var responseID string
	warmup := bytes.Equal(bytes.TrimSpace(create.Generate), []byte("false"))
	if s.completedResponses == nil {
		s.completedResponses = make(map[string]bool)
	}
	defer func() {
		if responseID != "" {
			s.completedResponses[responseID] = true
		}
	}()
	terminalOf := func(incoming responsesWSMessage) *responsesWSMessage {
		if socket != nil && stopErr == nil && incoming.kind == websocket.TextMessage {
			if body := socket.Terminal(incoming.body); body != nil {
				if retryStep != nil && retryStep.obs.enabled && !bytes.Equal(incoming.body, body) {
					retryStep.obs.outputChanged = ojson.GetBytesNoCopy(incoming.body, "response.output").Raw != ojson.GetBytesNoCopy(body, "response.output").Raw
				}
				incoming.body = body
			}
			stopErr = socket.Stopped()
		}
		if stopErr == nil {
			return &incoming
		}
		openAIErr := stopErr.ToOpenAIError(common.UpstreamAddresses(c)...)
		body, _ := common.Marshal(&responsesWSErrorEvent{Type: "error", Status: stopErr.StatusCode, EventID: create.EventID, StreamID: create.StreamID, ResponseID: responseID, Error: &openAIErr})
		return &responsesWSMessage{kind: websocket.TextMessage, body: body}
	}
	// finishSocket ends the reply check of a response that ended without
	// its terminal event.
	finishSocket := func() {
		if socket != nil && stopErr == nil {
			socket.Finish()
			stopErr = socket.Stopped()
		}
	}

	consume := func() {
		if s.deployment != nil {
			s.deployment.Settling()
		}
		if confirmedInterrupt {
			ConsumeResponsesQuota(c, info, accumulator.FinishReported())
		} else {
			ConsumeResponsesQuota(c, info, accumulator.Finish())
		}
	}
	accumulator = service.NewResponsesUsageAccumulator(info)
	info.StreamStatus = relaycommon.NewStreamStatus()
	info.StreamStatus.RequireTerminal()
	common.SetContextKey(c, appconstant.ContextKeyResponseStreamStatus, info.StreamStatus)
	timeout := time.Duration(appconstant.StreamingTimeout) * time.Second
	if timeout <= 0 {
		timeout = 300 * time.Second
	}
	idle := time.NewTimer(timeout)
	defer idle.Stop()
	accepted := false
	var sawEvent, createdOnly bool
	var pendingControl []byte
	var sentControl []byte
	var interruptible, interruptRequested, interruptSent bool
	// cancelled is set once the response.cancel of a stop went upstream.
	cancelled := false
	canResume := func(upstreamClosed bool) bool {
		return (!sawEvent || (upstreamClosed && createdOnly && s.ctx.Err() == nil)) &&
			!state.stopRequested.Load() && !interruptRequested && sentControl == nil && pendingControl == nil && stopErr == nil &&
			!accumulator.HasMeasuredUsage() && !accumulator.HasReportedUsage() && !info.StreamStatus.HasErrors()
	}
	for {
		select {
		case incoming := <-state.inbox:
			if incoming.err != nil {
				finishSocket()
				if !accepted && canResume(false) &&
					relaychannel.ConfirmedWSNotSent(incoming.err, s.upstreamNonce, s.upstreamCreates) {
					signedNotSent = true
					rejected = true
					state.retryImmediately = retryStep != nil && retryStep.codex && retryStep.tools
					state.closeCode, state.closeReason = websocket.CloseTryAgainLater, "please reconnect"
					info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonDone, nil)
					return types.NewErrorWithStatusCode(errors.New("服务暂时繁忙，本次请求尚未发出，请稍后重试。"), types.ErrorCodeDoRequestFailed, http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
				}
				// A plain disconnect is not proof of rejection. Keep the original
				// accounting outcome even if a later POST starts a new generation.
				if retryStep != nil {
					retryStep.interrupted = canResume(true)
					retryStep.createdOnly = createdOnly
				}
				// A private refusal that did not verify is an ordinary disconnect.
				var closeErr *websocket.CloseError
				if errors.As(incoming.err, &closeErr) && strings.HasPrefix(closeErr.Text, "kkai.ws.") {
					incoming.err = errors.New("upstream connection closed")
				}
				info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonScannerErr, incoming.err)
				state.closeCode, state.closeReason = websocket.CloseInternalServerErr, "upstream connection closed"
				if errors.Is(s.ctx.Err(), context.Canceled) && accumulator.HasMeasuredUsage() && (!info.HasDurableBilling() || accumulator.HasReportedUsage()) {
					consume()
					return nil
				}
				return types.NewErrorWithStatusCode(incoming.err, types.ErrorCodeBadResponse, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
			}
			// Even a second frame that is subsequently ignored ends this exception.
			createdOnly = false
			var event struct {
				dto.ResponsesStreamResponse
				ResponseID string `json:"response_id"`
				StreamID   string `json:"stream_id"`
			}
			if err := common.Unmarshal(incoming.body, &event); err != nil {
				info.StreamStatus.RecordError("invalid upstream websocket event")
				// A partially decoded frame cannot establish identity or finish a turn.
				event.Type = ""
			} else {
				if event.Type != "error" && event.StreamID != "" && event.StreamID != create.StreamID {
					if err := s.writeClient(incoming.kind, incoming.body); err != nil {
						s.shutdown(websocket.CloseInternalServerErr, "")
					}
					continue
				}
				// A local request ID changes on every turn. Filter old and foreign
				// upstream responses before plugins, usage or terminal handling.
				id := event.ResponseID
				if event.Response != nil && event.Response.ID != "" {
					if id != "" && id != event.Response.ID {
						continue
					}
					id = event.Response.ID
				}
				if s.completedResponses[id] {
					continue
				}
				if strings.HasPrefix(event.Type, "response.") && id != "" {
					if responseID != "" && responseID != id {
						continue
					}
					responseID = id
				}
				if event.Type == "response.created" && event.Response != nil && event.Response.ID != "" && !warmup && !interruptRequested {
					createdOnly = !sawEvent && retryStep != nil && retryStep.codex && !retryStep.replayBlocked && emptyWSCreation(incoming.body, event.Response)
					interruptible = interruptible || incoming.interruptible
					s.stateMu.Lock()
					state.interruptID, state.interruptStream = responseID, create.StreamID
					s.stateMu.Unlock()
				}
				if interruptSent && (event.Type == "response.cancelled" || event.Type == "response.canceled" ||
					(event.Type == "response.incomplete" && event.Response != nil && event.Response.IncompleteDetails != nil &&
						event.Response.IncompleteDetails.Reason == "interrupted")) {
					// Codex waits for a Responses terminal after steering. Preserve
					// the real ID, output and usage, never manufacture a completion.
					body, ok := interruptedResponseTerminal(incoming.body, responseID)
					if !ok {
						finishSocket()
						state.closeCode = websocket.CloseInternalServerErr
						info.BillingOutcomeUnknown = true
						info.StreamStatus.RecordError("invalid interruption receipt")
						logInterrupt("unconfirmed")
						return types.NewErrorWithStatusCode(errors.New("invalid interruption receipt"), types.ErrorCodeBadResponse, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
					}
					if event.Type != "response.incomplete" {
						incoming.body = body
						if err := common.Unmarshal(body, &event); err != nil {
							return types.NewError(err, types.ErrorCodeBadResponse, types.ErrOptionWithSkipRetry())
						}
					}
					confirmedInterrupt = true
				}
				if info.MembershipPostpaid && event.Response != nil && event.Response.Usage != nil {
					if !service.HasReportedResponsesUsage(ojson.GetBytes(incoming.body, "response.usage")) {
						event.Response.Usage = nil
					} else if event.Type == "response.error" {
						// As on HTTP, settle validated usage on a failed response.
						// Forward the original wire event to the client.
						event.Type = "response.failed"
					}
				}
				sawEvent = true
				idle.Reset(timeout)
				info.SetFirstResponseTime()
				if !warmup && info.WSFirstOutputMs == nil {
					incoming.recordFirstOutput(info, event.Type)
				}
				if event.Type == "error" {
					var rejection responsesWSErrorEvent
					_ = common.Unmarshal(incoming.body, &rejection)
					terminal, ambiguous, controlError := responsesWSErrorEndsRequest(rejection, create.StreamID, responseID, sentControl)
					if !terminal {
						// A stopped response sends nothing more before its error.
						if stopErr != nil {
							if controlError {
								sentControl = nil
							}
							continue
						}
						if err := s.writeClient(incoming.kind, incoming.body); err != nil {
							s.shutdown(websocket.CloseInternalServerErr, "")
						}
						// Only a control error in this stream resolves its pending control.
						if controlError {
							sentControl = nil
						}
						continue
					}
					if rejection.Error == nil {
						// An error frame without an error object still describes the
						// rejected request; keep the client-facing type stable.
						rejection.Error = &types.OpenAIError{Type: "invalid_request_error", Message: event.Message, Code: event.Code}
					}
					if upstreamError := service.NewKKAIStructuredRelayError(rejection.Error); upstreamError != nil {
						service.ProcessKKAIPolicyAPIError(c, *types.NewChannelError(info.ChannelId, info.ChannelType, c.GetString("channel_name"), info.ChannelIsMultiKey, info.ApiKey, c.GetBool("auto_ban")), upstreamError)
					}
					confirmedRejection := confirmedResponsesWSRejection(rejection, incoming.body, ambiguous)
					incoming.body = s.publicMessage(c, incoming.body)
					if accepted {
						if rejection.Error != nil {
							code := ""
							if rejection.Error.Code != nil {
								code = fmt.Sprint(rejection.Error.Code)
							}
							info.StreamStatus.MarkFailed(code, rejection.Error.Type, rejection.Status)
						}
						accumulator.Observe(&event.ResponsesStreamResponse, incoming.body)
						info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonDone, nil)
						state.terminal = terminalOf(incoming)
						if ambiguous {
							state.closeCode = websocket.CloseInternalServerErr
						}
						return types.WithOpenAIError(*rejection.Error, rejection.Status, types.ErrOptionWithSkipRetry())
					}
					rejected = confirmedRejection || (retryStep == nil && !info.HasDurableBilling())
					if confirmedRejection && info.MembershipBillingRequestID != "" && info.MembershipBillingRequestID == info.RequestId {
						// A confirmed rejection ends the call before a stream exists.
						info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonDone, nil)
					}
					if !rejected {
						info.BillingOutcomeUnknown = true
						state.closeCode = websocket.CloseInternalServerErr
					}
					rejectionErr := service.NewKKAIStructuredRelayError(rejection.Error)
					if rejectionErr == nil {
						rejectionErr = types.WithOpenAIError(*rejection.Error, rejection.Status, types.ErrOptionWithSkipRetry())
					} else if rejectionErr.GetPolicyEvidence() == "" {
						rejectionErr.StatusCode = rejection.Status
					}
					if rejectionErr.StatusCode < 400 || rejectionErr.StatusCode > 599 {
						rejectionErr.StatusCode = http.StatusBadRequest
					}
					return rejectionErr
				}
				if event.Response != nil {
					if upstreamError := service.NewKKAIStructuredRelayError(event.Response.GetOpenAIError()); upstreamError != nil {
						service.ProcessKKAIPolicyAPIError(c, *types.NewChannelError(info.ChannelId, info.ChannelType, c.GetString("channel_name"), info.ChannelIsMultiKey, info.ApiKey, c.GetBool("auto_ban")), upstreamError)
						incoming.body = s.publicMessage(c, incoming.body)
					}
				}
				if strings.HasPrefix(event.Type, "response.") {
					if !accepted {
						// Like HTTP, bind the session only once upstream accepted the request.
						service.RecordChannelAffinity(c, s.lockedChannelID)
					}
					accepted = true
				}
				accumulator.Observe(&event.ResponsesStreamResponse, incoming.body)
			}
			switch event.Type {
			case "response.completed", "response.done", "response.incomplete", "response.failed", "response.cancelled", "response.canceled":
				info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonDone, nil)
				state.terminal = terminalOf(incoming)
				if event.Type == "response.incomplete" {
					reason := info.StreamStatus.OutcomeSnapshot().IncompleteReason
					if !confirmedInterrupt && reason != "max_output_tokens" && reason != "max_tokens" {
						info.PerformanceBusinessRejection = reason == "content_filter" || reason == "safety" || reason == "content_policy_violation"
						return types.NewErrorWithStatusCode(errors.New("responses stream incomplete"), types.ErrorCodeBadResponse, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
					}
				}
				if (event.Type == "response.cancelled" || event.Type == "response.canceled") && (sentControl == nil || !accumulator.HasMeasuredUsage() || (info.HasDurableBilling() && !accumulator.HasReportedUsage())) {
					return types.NewErrorWithStatusCode(context.Canceled, types.ErrorCodeBadResponse, http.StatusRequestTimeout, types.ErrOptionWithSkipRetry())
				}
				if info.StreamStatus.ResponseFailed() {
					if event.Response != nil {
						if upstreamErr := service.NewKKAIStructuredRelayError(event.Response.GetOpenAIError()); upstreamErr != nil {
							return upstreamErr
						}
					}
					return types.NewErrorWithStatusCode(errors.New("responses stream failed"), types.ErrorCodeBadResponse, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
				}
				consume()
				if warmup && stopErr == nil && create.Request.PreviousResponseID == "" &&
					(event.Type == "response.completed" || event.Type == "response.done") && event.Response != nil && event.Response.ID != "" &&
					string(event.Response.Status) == `"completed"` && len(event.Response.Output) == 0 {
					var history []any
					if common.DecodeJsonNumbers(bytes.NewReader(create.Request.Input), &history) == nil && len(history) > 0 {
						s.historyParent = common.GenerateHMAC("responses-parent:" + event.Response.ID)
						s.historyDigest = responsesHistoryDigest(history)
					}
				}
				if confirmedInterrupt {
					logInterrupt("confirmed")
				} else if interruptRequested && (event.Type == "response.completed" || event.Type == "response.done") {
					logInterrupt("natural_end")
				}
				return nil
			}
			if stopErr == nil {
				if retryStep != nil && retryStep.codex {
					info.ResponsesBoundary.Observe(event.Type, string(incoming.body))
				}
				if socket != nil && incoming.kind == websocket.TextMessage {
					socket.Event(incoming.body)
					stopErr = socket.Stopped()
				} else if err := s.writeClient(incoming.kind, incoming.body); err != nil {
					s.shutdown(websocket.CloseInternalServerErr, "")
				}
			}
			if accepted && pendingControl != nil {
				if err := s.writeTarget(websocket.TextMessage, pendingControl); err != nil {
					s.shutdown(websocket.CloseInternalServerErr, "")
				}
				sentControl = pendingControl
				pendingControl = nil
			}
			if stopErr != nil && !cancelled && sentControl == nil {
				// A stop ends the response as a client cancel does; the
				// upstream terminal settles it and the client gets the error.
				cancelled = true
				cancel := map[string]string{"type": "response.cancel", "event_id": "evt_" + common.GetUUID()}
				if responseID != "" {
					cancel["response_id"] = responseID
				}
				if create.StreamID != "" {
					cancel["stream_id"] = create.StreamID
				}
				body, _ := common.Marshal(cancel)
				if err := s.writeTarget(websocket.TextMessage, body); err != nil {
					s.shutdown(websocket.CloseInternalServerErr, "")
				}
				sentControl = body
			}
		case control := <-state.controls:
			if stopErr != nil {
				// The response is already ending.
				continue
			}
			if control.interruptID != "" {
				if warmup || interruptRequested || pendingControl != nil || sentControl != nil ||
					control.interruptID != responseID || (control.streamID != "" && control.streamID != create.StreamID) {
					continue
				}
				interruptRequested = true
				if !interruptible {
					// Older peers and HTTP bridges must finish the original turn.
					// Its terminal is the only truthful continuation point.
					logInterrupt("draining")
					continue
				}
				interruptSent = true
				logInterrupt("forwarding")
			}
			if pendingControl != nil || sentControl != nil {
				s.sendError(control.eventID, control.streamID, newResponsesWSInvalidRequestError(errors.New("a response control event is already pending")))
				continue
			}
			if !accepted {
				pendingControl = control.body
				continue
			}
			if err := s.writeTarget(websocket.TextMessage, control.body); err != nil {
				s.shutdown(websocket.CloseInternalServerErr, "")
			}
			sentControl = control.body
		case <-requestDone:
			if s.ctx.Err() != nil {
				// Parent cancellation keeps the existing partial-usage settlement.
				requestDone = nil
				continue
			}
			if retryStep != nil {
				retryStep.interrupted = canResume(false)
			}
			info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonTimeout, context.DeadlineExceeded)
			state.closeCode = websocket.CloseInternalServerErr
			return types.NewErrorWithStatusCode(context.DeadlineExceeded, types.ErrorCodeBadResponse, http.StatusGatewayTimeout, types.ErrOptionWithSkipRetry())
		case <-idle.C:
			finishSocket()
			if retryStep != nil {
				retryStep.interrupted = canResume(false)
			}
			info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonTimeout, context.DeadlineExceeded)
			state.closeCode, state.closeReason = websocket.CloseInternalServerErr, "upstream response timed out"
			if !accumulator.HasMeasuredUsage() || (info.HasDurableBilling() && !accumulator.HasReportedUsage()) {
				return types.NewErrorWithStatusCode(context.DeadlineExceeded, types.ErrorCodeBadResponse, http.StatusGatewayTimeout, types.ErrOptionWithSkipRetry())
			}
			consume()
			return nil
		case <-s.ctx.Done():
			if retryStep != nil {
				retryStep.interrupted = canResume(false)
			}
			info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonClientGone, s.ctx.Err())
			if !accumulator.HasMeasuredUsage() || (info.HasDurableBilling() && !accumulator.HasReportedUsage()) {
				return types.NewErrorWithStatusCode(s.ctx.Err(), types.ErrorCodeBadResponse, http.StatusRequestTimeout, types.ErrOptionWithSkipRetry())
			}
			consume()
			return nil
		}
	}
}

// publicMessage changes only the outbound error envelope. Callers keep the
// original event for control attribution, health classification, and billing.
func (s *responsesWSSession) publicMessage(c *gin.Context, message []byte) []byte {
	if s.sanitize == nil {
		return message
	}
	var event struct {
		dto.ResponsesStreamResponse
		Status int `json:"status"`
	}
	if common.Unmarshal(message, &event) != nil {
		return message
	}
	upstreamError := dto.GetOpenAIError(event.Error)
	if event.Response != nil {
		upstreamError = event.Response.GetOpenAIError()
	} else if upstreamError == nil && event.Type == "error" {
		upstreamError = &types.OpenAIError{Type: "invalid_request_error", Code: event.Code, Message: event.Message, Param: event.Param}
	}
	apiError := service.NewKKAIStructuredRelayError(upstreamError)
	if apiError == nil {
		return message
	}
	if apiError.GetPolicyEvidence() == "" && event.Status >= 400 && event.Status <= 599 {
		apiError.StatusCode = event.Status
	}
	if c == nil {
		c = &gin.Context{Request: s.request}
		s.connectionMu.Lock()
		key := s.lockedKey
		s.connectionMu.Unlock()
		common.SetContextKey(c, appconstant.ContextKeyChannelKey, key)
	}
	status, publicError := s.sanitize(c, apiError)
	var envelope map[string]common.RawMessage
	if common.Unmarshal(message, &envelope) != nil {
		return message
	}
	encodedError, err := common.Marshal(publicError)
	if err != nil {
		return message
	}
	if event.Response != nil {
		var response map[string]common.RawMessage
		if common.Unmarshal(envelope["response"], &response) != nil {
			return message
		}
		response["error"] = encodedError
		envelope["response"], _ = common.Marshal(response)
	} else {
		envelope["error"] = encodedError
		envelope["status"], _ = common.Marshal(status)
		delete(envelope, "message")
		delete(envelope, "code")
		delete(envelope, "param")
	}
	encoded, err := common.Marshal(envelope)
	if err != nil {
		return message
	}
	return encoded
}

// A single generation is active, but a cancel can fail independently. Correlate
// available IDs first; uncorrelated control/server errors require a bounded
// connection close because continuing could leave the generation stuck forever.
func responsesWSErrorEndsRequest(event responsesWSErrorEvent, streamID, responseID string, control []byte) (terminal, ambiguous, controlError bool) {
	if len(control) > 0 {
		var pending struct {
			EventID    string `json:"event_id"`
			StreamID   string `json:"stream_id"`
			ResponseID string `json:"response_id"`
		}
		_ = common.Unmarshal(control, &pending)
		if event.EventID != "" && event.EventID == pending.EventID {
			return false, false, true
		}
		if event.ResponseID != "" && event.ResponseID == pending.ResponseID && event.ResponseID != responseID {
			return false, false, true
		}
		if (event.StreamID == "" || event.StreamID == pending.StreamID) && event.Error != nil && event.Error.Type == "invalid_request_error" {
			switch event.Error.Code {
			case "response_not_found", "response_not_active", "response_already_completed":
				return false, false, true
			}
		}
	}
	if event.StreamID != "" && event.StreamID != streamID || responseID != "" && event.ResponseID != "" && event.ResponseID != responseID {
		return false, false, false
	}
	return true, len(control) > 0 && event.ResponseID == "", false
}

func confirmedResponsesWSRejection(event responsesWSErrorEvent, payload []byte, ambiguous bool) bool {
	if ambiguous {
		return false
	}
	status := event.Status
	if status == 0 {
		status = http.StatusBadRequest // Native WS errors may omit an HTTP status.
	}
	return relaychannel.ConfirmedMembershipRejection(&http.Response{StatusCode: status, Body: io.NopCloser(bytes.NewReader(payload))})
}

func (s *responsesWSSession) restoreConnectionContext(c *gin.Context, model string) *types.NewAPIError {
	group := common.GetContextKeyString(c, appconstant.ContextKeyUsingGroup)
	if tenantID := common.GetContextKeyInt64(c, appconstant.ContextKeyTenantID); tenantID > 0 {
		if group != s.lockedGroup {
			return types.NewErrorWithStatusCode(errors.New("the connection group changed; reconnect required"), types.ErrorCodeAccessDenied, http.StatusForbidden, types.ErrOptionWithSkipRetry())
		}
		if _, err := service.ResolveTenantRequestCatalog(c.Request.Context(), tenantID, model, group); err != nil || !appmodel.IsChannelEnabledForGroupModel(group, model, s.lockedChannelID) {
			return types.NewErrorWithStatusCode(errors.New("the connection model or channel is no longer available on this reseller site"), types.ErrorCodeAccessDenied, http.StatusForbidden, types.ErrOptionWithSkipRetry())
		}
	}
	pin, found, _ := service.GetChannelConstraints(c).ResolvedPin()
	checkGroup := !found || group == service.CustomTokenGroup
	if checkGroup && service.IsTokenRoutingGroup(group) {
		if !slices.Contains(service.GetRequestAutoGroupCandidates(c, common.GetContextKeyString(c, appconstant.ContextKeyUserGroup), group), s.lockedGroup) {
			err := errors.New("the connection group is no longer allowed")
			if group == service.CustomTokenGroup {
				err = errResponsesWSGroupRemoved
			}
			return types.NewErrorWithStatusCode(err, types.ErrorCodeAccessDenied, http.StatusForbidden, types.ErrOptionWithSkipRetry())
		}
		group = s.lockedGroup
		common.SetContextKey(c, appconstant.ContextKeyAutoGroup, group)
	}
	// The channel type is not rechecked: a locked channel keeps its type, and
	// the FilterResponsesWebSocket rules were applied when it was selected.
	channel, err := appmodel.CacheGetChannel(s.lockedChannelID)
	if err != nil || channel == nil || channel.Status != common.ChannelStatusEnabled || !channel.GetSetting().ResponsesWebSocketEnabled {
		return types.NewErrorWithStatusCode(errors.New("Responses WebSocket is disabled for this channel"), types.ErrorCode(appdto.FilterResponsesWebSocket), http.StatusForbidden, types.ErrOptionWithSkipRetry())
	}
	keyEnabled := channel.Key == s.lockedKey
	if channel.ChannelInfo.IsMultiKey {
		keys := channel.GetKeys()
		status := channel.ChannelInfo.MultiKeyStatusList[s.lockedKeyIndex]
		keyEnabled = s.lockedKeyIndex >= 0 && s.lockedKeyIndex < len(keys) && keys[s.lockedKeyIndex] == s.lockedKey && (status == 0 || status == common.ChannelStatusEnabled)
	}
	if !keyEnabled {
		return types.NewErrorWithStatusCode(errors.New("the upstream connection credential is no longer enabled"), types.ErrorCodeAccessDenied, http.StatusForbidden, types.ErrOptionWithSkipRetry())
	}
	// Changes that alter the physical upstream connection require a new
	// handshake. Request-level settings can be refreshed without rotating keys.
	if channel.GetBaseURL() != s.lockedContext[appconstant.ContextKeyChannelBaseUrl] ||
		!reflect.DeepEqual(channel.GetHeaderOverride(), s.lockedContext[appconstant.ContextKeyChannelHeaderOverride]) {
		return types.NewErrorWithStatusCode(errors.New("upstream connection settings changed; reconnect required"), types.ErrorCodeAccessDenied, http.StatusForbidden, types.ErrOptionWithSkipRetry())
	}
	if previous, ok := s.lockedContext[appconstant.ContextKeyChannelSetting].(dto.ChannelSettings); ok && previous.Proxy != channel.GetSetting().Proxy {
		return types.NewErrorWithStatusCode(errors.New("upstream proxy changed; reconnect required"), types.ErrorCodeAccessDenied, http.StatusForbidden, types.ErrOptionWithSkipRetry())
	}
	// An advanced custom connection was dialed through the route matched for
	// this model. Only the fields that shape the upstream handshake force a
	// reconnect: target path, protocol conversion and credential placement.
	// Other channel types match the zero route on both sides.
	if pinned, ok := s.lockedContext[appconstant.ContextKeyProviderPlugin]; ok {
		c.Set(string(appconstant.ContextKeyProviderPlugin), pinned)
	}
	otherSettings := connectionOtherSettings(c, channel)
	route, _ := otherSettings.AdvancedCustom.MatchPathForModel(c.Request.URL.Path, model)
	if strings.TrimSpace(route.UpstreamPath) != strings.TrimSpace(s.lockedRoute.UpstreamPath) ||
		route.IsNative() != s.lockedRoute.IsNative() ||
		!reflect.DeepEqual(route.Auth, s.lockedRoute.Auth) {
		return types.NewErrorWithStatusCode(errors.New("upstream route changed; reconnect required"), types.ErrorCodeAccessDenied, http.StatusForbidden, types.ErrOptionWithSkipRetry())
	}
	if found && pin.ChannelId != s.lockedChannelID {
		return types.NewErrorWithStatusCode(errors.New("channel pin changed; reconnect required"), types.ErrorCodeAccessDenied, http.StatusForbidden, types.ErrOptionWithSkipRetry())
	}
	if checkGroup && !appmodel.IsChannelEnabledForGroupModel(group, model, s.lockedChannelID) {
		return types.NewErrorWithStatusCode(errors.New("the connection channel is no longer allowed for this group and model"), types.ErrorCodeAccessDenied, http.StatusForbidden, types.ErrOptionWithSkipRetry())
	}
	if common.GetContextKeyString(c, appconstant.ContextKeyTokenGroup) == service.CustomTokenGroup {
		if err := middleware.ApplyCustomGroupLimit(c, s.lockedGroup); err != nil {
			return err
		}
		common.SetContextKey(c, appconstant.ContextKeyUsingGroup, s.lockedGroup)
	}
	for key, value := range s.lockedContext {
		c.Set(string(key), value)
	}
	common.SetContextKey(c, appconstant.ContextKeyChannelSetting, channel.GetSetting())
	common.SetContextKey(c, appconstant.ContextKeyChannelOtherSetting, otherSettings)
	common.SetContextKey(c, appconstant.ContextKeyChannelParamOverride, channel.GetParamOverride())
	common.SetContextKey(c, appconstant.ContextKeyChannelModelMapping, channel.GetModelMapping())
	common.SetContextKey(c, appconstant.ContextKeyChannelStatusCodeMapping, channel.GetStatusCodeMapping())
	policy := service.RequestPolicy(c)
	policy.BeginAttempt(channel, s.lockedGroup)
	policy.AddEvent(service.PolicyEvent{ChannelID: channel.Id, Decision: service.PolicyDecision{Action: "select", Reason: "pinned_channel", Source: "channel_constraint"}})
	return nil
}

// connectionOtherSettings is the channel's other settings as its requests use
// them: a task plugin channel runs on the relay routes of the plugin pinned
// for the connection, with the channel's plugin config.
func connectionOtherSettings(c *gin.Context, channel *appmodel.Channel) dto.ChannelOtherSettings {
	otherSettings := channel.GetOtherSettings()
	pinned, _ := common.GetContextKey(c, appconstant.ContextKeyProviderPlugin)
	if plugin, ok := pinned.(jsplugin.PinnedPlugin); ok && channel.Type == appconstant.ChannelTypeTaskPlugin {
		otherSettings.AdvancedCustom = plugin.Plugin.Meta.ChannelRelayConfig(plugin.Plugin.ChannelConfigFor(otherSettings.PluginConfig), otherSettings.PluginRoutes)
	}
	return otherSettings
}

// reloadResponsesWSCreate decodes a create body the request plugins' ingress
// changed, with the checks the first decode applied.
func reloadResponsesWSCreate(c *gin.Context, create *responsesWSCreateRequest) *types.NewAPIError {
	storage, err := common.GetBodyStorage(c)
	var body []byte
	if err == nil {
		body, err = storage.Bytes()
	}
	var request dto.OpenAIResponsesRequest
	if err == nil {
		err = common.Unmarshal(body, &request)
	}
	if err == nil && helper.ExceedsMaxTokensLimit(request.MaxOutputTokens) {
		err = errors.New("max_output_tokens is invalid")
	}
	if err != nil {
		return newResponsesWSInvalidRequestError(err)
	}
	request.Stream = nil
	request.StreamOptions = nil
	create.Request = request
	create.Body = body
	return nil
}

// recordResponsesWSPluginError writes the error log of a create a request
// plugin stopped; it shows what the plugins did.
func recordResponsesWSPluginError(c *gin.Context, info *relaycommon.RelayInfo, apiErr *types.NewAPIError) {
	switch apiErr.GetErrorCode() {
	case types.ErrorCodeRequestRejected, types.ErrorCodeRequestPluginFailed:
		service.RecordRelayErrorLog(c, info.ChannelId, apiErr, info)
	}
}

func buildResponsesWSCreatePayload(c *gin.Context, info *relaycommon.RelayInfo, req dto.OpenAIResponsesRequest, generate common.RawMessage, streamID string) ([]byte, *types.NewAPIError) {
	_, body, closer, apiErr := PrepareResponsesRequest(c, info, &req)
	if apiErr != nil {
		return nil, apiErr
	}
	defer closer.Close()
	jsonData, err := io.ReadAll(body)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeReadRequestBodyFailed, types.ErrOptionWithSkipRetry())
	}
	if err := service.ValidateRelayJSONQuantities(jsonData); err != nil {
		return nil, types.NewErrorWithStatusCode(err, types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	if info.MembershipBillingRequestID != "" || info.TenantID > 0 {
		outbound, err := http.NewRequest(http.MethodPost, "http://request-authorization.invalid", bytes.NewReader(jsonData))
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
		}
		if err := service.ValidateMembershipOutbound(outbound, info); err != nil {
			return nil, types.NewError(err, types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
		}
		if err := service.ValidateTenantOutbound(outbound, info); err != nil {
			return nil, types.NewError(err, types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
		}
	}
	event, err := buildResponsesWSCreateEvent(jsonData, generate, streamID)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	return event, nil
}

// An empty creation proves acceptance but delivers no output. Never treat a
// tool, usage, partial result or unfamiliar envelope as an empty creation.
func emptyWSCreation(body []byte, r *dto.OpenAIResponsesResponse) bool {
	if strings.TrimSpace(r.ID) == "" || string(r.Status) != `"in_progress"` || r.Output == nil || len(r.Output) != 0 ||
		r.Usage != nil || r.Error != nil || r.IncompleteDetails != nil {
		return false
	}
	valid := true
	ojson.GetBytesNoCopy(body, "@this").ForEach(func(key, value ojson.Result) bool {
		switch key.Str {
		case "type", "sequence_number", "stream_id", "response_id":
		case "response":
			valid = !value.Get("output_text").Exists() && !value.Get("call_id").Exists() &&
				!value.Get("delta").Exists() && !value.Get("tool_usage").Exists() &&
				!value.Get("tool_calls").Exists() && !value.Get("function_call").Exists() &&
				(r.Tools == nil || responsesReplayToolsSafe(value.Get("tools").Value(), true, true))
		default:
			valid = false
		}
		return valid
	})
	return valid
}

func (s *responsesWSSession) startTargetReader(target *websocket.Conn) {
	limit := int64(helper.DefaultMaxScannerBufferSize)
	if appconstant.StreamScannerMaxBufferMB > 0 {
		limit = int64(appconstant.StreamScannerMaxBufferMB) << 20
	}
	target.SetReadLimit(limit)
	field := wsttft.Field(s.upstreamNonce)
	interruptField := kkaiattribution.WSInterruptField(s.upstreamNonce)
	s.workers.Go(func() {
		for {
			kind, body, err := target.ReadMessage()
			incoming := responsesWSMessage{kind: kind, body: body, err: err, receivedAt: time.Now()}
			if err == nil && field != "" {
				incoming.body, incoming.sub2Ms = wsttft.Extract(body, field)
				incoming.body, incoming.interruptible = extractWSInterruptCapability(incoming.body, interruptField)
			}
			if state := s.getCurrent(); state != nil {
				select {
				case state.inbox <- incoming:
					if err != nil {
						return
					}
					continue
				case <-state.done:
				case <-s.ctx.Done():
					return
				}
			}
			// No request owns this message. An idle upstream that closed
			// normally ends the client session with the same code.
			if err != nil {
				code := websocket.CloseInternalServerErr
				if websocket.IsCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway) {
					code = err.(*websocket.CloseError).Code
				}
				s.shutdown(code, "upstream connection closed")
				return
			}
			if writeErr := s.writeClient(kind, incoming.body); writeErr != nil {
				s.shutdown(websocket.CloseInternalServerErr, "")
				return
			}
		}
	})
}

// Only an event accepted by the current turn's stream and response ID checks
// may establish TTFT. Both intervals end at the same content-bearing frame.
func (m responsesWSMessage) recordFirstOutput(info *relaycommon.RelayInfo, eventType string) {
	if info.StartTime.IsZero() || !m.receivedAt.After(info.StartTime) || !wsttft.StartsOutput(eventType, m.body) {
		return
	}
	ms := wsttft.Millis(m.receivedAt.Sub(info.StartTime))
	info.WSFirstOutputMs = &ms
	if m.sub2Ms != nil && *m.sub2Ms > 0 && *m.sub2Ms <= ms {
		info.SetSub2TTFTMs(*m.sub2Ms)
	}
}

func (s *responsesWSSession) getCurrent() *responsesWSCallState {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return s.current
}

func (s *responsesWSSession) tryReserveCurrent(state *responsesWSCallState) bool {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	if s.current != nil {
		return false
	}
	if s.deployment != nil && !s.deployment.Begin() {
		s.restart()
		return false
	}
	s.current = state
	return true
}

func (s *responsesWSSession) getTarget() *websocket.Conn {
	s.connectionMu.Lock()
	defer s.connectionMu.Unlock()
	return s.target
}

func (s *responsesWSSession) setTarget(target *websocket.Conn) bool {
	s.connectionMu.Lock()
	defer s.connectionMu.Unlock()
	if s.ctx.Err() != nil {
		_ = target.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
		_ = target.Close()
		return false
	}
	s.target = target
	return true
}

// Only response.create owns the charge. A connection can carry further
// turns and control frames without another WebSocket handshake.
func (s *responsesWSSession) writeCreate(attempt *appmodel.QualityCharge, payload []byte) error {
	s.upstreamCreates++
	if err := s.writeTarget(websocket.TextMessage, payload); err != nil {
		return err
	}
	service.FinishQualityFrame(attempt, false)
	return nil
}

// Only failures before WriteMessage are known not to have sent a frame.
var errResponsesWSNotWritten = errors.New("responses websocket message not written")

func (s *responsesWSSession) writeTarget(kind int, message []byte) error {
	s.targetWriteMu.Lock()
	defer s.targetWriteMu.Unlock()
	target := s.getTarget()
	if target == nil {
		return fmt.Errorf("%w: upstream is not connected", errResponsesWSNotWritten)
	}
	if err := target.SetWriteDeadline(time.Now().Add(responsesWSWriteTimeout)); err != nil {
		return errors.Join(errResponsesWSNotWritten, err)
	}
	return target.WriteMessage(kind, message)
}

// Close the captured transport at the deadline independently of accounting,
// middleware, and blocked writers. A completed call stops this callback before
// cancelling its context, so the connection remains reusable for the next call.
func (s *responsesWSSession) closeUpstreamOnDeadline(ctx context.Context) func() bool {
	target := s.getTarget()
	return context.AfterFunc(ctx, func() {
		if target != nil {
			_ = target.Close()
		}
	})
}

func (s *responsesWSSession) writeClient(kind int, message []byte) error {
	message = s.publicMessage(nil, message)
	s.clientWriteMu.Lock()
	defer s.clientWriteMu.Unlock()
	if err := s.client.SetWriteDeadline(s.clientWriteBudget.Deadline(time.Now(), len(message))); err != nil {
		return err
	}
	return s.client.WriteMessage(kind, message)
}

func (s *responsesWSSession) sendError(eventID, streamID string, apiErr *types.NewAPIError) {
	if apiErr == nil {
		return
	}
	payload, err := buildResponsesWSErrorPayload(eventID, streamID, apiErr)
	if err == nil {
		_ = s.writeClient(websocket.TextMessage, payload)
	}
}

// closeTarget stops generation before durable accounting can block. The client
// remains open long enough for runRequest to send its final error and close code.
func (s *responsesWSSession) closeTarget(code int, reason string) {
	s.connectionMu.Lock()
	target, unregister := s.target, s.unregister
	s.target, s.unregister = nil, nil
	s.connectionMu.Unlock()
	if unregister != nil {
		unregister()
	}
	if target != nil {
		_ = target.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, reason), time.Now().Add(time.Second))
		_ = target.Close()
	}
}

// shutdown ends the connection once. Each peer gets a close frame that says
// why, bounded to one second, and both sockets close even if a write failed.
// Close frames are control writes, which gorilla allows alongside a blocked
// data writer, so shutdown takes no write lock and never waits for workers.
func (s *responsesWSSession) shutdown(code int, reason string) {
	s.closeOnce.Do(func() {
		s.cancel()
		s.connectionMu.Lock()
		target, unregister := s.target, s.unregister
		s.target, s.unregister = nil, nil
		s.connectionMu.Unlock()
		if unregister != nil {
			unregister()
		}
		closeMessage := websocket.FormatCloseMessage(code, reason)
		_ = s.client.WriteControl(websocket.CloseMessage, closeMessage, time.Now().Add(time.Second))
		if target != nil {
			_ = target.WriteControl(websocket.CloseMessage, closeMessage, time.Now().Add(time.Second))
			_ = target.Close()
		}
		_ = s.client.Close()
	})
}

func (s *responsesWSSession) restart() {
	s.shutdown(websocket.CloseServiceRestart, "service restart")
}

func (s *responsesWSSession) registerChannelClose(channelID int) {
	unregister := wsmanager.Register(channelID, wsmanager.KindResponses, s.closeForPolicy)
	s.connectionMu.Lock()
	if s.ctx.Err() != nil {
		s.connectionMu.Unlock()
		unregister()
		return
	}
	s.unregister = unregister
	s.connectionMu.Unlock()
}

// closeForPolicy tells both peers why the connection ends, like the realtime
// relay does.
func (s *responsesWSSession) closeForPolicy(reason string) {
	s.shutdown(websocket.ClosePolicyViolation, reason)
}

// Stream identity belongs to the WebSocket envelope. For the legacy wrapped
// input, the top-level field takes precedence over response.stream_id.
func parseResponsesWSEnvelope(message []byte) (responsesWSCreateEvent, string, error) {
	var event responsesWSCreateEvent
	if err := common.Unmarshal(message, &event); err != nil {
		return event, "", fmt.Errorf("invalid websocket event json: %w", err)
	}
	streamRaw := event.StreamID
	if len(streamRaw) == 0 && len(event.Request) > 0 {
		var wrapped struct {
			StreamID common.RawMessage `json:"stream_id"`
		}
		if err := common.Unmarshal(event.Request, &wrapped); err == nil {
			streamRaw = wrapped.StreamID
		}
	}
	var streamID string
	if len(streamRaw) > 0 {
		if err := common.Unmarshal(streamRaw, &streamID); err != nil || len(streamID) < 1 || len(streamID) > 256 {
			return event, "", errors.New("stream_id must contain 1-256 ASCII letters, digits, underscores, hyphens, or periods")
		}
		for _, char := range streamID {
			if !(char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || char == '_' || char == '-' || char == '.') {
				return event, "", errors.New("stream_id must contain only ASCII letters, digits, underscores, hyphens, or periods")
			}
		}
	}
	if strings.TrimSpace(event.Type) == "" {
		return event, streamID, errors.New("websocket event type is required")
	}
	return event, streamID, nil
}

func newResponsesWSInvalidRequestError(err error) *types.NewAPIError {
	return types.NewErrorWithStatusCode(err, types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
}

// normalizeResponsesWSCreateEvent builds the HTTP-shaped request body from a
// response.create whose envelope the read loop already parsed and validated.
// The body is the message with the WebSocket members removed, and is decoded
// once as the typed request; the envelope is not parsed again.
func normalizeResponsesWSCreateEvent(message []byte, event responsesWSCreateEvent, streamID string) (responsesWSCreateRequest, error) {
	create := responsesWSCreateRequest{StreamID: streamID, Generate: event.Generate, EventID: event.EventID}
	// Edit the wrapped request on its own so outer fields cannot enter the HTTP body.
	source := message
	if len(event.Request) > 0 {
		source = event.Request
	}
	if !ojson.GetBytesNoCopy(source, "@this").IsObject() {
		return create, errors.New("response.create request must be a JSON object")
	}
	doc := ojson.NewDoc(source)
	if len(event.Request) > 0 {
		if generate := doc.Get("generate"); len(create.Generate) == 0 && generate.Exists() {
			create.Generate = common.RawMessage(generate.Raw)
		}
	} else {
		for _, key := range []string{"type", "event_id", "background", "stream", "stream_options"} {
			if err := relaycommon.DeleteJSONMember(doc, key); err != nil {
				return create, err
			}
		}
	}
	for _, key := range []string{"generate", "stream_id"} {
		if err := relaycommon.DeleteJSONMember(doc, key); err != nil {
			return create, err
		}
	}
	payload := doc.Bytes()
	if err := common.Unmarshal(payload, &create.Request); err != nil {
		return create, err
	}
	if helper.ExceedsMaxTokensLimit(create.Request.MaxOutputTokens) {
		return create, errors.New("max_output_tokens is invalid")
	}
	create.Request.Stream = nil
	create.Request.StreamOptions = nil
	create.Body = payload
	return create, nil
}

func buildResponsesWSCreateEvent(jsonData []byte, generate common.RawMessage, streamID string) ([]byte, error) {
	if !ojson.ValidBytes(jsonData) || !ojson.GetBytesNoCopy(jsonData, "@this").IsObject() {
		return nil, errors.New("response.create body must be a JSON object")
	}
	event := ojson.NewDoc(jsonData)
	// The normalized body never carries stream_id; a channel parameter
	// override may inject one, and it must not shadow the envelope's value.
	keys := []string{"type", "stream_id", "event_id", "background", "stream", "stream_options"}
	if len(generate) > 0 {
		keys = append(keys, "generate")
	}
	for _, key := range keys {
		if err := relaycommon.DeleteJSONMember(event, key); err != nil {
			return nil, err
		}
	}
	if err := event.Set("type", responsesWSEventTypeResponseCreate); err != nil {
		return nil, err
	}
	if streamID != "" {
		if err := event.Set("stream_id", streamID); err != nil {
			return nil, err
		}
	}
	if len(generate) > 0 {
		if err := event.SetRawBytes("generate", generate); err != nil {
			return nil, err
		}
	}
	return event.Bytes(), nil
}

func buildResponsesWSErrorPayload(eventID, streamID string, apiErr *types.NewAPIError, upstreamURLs ...string) ([]byte, error) {
	if apiErr == nil {
		return nil, errors.New("api error is nil")
	}
	status := apiErr.StatusCode
	if status == 0 {
		status = http.StatusInternalServerError
	}
	openaiErr := apiErr.ToOpenAIError(upstreamURLs...)
	return common.Marshal(&responsesWSErrorEvent{
		Type:     "error",
		Status:   status,
		EventID:  eventID,
		StreamID: streamID,
		Error:    &openaiErr,
	})
}

// checkResponsesWSModelAccess applies the token model limit with the same name
// matching as the HTTP distributor. Unlike HTTP, it also runs for requests
// pinned to a channel: the check is stricter there on purpose, because a
// persistent connection keeps serving the model after the pin was resolved.
func checkResponsesWSModelAccess(c *gin.Context, modelName string) *types.NewAPIError {
	if !common.GetContextKeyBool(c, appconstant.ContextKeyTokenModelLimitEnabled) {
		return nil
	}
	raw, ok := common.GetContextKey(c, appconstant.ContextKeyTokenModelLimit)
	if !ok {
		return types.NewErrorWithStatusCode(errors.New("token has no model access"), types.ErrorCodeAccessDenied, http.StatusForbidden, types.ErrOptionWithSkipRetry())
	}
	tokenModelLimit, ok := raw.(map[string]bool)
	if !ok {
		tokenModelLimit = map[string]bool{}
	}
	if !middleware.TokenModelLimitAllows(tokenModelLimit, modelName) {
		return types.NewErrorWithStatusCode(fmt.Errorf("token is not allowed to use model %s", modelName), types.ErrorCodeAccessDenied, http.StatusForbidden, types.ErrOptionWithSkipRetry())
	}
	return nil
}

// selectResponsesWSChannel narrows the shared HTTP selection to channels that
// speak the Responses WebSocket protocol and renders its outcome as a
// non-retryable NewAPIError.
func selectResponsesWSChannel(c *gin.Context, modelName string, retryParam *service.RetryParam) (*appmodel.Channel, *types.NewAPIError) {
	constraints := service.GetChannelConstraints(c)
	if !slices.ContainsFunc(constraints.Filters, func(filter appdto.ChannelFilter) bool {
		return filter.Kind == appdto.FilterResponsesWebSocket
	}) {
		constraints.AddFilter(appdto.ChannelFilter{Kind: appdto.FilterResponsesWebSocket})
	}
	channel, _, selectErr := service.SelectChannelForRequest(c, modelName, retryParam)
	if selectErr != nil {
		message := selectErr.Message
		if selectErr.MessageID != "" {
			message = i18n.T(c, selectErr.MessageID, selectErr.Params)
		}
		code := selectErr.Code
		if code == "" {
			code = types.ErrorCodeGetChannelFailed
		}
		return nil, types.NewErrorWithStatusCode(errors.New(message), code, selectErr.StatusCode, types.ErrOptionWithSkipRetry())
	}
	if err := middleware.SetupContextForSelectedChannel(c, channel, modelName); err != nil {
		return nil, err
	}
	return channel, nil
}
