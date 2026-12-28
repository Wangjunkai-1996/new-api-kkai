package common

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/pkg/qualitynotice"
	"github.com/stretchr/testify/require"
)

func TestQualityMailSMTP(t *testing.T) {
	withSMTPSettings(t)
	server := newFakeSMTPServerWithDataReply(t, false, "250 2.0.0 Queued")
	t.Cleanup(server.close)
	old := OptionMap
	OptionMap = map[string]string{"EmailProvider": "smtp"}
	t.Cleanup(func() { OptionMap = old })
	SMTPServer, SMTPPort = server.host, server.port
	SMTPAccount, SMTPToken, SMTPFrom = "", "", "sender@example.invalid"
	SMTPSSLEnabled, SMTPStartTLSEnabled = false, false
	token := strings.Repeat("a", 64)
	m, err := qualitynotice.LaunchMessage(token)
	require.NoError(t, err)
	require.NoError(t, SendNotificationEmail(m.Subject, "inbox@example.invalid", m.HTML))
	require.Len(t, server.messages, 1)
	raw := <-server.messages
	require.Contains(t, raw, "To: inbox@example.invalid")
	require.Contains(t, raw, "https://api.kkai.win/api/quality/unsubscribe#"+token)
	require.NotContains(t, raw, "{{")
}
