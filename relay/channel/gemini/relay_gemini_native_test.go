package gemini

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNativeGeminiResponseStripsPlaceholderSignature(t *testing.T) {
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })

	t.Run("stream preserves signed frame and delivers STOP", func(t *testing.T) {
		const first = `{"candidates":[{"content":{"role":"model","parts":[{"text":"OK","thoughtSignature":"c2ln"}]},"index":0}]}`
		const terminal = `{"candidates":[{"content":{"role":"model","parts":[{"text":"","thoughtSignature":"skip_thought_signature_validator"}]},` +
			`"index":0,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":1,"totalTokenCount":11},"responseId":"test"}`
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-test:streamGenerateContent", nil)
		info := &relaycommon.RelayInfo{
			IsStream:    true,
			DisablePing: true,
			ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gemini-test"},
		}
		body := "data: " + first + "\n\ndata: " + terminal + "\n\n"
		usage, apiErr := GeminiTextGenerationStreamHandler(c, info, &http.Response{Body: io.NopCloser(strings.NewReader(body))})
		require.Nil(t, apiErr)
		require.NotNil(t, usage)
		assert.Equal(t, 11, usage.TotalTokens)
		assert.Equal(t, 2, info.SendResponseCount)
		frames := strings.Split(strings.TrimSuffix(w.Body.String(), "\n\n"), "\n\n")
		require.Len(t, frames, 2)
		assert.Equal(t, "data: "+first, frames[0])
		require.True(t, strings.HasPrefix(frames[1], "data: "))
		assert.JSONEq(t, `{
			"candidates":[{"content":{"role":"model","parts":[{"text":""}]},"index":0,"finishReason":"STOP"}],
			"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":1,"totalTokenCount":11},"responseId":"test"
		}`, strings.TrimPrefix(frames[1], "data: "))
	})

	t.Run("JSON preserves tool arguments and other candidates", func(t *testing.T) {
		const multi = `{
			"candidates":[
				{"index":1,"content":{"parts":[
					{"text":"skip_thought_signature_validator","thoughtSignature":"c2ln"},
					{"functionCall":{"name":"test","args":{"thoughtSignature":"skip_thought_signature_validator"}},"thoughtSignature":"skip_thought_signature_validator"}
				]}},
				{"index":0,"content":{"parts":[{"thoughtSignature":"skip_thought_signature_validator","text":"OK","extra":false}]}}
			],
			"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":1,"totalTokenCount":11}
		}`
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-test:generateContent", nil)
		info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gemini-test"}}
		usage, apiErr := GeminiTextGenerationHandler(c, info, &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(multi))})
		require.Nil(t, apiErr)
		require.NotNil(t, usage)
		assert.Equal(t, 11, usage.TotalTokens)
		assert.Equal(t, strconv.Itoa(w.Body.Len()), w.Header().Get("Content-Length"))
		assert.JSONEq(t, `{
			"candidates":[
				{"index":1,"content":{"parts":[
					{"text":"skip_thought_signature_validator","thoughtSignature":"c2ln"},
					{"functionCall":{"name":"test","args":{"thoughtSignature":"skip_thought_signature_validator"}}}
				]}},
				{"index":0,"content":{"parts":[{"text":"OK","extra":false}]}}
			],
			"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":1,"totalTokenCount":11}
		}`, w.Body.String())
	})
}
