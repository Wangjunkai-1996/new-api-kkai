package relay

import (
	"bytes"
	"errors"
	"strings"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
)

// Only forward the control schema. In particular, an interrupt cannot supply
// input, tool results, a different model or a replacement request.
func parseResponsesWSInterrupt(body []byte, streamID string) (responsesWSControl, error) {
	var command struct {
		Type       string `json:"type"`
		ResponseID string `json:"response_id"`
		Mode       string `json:"mode,omitempty"`
		StreamID   string `json:"stream_id,omitempty"`
	}
	if len(body) > 4096 || common.Unmarshal(body, &command) != nil || command.Type != "response.interrupt" ||
		len(command.ResponseID) > 256 || strings.TrimSpace(command.ResponseID) == "" ||
		(command.Mode != "" && command.Mode != "discard_partial_items") {
		return responsesWSControl{}, errors.New("invalid response.interrupt target or mode")
	}
	command.StreamID = streamID
	data, err := common.Marshal(command)
	return responsesWSControl{body: data, streamID: streamID, interruptID: command.ResponseID}, err
}

func extractWSInterruptCapability(body []byte, field string) ([]byte, bool) {
	if field == "" || !bytes.Contains(body, []byte(field)) {
		return body, false
	}
	doc := ojson.NewDoc(body)
	enabled := doc.Get(field).Raw == "true"
	if err := relaycommon.DeleteJSONMember(doc, field); err != nil {
		return body, false
	}
	return doc.Bytes(), enabled
}

// response.cancelled does not release Codex's steering wait. An explicitly
// targeted cancellation with a usage receipt is an interrupted, incomplete
// answer. Keep the upstream output and ID for previous_response_id.
func interruptedResponseTerminal(body []byte, responseID string) ([]byte, bool) {
	doc := ojson.NewDoc(body)
	status := doc.Get("response.status").Str
	if responseID == "" || doc.Get("response.id").Str != responseID || doc.Get("response.error").Type != ojson.Null ||
		doc.Get("error").Type != ojson.Null || !service.HasReportedResponsesUsage(doc.Get("response.usage")) {
		return nil, false
	}
	if doc.Get("type").Str == "response.incomplete" {
		return body, status == "incomplete" && doc.Get("response.incomplete_details.reason").Str == "interrupted"
	}
	if status != "cancelled" && status != "canceled" {
		return nil, false
	}
	if doc.Set("type", "response.incomplete") != nil || doc.Set("response.status", "incomplete") != nil ||
		doc.Set("response.incomplete_details.reason", "interrupted") != nil {
		return nil, false
	}
	return doc.Bytes(), true
}
