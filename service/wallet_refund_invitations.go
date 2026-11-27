package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"time"
	"unicode"

	"github.com/QuantumNous/new-api/common"
)

var ErrWalletRefundInvitationConflict = errors.New("invitation refund evidence changed")

type WalletRefundInvitationRequest struct {
	UserID          int    `json:"user_id"`
	TopUpID         int    `json:"topup_id"`
	RewardVersion   string `json:"reward_version,omitempty"`
	DecisionVersion int64  `json:"decision_version,omitempty"`
	HeldQuota       int64  `json:"held_quota,string"`
	EligibleQuota   int64  `json:"eligible_quota,string"`
	EvidenceRef     string `json:"evidence_ref,omitempty"`
}

type WalletRefundInvitationResult struct {
	State               string `json:"state"`
	Kind                string `json:"kind"`
	OperationID         string `json:"operation_id"`
	UserID              int    `json:"user_id"`
	TopUpID             int    `json:"topup_id"`
	BeneficiaryID       int    `json:"beneficiary_id"`
	OriginalOperationID string `json:"original_operation_id"`
	RewardID            int64  `json:"reward_id"`
	RewardVersion       string `json:"reward_version"`
	EligibleQuota       int64  `json:"eligible_quota,string"`
	Reason              string `json:"reason"`
}

// WalletRefundInvitation calls the trusted Invitations ledger. Absence of a
// configured service or response is unknown evidence, never a zero reward.
func WalletRefundInvitation(ctx context.Context, action, operationID string, input WalletRefundInvitationRequest) (*WalletRefundInvitationResult, error) {
	endpoint, err := url.Parse(os.Getenv("WALLET_REFUND_INVITATIONS_URL"))
	secret := os.Getenv("WALLET_REFUND_INVITATIONS_SECRET")
	if file := os.Getenv("WALLET_REFUND_INVITATIONS_SECRET_FILE"); file != "" {
		if secret != "" || path.Dir(file) != "/run/secrets" || path.Clean(file) != file {
			return nil, errors.New("invalid invitation refund secret source")
		}
		data, err := os.ReadFile(file)
		if err != nil || len(data) > 4096 {
			return nil, errors.New("unavailable invitation refund secret file")
		}
		secret = strings.TrimSuffix(strings.TrimSuffix(string(data), "\n"), "\r")
	}
	if err != nil || endpoint.Host == "" || (endpoint.Scheme != "http" && endpoint.Scheme != "https") || endpoint.User != nil || endpoint.RawQuery != "" || endpoint.Fragment != "" || len(secret) < 32 || strings.IndexFunc(secret, unicode.IsSpace) >= 0 {
		return nil, errors.New("invitation refund service is not configured")
	}
	method := http.MethodPut
	switch action {
	case "preview":
		method = http.MethodPost
		endpoint = endpoint.JoinPath("preview")
	case "prepare", "commit", "release", "status":
		if len(operationID) == 0 || len(operationID) > 128 || strings.Trim(operationID, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-") != "" {
			return nil, errors.New("invalid invitation refund operation ID")
		}
		endpoint = endpoint.JoinPath(operationID)
		if action == "status" {
			method = http.MethodGet
		} else {
			endpoint = endpoint.JoinPath(action)
		}
	default:
		return nil, errors.New("invalid invitation refund action")
	}
	payload, err := common.Marshal(input)
	if err != nil {
		return nil, err
	}
	var body io.Reader
	if method != http.MethodGet {
		body = bytes.NewReader(payload)
	}
	request, err := http.NewRequestWithContext(ctx, method, endpoint.String(), body)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Authorization", "Bearer "+secret)
	request.Header.Set("Content-Type", "application/json")
	client := http.Client{Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusConflict {
		return nil, ErrWalletRefundInvitationConflict
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("invitation refund service returned HTTP %d", resp.StatusCode)
	}
	var result WalletRefundInvitationResult
	if err := common.DecodeJson(io.LimitReader(resp.Body, 32<<10), &result); err != nil {
		return nil, err
	}
	if result.UserID != input.UserID || result.TopUpID != input.TopUpID || (action != "preview" && result.OperationID != operationID) || result.RewardVersion == "" || result.EligibleQuota < 0 {
		return nil, errors.New("unexpected invitation refund response identity")
	}
	switch action {
	case "preview":
		if result.State != "preview" {
			return nil, errors.New("unexpected invitation refund preview state")
		}
	case "prepare":
		if result.State != "prepared" && result.State != "review" {
			return nil, errors.New("unexpected invitation refund prepare state")
		}
	case "commit":
		if result.State != "committed" {
			return nil, errors.New("unexpected invitation refund settlement state")
		}
	case "release":
		if result.State != "released" {
			return nil, errors.New("unexpected invitation refund release state")
		}
	}
	switch result.Kind {
	case "none", "unpaid", "sales", "review":
	case "wallet":
		if result.OriginalOperationID == "" || result.RewardID <= 0 || result.BeneficiaryID <= 0 || result.EligibleQuota <= 0 {
			return nil, errors.New("missing invitation payout evidence")
		}
	default:
		return nil, errors.New("unexpected invitation refund disposition")
	}
	return &result, nil
}
