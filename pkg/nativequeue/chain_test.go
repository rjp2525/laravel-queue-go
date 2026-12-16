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

func TestNextReadsLaravelGoChains(t *testing.T) {
	queue, id, encoded, ok, err := next([]byte(goChain), "default")
	require.NoError(t, err)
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
	queue, id, encoded, ok, err := next([]byte(rustChain), "default")
	require.NoError(t, err)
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
	for _, stored := range []string{
		`{"version":1,"id":"a","job":"app.First","data":{},"dispatched_at":1}`,
		`{"version":1,"id":"a","job":"app.First","data":{},"dispatched_at":1,"chain":{"jobs":[],"queue":"q"}}`,
	} {
		_, _, _, ok, err := next([]byte(stored), "default")
		require.NoError(t, err)
		assert.False(t, ok)
	}
}

func TestNextRejectsBatchesAndBrokenLinks(t *testing.T) {
	_, _, _, _, err := next([]byte(`{"chain":{"jobs":[{"batch":{"id":"b"}}]}}`), "default")
	assert.ErrorIs(t, err, ErrBatchInChain)

	_, _, _, _, err = next([]byte(`{"chain":{"jobs":[{"job":{"data":null}}]}}`), "default")
	assert.Error(t, err)
}
