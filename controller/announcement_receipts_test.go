package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/console_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestAnnouncementReceipts(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(&model.User{}))
	cs := console_setting.GetConsoleSetting()
	prevDB, redis, items := model.DB, common.RedisEnabled, cs.Announcements
	t.Cleanup(func() {
		model.DB, common.RedisEnabled, cs.Announcements = prevDB, redis, items
		require.NoError(t, sqlDB.Close())
	})
	model.DB, common.RedisEnabled = db, false
	cs.Announcements = `[{"id":1,"content":"a","publishDate":"2020-01-01T00:00:00Z"},{"id":2,"content":"b","publishDate":"2020-01-02T00:00:00Z"}]`
	require.NoError(t, db.Create(&model.User{Id: 7, Username: "reader", Setting: `{"language":"zh","custom":5}`}).Error)
	require.NoError(t, db.Create(&model.User{Id: 8, Username: "other", AffCode: "other"}).Error)
	request := func(tenant int64, user int, body string, want int) model.AnnouncementReceipts {
		t.Helper()
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		method := http.MethodGet
		if body != "" {
			method = http.MethodPut
		}
		c.Request = httptest.NewRequest(method, "/api/user/announcement-receipts", strings.NewReader(body))
		c.Set("id", user)
		common.SetContextKey(c, constant.ContextKeyTenantContext, model.TenantContext{TenantID: tenant})
		AnnouncementReceipts(c)
		require.Equal(t, want, w.Code, w.Body.String())
		var result struct {
			Data model.AnnouncementReceipts `json:"data"`
		}
		require.NoError(t, common.Unmarshal(w.Body.Bytes(), &result))
		return result.Data
	}
	body := `{"userId":7,"changes":{"id:1":{"read":true},"id:2":{"snoozedUntil":42},"unknown":{"read":true}}}`
	request(2, 7, body, http.StatusForbidden)
	request(0, 8, body, http.StatusBadRequest)
	request(0, 7, `{"userId":7,"changes":{}}`, http.StatusBadRequest)
	request(0, 7, `{"userId":7,"changes":{"id:1":{"read":"yes"}}}`, http.StatusBadRequest)
	assert.Empty(t, request(0, 8, "", 200))
	expected := model.AnnouncementReceipts{"id:1": {Read: true}, "id:2": {SnoozedUntil: 42}}
	assert.Equal(t, expected, request(0, 7, body, 200))
	assert.Equal(t, expected, request(0, 7, body, 200))
	var user model.User
	require.NoError(t, db.First(&user, 7).Error)
	assert.Contains(t, user.Setting, `"custom":5`)
	assert.Equal(t, "zh", user.GetSetting().Language)
	require.NoError(t, model.UpdateUserSetting(7, dto.UserSetting{Language: "en"}))
	assert.Equal(t, expected, request(0, 7, "", 200))
	changed := request(0, 7, `{"userId":7,"changes":{"id:2":{"read":true},"id:1":{"dismissed":true}}}`, 200)
	assert.Equal(t, model.AnnouncementReceipts{"id:1": {Read: true}, "id:2": {Read: true}}, changed)
	assert.Equal(t, changed, request(0, 7, "", 200))
	until := time.Now().Add(24 * time.Hour).UnixMilli()
	deferred := request(0, 8, `{"userId":8,"changes":{"id:2":{"snoozedUntil":9223372036854775807}}}`, 200)
	assert.GreaterOrEqual(t, deferred["id:2"].SnoozedUntil, until)
	assert.LessOrEqual(t, deferred["id:2"].SnoozedUntil, time.Now().Add(24*time.Hour).UnixMilli())
	assert.Equal(t, deferred, request(0, 8, `{"userId":8,"changes":{"id:2":{"snoozedUntil":42}}}`, 200))
	cs.Announcements = `[{"notificationId":"1234567890abcdef","content":"new","publishDate":"2020-01-03T00:00:00Z","popupDays":0}]`
	assert.Equal(t, model.AnnouncementReceipts{"notice:1234567890abcdef": {Read: true}},
		request(0, 7, `{"userId":7,"changes":{"notice:1234567890abcdef":{"read":true}}}`, 200))
}
