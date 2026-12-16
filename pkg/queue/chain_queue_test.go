package queue

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestChainStaysOnItsQueue(t *testing.T) {
	job := dispatchChain(t, WithDefaultQueue("podcasts"))
	assert.Equal(t, "podcasts", job.GetString("chainQueue"))
	assert.Equal(t, "podcasts", job.GetString("queue"))

	job = dispatchChain(t, WithDefaultQueue("podcasts"), WithCommandFormat(FormatJSON))
	assert.Equal(t, "podcasts", job.GetString("chainQueue"))
}
