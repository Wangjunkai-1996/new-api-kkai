package console_setting

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAnnouncementImages(t *testing.T) {
	path := "/api/notice/images/" + strings.Repeat("a", 64) + ".jpg"
	item := map[string]any{"content": strings.Repeat("字", 500), "publishDate": "2026-12-26T08:30:00Z"}
	for _, tc := range []struct {
		images any
		valid  bool
	}{
		{nil, true},
		{[]string{path, path, path}, true},
		{[]string{path, path, path, path}, false},
		{[]string{"https://example.com" + path}, false},
		{[]string{path + "?x"}, false},
		{[]int{1}, false},
		{path, false},
	} {
		if tc.images != nil {
			item["images"] = tc.images
		}
		data, err := common.Marshal([]any{item})
		require.NoError(t, err)
		err = ValidateConsoleSettings(string(data), "Announcements")
		if tc.valid {
			assert.NoError(t, err)
		} else {
			assert.Error(t, err)
		}
	}
}
