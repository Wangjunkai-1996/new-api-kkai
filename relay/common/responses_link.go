package common

import (
	"crypto/sha256"
	"encoding/hex"

	"github.com/google/uuid"
)

// ResponsesLink correlates the gateway-generated response header with its
// upstream attempt. Do not fall back to client IDs or provider request IDs.
func ResponsesLink(id string) string {
	if len(id) != 36 || uuid.Validate(id) != nil {
		return "unknown"
	}
	v := sha256.Sum256([]byte("responses-link-v1:" + id))
	return hex.EncodeToString(v[:16])
}
