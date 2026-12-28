package service

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/QuantumNous/new-api/common"
)

const cashoutLedgerMaxResponse = 2 << 20

var cashoutAccountID = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,96}$`)

type CashoutLedger struct {
	endpoint string
	secret   string
	client   *http.Client
}

type CashoutCommand struct {
	Action      string `json:"action"`
	UserID      int    `json:"userId"`
	Admin       bool   `json:"admin"`
	CashoutID   string `json:"cashoutId,omitempty"`
	OperationID string `json:"operationId,omitempty"`
	Payload     any    `json:"payload,omitempty"`
}

type CashoutError struct {
	Status int
	Code   string
}

func (e *CashoutError) Error() string { return e.Code }

var ErrCashoutUnavailable = errors.New("invitation cashout is unavailable")

func NewCashoutLedger() (*CashoutLedger, error) {
	endpoint, err := url.Parse(os.Getenv("INVITATION_CASHOUT_URL"))
	secret, keyErr := readMountedSecret("INVITATION_CASHOUT_SECRET")
	if err != nil || endpoint.Host == "" || (endpoint.Scheme != "http" && endpoint.Scheme != "https") || endpoint.User != nil || endpoint.ForceQuery || endpoint.RawQuery != "" || endpoint.Fragment != "" ||
		!strings.HasSuffix(endpoint.Path, "/api/internal/cashouts") || keyErr != nil || os.Getenv("INVITATION_CASHOUT_SECRET_FILE") != "" && os.Getenv("INVITATION_CASHOUT_SECRET") != "" || len(secret) < 32 || len(secret) > 4096 || strings.IndexFunc(secret, unicode.IsSpace) >= 0 || strings.ContainsRune(secret, 0) {
		return nil, ErrCashoutUnavailable
	}
	return &CashoutLedger{endpoint.String(), secret, &http.Client{Timeout: 9 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

func (l *CashoutLedger) Call(ctx context.Context, cmd CashoutCommand, out any) error {
	payload, err := common.Marshal(cmd)
	if err != nil {
		return ErrCashoutUnavailable
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, l.endpoint, bytes.NewReader(payload))
	if err != nil {
		return ErrCashoutUnavailable
	}
	// A retry gets a fresh transport nonce but keeps its business operation ID.
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return ErrCashoutUnavailable
	}
	nonce := hex.EncodeToString(random[:])
	timestamp := strconv.FormatInt(time.Now().Unix(), 10)
	mac := hmac.New(sha256.New, []byte(l.secret))
	mac.Write([]byte("newapi:invitations:cashouts:v1\n" + timestamp + "\n" + nonce + "\n"))
	mac.Write(payload)
	req.Header.Set("X-Cashout-Time", timestamp)
	req.Header.Set("X-Cashout-Nonce", nonce)
	req.Header.Set("X-Cashout-Signature", hex.EncodeToString(mac.Sum(nil)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := l.client.Do(req)
	if err != nil {
		return ErrCashoutUnavailable
	}
	defer resp.Body.Close()
	// The ledger is trusted, but a proxy or old version can send an unexpected
	// response. Expose only known business errors and never echo raw messages.
	switch resp.StatusCode {
	case http.StatusOK, http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound, http.StatusConflict, http.StatusUnprocessableEntity, http.StatusLocked, http.StatusTooManyRequests:
	default:
		return ErrCashoutUnavailable
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, cashoutLedgerMaxResponse+1))
	if err != nil || len(body) > cashoutLedgerMaxResponse {
		return ErrCashoutUnavailable
	}
	var wire struct {
		Success bool              `json:"success"`
		Code    string            `json:"code"`
		Data    common.RawMessage `json:"data"`
	}
	if common.Unmarshal(body, &wire) != nil {
		return ErrCashoutUnavailable
	}
	if resp.StatusCode != http.StatusOK {
		return &CashoutError{resp.StatusCode, publicCashoutCode(resp.StatusCode, wire.Code)}
	}
	if !wire.Success || len(wire.Data) == 0 || string(wire.Data) == "null" || out != nil && common.Unmarshal(wire.Data, out) != nil {
		return ErrCashoutUnavailable
	}
	return nil
}

func publicCashoutCode(status int, code string) string {
	switch code {
	case "FORBIDDEN", "NOT_FOUND", "INVALID_FIELD", "STALE_VERSION", "QUOTE_CHANGED", "DUPLICATE_TRANSACTION", "AMOUNT_MISMATCH",
		"IDEMPOTENCY_CONFLICT", "EVIDENCE_REQUIRED", "FUNDS_MAINTENANCE", "REFUND_PAUSED", "BELOW_MINIMUM", "LIMIT_EXCEEDED",
		"REQUEST_INTERVAL", "OPEN_CASHOUT", "CASHOUT_UNAVAILABLE", "STATE_CONFLICT", "CHANNEL_UNAVAILABLE", "PAYOUT_REVIEW_REQUIRED":
		return code
	}
	switch status {
	case http.StatusBadRequest:
		return "INVALID_FIELD"
	case http.StatusForbidden:
		return "FORBIDDEN"
	case http.StatusNotFound:
		return "NOT_FOUND"
	case http.StatusConflict:
		return "STALE_VERSION"
	case http.StatusUnprocessableEntity:
		return "EVIDENCE_REQUIRED"
	case http.StatusLocked:
		return "FUNDS_MAINTENANCE"
	case http.StatusTooManyRequests:
		return "LIMIT_REACHED"
	default:
		return "DEPENDENCY_UNAVAILABLE"
	}
}

func CashoutPayoutAccount(channel string) string {
	var key string
	switch channel {
	case "wechat":
		key = "INVITATION_CASHOUT_WECHAT_ACCOUNT"
	case "alipay":
		key = "INVITATION_CASHOUT_ALIPAY_ACCOUNT"
	default:
		return ""
	}
	value := os.Getenv(key)
	// The ledger scopes transaction IDs by channel and account. Keep existing
	// deployments in their original scope, and use one stable scope per
	// channel for manual payouts without a configured account.
	if value == "" {
		return channel
	}
	if !cashoutAccountID.MatchString(value) {
		return ""
	}
	return value
}
