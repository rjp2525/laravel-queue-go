package nativequeue

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	goChain = `{"version":1,"id":"a","job":"app.First","data":{},"dispatched_at":1,"context":{"user":7},"group":"g","batch":"b","trace":{"t":"1"},` +
		`"chain":{"jobs":[{"job":{"id":"n","job":"app.Second","data":{"x":1}}},{"job":{"id":"m","job":"app.Third","data":null}}],"queue":"chains","catch":[{"id":"c","job":"app.Catch","data":null}]}}`
	rustChain = `{"version":1,"id":"a","job":"app.First","data":{},"dispatched_at":1,` +
		`"chain":{"jobs":[{"id":"n","job":"app.Second","data":{"x":1},"debounce_id":"d"},{"id":"m","job":"app.Third","data":null}]}}`
)

// next is the queue, ID and payload of the next job of the chain in raw.
func next(t *testing.T, raw, queue string) (string, string, []byte, bool) {
	t.Helper()
	var s stored
	require.NoError(t, json.Unmarshal([]byte(raw), &s))
	l, rest, ok, err := s.Chain.first()
	require.NoError(t, err)
	if !ok {
		return "", "", nil, false
	}
	encoded, err := s.payload(l, rest, "")
	require.NoError(t, err)
	if q := rest.str("queue"); q != "" {
		queue = q
	}

	return queue, l.ID, encoded, true
}

func TestNextReadsLaravelGoChains(t *testing.T) {
	queue, id, encoded, ok := next(t, goChain, "default")
	require.True(t, ok)
	assert.Equal(t, "chains", queue)
	assert.Equal(t, "n", id)

	var got map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(encoded, &got))
	assert.JSONEq(t, `"app.Second"`, string(got["job"]))
	assert.JSONEq(t, `{"x":1}`, string(got["data"]))
	assert.JSONEq(t, `{"user":7}`, string(got["context"]))
	assert.JSONEq(t, `"g"`, string(got["group"]))
	assert.JSONEq(t, `{"jobs":[{"job":{"id":"m","job":"app.Third","data":null}}],"queue":"chains","catch":[{"id":"c","job":"app.Catch","data":null}]}`, string(got["chain"]))
	assert.NotContains(t, got, "batch")
	assert.NotContains(t, got, "trace")
}

func TestNextReadsLaravelRustChains(t *testing.T) {
	queue, id, encoded, ok := next(t, rustChain, "default")
	require.True(t, ok)
	assert.Equal(t, "default", queue)
	assert.Equal(t, "n", id)

	var got map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(encoded, &got))
	assert.JSONEq(t, `"app.Second"`, string(got["job"]))
	assert.JSONEq(t, `"d"`, string(got["debounce_id"]))
	assert.JSONEq(t, `{"jobs":[{"id":"m","job":"app.Third","data":null}]}`, string(got["chain"]))
}

func TestNextWithoutAChain(t *testing.T) {
	for _, raw := range []string{
		`{"version":1,"id":"a","job":"app.First","data":{},"dispatched_at":1}`,
		`{"version":1,"id":"a","job":"app.First","data":{},"dispatched_at":1,"chain":{"jobs":[],"queue":"q"}}`,
	} {
		_, _, _, ok := next(t, raw, "default")
		assert.False(t, ok)
	}
}

func TestNextRejectsBrokenLinks(t *testing.T) {
	_, _, _, err := chain{"jobs": json.RawMessage(`[{"job":{"data":null}}]`)}.first()
	assert.Error(t, err)
	_, _, _, err = chain{"jobs": json.RawMessage(`[{"batch":{"jobs":[]}}]`)}.first()
	assert.Error(t, err)
}
