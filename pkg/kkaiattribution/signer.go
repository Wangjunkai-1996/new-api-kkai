package kkaiattribution

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type Signer struct {
	origins originSet
	secret  []byte
	now     func() time.Time
	nonce   func() (string, error)
}

func NewSigner(allowedOrigins []string, secret string) (*Signer, error) {
	origins, err := newOriginSet(allowedOrigins)
	if err != nil || len(secret) < 32 {
		return nil, ErrInvalidConfiguration
	}
	return &Signer{origins: origins, secret: []byte(secret), now: time.Now, nonce: randomNonce}, nil
}

func (s *Signer) ApplyRequest(req *http.Request, claims Claims) (bool, error) {
	if req == nil || req.URL == nil {
		return false, ErrInvalidEnvelope
	}
	return s.Apply(req.Header, req.Method, req.URL.String(), req.Host, claims)
}

func (s *Signer) Apply(headers http.Header, method string, rawURL string, authority string, claims Claims) (bool, error) {
	Strip(headers)
	if s == nil {
		return false, nil
	}
	target, allowed := s.origins.match(rawURL)
	if !allowed {
		return false, nil
	}
	if authority != "" && !sameAuthority(target.origin, authority) {
		return false, ErrOriginNotAllowed
	}
	if headers == nil || validateClaims(claims) != nil {
		return false, ErrInvalidEnvelope
	}
	method = strings.ToUpper(strings.TrimSpace(method))
	if !validHeaderText(method, 32) {
		return false, ErrInvalidEnvelope
	}
	nonce, err := s.nonce()
	if err != nil || !validNonce(nonce) {
		return false, ErrInvalidEnvelope
	}
	timestamp := strconv.FormatInt(s.now().Unix(), 10)
	signature := hex.EncodeToString(envelopeMAC(s.secret, method, target, timestamp, nonce, claims))

	headers.Set(RequestIDHeader, claims.RequestID)
	headers.Set(UserIDHeader, strconv.Itoa(claims.UserID))
	headers.Set(TokenIDHeader, strconv.Itoa(claims.TokenID))
	headers.Set(ChannelIDHeader, strconv.Itoa(claims.ChannelID))
	headers.Set(MultiKeyIndexHeader, strconv.Itoa(claims.MultiKeyIndex))
	headers.Set(ModelHeader, claims.Model)
	headers.Set(SourceHeader, claims.Source)
	headers.Set(VersionHeader, attributionVersion)
	headers.Set(TimestampHeader, timestamp)
	headers.Set(NonceHeader, nonce)
	headers.Set(SignatureHeader, signature)
	return true, nil
}

func randomNonce() (string, error) {
	value := make([]byte, 16)
	if _, err := rand.Read(value); err != nil {
		return "", err
	}
	return hex.EncodeToString(value), nil
}

// VerifyWSNotSent checks the private refusal of one create on a signed
// handshake. The nonce is unique per connection, not per conversation.
func (s *Signer) VerifyWSNotSent(nonce string, turn int, reason string) bool {
	if s == nil || !validNonce(nonce) || turn <= 0 {
		return false
	}
	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte("kkai.ws.not-sent.v1\n" + nonce + "\n" + strconv.Itoa(turn)))
	want := "kkai.ws.not-sent.v1:" + hex.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(want), []byte(reason))
}

// A negative acknowledgement covers one signed POST. Exact bytes deliberately
// exclude any extensions, including usage, output or a different refusal.
const ResponsesRefusalHeader = "X-Kkai-Responses-Refusal"
const ResponsesRefusalBody = `{"error":{"type":"continuation_error","code":"continuation_requires_original_binding","message":"Keep your tool results and resume the original session later. Do not rerun tools."}}`

func (s *Signer) VerifyResponsesRefusal(nonce, proof string) bool {
	if s == nil || !validNonce(nonce) || len(proof) != sha256.Size*2 {
		return false
	}
	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte("kkai.responses.refusal.v1\n" + nonce + "\n400\n" + ResponsesRefusalBody))
	return hmac.Equal([]byte(hex.EncodeToString(mac.Sum(nil))), []byte(proof))
}
