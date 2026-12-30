package wsttft

import (
	"bytes"
	"strconv"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// Extract runs before any plugin or client forwarding, including idle frames.
// Strip the private field even when its value is unusable. Do not interpret
// lookalike keys nested in a tool result or embedded in model text.
func Extract(data []byte, field string) ([]byte, *int64) {
	if field == "" || !bytes.Contains(data, []byte(field)) {
		return data, nil
	}
	value := gjson.GetBytes(data, field)
	if !value.Exists() {
		return data, nil
	}
	original, err := sjson.DeleteBytes(data, field)
	if err != nil {
		return data, nil
	}
	ms, err := strconv.ParseInt(value.Raw, 10, 64)
	if err != nil || ms <= 0 {
		return original, nil
	}
	return original, &ms
}
