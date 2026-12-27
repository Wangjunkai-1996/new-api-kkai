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
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

var ErrWalletRefundInvitationConflict = errors.New("invitation refund evidence changed")

type WalletRefundInvitationRequest struct {
	UserID          int    `json:"user_id"`
	TopUpID         int    `json:"topup_id"`
	RedemptionID    int    `json:"redemption_id,omitempty"`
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
	RedemptionID        int    `json:"redemption_id,omitempty"`
	BeneficiaryID       int    `json:"beneficiary_id"`
	OriginalOperationID string `json:"original_operation_id"`
	RewardID            int64  `json:"reward_id"`
	RewardVersion       string `json:"reward_version"`
	EligibleQuota       int64  `json:"eligible_quota,string"`
	Reason              string `json:"reason"`
}

func walletRefundInvitationSource(userID int, i model.WalletRefundItem) WalletRefundInvitationRequest {
	input := WalletRefundInvitationRequest{UserID: userID, TopUpID: i.TopUpID}
	if i.SourceKind == "redemption" {
		input.TopUpID = 0
		suffix, ok := strings.CutPrefix(i.TransactionID, "redemption:")
		id, err := strconv.Atoi(suffix)
		if i.TopUpID == 0 && ok && err == nil && id > 0 && strconv.Itoa(id) == suffix {
			input.RedemptionID = id
		}
	}
	return input
}

// WalletRefundInvitation calls the trusted Invitations ledger. Absence of a
// configured service or response is unknown evidence, never a zero reward.
func WalletRefundInvitation(ctx context.Context, action, operationID string, input WalletRefundInvitationRequest) (*WalletRefundInvitationResult, error) {
	if input.UserID <= 0 || input.TopUpID < 0 || input.RedemptionID < 0 || (input.TopUpID == 0) == (input.RedemptionID == 0) {
		return nil, errors.New("invalid invitation refund source")
	}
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
	// A redemption reply must explicitly echo both IDs, including topup_id=0.
	wire := struct {
		*WalletRefundInvitationResult
		TopUpID *int `json:"topup_id"`
	}{WalletRefundInvitationResult: &result}
	if err := common.DecodeJson(io.LimitReader(resp.Body, 32<<10), &wire); err != nil {
		return nil, err
	}
	if wire.TopUpID == nil {
		return nil, errors.New("missing invitation refund source")
	}
	result.TopUpID = *wire.TopUpID
	if result.UserID != input.UserID || result.TopUpID != input.TopUpID || result.RedemptionID != input.RedemptionID || (action != "preview" && result.OperationID != operationID) || result.RewardVersion == "" || result.EligibleQuota < 0 {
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
	case "cash":
		// An external payout has no reversible wallet credit. Never treat missing
		// cashout evidence as a zero-reward reply.
		if input.TopUpID <= 0 || input.EligibleQuota != 0 || input.HeldQuota != 0 ||
			result.RewardID <= 0 || result.BeneficiaryID <= 0 || result.OriginalOperationID != "" || result.EligibleQuota != 0 {
			return nil, errors.New("invalid invitation cashout refund evidence")
		}
	case "wallet":
		if result.OriginalOperationID == "" || result.RewardID <= 0 || result.BeneficiaryID <= 0 || result.EligibleQuota <= 0 {
			return nil, errors.New("missing invitation payout evidence")
		}
	default:
		return nil, errors.New("unexpected invitation refund disposition")
	}
	return &result, nil
}
