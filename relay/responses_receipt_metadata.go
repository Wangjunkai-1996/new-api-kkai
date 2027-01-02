package relay

import (
	"bytes"
	"strconv"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/new-api/common"
)

// Accept only redundant output positions and bounded Unix timestamps. A client rebuilding the history may omit those fields.
// Validate only the receipt copy. The original event, the history digest and
// the request sent upstream must stay byte-for-byte untouched.
func receiptOutputItem(raw common.RawMessage, index int) (common.RawMessage, bool) {
	if len(raw) > 1<<20 || (!bytes.Contains(raw, []byte(`"output_index"`)) &&
		!bytes.Contains(raw, []byte(`"created_at"`)) && !bytes.Contains(raw, []byte(`"completed_at"`))) {
		return raw, false
	}
	var item map[string]common.RawMessage
	if common.UnmarshalStrict(raw, &item) != nil {
		return raw, false
	}
	switch string(item["type"]) {
	case `"message"`, `"function_call"`, `"custom_tool_call"`:
	default:
		return raw, false
	}
	if pos := item["output_index"]; pos != nil && string(pos) != strconv.Itoa(index) {
		return raw, false
	}
	const maxUnixSecond = 253402300799 // End of year 9999, not a millisecond timestamp.
	var previous int64
	for _, key := range []string{"created_at", "completed_at"} {
		if field := item[key]; field != nil {
			value, err := strconv.ParseInt(string(field), 10, 64)
			if err != nil || value <= 0 || value < previous || value > maxUnixSecond {
				return raw, false
			}
			previous = value
		}
	}
	if item["output_index"] == nil && previous == 0 {
		return raw, false
	}
	delete(item, "output_index")
	delete(item, "created_at")
	delete(item, "completed_at")
	clean, err := common.Marshal(item)
	if err != nil {
		return raw, false
	}
	return clean, true
}

// The normal decoder accepts duplicate keys. Keep the no-extension path
// cheap and reject ambiguous tool metadata before it can certify delivery.
func unambiguousToolMetadata(raw []byte, decoded any) bool {
	item, _ := decoded.(map[string]any)
	_, meta := item["metadata"]
	_, provider := item["provider_metadata"]
	if !meta && !provider {
		return true
	}
	var fields map[string]common.RawMessage
	return len(raw) <= 1<<20 && common.UnmarshalStrict(raw, &fields) == nil
}

// Avoid a second scan of long inputs unless the rebuilt tail has metadata.
func validToolTail(raw []byte, tail []any, start int) bool {
	for _, value := range tail {
		item, _ := value.(map[string]any)
		_, meta := item["metadata"]
		_, provider := item["provider_metadata"]
		if !meta && !provider {
			continue
		}
		i := -start
		ojson.GetBytesNoCopy(raw, "@this").ForEach(func(_, item ojson.Result) bool {
			if i >= 0 && (i >= len(tail) || !unambiguousToolMetadata([]byte(item.Raw), tail[i])) {
				return false
			}
			i++
			return true
		})
		return i == len(tail)
	}
	return true
}
