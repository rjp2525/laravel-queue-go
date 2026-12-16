package nativequeue

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPrepareBatchKeepsTheRestOfALaravelGoChainInNext(t *testing.T) {
	raw := `{"id":"b","jobs":[{"jobs":[{"job":{"id":"j1","job":"app.B","data":null}}]},{"jobs":[{"job":{"id":"j2","job":"app.C","data":null}}],"queue":"own"}],` +
		`"options":{"then":[{"id":"t","job":"app.Then","data":null}]}}`
	rest := chain{"jobs": json.RawMessage(`[{"job":{"id":"d","job":"app.D","data":null}}]`), "queue": json.RawMessage(`"chains"`)}

	b, err := prepareBatch(json.RawMessage(raw), rest, "")
	require.NoError(t, err)
	assert.Equal(t, "b", b.id)
	require.NotNil(t, b.name)
	assert.Empty(t, *b.name)
	assert.JSONEq(t, `{"then":[{"id":"t","job":"app.Then","data":null}],"next":{"jobs":[{"job":{"id":"d","job":"app.D","data":null}}],"queue":"chains"}}`, string(b.options))
	assert.Equal(t, "chains", b.members[0].str("queue"))
	assert.Equal(t, "own", b.members[1].str("queue"))
}

func TestPrepareBatchKeepsTheRestOfALaravelRustChainInContinuation(t *testing.T) {
	raw := `{"id":"b","name":"n","jobs":[{"jobs":[{"id":"j1","job":"app.B","data":null}],"queue":"own"}],"options":{"allow_failures":true}}`
	rest := chain{"jobs": json.RawMessage(`[{"id":"d","job":"app.D","data":null}]`), "queue": json.RawMessage(`"chains"`)}

	b, err := prepareBatch(json.RawMessage(raw), rest, "outer")
	require.NoError(t, err)
	assert.Equal(t, "n", *b.name)
	assert.JSONEq(t, `{"allow_failures":true,"queue":"chains","continuation":{"chain":{"jobs":[{"id":"d","job":"app.D","data":null}],"queue":"chains"},"member_of":"outer"}}`, string(b.options))
	assert.Equal(t, "chains", b.members[0].str("queue"))

	var options batchOptions
	require.NoError(t, json.Unmarshal(b.options, &options))
	require.NotNil(t, options.Continuation)
	assert.Equal(t, "outer", options.Continuation.MemberOf)
}

func TestPrepareBatchRejectsBrokenSpecs(t *testing.T) {
	for _, raw := range []string{`[]`, `{"id":"b","jobs":[null]}`, `{"id":"b","options":[]}`, `{"id":"b","name":1}`} {
		_, err := prepareBatch(json.RawMessage(raw), chain{}, "")
		assert.Error(t, err, raw)
	}
}

func TestGoShapedLooksIntoBatches(t *testing.T) {
	rustBatch := chain{"jobs": json.RawMessage(`[{"batch":{"id":"b","jobs":[{"jobs":[{"id":"j","job":"app.B","data":null}]}]}}]`)}
	assert.False(t, goShaped(chain{}, rustBatch))
	assert.True(t, goShaped(chain{"jobs": json.RawMessage(`[{"job":{"id":"j","job":"app.B","data":null}}]`)}))
	assert.True(t, goShaped())
}

func TestMemberIDsCoverJobsAndBatches(t *testing.T) {
	ids, err := chain{"jobs": json.RawMessage(`[{"job":{"id":"a","job":"app.A","data":null}},{"id":"b","job":"app.B","data":null},{"batch":{"id":"c"}}]`)}.memberIDs()
	require.NoError(t, err)
	assert.Equal(t, []string{"a", "b", "c"}, ids)
}

func TestCallRunsCallbacksInBothShapesAndLogsFailures(t *testing.T) {
	var logs bytes.Buffer
	w := NewWorker(nil, WorkerOptions{Logger: slog.New(slog.NewTextHandler(&logs, nil))})
	var calls []*Call
	w.RegisterCallback("app.Done", func(_ context.Context, call *Call) error { calls = append(calls, call); return nil })
	w.RegisterCallback("app.Panics", func(context.Context, *Call) error { panic("boom") })
	batch := &Batch{ID: "b"}
	failure := errors.New("failed")

	w.call(context.Background(), json.RawMessage(`{"id":"x","job":"app.Done","data":{"a":1}}`), "catch", batch, failure)
	w.call(context.Background(), json.RawMessage(`{"callback":"app.Done","data":null}`), "then", nil, nil)
	require.Len(t, calls, 2)
	assert.Equal(t, &Call{Name: "app.Done", Method: "catch", Data: json.RawMessage(`{"a":1}`), Batch: batch, Err: failure}, calls[0])
	assert.Equal(t, "then", calls[1].Method)
	assert.Empty(t, logs.String())

	w.call(context.Background(), json.RawMessage(`{"callback":"app.Missing"}`), "then", nil, nil)
	w.call(context.Background(), json.RawMessage(`{"callback":"app.Panics"}`), "finally", nil, nil)
	assert.Contains(t, logs.String(), "app.Missing")
	assert.Contains(t, logs.String(), "boom")
}

func TestTimeValueReadsDriversTimesAndText(t *testing.T) {
	want := time.Date(2026, 12, 15, 10, 30, 0, 0, time.UTC)
	for _, src := range []any{want, "2026-12-15T10:30:00.000000000+00:00", []byte("2026-12-15 10:30:00"), "2026-12-15 10:30:00+00:00"} {
		var v timeValue
		require.NoError(t, v.Scan(src), src)
		assert.True(t, want.Equal(*v.t), src)
	}
	var v timeValue
	require.NoError(t, v.Scan(nil))
	assert.Nil(t, v.t)
	assert.Error(t, v.Scan("soon"))
}
