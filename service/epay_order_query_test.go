package service

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type epayTestConnection struct {
	net.Conn
	peer string
}

func (c epayTestConnection) RemoteAddr() net.Addr {
	return &net.TCPAddr{IP: net.ParseIP(c.peer), Port: 443}
}

func TestZPayOrderQueryRetriesOneAlternateAfterTransportFailure(t *testing.T) {
	const host = "zpayz.cn"
	const gateway = "https://" + host + "/merchant"
	const firstPeer, alternatePeer = "1.1.1.1", "8.8.8.8"
	public, private, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	cert := &x509.Certificate{
		SerialNumber: big.NewInt(1), DNSNames: []string{host},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, public, private)
	require.NoError(t, err)

	for _, tc := range []struct {
		name             string
		firstStatus      string
		alternateStatus  string
		wantErr          error
		dials            []string
		alternateBlocked bool
		proxyConfigured  bool
	}{
		{name: "closed before response", firstStatus: "eof", alternateStatus: "paid", dials: []string{host + ":443", alternatePeer + ":443"}},
		{name: "response header timeout", firstStatus: "timeout", alternateStatus: "paid", dials: []string{host + ":443", alternatePeer + ":443"}},
		{name: "alternate also closed", firstStatus: "eof", alternateStatus: "eof", wantErr: errEpayQueryTransport, dials: []string{host + ":443", alternatePeer + ":443"}},
		{name: "alternate denied by merchant budget", firstStatus: "eof", alternateBlocked: true, wantErr: errEpayQueryTransport, dials: []string{host + ":443"}},
		{name: "unpaid result must not retry", firstStatus: "unpaid", dials: []string{host + ":443"}},
		{name: "rate limited response must not retry", firstStatus: "rate limited", wantErr: errEpayQueryHTTP, dials: []string{host + ":443"}},
		{name: "proxy policy prevents direct fallback", firstStatus: "eof", proxyConfigured: true, wantErr: errEpayQueryTransport, dials: []string{"127.0.0.1:1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, host, r.Host)
				assert.Equal(t, host, r.TLS.ServerName)
				assert.Equal(t, "/merchant/api.php", r.URL.Path)
				assert.Equal(t, "test-key", r.URL.Query().Get("key"))
				assert.Equal(t, "wallet-order", r.URL.Query().Get("out_trade_no"))
				status := tc.firstStatus
				if requests.Add(1) > 1 {
					status = tc.alternateStatus
				}
				switch status {
				case "eof":
					conn, _, err := w.(http.Hijacker).Hijack()
					if assert.NoError(t, err) {
						_ = conn.Close()
					}
				case "timeout":
					<-r.Context().Done()
				case "rate limited":
					w.WriteHeader(http.StatusTooManyRequests)
				case "unpaid":
					_, _ = io.WriteString(w, `{"code":1,"status":0}`)
				default:
					_, _ = io.WriteString(w, `{"code":1,"status":1}`)
				}
			}))
			server.TLS = &tls.Config{Certificates: []tls.Certificate{{
				Certificate: [][]byte{der}, PrivateKey: private,
			}}}
			server.StartTLS()
			defer server.Close()
			transport := server.Client().Transport.(*http.Transport)
			transport.ResponseHeaderTimeout = 500 * time.Millisecond
			if tc.proxyConfigured {
				transport.Proxy = func(*http.Request) (*url.URL, error) {
					return url.Parse("http://127.0.0.1:1")
				}
			}
			dials := make(chan string, 3)
			transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
				dials <- address
				if tc.proxyConfigured {
					return nil, io.EOF
				}
				conn, err := (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
				if err != nil {
					return nil, err
				}
				peer := firstPeer
				if address == alternatePeer+":443" {
					peer = alternatePeer
				}
				return epayTestConnection{Conn: conn, peer: peer}, nil
			}
			lookups, waits := 0, 0
			query := epayQueryClient{
				client: server.Client(),
				lookup: func(_ context.Context, network, name string) ([]netip.Addr, error) {
					lookups++
					assert.Equal(t, "ip", network)
					assert.Equal(t, host, name)
					return []netip.Addr{
						netip.MustParseAddr(firstPeer), netip.MustParseAddr("100.64.0.1"), netip.MustParseAddr(alternatePeer),
					}, nil
				},
				wait: func(_ context.Context, address, merchant string) error {
					waits++
					assert.Equal(t, gateway, address)
					assert.Equal(t, "test-merchant", merchant)
					if tc.alternateBlocked && waits == 2 {
						return ErrEpayQueryBudgetUnavailable
					}
					return nil
				},
			}
			body, err := query.fetchOrder(context.Background(), gateway, "test-merchant", "test-key", "wallet-order")
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				assert.NotContains(t, err.Error(), "test-key")
			} else {
				require.NoError(t, err)
				status := 1
				if tc.firstStatus == "unpaid" {
					status = 0
				}
				assert.JSONEq(t, fmt.Sprintf(`{"code":1,"status":%d}`, status), string(body))
			}
			actualDials := make([]string, 0, len(dials))
			for len(dials) > 0 {
				actualDials = append(actualDials, <-dials)
			}
			assert.Equal(t, tc.dials, actualDials)
			wantWaits := len(tc.dials)
			if tc.alternateBlocked {
				wantWaits++
			}
			assert.Equal(t, wantWaits, waits)
			assert.Equal(t, wantWaits-1, lookups)
		})
	}
}
