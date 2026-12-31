package channel

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"

	commonpkg "github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/kkaiattribution"
	"github.com/QuantumNous/new-api/pkg/wsttft"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
)

var internalAttributionSigner *kkaiattribution.Signer

type signedResponsesPOST struct{}

func InitInternalAttribution() error {
	signer, err := kkaiattribution.NewSignerFromEnvironment()
	if err != nil {
		internalAttributionSigner = nil
		return err
	}
	internalAttributionSigner = signer
	return nil
}

func applyInternalAttributionHeaders(req *http.Request, c *gin.Context, info *relaycommon.RelayInfo) error {
	if req == nil {
		return kkaiattribution.ErrInvalidEnvelope
	}
	applied, err := internalAttributionSigner.ApplyRequest(req, internalAttributionClaims(c, info))
	if applied {
		if req.Method == http.MethodPost && info != nil && info.ResponsesRetryGuard && info.RelayFormat == types.RelayFormatOpenAIResponses {
			// Never trust a nonce copied from inbound headers or a channel override.
			*req = *req.WithContext(context.WithValue(req.Context(), signedResponsesPOST{}, req.Header.Get(kkaiattribution.NonceHeader)))
		}
		req.Header.Del("X-Session-Id")
		if sessionID := service.KKAIPolicyClientSessionID(c); sessionID != "" {
			req.Header.Set("X-Session-Id", sessionID)
		}
	}
	return err
}

func confirmedResponsesRefusal(req *http.Request, resp *http.Response) bool {
	if resp.StatusCode != http.StatusBadRequest || resp.Body == nil || len(resp.Header.Values(kkaiattribution.ResponsesRefusalHeader)) != 1 {
		return false
	}
	nonce, _ := req.Context().Value(signedResponsesPOST{}).(string)
	if nonce != req.Header.Get(kkaiattribution.NonceHeader) || !internalAttributionSigner.VerifyResponsesRefusal(nonce, resp.Header.Get(kkaiattribution.ResponsesRefusalHeader)) {
		return false
	}
	original := resp.Body
	data, err := io.ReadAll(io.LimitReader(original, int64(len(kkaiattribution.ResponsesRefusalBody)+1)))
	resp.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(data), original), original}
	return err == nil && string(data) == kkaiattribution.ResponsesRefusalBody
}

func applyInternalAttributionHeadersForURL(
	headers http.Header,
	method string,
	upstreamURL string,
	authority string,
	c *gin.Context,
	info *relaycommon.RelayInfo,
) error {
	headers.Del(wsttft.Header)
	headers.Del(kkaiattribution.WSInterruptHeader)
	applied, err := internalAttributionSigner.Apply(headers, method, upstreamURL, authority, internalAttributionClaims(c, info))
	if !applied && err == nil && strings.HasPrefix(upstreamURL, "wss://") {
		applied, err = internalAttributionSigner.Apply(headers, method, "https://"+strings.TrimPrefix(upstreamURL, "wss://"), authority, internalAttributionClaims(c, info))
	} else if !applied && err == nil && strings.HasPrefix(upstreamURL, "ws://") {
		applied, err = internalAttributionSigner.Apply(headers, method, "http://"+strings.TrimPrefix(upstreamURL, "ws://"), authority, internalAttributionClaims(c, info))
	}
	if applied {
		if method == http.MethodGet && info != nil && info.RelayFormat == types.RelayFormatOpenAIResponses {
			headers.Set(wsttft.Header, "1")
			headers.Set(kkaiattribution.WSInterruptHeader, "1")
		}
		headers.Del("X-Session-Id")
		if sessionID := service.KKAIPolicyClientSessionID(c); sessionID != "" {
			headers.Set("X-Session-Id", sessionID)
		}
	}
	return err
}

func internalAttributionClaims(c *gin.Context, info *relaycommon.RelayInfo) kkaiattribution.Claims {
	claims := kkaiattribution.Claims{
		RequestID: attributionRequestID(c, info),
		Model:     attributionModel(c, info),
		Source:    "new-api",
	}
	if info != nil {
		claims.UserID = info.UserId
		claims.TokenID = info.TokenId
		if info.ChannelMeta != nil {
			claims.ChannelID = info.ChannelId
			claims.MultiKeyIndex = info.ChannelMultiKeyIndex
		}
	}

	claims.UserID = attributionContextInt(c, constant.ContextKeyUserId, claims.UserID)
	claims.TokenID = attributionContextInt(c, constant.ContextKeyTokenId, claims.TokenID)
	claims.ChannelID = attributionContextInt(c, constant.ContextKeyChannelId, claims.ChannelID)
	claims.MultiKeyIndex = attributionContextInt(c, constant.ContextKeyChannelMultiKeyIndex, claims.MultiKeyIndex)
	return claims
}

func attributionRequestID(c *gin.Context, info *relaycommon.RelayInfo) string {
	if c != nil {
		if requestID := c.GetString(commonpkg.RequestIdKey); requestID != "" {
			return requestID
		}
	}
	if info == nil {
		return ""
	}
	return info.RequestId
}

func attributionModel(c *gin.Context, info *relaycommon.RelayInfo) string {
	if c != nil {
		if model := commonpkg.GetContextKeyString(c, constant.ContextKeyOriginalModel); model != "" {
			return model
		}
	}
	if info == nil {
		return ""
	}
	if info.OriginModelName != "" {
		return info.OriginModelName
	}
	if info.ChannelMeta != nil {
		return info.UpstreamModelName
	}
	return ""
}

func attributionContextInt(c *gin.Context, key constant.ContextKey, fallback int) int {
	if c != nil {
		if _, exists := commonpkg.GetContextKey(c, key); exists {
			return commonpkg.GetContextKeyInt(c, key)
		}
	}
	return fallback
}
