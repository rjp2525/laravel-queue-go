package horizon

import (
	"encoding/json"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPrepareAddsHorizonKeys(t *testing.T) {
	in := `{"uuid":"u-1","displayName":"App\\Jobs\\Ok","tags":null,"pushedAt":1.5,"id":"hex","attempts":0,"data":{"commandName":"App\\Jobs\\Ok"}}`

	out, j, err := prepare([]byte(in))
	require.NoError(t, err)

	var p map[string]any
	require.NoError(t, json.Unmarshal(out, &p))
	assert.Equal(t, "u-1", p["id"])
	assert.Equal(t, "job", p["type"])
	assert.Equal(t, []any{}, p["tags"])
	assert.Equal(t, false, p["silenced"])
	assert.IsType(t, "", p["pushedAt"])
	_, err = strconv.ParseFloat(p["pushedAt"].(string), 64)
	assert.NoError(t, err)
	assert.Equal(t, map[string]any{"commandName": `App\Jobs\Ok`}, p["data"])

	assert.Equal(t, "u-1", j.id())
	assert.Equal(t, `App\Jobs\Ok`, j.DisplayName)
}

func TestPrepareKeepsTags(t *testing.T) {
	_, j, err := prepare([]byte(`{"uuid":"u","tags":["a","b"]}`))
	require.NoError(t, err)
	assert.Equal(t, []string{"a", "b"}, j.tags())
}

func TestPrepareRejectsInvalidJSON(t *testing.T) {
	_, _, err := prepare([]byte(`nope`))
	assert.Error(t, err)
}

func TestParse(t *testing.T) {
	j, ok := parse(`{"id":"only-id","tags":{},"silenced":true,"retry_of":"parent"}`)
	require.True(t, ok)
	assert.Equal(t, "only-id", j.id())
	assert.Nil(t, j.tags(), "cjson turns [] into {}")
	assert.True(t, j.Silenced)
	assert.Equal(t, "parent", j.RetryOf)

	_, ok = parse(`{"displayName":"x"}`)
	assert.False(t, ok, "no id")
	_, ok = parse("")
	assert.False(t, ok)
}

func TestMicrotimeLooksLikePHP(t *testing.T) {
	s := microtime()
	f, err := strconv.ParseFloat(s, 64)
	require.NoError(t, err)
	assert.Equal(t, s, formatFloat(f))
	assert.LessOrEqual(t, len(s), len("1765812345.1234"))
}
