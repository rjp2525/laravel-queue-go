package phpserialize

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPropertyVisibilitySurvivesRoundTrip(t *testing.T) {
	in := "O:3:\"Job\":3:{s:8:\"\x00Job\x00key\";s:1:\"a\";s:7:\"\x00*\x00note\";s:1:\"b\";s:4:\"name\";s:1:\"c\";}"

	v, err := Decode(in)
	require.NoError(t, err)
	obj := v.(*Object)
	assert.Equal(t, map[string]any{"key": "a", "note": "b", "name": "c"}, obj.Properties)

	obj.Properties["added"] = "d"
	out, err := Encode(obj)
	require.NoError(t, err)
	assert.Equal(t, "O:3:\"Job\":4:{s:5:\"added\";s:1:\"d\";s:8:\"\x00Job\x00key\";s:1:\"a\";s:4:\"name\";s:1:\"c\";s:7:\"\x00*\x00note\";s:1:\"b\";}", out)
}
