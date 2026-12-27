package console_setting

import (
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPublishedAnnouncements(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	raw := `[
		{"id":1,"content":"legacy","publishDate":"2026-12-01T10:00:00Z","popupUntil":0},
		{"notificationId":"1234567890abcdef","content":"new","publishDate":"2026-12-27T20:00:00+08:00","popupDays":7},
		{"notificationId":"1234567890abcdeg","content":"future","publishDate":"2026-12-27T12:00:01Z","popupDays":0},
		{"notificationId":"1234567890abcdeh","content":"expired","publishDate":"2026-12-26T12:00:00Z","popupDays":1},
		{"notificationId":"1234567890abcdei","content":"permanent","publishDate":"2026-12-23T12:00:00Z","popupDays":0}
	]`
	require.NoError(t, ValidateConsoleSettings(raw, "Announcements"))
	items := publishedAnnouncements(raw, now)
	require.Len(t, items, 4)
	assert.Equal(t, "notice:1234567890abcdef", items[0]["readKey"])
	assert.Equal(t, now.AddDate(0, 0, 7).UnixMilli(), items[0]["popupUntil"])
	assert.Equal(t, "expired", items[1]["content"])
	assert.NotContains(t, items[1], "popupUntil")
	assert.Equal(t, 0, items[2]["popupUntil"])
	assert.Equal(t, "id:1", items[3]["readKey"])
	assert.NotContains(t, items[3], "popupUntil")
	for _, invalid := range []string{
		strings.Replace(raw, "1234567890abcdef", "1234567890abcdeg", 1),
		strings.Replace(raw, "1234567890abcdef", "", 1),
		strings.Replace(raw, `"popupDays":7`, `"popupDays":4`, 1),
		strings.Replace(raw, `"popupDays":7`, `"popupDays":"7"`, 1),
		strings.Replace(raw, `"id":1`, `"title":"`+strings.Repeat("x", 81)+`"`, 1),
	} {
		assert.Error(t, ValidateConsoleSettings(invalid, "Announcements"))
	}
}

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
