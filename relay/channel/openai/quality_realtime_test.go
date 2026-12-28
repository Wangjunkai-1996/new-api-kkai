package openai

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestQualityRealtimeTurnEvidence(t *testing.T) {
	var turns realtimeQualityTurns
	failed := errors.New("frame not written")
	require.ErrorIs(t, turns.write(func() error { return failed }), failed)
	require.Zero(t, turns.take())
	first, ambiguous := turns.summary()
	require.Zero(t, first)
	require.False(t, ambiguous)
	sent := func() error { return nil }
	require.NoError(t, turns.write(sent))
	first, ambiguous = turns.summary()
	require.Positive(t, first)
	require.False(t, ambiguous)
	require.Equal(t, first, turns.take())
	require.Zero(t, turns.take()) // VAD or unmatched response.done cannot inherit manual dispatch
	require.NoError(t, turns.write(sent))
	require.NoError(t, turns.write(sent))
	require.Zero(t, turns.take())
	require.Zero(t, turns.take())
	require.NoError(t, turns.write(sent))
	require.Positive(t, turns.take())
	_, ambiguous = turns.summary()
	require.True(t, ambiguous)
}
