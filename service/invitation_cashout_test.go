package service

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCashoutLedgerBindsActorAndRetryToExactBody(t *testing.T) {
	secret := strings.Repeat("x", 32)
	seen := make(chan string, 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if !assert.NoError(t, err) {
			w.WriteHeader(400)
			return
		}
		assert.Empty(t, r.Header.Get("Authorization"))
		ts, nonce := r.Header.Get("X-Cashout-Time"), r.Header.Get("X-Cashout-Nonce")
		assert.Len(t, nonce, 32)
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write([]byte("newapi:invitations:cashouts:v1\n" + ts + "\n" + nonce + "\n"))
		mac.Write(body)
		assert.Equal(t, hex.EncodeToString(mac.Sum(nil)), r.Header.Get("X-Cashout-Signature"))
		assert.JSONEq(t, `{"action":"withdraw","userId":11,"admin":false,"cashoutId":"TX","operationId":"same","payload":{"expectedVersion":1}}`, string(body))
		seen <- nonce
		w.WriteHeader(409)
		_, _ = w.Write([]byte(`{"success":false,"code":"private diagnostics","message":"internal"}`))
	}))
	defer srv.Close()
	t.Setenv("INVITATION_CASHOUT_SECRET_FILE", "")
	t.Setenv("INVITATION_CASHOUT_SECRET", secret)
	t.Setenv("INVITATION_CASHOUT_URL", srv.URL+"/api/internal/cashouts")
	l, err := NewCashoutLedger()
	require.NoError(t, err)
	cmd := CashoutCommand{Action: "withdraw", UserID: 11, OperationID: "same", CashoutID: "TX", Payload: map[string]int{"expectedVersion": 1}}
	for range 2 {
		err := l.Call(t.Context(), cmd, nil)
		var remote *CashoutError
		require.ErrorAs(t, err, &remote)
		assert.Equal(t, 409, remote.Status)
		assert.Equal(t, "STALE_VERSION", remote.Code)
	}
	require.Len(t, seen, 2)
	assert.NotEqual(t, <-seen, <-seen)
}

func TestCashoutVerificationRejectsOtherOperations(t *testing.T) {
	digest := strings.Repeat("a", 64)
	var bindings []string
	for _, action := range []string{"claim", "settle", "republish", "close-unpaid", "approve", "refund", ""} {
		raw, err := common.Marshal(CashoutVerificationContext{Action: action, Digest: digest})
		require.NoError(t, err)
		b, err := BindVerificationOperation(VerificationOperation{Scope: VerificationScopeAdminInvitationCashout, Context: raw})
		switch action {
		case "claim", "settle", "republish", "close-unpaid":
			require.NoError(t, err)
			assert.NotContains(t, bindings, b.ContextHash)
			bindings = append(bindings, b.ContextHash)
		default:
			assert.ErrorIs(t, err, ErrVerificationContextInvalid)
		}
	}
	for _, raw := range []string{`{"action":"settle","digest":"f"}`, `{"action":"claim","digest":"` + digest + `","amount":42}`} {
		_, err := BindVerificationOperation(VerificationOperation{Scope: VerificationScopeAdminInvitationCashout, Context: []byte(raw)})
		require.ErrorIs(t, err, ErrVerificationContextInvalid)
	}
}

func TestCashoutRefundRequiresZeroWalletImpact(t *testing.T) {
	t.Setenv("WALLET_REFUND_INVITATIONS_SECRET", strings.Repeat("x", 32))
	t.Setenv("WALLET_REFUND_INVITATIONS_SECRET_FILE", "")
	for _, tc := range []struct {
		name                string
		invalid             bool
		redemption          bool
		original            string
		held, eligible      int64
		reward, beneficiary int
		amount              string
	}{
		{name: "cash", reward: 71, beneficiary: 11, amount: "0"},
		{name: "missing beneficiary", invalid: true, reward: 71, amount: "0"},
		{name: "missing reward", invalid: true, beneficiary: 11, amount: "0"},
		{name: "claimed credit", invalid: true, reward: 71, beneficiary: 11, amount: "1"},
		{name: "held credit", invalid: true, reward: 71, beneficiary: 11, amount: "0", held: 2},
		{name: "eligible credit", invalid: true, reward: 71, beneficiary: 11, amount: "0", eligible: 1},
		{name: "wallet operation", invalid: true, reward: 71, beneficiary: 11, amount: "0", original: "wallet-1"},
		{name: "redemption", invalid: true, reward: 71, beneficiary: 11, amount: "0", redemption: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := WalletRefundInvitationRequest{TopUpID: 901, UserID: 12, HeldQuota: tc.held, EligibleQuota: tc.eligible}
			if tc.redemption {
				input.TopUpID, input.RedemptionID = 0, 901
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				raw, e := common.Marshal(map[string]any{
					"kind": "cash", "state": "preview", "user_id": input.UserID,
					"topup_id": input.TopUpID, "redemption_id": input.RedemptionID,
					"reward_id": tc.reward, "beneficiary_id": tc.beneficiary, "reward_version": "v1",
					"original_operation_id": tc.original, "eligible_quota": tc.amount,
				})
				assert.NoError(t, e)
				_, _ = w.Write(raw)
			}))
			defer srv.Close()
			t.Setenv("WALLET_REFUND_INVITATIONS_URL", srv.URL)
			result, err := WalletRefundInvitation(t.Context(), "preview", "", input)
			if tc.invalid {
				require.Error(t, err)
				assert.Nil(t, result)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, "cash", result.Kind)
			assert.Zero(t, result.EligibleQuota)
		})
	}
}

func TestCashoutManualPayoutDefaults(t *testing.T) {
	t.Setenv("INVITATION_CASHOUT_WECHAT_ACCOUNT", "")
	t.Setenv("INVITATION_CASHOUT_ALIPAY_ACCOUNT", "")
	wechat, alipay := CashoutPayoutAccount("wechat"), CashoutPayoutAccount("alipay")
	require.NotEmpty(t, wechat)
	require.NotEmpty(t, alipay)
	assert.NotEqual(t, wechat, alipay)
	assert.Empty(t, CashoutPayoutAccount("unknown"))
	t.Setenv("INVITATION_CASHOUT_WECHAT_ACCOUNT", "finance-a")
	assert.Equal(t, "finance-a", CashoutPayoutAccount("wechat"))
	assert.Equal(t, alipay, CashoutPayoutAccount("alipay"))
	t.Setenv("INVITATION_CASHOUT_WECHAT_ACCOUNT", "invalid alias")
	assert.Empty(t, CashoutPayoutAccount("wechat"))
}

func TestCashoutProfileRetentionDays(t *testing.T) {
	for setting, want := range map[string]int{"": 30, "90": 90, "0": 0, "36501": 0, "invalid": 0} {
		t.Setenv("KKAI_CASHOUT_PROFILE_RETENTION_DAYS", setting)
		days, err := CashoutProfileRetentionDays()
		if want == 0 {
			require.ErrorIs(t, err, ErrCashoutAssetInvalid)
		} else {
			require.NoError(t, err)
		}
		assert.Equal(t, want, days)
	}
}
