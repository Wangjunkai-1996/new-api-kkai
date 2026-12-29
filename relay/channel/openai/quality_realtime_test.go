package openai

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestQualityRealtimeTurnEvidence(t *testing.T) {
	var turns realtimeQualityTurns
	failed := errors.New("frame not written")
	require.ErrorIs(t, turns.write("response.create", func() error { return failed }), failed)
	first, ambiguous := turns.summary()
	require.Zero(t, first)
	require.False(t, ambiguous)
	sent := func() error { return nil }
	require.NoError(t, turns.write("response.create", sent))
	turns.observe("response.created", []byte(`{"response":{"id":"first"}}`))
	done := []byte(`{"response":{"id":"first"}}`)
	one, ok := turns.complete(done)
	require.True(t, ok)
	require.Positive(t, one.sentAtMS)
	first, ambiguous = turns.summary()
	assert.Equal(t, one.sentAtMS, first)
	assert.False(t, ambiguous)
	_, ok = turns.complete(done)
	assert.False(t, ok)
	_, ok = turns.complete([]byte(`{"response":{}}`))
	assert.False(t, ok)
	require.NoError(t, turns.write("response.create", sent))
	require.NoError(t, turns.write("response.create", sent))
	for _, id := range []string{"two", "three"} {
		turn, ok := turns.complete([]byte(`{"response":{"id":"` + id + `"}}`))
		require.True(t, ok)
		assert.Zero(t, turn.sentAtMS)
	}
	require.NoError(t, turns.write("response.create", sent))
	turn, ok := turns.complete([]byte(`{"response":{"id":"four"}}`))
	require.True(t, ok)
	require.Positive(t, turn.sentAtMS)
	first, ambiguous = turns.summary()
	assert.Zero(t, first)
	assert.True(t, ambiguous)
}

func TestQualityRealtimeAutomaticResponseCannotTakeManualTimestamp(t *testing.T) {
	for _, tc := range []struct {
		name, session string
		manual        bool
	}{
		{"unknown", "", false},
		{"automatic", `{"session":{"turn_detection":{"type":"server_vad"}}}`, false},
		{"disabled", `{"session":{"turn_detection":null}}`, true},
		{"no_generation", `{"session":{"audio":{"input":{"turn_detection":{"create_response":false}}}}}`, true},
		{"contradictory", `{"session":{"turn_detection":{"create_response":true},"audio":{"input":{"turn_detection":null}}}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var turns realtimeQualityTurns
			sent := func() error { return nil }
			if tc.session != "" {
				turns.observe("session.updated", []byte(tc.session))
			}
			require.NoError(t, turns.write("input_audio_buffer.append", sent))
			require.NoError(t, turns.write("response.create", sent))
			first, ok := turns.complete([]byte(`{"response":{"id":"one"}}`))
			require.True(t, ok)
			if tc.manual {
				assert.Positive(t, first.sentAtMS)
				return
			}
			assert.Zero(t, first.sentAtMS)
			second, ok := turns.complete([]byte(`{"response":{"id":"two"}}`))
			require.True(t, ok)
			assert.Zero(t, second.sentAtMS)
			at, ambiguous := turns.summary()
			assert.Zero(t, at)
			assert.True(t, ambiguous)
		})
	}
}

func TestQualityRealtimeResponseIdentityConflict(t *testing.T) {
	var turns realtimeQualityTurns
	require.NoError(t, turns.write("response.create", func() error { return nil }))
	turns.observe("response.created", []byte(`{"response":{"id":"manual"}}`))
	for _, raw := range []string{`{"response":{"id":"vad"}}`, `{"response":{"id":"manual"}}`} {
		turn, ok := turns.complete([]byte(raw))
		require.True(t, ok)
		assert.Zero(t, turn.sentAtMS)
	}
	at, ambiguous := turns.summary()
	assert.Zero(t, at)
	assert.True(t, ambiguous)
}
