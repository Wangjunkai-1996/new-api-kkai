package service

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWalletRefundProofBindsPersonQuoteAndNormalizedReason(t *testing.T) {
	reason, err := RefundReason(" \t客户\r\n退款\n")
	require.NoError(t, err)
	digest := sha256.Sum256([]byte(reason))
	const expectedReason = "9d6449699c308c34619a17751b2e929b7129c733b2108ceea055806dd0cbfba0"
	assert.Equal(t, expectedReason, hex.EncodeToString(digest[:]))
	original := AdminUserRefundContext{UserID: 2, QuoteDigest: strings.Repeat("a", 64), ReasonDigest: expectedReason}
	bind := func(ctx any) (VerificationBinding, error) {
		raw, err := common.Marshal(ctx)
		require.NoError(t, err)
		return BindVerificationOperation(VerificationOperation{Scope: VerificationScopeAdminUserRefund, Context: raw})
	}
	baseline, err := bind(original)
	require.NoError(t, err)
	for _, ctx := range []AdminUserRefundContext{
		{UserID: 3, QuoteDigest: original.QuoteDigest, ReasonDigest: original.ReasonDigest},
		{UserID: 2, QuoteDigest: strings.Repeat("b", 64), ReasonDigest: original.ReasonDigest},
		{UserID: 2, QuoteDigest: original.QuoteDigest, ReasonDigest: strings.Repeat("c", 64)},
	} {
		changed, err := bind(ctx)
		require.NoError(t, err)
		assert.NotEqual(t, baseline.ContextHash, changed.ContextHash)
	}
	for _, ctx := range []any{
		AdminUserRefundContext{UserID: 2, QuoteDigest: strings.ToUpper(original.QuoteDigest), ReasonDigest: original.ReasonDigest},
		map[string]any{"quote_digest": original.QuoteDigest, "user_id": 2},
		map[string]any{"quote_digest": original.QuoteDigest, "user_id": 2, "reason_digest": expectedReason, "amount": 100},
	} {
		_, err := bind(ctx)
		assert.ErrorIs(t, err, ErrVerificationContextInvalid)
	}
}
