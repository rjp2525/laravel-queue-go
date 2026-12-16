package queue

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/rjp2525/laravel-queue-go/v2/pkg/phpserialize"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// closureFixtures were pushed by Laravel 13 with dispatch(function () {...})
// and read back from Redis. "unsigned" was dispatched with no secret key set.
func closureFixtures(t *testing.T) (key string, payloads map[string]string) {
	t.Helper()
	data, err := os.ReadFile("../../testdata/fixtures/queued_closures.json")
	require.NoError(t, err)
	var raw map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(data, &raw))
	require.NoError(t, json.Unmarshal(raw["key"], &key))
	payloads = map[string]string{}
	for name, p := range raw {
		if name != "key" {
			payloads[name] = string(p)
		}
	}
	return key, payloads
}

func closureJob(t *testing.T, body string, enc *Encrypter) *Job {
	t.Helper()
	job, err := parseJob(context.Background(), &RawJob{Body: body, Queue: "default"}, &mockDriver{}, enc)
	require.NoError(t, err)
	return job
}

func TestClosureDecodesSignedLaravelClosures(t *testing.T) {
	key, payloads := closureFixtures(t)
	enc, err := NewEncrypter(key, "AES-256-CBC")
	require.NoError(t, err)

	c, err := closureJob(t, payloads["plain"], enc).Closure()
	require.NoError(t, err)
	assert.Empty(t, c.Name)
	assert.Equal(t, "function () {\n    \\logger()->info('plain');\n}", c.Code)
	assert.Empty(t, c.Use)
	assert.Nil(t, c.This)

	c, err = closureJob(t, payloads["use"], enc).Closure()
	require.NoError(t, err)
	assert.Equal(t, "ship-order", c.Name)
	assert.Equal(t, "A-1001", c.Use["order"])
	assert.Equal(t, int64(3), c.Use["qty"])
	tags := c.Use["tags"].(*phpserialize.Array).ToMap()
	assert.Equal(t, true, tags["vip"])

	c, err = closureJob(t, payloads["this"], enc).Closure()
	require.NoError(t, err)
	assert.Equal(t, "team-report", c.Name)
	assert.Equal(t, `App\Support\Reporter`, c.Scope)
	assert.Equal(t, "ops@example.com", c.Use["recipient"])
	require.NotNil(t, c.This)
	assert.Equal(t, "billing", c.This.Properties["team"])
	assert.Equal(t, int64(7), c.This.Properties["limit"])
}

func TestClosureSignatureChecks(t *testing.T) {
	key, payloads := closureFixtures(t)
	enc, err := NewEncrypter(key, "AES-256-CBC")
	require.NoError(t, err)

	tampered := strings.Replace(payloads["use"], "A-1001", "A-9999", 1)
	_, err = closureJob(t, tampered, enc).Closure()
	assert.ErrorIs(t, err, ErrInvalidClosureSignature)

	other, err := NewEncrypter("base64:"+base64.StdEncoding.EncodeToString(make([]byte, 32)), "AES-256-CBC", key)
	require.NoError(t, err)
	_, err = closureJob(t, payloads["use"], other).Closure()
	assert.ErrorIs(t, err, ErrInvalidClosureSignature, "only the current key signs closures")

	_, err = closureJob(t, payloads["use"], nil).Closure()
	assert.ErrorIs(t, err, ErrMissingClosureKey)

	_, err = closureJob(t, payloads["unsigned"], enc).Closure()
	assert.ErrorIs(t, err, ErrInvalidClosureSignature, "an unsigned closure is rejected when a key is set")

	c, err := closureJob(t, payloads["unsigned"], nil).Closure()
	require.NoError(t, err)
	assert.Equal(t, "A-1001", c.Use["order"])
}

func TestClosureOnClassJob(t *testing.T) {
	_, err := closureJob(t, encryptedRaw(`O:8:"stdClass":0:{}`).Body, nil).Closure()
	assert.ErrorIs(t, err, ErrNotClosure)
}

func TestWorkerRoutesClosuresByName(t *testing.T) {
	key, payloads := closureFixtures(t)
	enc, err := NewEncrypter(key, "AES-256-CBC")
	require.NoError(t, err)

	w := NewWorker(&mockDriver{}, WorkerOptions{Encrypter: enc})
	var order any
	w.Register("ship-order", func(_ context.Context, job *Job) error {
		c, err := job.Closure()
		if err == nil {
			order = c.Use["order"]
		}
		return err
	})

	h := w.resolveHandler(closureJob(t, payloads["use"], enc))
	require.NotNil(t, h)
	require.NoError(t, h(context.Background(), closureJob(t, payloads["use"], enc)))
	assert.Equal(t, "A-1001", order)

	tampered := closureJob(t, strings.Replace(payloads["use"], "A-1001", "A-9999", 1), enc)
	assert.ErrorIs(t, w.resolveHandler(tampered)(context.Background(), tampered), ErrInvalidClosureSignature)

	assert.Nil(t, w.resolveHandler(closureJob(t, payloads["plain"], enc)), "unnamed closures need a CallQueuedClosure or default handler")
}
