package service

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"net/url"
	"path"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"gorm.io/gorm"
)

const (
	errEpayQueryConfig    epayQueryError = "PAYMENT_QUERY_CONFIG_INVALID"
	errEpayQueryTransport epayQueryError = "PAYMENT_QUERY_TRANSPORT_UNAVAILABLE"
	errEpayQueryHTTP      epayQueryError = "PAYMENT_QUERY_HTTP_UNAVAILABLE"
	errEpayQueryResponse  epayQueryError = "PAYMENT_QUERY_RESPONSE_INVALID"
)

type epayQueryError string

func (e epayQueryError) Error() string { return string(e) }

var zpayLastAlternateResponseLog, zpayLastAlternateFailureLog atomic.Int64

type epayQueryClient struct {
	client *http.Client
	wait   func(context.Context, string, string) error
	lookup func(context.Context, string, string) ([]netip.Addr, error)
}

func newEpayQueryClient(client *http.Client, db *gorm.DB) epayQueryClient {
	return epayQueryClient{client: client, wait: func(ctx context.Context, address, merchantID string) error {
		return WaitEpayQueryBudget(ctx, db, address, merchantID)
	}}
}

func (q epayQueryClient) fetchOrder(ctx context.Context, address, merchantID, key, tradeNo string) ([]byte, error) {
	base, err := url.Parse(address)
	if err != nil || base.Scheme != "https" || base.Host == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" || merchantID == "" || key == "" {
		return nil, errEpayQueryConfig
	}
	base.Path = path.Join(base.Path, "api.php")
	base.RawPath = ""
	base.RawQuery = url.Values{"act": {"order"}, "pid": {merchantID}, "key": {key}, "out_trade_no": {tradeNo}}.Encode()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, base.String(), nil)
	if err != nil {
		return nil, errEpayQueryConfig
	}
	request.Header.Set("Accept", "application/json")

	client := q.client
	if client == nil {
		client = http.DefaultClient
	}
	bounded := *client
	bounded.Timeout = 10 * time.Second
	bounded.Jar = nil
	bounded.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	transport := bounded.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	direct, canChoosePeer := transport.(*http.Transport)
	if q.wait != nil {
		if err := q.wait(ctx, address, merchantID); err != nil {
			return nil, ErrEpayQueryBudgetUnavailable
		}
	}

	// Only the measured ZPay endpoint uses address fallback. A proxy chooses
	// its own peer, so respect that routing and leave its failures to the job.
	tryAlternate := canChoosePeer && strings.EqualFold(base.Hostname(), "zpayz.cn") &&
		(base.Port() == "" || base.Port() == "443") &&
		direct.DialTLSContext == nil && direct.DialTLS == nil &&
		(direct.TLSClientConfig == nil || !direct.TLSClientConfig.InsecureSkipVerify)
	if tryAlternate && direct.Proxy != nil {
		proxy, proxyErr := direct.Proxy(request)
		tryAlternate = proxyErr == nil && proxy == nil
	}
	var peer atomic.Pointer[netip.Addr]
	var responseStarted atomic.Bool
	firstRequest := request
	if tryAlternate {
		// Fresh HTTP/1 connections prevent net/http from replaying eligible
		// requests internally without acquiring another merchant query slot.
		direct = direct.Clone()
		direct.DisableKeepAlives = true
		direct.Protocols = new(http.Protocols)
		direct.Protocols.SetHTTP1(true)
		bounded.Transport = direct
		bounded.Timeout = 3 * time.Second
		firstRequest = request.WithContext(httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
			GotConn: func(info httptrace.GotConnInfo) {
				if remote, ok := info.Conn.RemoteAddr().(*net.TCPAddr); ok {
					ip := remote.AddrPort().Addr().Unmap()
					peer.Store(&ip)
				}
			},
			GotFirstResponseByte: func() { responseStarted.Store(true) },
		}))
	}
	response, err := bounded.Do(firstRequest)
	firstPeer := peer.Load()
	if firstFailure := epayConnectionFailure(err); firstFailure != "" && tryAlternate && firstPeer != nil && !responseStarted.Load() && ctx.Err() == nil {
		outcome := "dns_failed"
		var alternatePeer netip.Addr
		var httpStatus int
		retryCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		lookup := q.lookup
		if lookup == nil {
			lookup = net.DefaultResolver.LookupNetIP
		}
		addresses, lookupErr := lookup(retryCtx, "ip", base.Hostname())
		if lookupErr == nil {
			outcome = "no_distinct_peer"
			publicIPOnly := common.SSRFProtection{}
			for _, ip := range addresses {
				ip = ip.Unmap()
				if ip == *firstPeer || !ip.IsGlobalUnicast() || !publicIPOnly.IsIPAccessAllowed(ip.AsSlice()) {
					continue
				}
				alternate := direct.Clone()
				dial := direct.DialContext
				if dial == nil {
					dial = (&net.Dialer{}).DialContext
				}
				alternate.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
					return dial(ctx, network, net.JoinHostPort(ip.String(), "443"))
				}
				bounded.Transport = alternate
				if q.wait != nil && q.wait(retryCtx, address, merchantID) != nil {
					outcome = "budget_unavailable"
					break
				}
				// The request still uses the original hostname for Host, SNI and
				// certificate verification. Only the remote socket changes.
				alternatePeer = ip
				response, err = bounded.Do(request.WithContext(retryCtx))
				outcome = "transport_failed"
				if err == nil {
					outcome = "http_response"
					httpStatus = response.StatusCode
				}
				break
			}
		}
		last := &zpayLastAlternateFailureLog
		if httpStatus == http.StatusOK {
			last = &zpayLastAlternateResponseLog
		}
		// Sample successful and unsuccessful outcomes independently so that a
		// steady stream of reconnects does not suppress failure evidence.
		minute, previous := time.Now().Unix()/60, last.Load()
		if minute > previous && last.CompareAndSwap(previous, minute) {
			logger.LogWarn(ctx, "zpay_order_query first_peer=%s failure=%s alternate_peer=%s outcome=%s http_status=%d", firstPeer, firstFailure, alternatePeer, outcome, httpStatus)
		}
	}
	if err != nil {
		// net/http errors may include the credential-bearing request URL.
		return nil, errEpayQueryTransport
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, errEpayQueryHTTP
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, (64<<10)+1))
	if err != nil || len(body) > 64<<10 {
		return nil, errEpayQueryResponse
	}
	return body, nil
}

func epayConnectionFailure(err error) string {
	var networkErr net.Error
	if errors.As(err, &networkErr) && networkErr.Timeout() {
		return "timeout"
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE) {
		return "connection_closed"
	}
	return ""
}
