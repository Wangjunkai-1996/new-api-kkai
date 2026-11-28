package service

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWalletRefundInvitationSourceIdentity(t *testing.T) {
	t.Setenv("WALLET_REFUND_INVITATIONS_SECRET", strings.Repeat("x", 32))
	t.Setenv("WALLET_REFUND_INVITATIONS_SECRET_FILE", "")
	for _, tt := range []struct {
		name, transaction, response string
		topup, replyTopup           int
		ok, send                    bool
	}{
		{"existing topup", "", `"topup_id":72`, 72, 72, true, true},
		{"verified redemption", "redemption:72", `"topup_id":0,"redemption_id":72`, 0, 0, true, true},
		{"old provider does not echo voucher", "redemption:72", `"topup_id":0`, 0, 0, false, true},
		{"missing topup echo", "redemption:72", `"redemption_id":72`, 0, 0, false, true},
		{"wrong redemption", "redemption:72", `"topup_id":0,"redemption_id":73`, 0, 0, false, true},
		{"colliding topup number", "redemption:72", `"topup_id":72,"redemption_id":72`, 0, 0, false, true},
		{"wrong source in topup reply", "", `"topup_id":72,"redemption_id":72`, 72, 72, false, true},
		{"ambiguous source", "redemption:72", "", 72, 0, false, false},
		{"opaque redemption key", "redemption:private-code", "", 0, 0, false, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				var body map[string]any
				if err := common.DecodeJson(r.Body, &body); err != nil {
					t.Error(err)
					return
				}
				assert.EqualValues(t, tt.replyTopup, body["topup_id"])
				if tt.transaction == "" {
					assert.NotContains(t, body, "redemption_id")
				} else {
					assert.EqualValues(t, 72, body["redemption_id"])
				}
				_, _ = w.Write([]byte(`{"state":"preview","kind":"none","user_id":2,"reward_version":"v1",` + tt.response + `}`))
			}))
			t.Cleanup(srv.Close)
			t.Setenv("WALLET_REFUND_INVITATIONS_URL", srv.URL)
			item := model.WalletRefundItem{SourceKind: "topup", TopUpID: tt.topup}
			if tt.transaction != "" {
				item.SourceKind, item.TransactionID = "redemption", tt.transaction
			}
			req := walletRefundInvitationSource(2, item)
			res, err := WalletRefundInvitation(t.Context(), "preview", "", req)
			if tt.ok {
				require.NoError(t, err)
				assert.Equal(t, req.RedemptionID, res.RedemptionID)
				assert.Equal(t, req.TopUpID, res.TopUpID)
			} else {
				require.Error(t, err)
				assert.Nil(t, res)
			}
			assert.Equal(t, tt.send, calls.Load() == 1)
		})
	}
}
