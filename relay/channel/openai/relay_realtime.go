package openai

import (
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relay/requestplugin"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

func OpenaiRealtimeHandler(c *gin.Context, info *relaycommon.RelayInfo) (*types.NewAPIError, *dto.RealtimeUsage) {
	if info == nil || info.ClientWs == nil || info.TargetWs == nil {
		return types.NewError(fmt.Errorf("invalid websocket connection"), types.ErrorCodeBadResponse), nil
	}
	if info.MembershipRealtime {
		return membershipRealtimeHandler(c, info)
	}

	session, err := service.BeginQualityDispatch(info)
	if err != nil {
		return types.NewError(err, types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry()), nil
	}
	var turns realtimeQualityTurns
	meter := service.QualityTurnMeter{Session: session}
	if session != nil {
		defer func() {
			first, multiple := turns.summary()
			if err := model.FinishQualityAttempt(session, first, multiple || session.ReviewReason != ""); err != nil {
				common.SysError("quality socket dispatch pending, charge=" + session.ChargeID)
			}
		}()
	}
	info.IsStream = true
	clientConn := info.ClientWs
	targetConn := info.TargetWs

	clientClosed := make(chan struct{})
	targetClosed := make(chan struct{})
	clientReaderDone := make(chan struct{})
	targetReaderDone := make(chan struct{})
	sendChan := make(chan []byte, 100)
	receiveChan := make(chan []byte, 100)
	clientErrChan := make(chan error, 1)
	targetErrChan := make(chan error, 1)
	policyErrChan := make(chan *types.NewAPIError, 1)
	var clientGone atomic.Bool
	var closeClientOnce sync.Once
	markClientGone := func() {
		clientGone.Store(true)
		closeClientOnce.Do(func() { close(clientClosed) })
	}

	usage := &dto.RealtimeUsage{}
	localUsage := &dto.RealtimeUsage{}
	sumUsage := &dto.RealtimeUsage{}
	var localUsageMu sync.Mutex
	var realtimeStateMu sync.Mutex
	countRealtimeTokens := func(event dto.RealtimeEvent, finishFirstRequest bool) (int, int, error) {
		realtimeStateMu.Lock()
		defer realtimeStateMu.Unlock()
		textToken, audioToken, err := service.CountTokenRealtime(info, event, info.UpstreamModelName)
		if err == nil && finishFirstRequest {
			info.IsFirstRequest = false
		}
		return textToken, audioToken, err
	}

	// The request plugins answer the client and cancel upstream responses
	// from either reader, so each socket takes one writer at a time.
	var clientWriteMu, targetWriteMu sync.Mutex
	writeClient := func(message []byte) error {
		clientWriteMu.Lock()
		defer clientWriteMu.Unlock()
		return helper.WssString(c, clientConn, string(message))
	}
	writeTarget := func(message []byte) error {
		targetWriteMu.Lock()
		defer targetWriteMu.Unlock()
		return helper.WssString(c, targetConn, string(message))
	}
	plugins := requestplugin.NewRealtime(c, info, func(message []byte) {
		if err := writeClient(message); err != nil {
			select {
			case clientErrChan <- fmt.Errorf("error writing to client: %v", err):
			default:
			}
		}
	}, func(message []byte) {
		if err := writeTarget(message); err != nil {
			select {
			case targetErrChan <- fmt.Errorf("error writing to target: %v", err):
			default:
			}
		}
	})
	if plugins != nil {
		// The consume log reads what the plugins did once the session ends.
		defer plugins.Close(info)
	}

	gopool.Go(func() {
		defer close(clientReaderDone)
		defer markClientGone()
		defer func() {
			if r := recover(); r != nil {
				sendRealtimeRelayError(clientErrChan, fmt.Errorf("panic in client reader: %v", r))
			}
		}()
		for {
			select {
			case <-c.Done():
				return
			default:
				_, message, err := clientConn.ReadMessage()
				if err != nil {
					if !websocket.IsCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway) {
						sendRealtimeRelayError(clientErrChan, fmt.Errorf("error reading from client: %v", err))
					}
					return
				}

				realtimeEvent := &dto.RealtimeEvent{}
				err = common.Unmarshal(message, realtimeEvent)
				if err != nil {
					sendRealtimeRelayError(clientErrChan, fmt.Errorf("error unmarshalling message: %v", err))
					return
				}
				if plugins != nil {
					patched, dropped := plugins.ClientEvent(realtimeEvent.Type, message)
					if dropped {
						continue
					}
					if patched != nil {
						message, realtimeEvent = patched, &dto.RealtimeEvent{}
						if err = common.Unmarshal(message, realtimeEvent); err != nil {
							sendRealtimeRelayError(clientErrChan, fmt.Errorf("error unmarshalling message: %v", err))
							return
						}
					}
				}

				if realtimeEvent.Type == dto.RealtimeEventTypeSessionUpdate {
					if realtimeEvent.Session != nil {
						if realtimeEvent.Session.Tools != nil {
							realtimeStateMu.Lock()
							info.RealtimeTools = realtimeEvent.Session.Tools
							realtimeStateMu.Unlock()
						}
					}
				}

				textToken, audioToken, err := countRealtimeTokens(*realtimeEvent, false)
				if err != nil {
					sendRealtimeRelayError(clientErrChan, fmt.Errorf("error counting text token: %v", err))
					return
				}
				logger.LogInfo(c, common.LogText("type: %s, textToken: %d, audioToken: %d", realtimeEvent.Type, textToken, audioToken))
				localUsageMu.Lock()
				localUsage.TotalTokens += textToken + audioToken
				localUsage.InputTokens += textToken + audioToken
				localUsage.InputTokenDetails.TextTokens += textToken
				localUsage.InputTokenDetails.AudioTokens += audioToken
				localUsageMu.Unlock()

				if session != nil && realtimeEvent.Type == dto.RealtimeEventTypeResponseCreate {
					err = turns.write(func() error { return writeTarget(message) })
				} else {
					err = writeTarget(message)
				}
				if err != nil {
					sendRealtimeRelayError(clientErrChan, fmt.Errorf("error writing to target: %v", err))
					return
				}

				select {
				case sendChan <- message:
				default:
				}
			}
		}
	})

	gopool.Go(func() {
		defer close(targetReaderDone)
		defer func() {
			if r := recover(); r != nil {
				sendRealtimeRelayError(targetErrChan, fmt.Errorf("panic in target reader: %v", r))
			}
		}()
		requestDone := c.Done()
		for {
			select {
			case <-requestDone:
				// The request context can be canceled as soon as the downstream
				// disconnects. Keep reading the already-dispatched upstream turn
				// during the bounded policy drain so a terminal Cyber event is not
				// lost merely because the client closed first.
				markClientGone()
				requestDone = nil
			default:
				_, message, err := targetConn.ReadMessage()
				if err != nil {
					if !websocket.IsCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway) {
						sendRealtimeRelayError(targetErrChan, fmt.Errorf("error reading from target: %v", err))
					}
					close(targetClosed)
					return
				}
				info.SetFirstResponseTime()
				realtimeEvent := &dto.RealtimeEvent{}
				err = common.Unmarshal(message, realtimeEvent)
				if err != nil {
					sendRealtimeRelayError(targetErrChan, fmt.Errorf("error unmarshalling message: %v", err))
					return
				}
				if policyErr := realtimePolicyError(realtimeEvent); policyErr != nil {
					policyErrChan <- policyErr
					return
				}

				// quota is what a response.done was charged.
				quota := 0
				anonymous := false
				if realtimeEvent.Type == dto.RealtimeEventTypeResponseDone {
					if session != nil && session.GPT {
						first, identified := turns.firstCompletion(message)
						if !first {
							continue
						}
						if !identified {
							anonymous = true
							session.ReviewReason = "missing_response_id"
						}
					}
					var realtimeUsage *dto.RealtimeUsage
					if realtimeEvent.Response != nil {
						realtimeUsage = realtimeEvent.Response.Usage
					}
					if realtimeUsage != nil {
						usage.TotalTokens += realtimeUsage.TotalTokens
						usage.InputTokens += realtimeUsage.InputTokens
						usage.OutputTokens += realtimeUsage.OutputTokens
						usage.InputTokenDetails.AudioTokens += realtimeUsage.InputTokenDetails.AudioTokens
						usage.InputTokenDetails.CachedTokens += realtimeUsage.InputTokenDetails.CachedTokens
						usage.InputTokenDetails.TextTokens += realtimeUsage.InputTokenDetails.TextTokens
						usage.OutputTokenDetails.AudioTokens += realtimeUsage.OutputTokenDetails.AudioTokens
						usage.OutputTokenDetails.TextTokens += realtimeUsage.OutputTokenDetails.TextTokens
						quota, err = preConsumeUsage(c, info, usage, sumUsage, &meter, turns.take())
						// sumUsage already includes this response even if the debit
						// failed. Never append the same usage again during drain.
						usage = &dto.RealtimeUsage{}

						localUsageMu.Lock()
						localUsage = &dto.RealtimeUsage{}
						localUsageMu.Unlock()
						if err != nil {
							sendRealtimeRelayError(targetErrChan, fmt.Errorf("error consume usage: %v", err))
							return
						}
					} else {
						textToken, audioToken, err := countRealtimeTokens(*realtimeEvent, true)
						if err != nil {
							sendRealtimeRelayError(targetErrChan, fmt.Errorf("error counting text token: %v", err))
							return
						}
						logger.LogInfo(c, common.LogText("type: %s, textToken: %d, audioToken: %d", realtimeEvent.Type, textToken, audioToken))
						localUsageMu.Lock()
						localUsage.TotalTokens += textToken + audioToken
						localUsage.InputTokens += textToken + audioToken
						localUsage.InputTokenDetails.TextTokens += textToken
						localUsage.InputTokenDetails.AudioTokens += audioToken
						quota, err = preConsumeUsage(c, info, localUsage, sumUsage, &meter, turns.take())
						localUsage = &dto.RealtimeUsage{}
						localUsageMu.Unlock()
						if err != nil {
							sendRealtimeRelayError(targetErrChan, fmt.Errorf("error consume usage: %v", err))
							return
						}
					}
					logger.LogInfo(c, common.LogText("realtime streaming sumUsage: %v", sumUsage))
					localUsageMu.Lock()
					localUsageSnapshot := *localUsage
					localUsageMu.Unlock()
					logger.LogInfo(c, common.LogText("realtime streaming localUsage: %v", &localUsageSnapshot))

				} else if realtimeEvent.Type == dto.RealtimeEventTypeSessionUpdated || realtimeEvent.Type == dto.RealtimeEventTypeSessionCreated {
					realtimeSession := realtimeEvent.Session
					if realtimeSession != nil {
						// update audio format
						realtimeStateMu.Lock()
						info.InputAudioFormat = common.GetStringIfEmpty(realtimeSession.InputAudioFormat, info.InputAudioFormat)
						info.OutputAudioFormat = common.GetStringIfEmpty(realtimeSession.OutputAudioFormat, info.OutputAudioFormat)
						realtimeStateMu.Unlock()
					}
				} else {
					textToken, audioToken, err := countRealtimeTokens(*realtimeEvent, false)
					if err != nil {
						sendRealtimeRelayError(targetErrChan, fmt.Errorf("error counting text token: %v", err))
						return
					}
					logger.LogInfo(c, common.LogText("type: %s, textToken: %d, audioToken: %d", realtimeEvent.Type, textToken, audioToken))
					localUsageMu.Lock()
					localUsage.TotalTokens += textToken + audioToken
					localUsage.OutputTokens += textToken + audioToken
					localUsage.OutputTokenDetails.TextTokens += textToken
					localUsage.OutputTokenDetails.AudioTokens += audioToken
					localUsageMu.Unlock()
				}

				if plugins != nil {
					var responseUsage *dto.RealtimeUsage
					if realtimeEvent.Response != nil {
						responseUsage = realtimeEvent.Response.Usage
					}
					plugins.ServerEvent(realtimeEvent.Type, message, responseUsage, quota)
				} else if !clientGone.Load() {
					err = writeClient(message)
					if err != nil {
						markClientGone()
					}
				}

				select {
				case receiveChan <- message:
				default:
				}
				if anonymous {
					// Without response.id an upstream replay can have a new
					// event_id and consume another dispatch. Deliver the result
					// once, hold its eligibility for review and end this stream.
					close(targetClosed)
					return
				}
			}
		}
	})

	var policyErr *types.NewAPIError
	clientEnded := false
	select {
	case <-clientClosed:
		clientEnded = true
	case <-targetClosed:
	case policyErr = <-policyErrChan:
	case err := <-clientErrChan:
		clientEnded = true
		logger.LogError(c, "realtime client error: "+err.Error())
	case err := <-targetErrChan:
		logger.LogError(c, "realtime error: "+err.Error())
	case <-c.Done():
		markClientGone()
		clientEnded = true
	}
	if clientEnded && policyErr == nil {
		timer := time.NewTimer(realtimePolicyDrainDuration())
		select {
		case policyErr = <-policyErrChan:
		case <-targetClosed:
		case err := <-targetErrChan:
			logger.LogError(c, "realtime error while draining upstream policy: "+err.Error())
		case <-timer.C:
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
	}
	if policyErr == nil {
		select {
		case policyErr = <-policyErrChan:
		default:
		}
	}
	stopRealtimeReaders(clientConn, targetConn, clientReaderDone, targetReaderDone)
	if policyErr == nil {
		select {
		case policyErr = <-policyErrChan:
		default:
		}
	}

	if usage.TotalTokens != 0 {
		_, _ = preConsumeUsage(c, info, usage, sumUsage, &meter, turns.take())
	}

	localUsageMu.Lock()
	if localUsage.TotalTokens != 0 {
		_, _ = preConsumeUsage(c, info, localUsage, sumUsage, &meter, turns.take())
	}
	localUsageMu.Unlock()

	// check usage total tokens, if 0, use local usage

	return policyErr, sumUsage
}

func preConsumeUsage(ctx *gin.Context, info *relaycommon.RelayInfo, usage *dto.RealtimeUsage, totalUsage *dto.RealtimeUsage, meter *service.QualityTurnMeter, sentAtMS int64) (int, error) {
	if usage == nil || totalUsage == nil {
		return 0, fmt.Errorf("invalid usage pointer")
	}

	totalUsage.TotalTokens += usage.TotalTokens
	totalUsage.InputTokens += usage.InputTokens
	totalUsage.OutputTokens += usage.OutputTokens
	totalUsage.InputTokenDetails.CachedTokens += usage.InputTokenDetails.CachedTokens
	totalUsage.InputTokenDetails.TextTokens += usage.InputTokenDetails.TextTokens
	totalUsage.InputTokenDetails.AudioTokens += usage.InputTokenDetails.AudioTokens
	totalUsage.OutputTokenDetails.TextTokens += usage.OutputTokenDetails.TextTokens
	totalUsage.OutputTokenDetails.AudioTokens += usage.OutputTokenDetails.AudioTokens
	if meter.Session != nil && meter.Session.GPT {
		return meter.Charge(info, totalUsage, sentAtMS)
	}
	return service.PreWssConsumeQuota(ctx, info, usage)
}

// A single manually triggered response is unambiguous. Concurrent creates,
// automatic VAD responses and a multi-turn closing adjustment need review.
type realtimeQualityTurns struct {
	mu                 sync.Mutex
	first, last        int64
	count, outstanding int
	completed          map[string]struct{}
}

// Invoked only by the upstream reader, before either usage aggregation or
// consuming a dispatch timestamp. Replays may use a new event_id.
func (q *realtimeQualityTurns) firstCompletion(raw []byte) (first, identified bool) {
	var envelope struct {
		Response struct {
			ID string `json:"id"`
		} `json:"response"`
	}
	if common.Unmarshal(raw, &envelope) != nil || envelope.Response.ID == "" {
		return true, false
	}
	key := envelope.Response.ID
	if q.completed == nil {
		q.completed = make(map[string]struct{})
	}
	if _, exists := q.completed[key]; exists {
		return false, true
	}
	q.completed[key] = struct{}{}
	return true, true
}

func (q *realtimeQualityTurns) write(send func() error) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if err := send(); err != nil {
		return err
	}
	q.last = time.Now().UnixMilli()
	q.count++
	q.outstanding++
	if q.count == 1 {
		q.first = q.last
	}
	if q.outstanding > 1 {
		q.last = 0
	}
	return nil
}
func (q *realtimeQualityTurns) take() int64 {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.outstanding == 0 {
		return 0
	}
	q.outstanding--
	return q.last
}
func (q *realtimeQualityTurns) summary() (int64, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.first, q.count > 1
}
