package phpserialize

import (
	"encoding/json"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// phpObjects were written by serialize() in a Laravel 13 app on PHP 8.5.
func phpObjects(t *testing.T) map[string]string {
	t.Helper()
	data, err := os.ReadFile("../../testdata/fixtures/php_objects.json")
	require.NoError(t, err)
	var fixtures map[string]string
	require.NoError(t, json.Unmarshal(data, &fixtures))
	return fixtures
}

func decodeFixture(t *testing.T, name string) any {
	t.Helper()
	v, err := Decode(phpObjects(t)[name])
	require.NoError(t, err)
	return v
}

func TestSerializableObjects(t *testing.T) {
	raw := decodeFixture(t, "serializable_raw").(*Object)
	assert.Equal(t, "Token", raw.ClassName)
	assert.Equal(t, `v1|abc{}"`, raw.Serializable.Data)
	assert.Nil(t, raw.Serializable.Value)

	nested := decodeFixture(t, "serializable_nested").(*Object)
	m := nested.Serializable.Value.(*Array).ToMap()
	assert.Equal(t, "v", m["k"])
	when, ok := AsTime(m["when"])
	require.True(t, ok)
	assert.Equal(t, time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC), when)

	// PHP shares the slot table with the payload, so r:2 is the stdClass.
	shared := decodeFixture(t, "serializable_shared_ref").(*Array)
	first := shared.Values[0].(*Object)
	assert.Same(t, first, shared.Values[1].(*Object).Serializable.Value)
	inner := shared.Values[2].(*Object).Serializable.Value.(*Object)
	assert.Equal(t, "deep", inner.Serializable.Value)

	for _, name := range []string{"serializable_raw", "serializable_nested", "serializable_shared_ref"} {
		v := decodeFixture(t, name)
		got, err := Encode(v)
		require.NoError(t, err)
		assert.Equal(t, phpObjects(t)[name], got, name)
	}
}

func TestSerializableObjectWithBadPayloadKeepsSlots(t *testing.T) {
	v, err := Decode(`a:3:{i:0;C:1:"A":4:{i:1;}i:1;C:1:"A":3:{i:1}i:2;r:4;}`)
	require.NoError(t, err)
	arr := v.(*Array)
	assert.Equal(t, int64(1), arr.Values[0].(*Object).Serializable.Value)
	assert.Nil(t, arr.Values[1].(*Object).Serializable.Value)
	assert.Same(t, arr.Values[1], arr.Values[2], "slot 3 is the first payload, the bad one adds none")
}

func TestAsTime(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	require.NoError(t, err)
	cases := map[string]time.Time{
		"carbon_utc":              time.Date(2026, 12, 15, 10, 30, 45, 123456000, time.UTC),
		"carbon_ny":               time.Date(2026, 7, 4, 13, 0, 0, 0, time.UTC),
		"carbon_immutable_tokyo":  time.Date(2026, 1, 1, 18, 4, 5, 500000000, time.UTC),
		"datetime_offset":         time.Date(2026, 3, 1, 6, 30, 0, 0, time.UTC),
		"datetime_immutable_abbr": time.Date(2026, 3, 1, 17, 0, 0, 0, time.UTC),
	}
	for name, want := range cases {
		got, ok := AsTime(decodeFixture(t, name))
		require.True(t, ok, name)
		assert.True(t, want.Equal(got), "%s: %s", name, got)
	}
	got, _ := AsTime(decodeFixture(t, "carbon_ny"))
	assert.Equal(t, ny, got.Location())

	_, ok := AsTime(decodeFixture(t, "collection"))
	assert.False(t, ok)
}

func TestTimeObjectAgainstPHP(t *testing.T) {
	php, err := exec.LookPath("php")
	if err != nil {
		t.Skip("php not installed")
	}
	paris, err := time.LoadLocation("Europe/Paris")
	require.NoError(t, err)
	for want, in := range map[string]time.Time{
		"2026-06-01T12:00:00.250+02:00 Europe/Paris": time.Date(2026, 6, 1, 12, 0, 0, 250e6, paris),
		"2026-06-01T12:00:00.000+05:30 +05:30":       time.Date(2026, 6, 1, 12, 0, 0, 0, time.FixedZone("IST", 19800)),
	} {
		s, err := Encode(TimeObject("DateTimeImmutable", in))
		require.NoError(t, err)
		out, err := exec.Command(php, "-r", `$d = unserialize($argv[1]); echo $d->format(DATE_RFC3339_EXTENDED), " ", $d->getTimezone()->getName();`, s).Output()
		require.NoError(t, err)
		assert.Equal(t, want, string(out))

		back, ok := AsTime(decodeFixtureString(t, s))
		require.True(t, ok)
		assert.True(t, in.Equal(back))
	}
}

func decodeFixtureString(t *testing.T, s string) any {
	t.Helper()
	v, err := Decode(s)
	require.NoError(t, err)
	return v
}

func TestAsCollection(t *testing.T) {
	items := AsCollection(decodeFixture(t, "collection"))
	require.NotNil(t, items)
	assert.Equal(t, int64(1), items.ToMap()["a"])

	items = AsCollection(decodeFixture(t, "eloquent_collection"))
	require.NotNil(t, items)
	assert.Equal(t, []any{int64(1), int64(2), int64(3)}, items.ToSlice())

	assert.Nil(t, AsCollection(decodeFixture(t, "carbon_utc")))
}
