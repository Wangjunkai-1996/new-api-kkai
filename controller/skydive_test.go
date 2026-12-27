package controller

import (
	"github.com/stretchr/testify/assert"
	"testing"
)

func TestSkydiveInput(t *testing.T) {
	valid := func(data []byte, first bool) bool { _, ok := skyInput(data, first); return ok }
	pic, ok := skyInput([]byte(`  {
        "image" : "abcdefghijkl"
    }`), false)
	assert.True(t, ok && pic.image)
	assert.Equal(t, `{"image":"abcdefghijkl"}`, string(pic.data))
	assert.False(t, valid([]byte("{\"text\":\"good\"}\n{\"answer\":true}"), false))
	for _, s := range []string{`{"ready":true}`, `{"answer":{"session":{}}}`, `{"text":"hi","answer":true}`, `{"kind":"computer.text","value":"x"}`, `{"result":1.5,"ok":true}`, `{"pcm":"x"}`, `{"text":""}`} {
		assert.False(t, valid([]byte(s), false))
	}
	for _, s := range []string{`{"text":"hello"}`, `{"result":1,"ok":false}`, `{"mute":true}`} {
		assert.True(t, valid([]byte(s), false))
	}
	assert.False(t, valid([]byte(`{"control":true,"notes":true,"editor":false}`), true))
	assert.True(t, valid([]byte(`{"control":true,"notes":false,"editor":true}`), true))
}
