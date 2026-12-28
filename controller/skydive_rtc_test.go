package controller

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestSkydiveRTCLocal(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("GET", "/config", nil)
	c.Request.RemoteAddr = "127.0.0.1:12345"
	for _, k := range []string{"KKAI_SKYDIVE_RTC_LOCAL", common.NodeRoleEnvironmentVariable, "NODE_TYPE", "NEWAPI_SKYDIVE_SERVICE_KEY_FILE"} {
		t.Setenv(k, "")
	}
	c.Request.Header.Set("X-KKAI-Client", skyRTCProfile)
	require.False(t, skyRTCAllowed(c))
	t.Setenv("KKAI_SKYDIVE_RTC_LOCAL", "1")
	require.Equal(t, common.SchemaManagementMode == common.SchemaManagementRuntime, skyRTCAllowed(c))
	c.Request.RemoteAddr = "192.0.2.1:12345"
	c.Request.Header.Set("X-Forwarded-For", "127.0.0.1")
	require.False(t, skyRTCAllowed(c))
	c.Request.RemoteAddr = "127.0.0.1:12345"
	c.Request.Header.Add("X-KKAI-Client", skyRTCProfile)
	require.False(t, skyRTCAllowed(c))
	c.Request.Header.Del("X-KKAI-Client")
	require.False(t, skyRTCAllowed(c))
	c.Request.Header.Set("X-KKAI-Client", skyRTCProfile)
	for _, k := range []string{common.NodeRoleEnvironmentVariable, "NODE_TYPE", "NEWAPI_SKYDIVE_SERVICE_KEY_FILE"} {
		t.Setenv(k, "set")
		require.False(t, skyRTCAllowed(c))
		t.Setenv(k, "")
	}
}

func TestSkydiveRTCInput(t *testing.T) {
	offer := "{\"rtc\":\"" + strings.Repeat("s", 64) + "\"}"
	_, ok := skyRTCInput([]byte(offer), true)
	require.True(t, ok)
	_, ok = skyRTCInput([]byte(offer), false)
	require.False(t, ok)
	for _, s := range []string{`{"mute":true}`, `{"text":"hello"}`, `{"voice":1}`, `{"result":1,"ok":true}`} {
		_, ok := skyRTCInput([]byte(s), false)
		require.True(t, ok)
		_, ok = skyRTCInput([]byte(s), true)
		require.False(t, ok)
	}
	for _, s := range []string{`{"control":true}`, `{"voice":1.1}`, `{"voice":0}`, `{"voice":129}`, `{"image":"abcdefghijk"}`, `{"opus":"CAI="}`, offer[:len(offer)-1] + `,"editor":true}`} {
		for _, first := range []bool{true, false} {
			_, ok := skyRTCInput([]byte(s), first)
			require.False(t, ok)
		}
	}
}

func TestSkydiveRTCClock(t *testing.T) {
	var r skyRTCClock
	now := time.Now()
	check := func(seq, voice float64, after time.Duration) bool {
		return r.advance(map[string]any{"seq": seq, "voice": voice}, now, now, now.Add(after))
	}
	require.False(t, check(1, 0, 0))
	r.answered = true
	require.False(t, r.advance(map[string]any{"seq": 1.0, "voice": 0.0}, time.Time{}, now, now))
	require.True(t, check(1, 0, 0))
	require.False(t, check(1, 1, 0))
	require.True(t, check(4, 20, time.Second))
	require.False(t, check(3, 21, 0))
	require.False(t, check(5, 19, 0))
	require.False(t, check(5, 21, 3*time.Second+1))
	require.False(t, check(5, 21.5, 0))
	require.Equal(t, 20, r.voice)
}

func TestSkydiveRTCBoundAdmission(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("GET", "/config", nil)
	c.Request.Header.Set("X-KKAI-Client", skyBoundProfile)
	require.False(t, skyBoundAllowed(c))
	c.Set("token_id", 7)
	c.Set("skydive_token_id", 8)
	c.Set("skydive_until", time.Now().Unix()+300)
	require.False(t, skyBoundAllowed(c))
	c.Set("skydive_token_id", 7)
	require.True(t, skyBoundAllowed(c))
	require.False(t, skyRTCAllowed(c))
	c.Set("skydive_until", time.Now().Unix())
	require.False(t, skyBoundAllowed(c))
	c.Set("skydive_until", time.Now().Unix()+300)
	c.Request.Header.Add("X-KKAI-Client", skyBoundProfile)
	require.False(t, skyBoundAllowed(c))
}

func TestSkydiveRTCInkBoundOnly(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("GET", "/config", nil)
	c.Request.Header.Set("X-KKAI-Client", skyInkProfile)
	c.Set("token_id", 11)
	c.Set("skydive_token_id", 12)
	c.Set("skydive_until", time.Now().Unix()+60)
	require.False(t, skyBoundAllowed(c))
	c.Set("skydive_token_id", 11)
	require.True(t, skyBoundAllowed(c))
	require.False(t, skyRTCAllowed(c))
	c.Set("skydive_until", time.Now().Unix())
	require.False(t, skyBoundAllowed(c))
	c.Set("skydive_until", time.Now().Unix()+60)
	c.Request.Header.Add("X-KKAI-Client", skyBoundProfile)
	require.False(t, skyBoundAllowed(c))
	require.NotContains(t, skyBoundEnv(skyWorkerEnv(), skyBoundProfile), "KKAI_SKYDIVE_INK=1")
	require.Contains(t, skyBoundEnv(skyWorkerEnv(), skyInkProfile), "KKAI_SKYDIVE_INK=1")
}
