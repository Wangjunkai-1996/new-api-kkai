package channel

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/MoeForge/moego/regexp"
	common2 "github.com/QuantumNous/new-api/common"
	systemconstant "github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/kkaiattribution"
	"github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/bytedance/gopkg/util/gopool"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

// ApplyUpstreamBodyMetadata restores metadata that net/http cannot infer from
// a ReplayableBody. Callers pass the body given to NewRequest, which wraps a
// body that has no Close method.
func ApplyUpstreamBodyMetadata(req *http.Request, body io.Reader) {
	replayable, ok := body.(common2.ReplayableBody)
	if !ok {
		return
	}

	// BodyStorage structurally satisfies ReplayableBody, but its Read uses the
	// shared storage cursor and its Close closes the storage. Send it through
	// a body with its own cursor so the replay source stays open for GetBody.
	if storage, rawStorage := body.(common2.BodyStorage); rawStorage {
		replayable = common2.NewReplayableBodyReader(storage)
		req.Body = replayable.(io.ReadCloser)
	}

	req.ContentLength = replayable.Size()
	if req.GetBody == nil {
		req.GetBody = replayable.NewReader
	}
}

// Image providers may keep generating and billing after the downstream client
// is gone. Keep the upstream alive past the public proxy window so a terminal
// result can still drive local settlement.
const (
	defaultUpstreamPolicyDrainTimeout = 5 * time.Minute
	imageUpstreamPolicyDrainTimeout   = 20 * time.Minute
	imageUpstreamRequestTimeout       = 40 * time.Minute
)

type upstreamPolicyResponseBody struct {
	io.ReadCloser
	cancel context.CancelFunc
	once   sync.Once
}

type upstreamPolicyRequestLifecycle struct {
	mu                sync.Mutex
	upstreamCommitted bool
	cancel            context.CancelFunc
	stopParent        func() bool
}

func (l *upstreamPolicyRequestLifecycle) markUpstreamCommitted() {
	if l == nil {
		return
	}
	l.mu.Lock()
	if l.upstreamCommitted {
		l.mu.Unlock()
		return
	}
	l.upstreamCommitted = true
	stopParent := l.stopParent
	l.mu.Unlock()
	if stopParent != nil {
		stopParent()
	}
}

func (b *upstreamPolicyResponseBody) Close() error {
	b.once.Do(b.cancel)
	return b.ReadCloser.Close()
}

func upstreamPolicyRequestContext(parent context.Context, info *common.RelayInfo) (context.Context, context.CancelFunc) {
	if parent == nil {
		parent = context.Background()
	}
	if parent.Err() != nil {
		ctx, cancel := context.WithCancel(parent)
		cancel()
		return ctx, cancel
	}
	if info != nil && info.DurableImageExecution {
		return context.WithCancel(parent)
	}

	drainTimeout := defaultUpstreamPolicyDrainTimeout
	if isImageRelay(info) {
		drainTimeout = imageUpstreamPolicyDrainTimeout
	} else if info != nil && info.IsStream && systemconstant.StreamingTimeout > 0 {
		drainTimeout = time.Duration(systemconstant.StreamingTimeout) * time.Second
	} else if common2.RelayTimeout > 0 {
		drainTimeout = time.Duration(common2.RelayTimeout) * time.Second
	}

	ctx, cancel := context.WithCancel(context.WithoutCancel(parent))
	lifecycle := &upstreamPolicyRequestLifecycle{cancel: cancel}
	if !isImageRelay(info) {
		lifecycle.stopParent = context.AfterFunc(parent, func() {
			lifecycle.mu.Lock()
			defer lifecycle.mu.Unlock()
			if !lifecycle.upstreamCommitted {
				lifecycle.cancel()
			}
		})
	}
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotFirstResponseByte: lifecycle.markUpstreamCommitted})
	gopool.Go(func() {
		select {
		case <-ctx.Done():
			return
		case <-parent.Done():
		}
		if errors.Is(context.Cause(parent), common.ErrReplyRejected) {
			cancel()
			return
		}
		timer := time.NewTimer(drainTimeout)
		defer timer.Stop()
		select {
		case <-ctx.Done():
		case <-timer.C:
			cancel()
		}
	})
	return ctx, cancel
}

func isImageRelay(info *common.RelayInfo) bool {
	if info == nil {
		return false
	}
	return info.RelayMode == constant.RelayModeImagesGenerations || info.RelayMode == constant.RelayModeImagesEdits
}

func upstreamPolicyHTTPClient(client *http.Client, info *common.RelayInfo) *http.Client {
	if client == nil || !isImageRelay(info) || client.Timeout == 0 || client.Timeout >= imageUpstreamRequestTimeout {
		return client
	}
	imageClient := *client
	imageClient.Timeout = imageUpstreamRequestTimeout
	return &imageClient
}

func bindUpstreamPolicyResponseBody(resp *http.Response, cancel context.CancelFunc) *http.Response {
	if resp == nil {
		cancel()
		return nil
	}
	if resp.Body == nil {
		resp.Body = http.NoBody
	}
	resp.Body = &upstreamPolicyResponseBody{ReadCloser: resp.Body, cancel: cancel}
	return resp
}

func SetupApiRequestHeader(info *common.RelayInfo, c *gin.Context, req *http.Header) {
	if info.RelayMode == constant.RelayModeAudioTranscription || info.RelayMode == constant.RelayModeAudioTranslation {
		// multipart/form-data
	} else if info.RelayMode == constant.RelayModeRealtime {
		// websocket
	} else {
		req.Set("Content-Type", c.Request.Header.Get("Content-Type"))
		req.Set("Accept", c.Request.Header.Get("Accept"))
		if (info.IsStream || info.UpstreamIsStream) && c.Request.Header.Get("Accept") == "" {
			req.Set("Accept", "text/event-stream")
		}
	}
}

const clientHeaderPlaceholderPrefix = "{client_header:"

const (
	headerPassthroughAllKey        = "*"
	headerPassthroughRegexPrefix   = "re:"
	headerPassthroughRegexPrefixV2 = "regex:"
)

var passthroughSkipHeaderNamesLower = map[string]struct{}{
	// RFC 7230 hop-by-hop headers.
	"connection":          {},
	"keep-alive":          {},
	"proxy-authenticate":  {},
	"proxy-authorization": {},
	"te":                  {},
	"trailer":             {},
	"transfer-encoding":   {},
	"upgrade":             {},

	"cookie": {},

	// Additional headers that should not be forwarded by name-matching passthrough rules.
	"host":            {},
	"content-length":  {},
	"accept-encoding": {},

	// Do not passthrough credentials by wildcard/regex.
	"authorization":  {},
	"x-api-key":      {},
	"x-goog-api-key": {},

	// WebSocket handshake headers are generated by the client/dialer.
	"sec-websocket-key":        {},
	"sec-websocket-version":    {},
	"sec-websocket-extensions": {},
}

var headerPassthroughRegexCache sync.Map // map[string]*regexp.Regexp

func getHeaderPassthroughRegex(pattern string) (*regexp.Regexp, error) {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		return nil, errors.New("empty regex pattern")
	}
	if v, ok := headerPassthroughRegexCache.Load(pattern); ok {
		if re, ok := v.(*regexp.Regexp); ok {
			return re, nil
		}
		headerPassthroughRegexCache.Delete(pattern)
	}
	compiled, err := regexp.Compile(pattern)
	if err != nil {
		return nil, err
	}
	actual, _ := headerPassthroughRegexCache.LoadOrStore(pattern, compiled)
	if re, ok := actual.(*regexp.Regexp); ok {
		return re, nil
	}
	return compiled, nil
}

func IsHeaderPassthroughRuleKey(key string) bool {
	return isHeaderPassthroughRuleKey(key)
}
func isHeaderPassthroughRuleKey(key string) bool {
	key = strings.TrimSpace(key)
	if key == "" {
		return false
	}
	if key == headerPassthroughAllKey {
		return true
	}
	lower := strings.ToLower(key)
	return strings.HasPrefix(lower, headerPassthroughRegexPrefix) || strings.HasPrefix(lower, headerPassthroughRegexPrefixV2)
}

func shouldSkipPassthroughHeader(name string) bool {
	name = strings.TrimSpace(name)
	if name == "" {
		return true
	}
	lower := strings.ToLower(name)
	if _, ok := passthroughSkipHeaderNamesLower[lower]; ok {
		return true
	}
	return false
}

func applyHeaderOverridePlaceholders(template string, c *gin.Context, apiKey string) (string, bool, error) {
	trimmed := strings.TrimSpace(template)
	if strings.HasPrefix(trimmed, clientHeaderPlaceholderPrefix) {
		afterPrefix := trimmed[len(clientHeaderPlaceholderPrefix):]
		end := strings.Index(afterPrefix, "}")
		if end < 0 || end != len(afterPrefix)-1 {
			return "", false, fmt.Errorf("client_header placeholder must be the full value: %q", template)
		}

		name := strings.TrimSpace(afterPrefix[:end])
		if name == "" {
			return "", false, fmt.Errorf("client_header placeholder name is empty: %q", template)
		}
		if c == nil || c.Request == nil {
			return "", false, fmt.Errorf("missing request context for client_header placeholder")
		}
		clientHeaderValue := c.Request.Header.Get(name)
		if strings.TrimSpace(clientHeaderValue) == "" {
			return "", false, nil
		}
		// Do not interpolate {api_key} inside client-supplied content.
		return clientHeaderValue, true, nil
	}

	if strings.Contains(template, "{api_key}") {
		template = strings.ReplaceAll(template, "{api_key}", apiKey)
	}
	if strings.TrimSpace(template) == "" {
		return "", false, nil
	}
	return template, true, nil
}

// processHeaderOverride applies channel header overrides, with placeholder substitution.
// Supported placeholders:
//   - {api_key}: resolved to the channel API key
//   - {client_header:<name>}: resolved to the incoming request header value
//
// Header passthrough rules (keys only; values are ignored):
//   - "*": passthrough all incoming headers by name (excluding unsafe headers)
//   - "re:<regex>" / "regex:<regex>": passthrough headers whose names match the regex (Go regexp)
//
// Passthrough rules are applied first, then normal overrides are applied, so explicit overrides win.
func processHeaderOverride(info *common.RelayInfo, c *gin.Context) (map[string]string, error) {
	headerOverride := make(map[string]string)
	if info == nil {
		return headerOverride, nil
	}

	headerOverrideSource := common.GetEffectiveHeaderOverride(info)
	// Background polling has no client request from which to copy headers.
	hasClientRequest := !info.IsChannelTest && c != nil && c.Request != nil

	passAll := false
	var passthroughRegex []*regexp.Regexp
	if hasClientRequest {
		for k := range headerOverrideSource {
			key := strings.TrimSpace(strings.ToLower(k))
			if key == "" {
				continue
			}
			if key == headerPassthroughAllKey {
				passAll = true
				continue
			}

			var pattern string
			switch {
			case strings.HasPrefix(key, headerPassthroughRegexPrefix):
				pattern = strings.TrimSpace(key[len(headerPassthroughRegexPrefix):])
			case strings.HasPrefix(key, headerPassthroughRegexPrefixV2):
				pattern = strings.TrimSpace(key[len(headerPassthroughRegexPrefixV2):])
			default:
				continue
			}

			if pattern == "" {
				return nil, types.NewError(fmt.Errorf("header passthrough regex pattern is empty: %q", k), types.ErrorCodeChannelHeaderOverrideInvalid)
			}
			compiled, err := getHeaderPassthroughRegex(pattern)
			if err != nil {
				return nil, types.NewError(err, types.ErrorCodeChannelHeaderOverrideInvalid)
			}
			passthroughRegex = append(passthroughRegex, compiled)
		}
	}

	if passAll || len(passthroughRegex) > 0 {
		for name := range c.Request.Header {
			if shouldSkipPassthroughHeader(name) {
				continue
			}
			if !passAll {
				matched := false
				for _, re := range passthroughRegex {
					if re.MatchString(name) {
						matched = true
						break
					}
				}
				if !matched {
					continue
				}
			}
			value := strings.TrimSpace(c.Request.Header.Get(name))
			if value == "" {
				continue
			}
			headerOverride[strings.ToLower(strings.TrimSpace(name))] = value
		}
	}

	for k, v := range headerOverrideSource {
		if isHeaderPassthroughRuleKey(k) {
			continue
		}
		key := strings.TrimSpace(strings.ToLower(k))
		if key == "" {
			continue
		}

		str, ok := v.(string)
		if !ok {
			return nil, types.NewError(nil, types.ErrorCodeChannelHeaderOverrideInvalid)
		}
		if !hasClientRequest && strings.HasPrefix(strings.TrimSpace(str), clientHeaderPlaceholderPrefix) {
			continue
		}

		value, include, err := applyHeaderOverridePlaceholders(str, c, info.ApiKey)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeChannelHeaderOverrideInvalid)
		}
		if !include {
			continue
		}

		headerOverride[key] = value
	}
	return headerOverride, nil
}

func ResolveHeaderOverride(info *common.RelayInfo, c *gin.Context) (map[string]string, error) {
	return processHeaderOverride(info, c)
}

// ApplyHeaderOverride applies the request plugins' header changes, then the
// channel overrides, after the adaptor's headers. Without a client request,
// only static values and {api_key} are resolved.
func ApplyHeaderOverride(info *common.RelayInfo, c *gin.Context, req *http.Request) error {
	headers, err := processHeaderOverride(info, c)
	if err != nil {
		return err
	}
	if info == nil || req == nil || len(info.RequestPluginHeaders) == 0 {
		applyHeaderOverrideToRequest(req, headers)
		return nil
	}
	// The outbound stage refused protected and credential header names; a
	// header that carries the channel key is a credential too and stays as
	// the adaptor set it.
	pluginValues := map[string][]string{}
	for _, effect := range info.RequestPluginHeaders {
		for _, name := range effect.Remove {
			name = strings.TrimSpace(name)
			if info.ApiKey == "" || !strings.Contains(req.Header.Get(name), info.ApiKey) {
				req.Header.Del(name)
			}
			pluginValues[strings.ToLower(name)] = nil
		}
		for name, value := range effect.Set {
			name = strings.TrimSpace(name)
			if info.ApiKey == "" || !strings.Contains(req.Header.Get(name), info.ApiKey) {
				req.Header.Set(name, value)
			}
			pluginValues[strings.ToLower(name)] = nil
		}
	}
	for name := range pluginValues {
		pluginValues[name] = req.Header.Values(name)
	}
	applyHeaderOverrideToRequest(req, headers)
	var replaced []string
	for name, values := range pluginValues {
		if !slices.Equal(values, req.Header.Values(name)) {
			replaced = append(replaced, name)
		}
	}
	info.MarkRequestPluginHeaderOverrides(replaced)
	return nil
}

func applyHeaderOverrideToRequest(req *http.Request, headerOverride map[string]string) {
	if req == nil {
		return
	}
	for key, value := range headerOverride {
		req.Header.Set(key, value)
		// set Host in req
		if strings.EqualFold(key, "Host") {
			req.Host = value
		}
	}
}

// RequestSigner is an adaptor that signs every upstream request it sends.
// The request senders call it last, after the header overrides; it may
// change only the headers and the URL query.
type RequestSigner interface {
	SignUpstreamRequest(c *gin.Context, info *common.RelayInfo, method string, target *url.URL, header http.Header) error
}

func signUpstreamRequest(adaptor any, c *gin.Context, info *common.RelayInfo, method string, target *url.URL, header http.Header) error {
	signer, ok := adaptor.(RequestSigner)
	if !ok {
		return nil
	}
	if err := signer.SignUpstreamRequest(c, info, method, target, header); err != nil {
		return fmt.Errorf("sign request failed: %w", err)
	}
	return nil
}

func DoApiRequest(a Adaptor, c *gin.Context, info *common.RelayInfo, requestBody io.Reader) (*http.Response, error) {
	if info.ResponsesRetryGuard {
		info.ResponsesPossiblySent = false
	}
	fullRequestURL, err := a.GetRequestURL(info)
	if err != nil {
		return nil, fmt.Errorf("get request url failed: %w", err)
	}
	logger.LogDebug(c, "fullRequestURL: %s", common.SanitizeURLForLog(fullRequestURL))
	requestCtx, cancelRequest := upstreamPolicyRequestContext(c.Request.Context(), info)
	req, err := http.NewRequestWithContext(
		requestCtx, c.Request.Method, fullRequestURL, requestBody,
	)
	if err != nil {
		cancelRequest()
		return nil, fmt.Errorf("new request failed: %w", err)
	}
	ApplyUpstreamBodyMetadata(req, requestBody)
	headers := req.Header
	err = a.SetupRequestHeader(c, &headers, info)
	if err != nil {
		cancelRequest()
		return nil, fmt.Errorf("setup request header failed: %w", err)
	}
	// 在 SetupRequestHeader 之后应用 Header Override，确保用户设置优先级最高
	// 这样可以覆盖默认的 Authorization header 设置
	if err = ApplyHeaderOverride(info, c, req); err != nil {
		cancelRequest()
		return nil, err
	}
	if err := applyInternalAttributionHeaders(req, c, info); err != nil {
		cancelRequest()
		return nil, fmt.Errorf("apply internal attribution headers failed: %w", err)
	}
	// Prevent retired internal protocol headers from reactivating an older upstream.
	req.Header.Del("X-KKAI-Recovery-Protocol")
	if err = signUpstreamRequest(a, c, info, req.Method, req.URL, req.Header); err != nil {
		cancelRequest()
		return nil, err
	}
	resp, err := doRequest(c, req, info)
	if err != nil {
		cancelRequest()
		return nil, fmt.Errorf("do request failed: %w", err)
	}
	resp.Header.Del("X-KKAI-Recovery-Protocol")
	resp.Header.Del("X-KKAI-Recovery-Diagnostics")
	return bindUpstreamPolicyResponseBody(resp, cancelRequest), nil
}

func DoFormRequest(a Adaptor, c *gin.Context, info *common.RelayInfo, requestBody io.Reader) (*http.Response, error) {
	fullRequestURL, err := a.GetRequestURL(info)
	if err != nil {
		return nil, fmt.Errorf("get request url failed: %w", err)
	}
	logger.LogDebug(c, "fullRequestURL: %s", common.SanitizeURLForLog(fullRequestURL))
	requestCtx, cancelRequest := upstreamPolicyRequestContext(c.Request.Context(), info)
	req, err := http.NewRequestWithContext(requestCtx, c.Request.Method, fullRequestURL, requestBody)
	if err != nil {
		cancelRequest()
		return nil, fmt.Errorf("new request failed: %w", err)
	}
	ApplyUpstreamBodyMetadata(req, requestBody)
	// set form data
	req.Header.Set("Content-Type", c.Request.Header.Get("Content-Type"))
	headers := req.Header
	err = a.SetupRequestHeader(c, &headers, info)
	if err != nil {
		cancelRequest()
		return nil, fmt.Errorf("setup request header failed: %w", err)
	}
	// 在 SetupRequestHeader 之后应用 Header Override，确保用户设置优先级最高
	// 这样可以覆盖默认的 Authorization header 设置
	if err = ApplyHeaderOverride(info, c, req); err != nil {
		cancelRequest()
		return nil, err
	}
	if err := applyInternalAttributionHeaders(req, c, info); err != nil {
		cancelRequest()
		return nil, fmt.Errorf("apply internal attribution headers failed: %w", err)

	}
	if err = signUpstreamRequest(a, c, info, req.Method, req.URL, req.Header); err != nil {
		cancelRequest()
		return nil, err
	}
	resp, err := doRequest(c, req, info)
	if err != nil {
		cancelRequest()
		return nil, fmt.Errorf("do request failed: %w", err)
	}
	return bindUpstreamPolicyResponseBody(resp, cancelRequest), nil
}

// WebSocketPreparer is an adaptor that prepares the request before its
// WebSocket handshake is built, such as binding the key it sends.
type WebSocketPreparer interface {
	PrepareWebSocket(c *gin.Context, info *common.RelayInfo) error
}

// DoWssRequest dials the adaptor's upstream over WebSocket for the realtime
// and Responses WebSocket relays. It honors the channel proxy, is bound to the
// request context, and reports a rejected handshake as a *types.NewAPIError
// carrying the upstream status code (types.NewError preserves it).
func DoWssRequest(a Adaptor, c *gin.Context, info *common.RelayInfo, requestBody io.Reader) (*websocket.Conn, error) {
	if preparer, ok := a.(WebSocketPreparer); ok {
		if err := preparer.PrepareWebSocket(c, info); err != nil {
			return nil, err
		}
	}
	fullRequestURL, err := a.GetRequestURL(info)
	if err != nil {
		return nil, fmt.Errorf("get request url failed: %w", err)
	}
	fullRequestURL = toWebSocketURL(fullRequestURL)
	if targetURL, parseErr := url.Parse(fullRequestURL); parseErr == nil {
		common2.SetContextKey(c, systemconstant.ContextKeyUpstreamRequestOrigin, targetURL.Scheme+"://"+targetURL.Host)
	}
	targetHeader := http.Header{}
	err = a.SetupRequestHeader(c, &targetHeader, info)
	if err != nil {
		return nil, fmt.Errorf("setup request header failed: %w", err)
	}
	// 在 SetupRequestHeader 之后应用 Header Override，确保用户设置优先级最高
	// 这样可以覆盖默认的 Authorization header 设置
	headerOverride, err := processHeaderOverride(info, c)
	if err != nil {
		return nil, err
	}
	for key, value := range headerOverride {
		targetHeader.Set(key, value)
	}
	if err := applyInternalAttributionHeadersForURL(targetHeader, http.MethodGet, fullRequestURL, targetHeader.Get("Host"), c, info); err != nil {
		return nil, fmt.Errorf("apply internal attribution headers failed: %w", err)
	}
	targetHeader.Set("Content-Type", c.Request.Header.Get("Content-Type"))
	if _, signs := a.(RequestSigner); signs {
		targetURL, parseErr := url.Parse(fullRequestURL)
		if parseErr != nil {
			return nil, fmt.Errorf("get request url failed: %w", parseErr)
		}
		if err = signUpstreamRequest(a, c, info, http.MethodGet, targetURL, targetHeader); err != nil {
			return nil, err
		}
		fullRequestURL = targetURL.String()
	}
	dialer := *websocket.DefaultDialer
	if info.ChannelSetting.Proxy != "" {
		proxyURL, _, proxyErr := common2.ParseProxyURLRuntime(info.ChannelSetting.Proxy)
		if proxyErr != nil {
			return nil, proxyErr
		}
		dialer.Proxy = http.ProxyURL(proxyURL)
	}
	if info.ChannelSetting.TLSInsecureSkipVerify {
		dialer.TLSClientConfig = common2.InsecureTLSConfig
	}
	targetConn, targetResponse, err := dialer.DialContext(c.Request.Context(), fullRequestURL, targetHeader)
	if err != nil {
		if targetResponse != nil {
			if targetResponse.Body == nil {
				targetResponse.Body = http.NoBody
			}
			return nil, service.RelayErrorHandler(c.Request.Context(), targetResponse, false)
		}
		return nil, fmt.Errorf("dial failed to %s: %w", common.SanitizeURLForLog(fullRequestURL), err)
	}
	info.ResponsesWSNonce = targetHeader.Get(kkaiattribution.NonceHeader)
	return targetConn, nil
}

// ConfirmedWSNotSent only accepts an authenticated local refusal from the
// configured gateway. A bare 1013, timeout or upstream message proves nothing.
func ConfirmedWSNotSent(err error, nonce string, turn int) bool {
	var closed *websocket.CloseError
	return errors.As(err, &closed) && closed.Code == websocket.CloseTryAgainLater &&
		internalAttributionSigner.VerifyWSNotSent(nonce, turn, closed.Text)
}

// toWebSocketURL maps an http(s) endpoint to ws(s). Realtime adaptors already
// return ws(s) URLs, which pass through unchanged.
func toWebSocketURL(raw string) string {
	switch {
	case strings.HasPrefix(raw, "https://"):
		return "wss://" + strings.TrimPrefix(raw, "https://")
	case strings.HasPrefix(raw, "http://"):
		return "ws://" + strings.TrimPrefix(raw, "http://")
	default:
		return raw
	}
}

func DoRequest(c *gin.Context, req *http.Request, info *common.RelayInfo) (*http.Response, error) {
	return doRequest(c, req, info)
}

func imageRequestTransportError(err error, info *common.RelayInfo, message string) *types.NewAPIError {
	var timeout net.Error
	isTimeout := errors.Is(err, context.DeadlineExceeded) || errors.As(err, &timeout) && timeout.Timeout()
	apiErr := types.NewError(err, types.ErrorCodeDoRequestFailed, types.ErrOptionWithHideErrMsg(message))
	if info.RelayFormat == types.RelayFormatOpenAIImage && isTimeout {
		types.ErrOptionWithOriginalErrorCode("request_timeout")(apiErr)
	}
	return apiErr
}

// keepUpstreamRedirectResponse stops net/http from following redirects while
// returning the upstream 3xx response to the relay without an extra error.
func keepUpstreamRedirectResponse(_ *http.Request, _ []*http.Request) error {
	return http.ErrUseLastResponse
}

// ConfirmedMembershipRejection recognizes protocol-level failures before model
// execution. A status alone, particularly a gateway 5xx, is never zero-cost
// evidence. Preserve every inspected byte for the normal error/policy parser.
func ConfirmedMembershipRejection(resp *http.Response) bool {
	if resp == nil || resp.Body == nil {
		return false
	}
	switch resp.StatusCode {
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity, http.StatusTooManyRequests:
	default:
		return false
	}
	const maximumErrorBytes = 64 << 10
	original := resp.Body
	data, readErr := io.ReadAll(io.LimitReader(original, maximumErrorBytes+1))
	resp.Body = struct {
		io.Reader
		io.Closer
	}{Reader: io.MultiReader(bytes.NewReader(data), original), Closer: original}
	if readErr != nil || len(data) > maximumErrorBytes {
		return false
	}
	var payload map[string]any
	if common2.Unmarshal(data, &payload) != nil {
		return false
	}
	// Any usage/output envelope makes even a nominal validation error ambiguous.
	// Traverse structured fields, never infer acceptance from free-form messages.
	pending := []any{payload}
	for len(pending) > 0 {
		value := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		switch item := value.(type) {
		case map[string]any:
			for key, nested := range item {
				switch strings.ToLower(key) {
				case "usage", "usage_metadata", "usagemetadata", "input_tokens", "output_tokens", "prompt_tokens", "completion_tokens", "total_tokens", "cost", "charged", "billing", "output", "choices", "response", "results", "images":
					return false
				}
				pending = append(pending, nested)
			}
		case []any:
			pending = append(pending, item...)
		}
	}
	providerError, ok := payload["error"].(map[string]any)
	if !ok {
		return false
	}
	for _, field := range []string{"type", "code", "status"} {
		code, _ := providerError[field].(string)
		switch strings.ToLower(code) {
		case "invalid_request_error", "authentication_error", "permission_error", "not_found_error", "rate_limit_error",
			"invalid_api_key", "context_length_exceeded", "model_not_found", "rate_limit_exceeded", "insufficient_quota",
			"invalid_argument", "unauthenticated", "permission_denied", "not_found", "resource_exhausted":
			return true
		}
	}
	return false
}

func doRequest(c *gin.Context, req *http.Request, info *common.RelayInfo) (*http.Response, error) {
	if info.ResponsesRetryGuard {
		info.ResponsesPossiblySent = false
	}
	if err := service.ValidateRelayOutboundQuantities(req); err != nil {
		return nil, types.NewErrorWithStatusCode(err, types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	if err := service.ValidateMembershipOutbound(req, info); err != nil {
		return nil, types.NewError(err, types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
	}
	if err := service.ValidateTenantOutbound(req, info); err != nil {
		return nil, types.NewError(err, types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
	}
	c.Set(common2.UpstreamRequestIdKey, "")
	client, err := service.GetHttpClientWithProxySettings(info.ChannelSetting.Proxy, info.ChannelSetting)
	if err != nil {
		return nil, fmt.Errorf("new proxy http client failed: %w", err)
	}
	client = upstreamPolicyHTTPClient(client, info)

	// Clients are cached and shared across channels, so override redirect
	// behavior on a shallow copy instead of mutating the cached client. This
	// still reuses its transport and connection pools, including HTTP/2's
	// transparent stream retries.
	relayClient := *client
	relayClient.CheckRedirect = keepUpstreamRedirectResponse
	if info.PersistentReasoning {
		relayClient.Timeout = service.PersistentResponsesTimeout
	}
	// Negotiate the timing comment after all client/header overrides.
	req.Header.Del("X-Sub2-TTFT")
	if info.IsStream && (info.ApiType == systemconstant.APITypeOpenAI || info.ApiType == systemconstant.APITypeSub2API) {
		req.Header.Set("X-Sub2-TTFT", "1")
	}

	if info.IsStream {
		helper.SetEventStreamHeaders(c)
		// 处理流式请求的 ping 保活
		generalSettings := operation_setting.GetGeneralSetting()
		if generalSettings.PingIntervalEnabled && !info.DisablePing {
			pingInterval := time.Duration(generalSettings.PingIntervalSeconds) * time.Second
			stopPinger := helper.StartStreamKeepAlive(c, pingInterval)
			defer stopPinger()
		}
	}

	if c != nil && c.Request != nil {
		if err := c.Request.Context().Err(); err != nil {
			return nil, imageRequestTransportError(err, info, "upstream error: do request canceled before dispatch")
		}
	}
	qualityAttempt, err := service.BeginQualityDispatch(info)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
	}
	dispatchCtx, cancelDispatch, err := service.PrepareMembershipDispatch(req.Context(), info)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
	}
	var possiblySent, dialing, connected atomic.Bool
	dispatchCtx, finishQuality := service.TraceQualityHTTP(dispatchCtx, qualityAttempt)
	dispatchCtx = httptrace.WithClientTrace(dispatchCtx, &httptrace.ClientTrace{
		GetConn:      func(string) { dialing.Store(true) },
		GotConn:      func(httptrace.GotConnInfo) { connected.Store(true) },
		WroteHeaders: func() { possiblySent.Store(true) },
		WroteRequest: func(httptrace.WroteRequestInfo) { possiblySent.Store(true) },
	})
	req = req.WithContext(dispatchCtx)
	req.Header.Del(kkaiattribution.ResponsesRefusalHeader)
	imageGateway := isImageRelay(info) && service.IsImageOutcomeGatewayRequest(req)
	if replayBody := req.GetBody; (imageGateway || info.ResponsesRetryGuard) && replayBody != nil {
		// A forwarded idempotency header can make net/http replay a POST on
		// a reused connection before it returns the transport error to us.
		req.GetBody = func() (io.ReadCloser, error) {
			if possiblySent.Load() {
				if info.ResponsesRetryGuard {
					return nil, errors.New("responses request may already have been submitted")
				}
				return nil, errors.New("image gateway request may already have been submitted")
			}
			return replayBody()
		}
	}
	common2.SetContextKey(c, systemconstant.ContextKeyUpstreamRequestOrigin, req.URL.Scheme+"://"+req.URL.Host)
	if info.ResponsesRetryGuard {
		info.ResponsesPossiblySent = true
	}
	resp, err := relayClient.Do(req)
	refused := false
	if resp != nil {
		refused = err == nil && info.ResponsesRetryGuard && info.RetryIndex == 0 &&
			!info.ResponsesBillingUncertain() && !info.ResponsesObservedHTTP && confirmedResponsesRefusal(req, resp)
		resp.Header.Del(kkaiattribution.ResponsesRefusalHeader)
	}
	if info.ResponsesRetryGuard {
		info.ResponsesRefused = info.ResponsesRefused || refused
		// Never infer rejection from a later attempt or mapped HTTP status.
		// A 2xx with an unreadable / incomplete body may already be billable.
		if err != nil && resp == nil && dialing.Load() && !connected.Load() && !possiblySent.Load() {
			info.ResponsesPossiblySent = false
		} else if refused || (err == nil && resp != nil && resp.StatusCode >= 400 && ConfirmedMembershipRejection(resp)) {
			info.ResponsesPossiblySent = false
		}
	}
	if evidenceErr := finishQuality(); evidenceErr != nil {
		// Never retry an already sent request because a receipt failed. The
		// durable intent will route any charge without evidence to review.
		logger.LogError(c, "quality dispatch evidence pending: "+evidenceErr.Error())
	}
	if info.HasDurableBilling() && err != nil {
		info.BillingOutcomeUnknown = possiblySent.Load()
		if !info.MembershipPostpaid && !info.BillingOutcomeUnknown && info.MembershipBillingRequestID != "" && info.MembershipBillingRequestID == info.RequestId {
			if clearErr := model.ClearMembershipBillingRejectedAttempt(info.MembershipBillingRequestID, info.ChannelId); clearErr != nil {
				info.BillingOutcomeUnknown = true
				logger.LogError(c, "failed to close rejected membership attempt: "+clearErr.Error())
			}
		}
	}
	if err != nil {
		cancelDispatch()
		// A url.Error quotes the request URL, whose query may carry a
		// credential: log its operation, the host and the cause only.
		reason := err.Error()
		var urlErr *url.Error
		if errors.As(err, &urlErr) && urlErr.Err != nil {
			reason = fmt.Sprintf("%s %s: %v", urlErr.Op, req.URL.Host, urlErr.Err)
		}
		logger.LogError(c, common2.LogText("do request failed: %s", reason))
		apiErr := imageRequestTransportError(err, info, "upstream error: do request failed")
		if (imageGateway && possiblySent.Load()) || (info.ResponsesRetryGuard && info.ResponsesPossiblySent) {
			types.ErrOptionWithSkipRetry()(apiErr)
		}
		return nil, apiErr
	}
	if resp == nil {
		cancelDispatch()
		info.BillingOutcomeUnknown = info.HasDurableBilling()
		return nil, errors.New("resp is nil")
	}
	if info.MembershipBillingRequestID == info.RequestId && info.MembershipBillingRequestID != "" && resp.StatusCode >= 300 {
		if !refused && !ConfirmedMembershipRejection(resp) {
			info.BillingOutcomeUnknown = true
		} else if !info.MembershipPostpaid {
			if clearErr := model.ClearMembershipBillingRejectedAttempt(info.MembershipBillingRequestID, info.ChannelId); clearErr != nil {
				info.BillingOutcomeUnknown = true
				cancelDispatch()
				_ = resp.Body.Close()
				return nil, types.NewError(clearErr, types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
			}
		}
	}
	if info.TenantID > 0 && info.HasDurableBilling() && resp.StatusCode >= 300 && !refused && !ConfirmedMembershipRejection(resp) {
		info.BillingOutcomeUnknown = true
	}
	info.SetUpstreamHeaderTime()

	if info.RelayFormat == types.RelayFormatOpenAIResponses {
		info.ResponsesLink = common.ResponsesLink(resp.Header.Get("X-Client-Request-ID"))
		info.ResponsesHTTPStatus = resp.StatusCode
	}
	upID := resp.Header.Get(common2.RequestIdKey)
	if upID == "" {
		upID = resp.Header.Get("X-Client-Request-ID")
	}
	if upID != "" {
		c.Set(common2.UpstreamRequestIdKey, upID)
	}

	// The transport closes req.Body once it has written it. Closing it here
	// would abort a body still being written after an early response and
	// make the transport drop the connection that carries the response.
	_ = c.Request.Body.Close()
	return bindUpstreamPolicyResponseBody(resp, cancelDispatch), nil
}

func DoTaskApiRequest(a TaskAdaptor, c *gin.Context, info *common.RelayInfo, requestBody io.Reader) (*http.Response, error) {
	fullRequestURL, err := a.BuildRequestURL(info)
	if err != nil {
		return nil, NewTaskRequestError(err, false)
	}
	requestCtx, cancelRequest := upstreamPolicyRequestContext(c.Request.Context(), info)
	req, err := http.NewRequestWithContext(requestCtx, c.Request.Method, fullRequestURL, requestBody)
	if err != nil {
		cancelRequest()
		return nil, NewTaskRequestError(fmt.Errorf("new request failed: %w", err), false)
	}
	ApplyUpstreamBodyMetadata(req, requestBody)
	// Do NOT wrap requestBody in a GetBody closure here: returning the same
	// (already consumed) reader would make any transport-level retry silently
	// replay an empty body. http.NewRequest already derives a correct,
	// snapshot-based GetBody for *bytes.Reader/Buffer/strings.Reader bodies
	// (which most task adaptors pass in); ApplyUpstreamBodyMetadata wires the
	// same contract for bodies that explicitly implement ReplayableBody.
	// Otherwise GetBody stays nil so the transport fails the retry instead of
	// sending a corrupted request.

	err = a.BuildRequestHeader(c, req, info)
	if err != nil {
		cancelRequest()
		return nil, NewTaskRequestError(fmt.Errorf("setup request header failed: %w", err), false)
	}
	if err = ApplyHeaderOverride(info, c, req); err != nil {
		cancelRequest()
		return nil, NewTaskRequestError(err, false)
	}
	if err := applyInternalAttributionHeaders(req, c, info); err != nil {
		cancelRequest()
		return nil, NewTaskRequestError(fmt.Errorf("apply internal attribution headers failed: %w", err), false)
	}
	if err = signUpstreamRequest(a, c, info, req.Method, req.URL, req.Header); err != nil {
		cancelRequest()
		return nil, NewTaskRequestError(err, false)
	}
	resp, err := executeTaskRequest(req, func(tracedRequest *http.Request) (*http.Response, error) {
		return doRequest(c, tracedRequest, info)
	})
	if err != nil {
		cancelRequest()
		return nil, err
	}
	return bindUpstreamPolicyResponseBody(resp, cancelRequest), nil
}

func executeTaskRequest(req *http.Request, send func(*http.Request) (*http.Response, error)) (*http.Response, error) {
	if req == nil {
		return nil, NewTaskRequestError(errors.New("task request is nil"), false)
	}
	if send == nil {
		return nil, NewTaskRequestError(errors.New("task request sender is nil"), false)
	}

	var writeAttempted atomic.Bool
	trace := &httptrace.ClientTrace{
		WroteRequest: func(_ httptrace.WroteRequestInfo) {
			writeAttempted.Store(true)
		},
	}
	tracedRequest := req.WithContext(httptrace.WithClientTrace(req.Context(), trace))
	resp, err := send(tracedRequest)
	if err != nil {
		return nil, NewTaskRequestError(fmt.Errorf("do request failed: %w", err), writeAttempted.Load())
	}
	return resp, nil
}
