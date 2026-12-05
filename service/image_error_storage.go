package service

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/types"
)

const imageErrorStoragePrefix = "image-error:v1:"

// StoredImageErrorMessage uses the existing 1024-character diagnostic column.
// Only locally validated descriptors may replace the ordinary diagnostic.
func StoredImageErrorMessage(d *types.ImageErrorDescription, fallback string) string {
	if !d.Valid() {
		return fallback
	}
	b, err := common.Marshal(d)
	if err != nil || len(imageErrorStoragePrefix)+len(b) > 1024 {
		return fallback
	}
	return imageErrorStoragePrefix + string(b)
}

func readStoredImageError(s string) *types.ImageErrorDescription {
	body, ok := strings.CutPrefix(s, imageErrorStoragePrefix)
	if !ok || len(s) > 1024 {
		return nil
	}
	var d types.ImageErrorDescription
	if common.UnmarshalStrict([]byte(body), &d) != nil || !d.Valid() || StoredImageErrorMessage(&d, "") != s {
		return nil
	}
	return &d
}
