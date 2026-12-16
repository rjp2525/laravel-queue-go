package queue

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Horizon writes pushedAt as a string; plain Laravel and this package write
// a number.
func TestPayloadReadsHorizonPushedAt(t *testing.T) {
	for _, in := range []string{
		`{"uuid":"u","pushedAt":"1765812345.1234"}`,
		`{"uuid":"u","pushedAt":1765812345.1234}`,
	} {
		var p LaravelPayload
		require.NoError(t, json.Unmarshal([]byte(in), &p), in)
		assert.InDelta(t, 1765812345.1234, p.PushedAt, 1e-6, in)
	}

	var p LaravelPayload
	require.NoError(t, json.Unmarshal([]byte(`{"uuid":"u"}`), &p))
	assert.Zero(t, p.PushedAt)
}
