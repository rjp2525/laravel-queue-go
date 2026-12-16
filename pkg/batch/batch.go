package batch

import (
	"time"

	"github.com/rjp2525/laravel-queue-go/v2/pkg/phpserialize"
)

type Batch struct {
	ID           string
	Name         string
	TotalJobs    int
	PendingJobs  int
	FailedJobs   int
	FailedJobIDs []string
	// Options is the batch's options as PHP serialize() output (already
	// base64-decoded when read from PostgreSQL). See AllowsFailures.
	Options     string
	CancelledAt *time.Time
	CreatedAt   time.Time
	FinishedAt  *time.Time
}

func (b *Batch) Cancelled() bool   { return b.CancelledAt != nil }
func (b *Batch) Finished() bool    { return b.FinishedAt != nil }
func (b *Batch) HasFailures() bool { return b.FailedJobs > 0 }

// AllowsFailures reports whether the batch keeps running after a job fails
// (Laravel's allowFailures option). It is false when the options cannot be
// read.
func (b *Batch) AllowsFailures() bool {
	allow, _ := b.option("allowFailures").(bool)
	return allow
}

// HasCallbacks reports whether the batch has callbacks of the given kind
// ("then", "catch", "finally", "progress" or "failure"). They are PHP
// closures that only a Laravel worker can run.
func (b *Batch) HasCallbacks(kind string) bool {
	callbacks, _ := b.option(kind).(*phpserialize.Array)
	return callbacks != nil && callbacks.Len() > 0
}

func (b *Batch) option(key string) any {
	decoded, err := phpserialize.Decode(b.Options)
	if err != nil {
		return nil
	}
	options, ok := decoded.(*phpserialize.Array)
	if !ok {
		return nil
	}
	return options.ToMap()[key]
}

func (b *Batch) Progress() int {
	if b.TotalJobs == 0 {
		return 0
	}
	return ((b.TotalJobs - b.PendingJobs) * 100) / b.TotalJobs
}
