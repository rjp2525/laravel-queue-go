package phpserialize

import (
	"math"
	"os/exec"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var floatCases = []float64{
	0, math.Copysign(0, -1), 1, -1, 0.1, 0.5, 3.14, -2.5, 1.5e-7, 0.0001, 0.00012345, 0.00001,
	100, 1e15, 1e16, 1e17, 1e18, 1e25, -1e25, 1.2345e22, 123456789012345678,
	math.MaxFloat64, math.SmallestNonzeroFloat64, 2.2250738585072014e-308, 1.0 / 3,
	math.Inf(1), math.Inf(-1),
}

func TestEncodeFloatMatchesPHPFormat(t *testing.T) {
	cases := map[float64]string{
		1e25:    "d:1.0E+25;",
		-1e25:   "d:-1.0E+25;",
		1e17:    "d:1.0E+17;",
		1e16:    "d:10000000000000000;",
		0.0001:  "d:0.0001;",
		0.00001: "d:1.0E-5;",
		1.5e-7:  "d:1.5E-7;",
		0.1:     "d:0.1;",
		100:     "d:100;",
		0:       "d:0;",
	}
	for in, want := range cases {
		got, err := Encode(in)
		require.NoError(t, err)
		assert.Equal(t, want, got, "%g", in)
	}

	got, err := Encode(math.Copysign(0, -1))
	require.NoError(t, err)
	assert.Equal(t, "d:-0;", got)
}

// TestEncodeFloatAgainstPHP diffs the encoder against the local php binary.
func TestEncodeFloatAgainstPHP(t *testing.T) {
	php, err := exec.LookPath("php")
	if err != nil {
		t.Skip("php not installed")
	}

	literals := make([]string, len(floatCases))
	for i, f := range floatCases {
		switch {
		case math.IsInf(f, 1):
			literals[i] = "INF"
		case math.IsInf(f, -1):
			literals[i] = "-INF"
		case f == 0 && math.Signbit(f):
			literals[i] = "-0.0"
		default:
			literals[i] = strconv.FormatFloat(f, 'g', -1, 64)
		}
	}
	script := "ini_set('serialize_precision', '-1'); foreach ([" + strings.Join(literals, ",") + "] as $f) echo serialize((float) $f), \"\\n\";"
	out, err := exec.Command(php, "-r", script).Output()
	require.NoError(t, err)

	want := strings.Split(strings.TrimSpace(string(out)), "\n")
	require.Len(t, want, len(floatCases))
	for i, f := range floatCases {
		got, err := Encode(f)
		require.NoError(t, err)
		assert.Equal(t, want[i], got, "%g", f)

		back, err := Decode(want[i])
		require.NoError(t, err)
		assert.Equal(t, math.Float64bits(f), math.Float64bits(back.(float64)), "decode %s", want[i])
	}
}

func TestEncodeArrayKeysLikePHP(t *testing.T) {
	got, err := Encode(map[string]any{"1": "a", "-2": "b", "01": "c", "-0": "d", "x": "e"})
	require.NoError(t, err)
	assert.Equal(t, `a:5:{s:2:"-0";s:1:"d";i:-2;s:1:"b";s:2:"01";s:1:"c";i:1;s:1:"a";s:1:"x";s:1:"e";}`, got)

	obj, err := Encode(&Object{ClassName: "Foo", Properties: map[string]any{"1": true}})
	require.NoError(t, err)
	assert.Equal(t, `O:3:"Foo":1:{s:1:"1";b:1;}`, obj)
}

func TestEncodeUintOverflow(t *testing.T) {
	_, err := Encode(uint64(math.MaxInt64) + 1)
	require.Error(t, err)

	got, err := Encode(uint64(math.MaxInt64))
	require.NoError(t, err)
	assert.Equal(t, "i:9223372036854775807;", got)
}
