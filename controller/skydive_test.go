package controller

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSkydiveInput(t *testing.T) {
	valid := func(data []byte, first bool) bool { _, ok := skyInput(data, first); return ok }
	pic, ok := skyInput([]byte(`  {
        "image" : "abcdefghijkl"
    }`), false)
	assert.True(t, ok && pic.image)
	assert.Equal(t, `{"image":"abcdefghijkl"}`, string(pic.data))
	assert.False(t, valid([]byte("{\"text\":\"good\"}\n{\"answer\":true}"), false))
	for _, s := range []string{`{"ready":true}`, `{"answer":{"session":{}}}`, `{"text":"hi","answer":true}`, `{"kind":"computer.text","value":"x"}`, `{"result":1.5,"ok":true}`, `{"result":1,"ok":true,"report":"yes"}`, `{"result":1,"ok":true,"extra":true}`, `{"pcm":"x"}`, `{"text":""}`} {
		assert.False(t, valid([]byte(s), false))
	}
	for _, s := range []string{`{"text":"hello"}`, `{"result":1,"ok":false}`, `{"result":1,"ok":true,"report":true}`, `{"mute":true}`} {
		assert.True(t, valid([]byte(s), false))
	}
	assert.False(t, valid([]byte(`{"control":true,"notes":true,"editor":false}`), true))
	assert.True(t, valid([]byte(`{"control":true,"notes":false,"editor":true}`), true))
}

func TestSkydiveVoiceTransport(t *testing.T) {
	// A 20 ms fullband mono Opus silence frame and the legacy PCM path.
	for _, body := range []string{`{"opus":"+P/+"}`, `{"pcm":"` + strings.Repeat("A", 2560) + `"}`} {
		packet, ok := skyInput([]byte(body), false)
		require.True(t, ok && packet.audio && !packet.image)
		require.JSONEq(t, body, string(packet.data))
		_, ok = skyInput([]byte(body), true)
		require.False(t, ok)
	}
	for _, bad := range []string{
		"", "???=", "AA==", "+P/+\\n", "AAAA", "/P/+", "+f/+", "+v/+", "+//+", "8P/+",
		base64.StdEncoding.EncodeToString(append([]byte{0xf8}, make([]byte, 1275)...)),
	} {
		_, ok := skyInput([]byte(`{"opus":"`+bad+`"}`), false)
		require.False(t, ok)
	}
	_, ok := skyInput([]byte(`{"opus":"+P/+","mute":true}`), false)
	require.False(t, ok)
}

func TestSkydiveManagedServiceKey(t *testing.T) {
	t.Setenv("KKAI_NODE_ROLE", "serving")
	t.Setenv("NEWAPI_SKYDIVE_SERVICE_KEY_FILE", "/run/secrets/skydive_service_key")
	t.Setenv("KKAI_SKYDIVE_SERVICE_KEY", "")
	t.Setenv("KKAI_SKYDIVE_LEASE_URL", "https://lumen-d7e11.kkrich.ltd/backend-api/codex/skydive/lease")
	require.True(t, skyServiceConfigured())
	for name, value := range map[string]string{
		"KKAI_NODE_ROLE":                  "leader",
		"NEWAPI_SKYDIVE_SERVICE_KEY_FILE": "/tmp/key",
		"KKAI_SKYDIVE_SERVICE_KEY":        "unexpected",
		"KKAI_SKYDIVE_LEASE_URL":          "https://example.invalid/backend-api/codex/skydive/lease",
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(name, value)
			assert.False(t, skyServiceConfigured())
		})
	}
	t.Run("external images always require the managed file", func(t *testing.T) {
		t.Setenv("KKAI_NODE_ROLE", "")
		t.Setenv("NODE_TYPE", "")
		t.Setenv("NEWAPI_SKYDIVE_SERVICE_KEY_FILE", "")
		t.Setenv("KKAI_SKYDIVE_SERVICE_KEY", "fixture")
		old := common.SchemaManagementMode
		t.Cleanup(func() { common.SchemaManagementMode = old })
		common.SchemaManagementMode = common.SchemaManagementExternal
		assert.False(t, skyServiceConfigured())
		common.SchemaManagementMode = common.SchemaManagementRuntime
		assert.True(t, skyServiceConfigured())
		t.Setenv("NODE_TYPE", "slave")
		assert.False(t, skyServiceConfigured())
	})
	dir := t.TempDir()
	path := filepath.Join(dir, "service")
	const sample = "fake-test-identity_1024"
	require.NoError(t, os.WriteFile(path, []byte(sample+"\r\n"), 0400))
	actual, err := readSkyServiceKey(path)
	require.NoError(t, err)
	assert.Equal(t, sample, actual)
	require.NoError(t, os.Symlink(path, path+"-link"))
	for _, p := range []string{path + "-link", dir, path + "-missing"} {
		_, err = readSkyServiceKey(p)
		assert.Error(t, err)
	}
	require.NoError(t, os.Chmod(path, 0644))
	_, err = readSkyServiceKey(path)
	assert.Error(t, err)
	for _, bad := range []string{"", "short", sample + "\r", sample + "\n\n", sample + "\nmore", " " + sample, strings.Repeat("x", 4099)} {
		require.NoError(t, os.Remove(path))
		require.NoError(t, os.WriteFile(path, []byte(bad), 0400))
		_, err = readSkyServiceKey(path)
		require.Error(t, err)
		assert.NotContains(t, err.Error(), sample)
	}
}
