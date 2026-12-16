package nativequeue

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestRegisterWithFallsBackToTheWorkersOptions(t *testing.T) {
	w := NewWorker(nil, WorkerOptions{Tries: 3, Backoff: []time.Duration{time.Second}})
	h := func(context.Context, *Job) error { return nil }
	w.Register("a", h)
	w.RegisterWith("b", JobOptions{Tries: 5, Backoff: []time.Duration{}, Timeout: time.Minute, RetryFor: time.Hour}, h)

	assert.Equal(t, JobOptions{Tries: 3, Backoff: []time.Duration{time.Second}}, w.handlers["a"].opts)
	assert.Equal(t, JobOptions{Tries: 5, Backoff: []time.Duration{}, Timeout: time.Minute, RetryFor: time.Hour}, w.handlers["b"].opts)
}

func TestExpiresWithinCountsWholeSecondsFromDispatch(t *testing.T) {
	now := time.Now().Unix()
	job := &Job{dispatchedAt: now - 50}
	o := JobOptions{RetryFor: time.Minute}

	assert.False(t, o.expiresWithin(job, 0))
	assert.False(t, o.expiresWithin(job, 9*time.Second))
	assert.True(t, o.expiresWithin(job, 10*time.Second))
	assert.True(t, o.expiresWithin(&Job{dispatchedAt: now - 60}, 0))
	assert.False(t, JobOptions{}.expiresWithin(&Job{}, time.Hour), "no RetryFor never expires")
}
