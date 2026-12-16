package config

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestFromEnvAppKeys(t *testing.T) {
	t.Setenv("APP_KEY", `"base64:bmV3"`)
	t.Setenv("APP_PREVIOUS_KEYS", "base64:b2xk,,base64:b2xkZXI=")

	c := FromEnv()
	assert.Equal(t, "base64:bmV3", c.AppKey)
	assert.Equal(t, []string{"base64:b2xk", "base64:b2xkZXI="}, c.AppPreviousKeys)
}
