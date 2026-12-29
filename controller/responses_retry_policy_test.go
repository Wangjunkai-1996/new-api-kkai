package controller

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	pluginruntime "github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/relay"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResponsesDispatchedWalletStopsChannelRetry(t *testing.T) {
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	apiErr := types.NewErrorWithStatusCode(errors.New("upstream timeout"), types.ErrorCodeChannelResponseTimeExceeded, http.StatusGatewayTimeout)
	info := &relaycommon.RelayInfo{ResponsesRetryGuard: true}
	require.Equal(t, "retry", decideRelayRetry(ctx, info, apiErr, 2).Action)
	info.ResponsesPossiblySent = true
	assert.Equal(t, "stop", decideRelayRetry(ctx, info, apiErr, 2).Action)
}

func TestResponsesTaskBridgeCannotResubmitActiveStep(t *testing.T) {
	redisEnabled := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = redisEnabled })
	const protocol = "openai_responses"
	const body = `{"model":"m","input":"hello","client_metadata":{"session_id":"s","thread_id":"t","turn_id":"1"}}`
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(body))
	c.Set("id", 71)
	c.Set("token_id", 17)
	c.Set("resolved_task_model", "m")
	c.Set(pluginruntime.ContextKeyProtocolRequest, pluginruntime.ProtocolRequestContext{
		RouteRequestContext: pluginruntime.RouteRequestContext{BodyText: []byte(body)}, Protocol: protocol, Model: "m",
	})
	pinned := pluginruntime.PinnedEndpoint{Protocol: protocol, Plugin: &pluginruntime.LoadedPlugin{Meta: pluginruntime.Meta{
		Key: "synthetic", Protocols: []pluginruntime.ProtocolClaim{{Name: protocol, Supports: []string{"sync"}}},
	}}}
	// A local failure, such as insufficient balance before task dispatch,
	// must leave this same step available for the next attempt.
	beforeDispatch := pluginProtocolBridgeDeps{submit: func(*gin.Context, *relaycommon.RelayInfo) (*taskSubmissionOutcome, *dto.TaskError) {
		return nil, &dto.TaskError{LocalError: true, StatusCode: http.StatusForbidden, Code: "insufficient_quota", Message: "insufficient quota"}
	}}
	serveTaskPluginProtocol(c, pinned, beforeDispatch)
	require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	retryWriter := httptest.NewRecorder()
	retry, _ := gin.CreateTestContext(retryWriter)
	retry.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(body))
	retry.Keys = c.Keys
	finish, apiErr := relay.BeginResponsesHTTP(c, &relaycommon.RelayInfo{}, nil, []byte(body))
	require.Nil(t, apiErr)
	require.NotNil(t, finish)
	defer finish()
	deps := pluginProtocolBridgeDeps{submit: func(*gin.Context, *relaycommon.RelayInfo) (*taskSubmissionOutcome, *dto.TaskError) {
		t.Fatal("duplicate reached task submission")
		return nil, nil
	}}
	serveTaskPluginProtocol(retry, pinned, deps)
	assert.Equal(t, http.StatusConflict, retryWriter.Code, retryWriter.Body.String())
	assert.Contains(t, retryWriter.Body.String(), "duplicate response.create")
}
