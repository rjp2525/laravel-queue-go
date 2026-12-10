package nativequeue

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewPayloadMatchesTheFrameworkFormat(t *testing.T) {
	before := time.Now().Unix()
	id, encoded, err := newPayload("app.SendEmail", map[string]any{"to": "a@b.c"})
	require.NoError(t, err)

	var got map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(encoded, &got))
	assert.Len(t, got, 5)
	assert.JSONEq(t, `1`, string(got["version"]))
	assert.JSONEq(t, `"`+id+`"`, string(got["id"]))
	assert.JSONEq(t, `"app.SendEmail"`, string(got["job"]))
	assert.JSONEq(t, `{"to":"a@b.c"}`, string(got["data"]))

	var at int64
	require.NoError(t, json.Unmarshal(got["dispatched_at"], &at))
	assert.GreaterOrEqual(t, at, before)

	u, err := uuid.Parse(id)
	require.NoError(t, err)
	assert.Equal(t, uuid.Version(7), u.Version())
}

func TestNewPayloadWritesNullForNilData(t *testing.T) {
	_, encoded, err := newPayload("job", nil)
	require.NoError(t, err)
	assert.Contains(t, string(encoded), `"data":null`)
}

func TestNewPayloadRejectsUnencodableData(t *testing.T) {
	_, _, err := newPayload("job", make(chan int))
	assert.Error(t, err)
}

func TestKeysAreUnprefixedAndHashTagged(t *testing.T) {
	assert.Equal(t, []string{
		"queues:{mail}", "queues:{mail}:delayed", "queues:{mail}:reserved",
		"queues:{mail}:payloads", "queues:{mail}:attempts", "queues:{mail}:notify",
	}, keys("mail"))
}

func TestBackoffFollowsTheDelaysAndRepeatsTheLast(t *testing.T) {
	w := NewWorker(nil, WorkerOptions{Backoff: []time.Duration{10 * time.Second, time.Minute}})
	assert.Equal(t, 10*time.Second, w.backoff(1))
	assert.Equal(t, time.Minute, w.backoff(2))
	assert.Equal(t, time.Minute, w.backoff(5))
	assert.Zero(t, NewWorker(nil, WorkerOptions{}).backoff(3))
}
