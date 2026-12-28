package console_setting

import (
	"os"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func TestQualityAnnouncementOffline(t *testing.T) {
	raw, err := os.ReadFile("../../docs/kkai/gpt-quality-guarantee/development/materials/announcement.json")
	require.NoError(t, err)
	var draft map[string]any
	require.NoError(t, common.Unmarshal(raw, &draft))
	require.NotContains(t, draft, "publishDate")
	require.Equal(t, "kkai-gpt-quality-guarantee-v1", draft["notificationId"])
	require.NotEmpty(t, draft["title"])
	list := func(items ...map[string]any) string {
		b, err := common.Marshal(items)
		require.NoError(t, err)
		return string(b)
	}
	require.Error(t, ValidateConsoleSettings(list(draft), "Announcements"))
	// All publication times are synthetic. Never mutate console settings.
	at := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	old := map[string]any{"id": 9, "content": "existing", "publishDate": at.Add(-time.Hour).Format(time.RFC3339)}
	draft["publishDate"] = at.Format(time.RFC3339)
	require.Error(t, ValidateConsoleSettings(list(old, draft, draft), "Announcements"))
	merged := list(old, draft)
	require.NoError(t, ValidateConsoleSettings(merged, "Announcements"))
	require.Len(t, publishedAnnouncements(merged, at.Add(-time.Millisecond)), 1)
	items := publishedAnnouncements(merged, at)
	require.Len(t, items, 2)
	require.Equal(t, "existing", items[1]["content"])
	require.Equal(t, "notice:kkai-gpt-quality-guarantee-v1", items[0]["readKey"])
	until := at.AddDate(0, 0, 7)
	require.Equal(t, until.UnixMilli(), items[0]["popupUntil"])
	past := publishedAnnouncements(merged, until)
	require.Equal(t, items[0]["readKey"], past[0]["readKey"])
	require.NotContains(t, past[0], "popupUntil")
}
