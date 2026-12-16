package queue

import (
	"context"
	"database/sql"
	"errors"

	"github.com/rjp2525/laravel-queue-go/v2/pkg/batch"
)

// recordBatch updates the job's batch, if it has one and WorkerOptions.Batches
// is set, the way Laravel's CallQueuedHandler does.
func (w *Worker) recordBatch(ctx context.Context, job *Job, failed bool) error {
	repo, id := w.options.Batches, job.BatchID()
	if repo == nil || id == "" {
		return nil
	}
	record := repo.RecordSuccessfulJob
	if failed {
		record = repo.RecordFailedJob
	}
	b, err := record(ctx, id, job.UUID())
	if errors.Is(err, sql.ErrNoRows) {
		return nil // the batch was deleted, which Laravel ignores too
	}
	if err != nil {
		return err
	}
	if missed := missedCallbacks(b, failed); len(missed) > 0 {
		w.logger.Warn("batch callbacks are PHP closures and did not run", "batch", id, "callbacks", missed)
	}
	return nil
}

// missedCallbacks lists the callbacks Laravel's Batch would have run after
// this update.
func missedCallbacks(b *batch.Batch, failed bool) []string {
	due := map[string]bool{
		"progress": !failed || b.AllowsFailures(),
		"then":     !failed && b.PendingJobs == 0,
		"failure":  failed && b.AllowsFailures(),
		"catch":    failed && b.FailedJobs == 1,
		"finally":  b.PendingJobs == b.FailedJobs,
	}
	var missed []string
	for _, kind := range []string{"progress", "then", "failure", "catch", "finally"} {
		if due[kind] && b.HasCallbacks(kind) {
			missed = append(missed, kind)
		}
	}
	return missed
}
