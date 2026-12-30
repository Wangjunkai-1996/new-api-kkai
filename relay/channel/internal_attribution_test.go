package channel

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	commonpkg "github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/kkaiattribution"
	"github.com/QuantumNous/new-api/pkg/wsttft"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
)

type attributionNonceStore struct {
	seen map[string]struct{}
}

func (s *attributionNonceStore) Reserve(_ context.Context, nonce string, _ time.Time) (bool, error) {
	if _, exists := s.seen[nonce]; exists {
		return false, nil
	}
	s.seen[nonce] = struct{}{}
	return true, nil
}

func TestApplyInternalAttributionHeadersSignsContextWithoutTokenName(t *testing.T) {
	const secret = "0123456789abcdef0123456789abcdef"
	signer, err := kkaiattribution.NewSigner([]string{"https://guard.internal.example:8443"}, secret)
	require.NoError(t, err)
	previous := internalAttributionSigner
	internalAttributionSigner = signer
	t.Cleanup(func() { internalAttributionSigner = previous })

	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	ctx.Request.Header.Set("session_id", "conversation-42")
	ctx.Set(commonpkg.RequestIdKey, "req-context")
	ctx.Set("token_name", "must-not-leave-process")
	commonpkg.SetContextKey(ctx, constant.ContextKeyUserId, 42)
	commonpkg.SetContextKey(ctx, constant.ContextKeyTokenId, 77)
	commonpkg.SetContextKey(ctx, constant.ContextKeyChannelId, 13)
	commonpkg.SetContextKey(ctx, constant.ContextKeyChannelMultiKeyIndex, 2)
	commonpkg.SetContextKey(ctx, constant.ContextKeyOriginalModel, "gpt-4.1")
	info := &relaycommon.RelayInfo{RequestId: "fallback", OriginModelName: "fallback-model"}
	req := httptest.NewRequest(http.MethodPost, "https://guard.internal.example:8443/v1/policy", nil)
	req.Header.Set(kkaiattribution.UserIDHeader, "forged")
	req.Header.Set(kkaiattribution.LegacyTokenNameHeader, "forged-name")

	err = applyInternalAttributionHeaders(req, ctx, info)
	require.NoError(t, err)
	require.Empty(t, req.Header.Get(kkaiattribution.LegacyTokenNameHeader))
	require.Equal(t, "42", req.Header.Get(kkaiattribution.UserIDHeader))
	require.NotEmpty(t, req.Header.Get(kkaiattribution.SignatureHeader))
	require.Equal(t, "conversation-42", req.Header.Get("X-Session-Id"))

	verifier, err := kkaiattribution.NewVerifier(
		[]string{"https://guard.internal.example:8443"},
		secret,
		&attributionNonceStore{seen: make(map[string]struct{})},
	)
	require.NoError(t, err)
	claims, err := verifier.VerifyRequest(context.Background(), req)
	require.NoError(t, err)
	require.Equal(t, kkaiattribution.Claims{
		RequestID:     "req-context",
		UserID:        42,
		TokenID:       77,
		ChannelID:     13,
		MultiKeyIndex: 2,
		Model:         "gpt-4.1",
		Source:        "new-api",
	}, claims)

	ctx.Request.Header.Del("session_id")
	req.Header.Set("X-Session-Id", "derived-from-cache")
	require.NoError(t, applyInternalAttributionHeaders(req, ctx, info))
	require.Empty(t, req.Header.Get("X-Session-Id"))
}

func TestApplyInternalAttributionWebSocketForwardsExplicitSession(t *testing.T) {
	signer, err := kkaiattribution.NewSigner([]string{"https://guard.internal.example:8443"}, "0123456789abcdef0123456789abcdef")
	require.NoError(t, err)
	previous := internalAttributionSigner
	internalAttributionSigner = signer
	t.Cleanup(func() { internalAttributionSigner = previous })

	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodGet, "/v1/responses", nil)
	ctx.Request.Header.Set("X-Conversation-ID", "conversation-ws")
	ctx.Set(commonpkg.RequestIdKey, "req-ws")
	commonpkg.SetContextKey(ctx, constant.ContextKeyUserId, 42)
	commonpkg.SetContextKey(ctx, constant.ContextKeyTokenId, 77)
	commonpkg.SetContextKey(ctx, constant.ContextKeyOriginalModel, "gpt-5")
	headers := http.Header{}
	require.NoError(t, applyInternalAttributionHeadersForURL(headers, http.MethodGet, "wss://guard.internal.example:8443/v1/responses", "", ctx, nil))
	require.Equal(t, "conversation-ws", headers.Get("X-Session-Id"))
	require.NotEmpty(t, headers.Get(kkaiattribution.SignatureHeader))
	request := httptest.NewRequest(http.MethodGet, "https://guard.internal.example:8443/v1/responses", nil)
	request.Header = headers
	verifier, err := kkaiattribution.NewVerifier(
		[]string{"https://guard.internal.example:8443"},
		"0123456789abcdef0123456789abcdef",
		&attributionNonceStore{seen: make(map[string]struct{})},
	)
	require.NoError(t, err)
	claims, err := verifier.VerifyRequest(context.Background(), request)
	require.NoError(t, err)
	require.Equal(t, 42, claims.UserID)
	require.Equal(t, 77, claims.TokenID)
}

func TestApplyInternalAttributionHeadersStripsUnlistedOrigin(t *testing.T) {
	signer, err := kkaiattribution.NewSigner(
		[]string{"https://guard.internal.example:8443"},
		"0123456789abcdef0123456789abcdef",
	)
	require.NoError(t, err)
	previous := internalAttributionSigner
	internalAttributionSigner = signer
	t.Cleanup(func() { internalAttributionSigner = previous })

	req := httptest.NewRequest(http.MethodPost, "https://api.external.example/v1/chat", nil)
	for _, name := range kkaiattribution.HeaderNames() {
		req.Header.Set(name, "forged")
	}
	req.Header.Set(kkaiattribution.LegacyTokenNameHeader, "forged-name")

	err = applyInternalAttributionHeaders(req, nil, nil)
	require.NoError(t, err)
	for _, name := range kkaiattribution.HeaderNames() {
		require.Empty(t, req.Header.Get(name))
	}
	require.Empty(t, req.Header.Get(kkaiattribution.LegacyTokenNameHeader))
}

func TestApplyInternalAttributionWSTTFT(t *testing.T) {
	signer, err := kkaiattribution.NewSigner([]string{"https://guard.internal.example"}, "0123456789abcdef0123456789abcdef")
	require.NoError(t, err)
	previous := internalAttributionSigner
	internalAttributionSigner = signer
	t.Cleanup(func() { internalAttributionSigner = previous })
	for _, tc := range []struct {
		url    string
		format types.RelayFormat
		want   string
	}{
		{"wss://guard.internal.example/v1/responses", types.RelayFormatOpenAIResponses, "1"},
		{"wss://guard.internal.example/v1/realtime", types.RelayFormatOpenAIRealtime, ""},
		{"wss://external.example/v1/responses", types.RelayFormatOpenAIResponses, ""},
	} {
		info := &relaycommon.RelayInfo{UserId: 42, TokenId: 77, RequestId: "req-ws", OriginModelName: "gpt-5", RelayFormat: tc.format}
		headers := make(http.Header)
		headers.Set(wsttft.Header, "client-override")
		headers.Set(kkaiattribution.WSInterruptHeader, "client-override")
		require.NoError(t, applyInternalAttributionHeadersForURL(headers, http.MethodGet, tc.url, "", nil, info))
		require.Equal(t, tc.want, headers.Get(wsttft.Header))
		require.Equal(t, tc.want, headers.Get(kkaiattribution.WSInterruptHeader))
	}
}

func TestConfirmedWSNotSent(t *testing.T) {
	const nonce = "0123456789abcdef0123456789abcdef"
	// Sub2API's v1 close reason for the second create, after a warmup.
	const proof = "kkai.ws.not-sent.v1:99abed06d8a621d84c5a81940aa3f5c55f4da5cbc7b2d228c1ce00ee730d8586"
	signer, err := kkaiattribution.NewSigner([]string{"https://gateway.example"}, "0123456789abcdef0123456789abcdef")
	require.NoError(t, err)
	previous := internalAttributionSigner
	t.Cleanup(func() { internalAttributionSigner = previous })
	internalAttributionSigner = signer
	closed := &websocket.CloseError{Code: websocket.CloseTryAgainLater, Text: proof}
	require.True(t, ConfirmedWSNotSent(closed, nonce, 2))
	require.False(t, ConfirmedWSNotSent(closed, nonce, 1))
	require.False(t, ConfirmedWSNotSent(closed, "1123456789abcdef0123456789abcdef", 2))
	require.False(t, ConfirmedWSNotSent(&websocket.CloseError{Code: websocket.CloseInternalServerErr, Text: proof}, nonce, 2))
	require.False(t, ConfirmedWSNotSent(&websocket.CloseError{Code: websocket.CloseTryAgainLater, Text: "busy"}, nonce, 2))
	internalAttributionSigner = nil
	require.False(t, ConfirmedWSNotSent(closed, nonce, 2))
}
