package controller

import (
	"github.com/gin-gonic/gin"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSkydiveVideoProbe(t *testing.T) {
	t.Setenv("KKAI_SKYDIVE_H264_PROBE", "")
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("GET", "/", nil)
	c.Set("token_id", 7)
	c.Set("skydive_token_id", 7)
	c.Set("skydive_until", time.Now().Unix()+90)
	assert.False(t, skyVideoEnabled(c))
	c.Request.Header.Set("X-KKAI-Client", skyH264Profile)
	assert.True(t, skyVideoEnabled(c))
	c.Set("skydive_token_id", 8)
	assert.False(t, skyVideoEnabled(c))
	c.Set("skydive_token_id", 7)
	c.Set("skydive_until", time.Now().Unix())
	assert.False(t, skyProfileAllowed([]string{skyH264Profile}, skyVideoEnabled(c)))
	assert.True(t, skyProfileAllowed(nil, false))
	assert.True(t, skyProfileAllowed([]string{"windows-workshop-v1"}, false))
	t.Setenv("KKAI_SKYDIVE_H264_PROBE", "1")
	assert.True(t, skyProfileAllowed([]string{skyH264Profile}, skyVideoEnabled(c)))
	assert.False(t, skyProfileAllowed([]string{skyH264Profile, skyH264Profile}, skyVideoEnabled(c)))
	now := time.Now()
	var stream skyVideoInput
	for _, s := range []string{`{"control":true,"notes":false,"editor":false}`, `{"control":false,"notes":true,"editor":false}`} {
		_, ok := stream.parse(websocket.TextMessage, []byte(s), true, now)
		assert.False(t, ok)
	}
	_, ok := stream.parse(websocket.TextMessage, []byte(`{"control":false,"notes":false,"editor":false}`), true, now)
	require.True(t, ok)
	for _, s := range []string{`{"image":"abcdefghijkl"}`, `{"seq":0,"h264":"aaaa"}`, `{"kind":"video_accepted","seq":0}`} {
		_, ok = stream.parse(websocket.TextMessage, []byte(s), false, now)
		assert.False(t, ok)
	}
	frame := []byte{0, 0, 0, 0, 0, 0, 0, 1, 0x25, 1}
	_, ok = stream.parse(websocket.BinaryMessage, frame, true, now)
	assert.False(t, ok)
	_, ok = stream.parse(websocket.BinaryMessage, frame[:7], false, now)
	assert.False(t, ok)
	packet, ok := stream.parse(websocket.BinaryMessage, frame, false, now)
	require.True(t, ok && packet.video && !packet.image)
	_, ok = stream.parse(websocket.BinaryMessage, frame, false, now)
	assert.False(t, ok, "duplicate")
	frame[3] = 2
	_, ok = stream.parse(websocket.BinaryMessage, frame, false, now)
	assert.False(t, ok, "gap")
	for i := 1; i <= 16; i++ {
		frame[3] = byte(i)
		_, ok = stream.parse(websocket.BinaryMessage, frame, false, now)
		assert.Equal(t, i < 16, ok)
	}
	_, ok = stream.parse(websocket.BinaryMessage, frame, false, now.Add(time.Second))
	assert.True(t, ok)
}

func TestSkydiveVideoClock(t *testing.T) {
	now := time.Now()
	clock := skyVideoClock{pending: []time.Time{now, now.Add(time.Second)}, next: 1}
	for _, bad := range []any{nil, 0.0, 1.5, 2.0, "1"} {
		_, ok := clock.acknowledge(bad, now)
		assert.False(t, ok)
	}
	at, ok := clock.acknowledge(1.0, now.Add(2*time.Second))
	require.True(t, ok)
	assert.Equal(t, now, at)
	_, ok = clock.acknowledge(1.0, now.Add(2*time.Second))
	assert.False(t, ok)
	_, ok = clock.acknowledge(2.0, now.Add(5*time.Second))
	assert.False(t, ok, "late frame must not restore liveness")
}
