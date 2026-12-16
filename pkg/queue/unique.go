package queue

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/rjp2525/laravel-queue-go/v2/pkg/phpserialize"
)

// uniqueLock returns the ShouldBeUnique lock a job was dispatched with. Since
// Laravel 11, PendingDispatch writes its key to the job's hidden context
// (InteractsWithUniqueJobs) and Laravel 13 adds the lock owner. key is "" for
// a job that is not unique or was dispatched without PendingDispatch.
func (j *Job) uniqueLock() (key, owner string) {
	var lc struct {
		Hidden map[string]string `json:"hidden"`
	}
	if json.Unmarshal(j.payload.LogContext, &lc) != nil {
		return "", ""
	}
	hidden := func(name string) string {
		v, _ := phpserialize.Decode(lc.Hidden[name])
		s, _ := v.(string)
		return s
	}
	return hidden("laravel_unique_job_key"), hidden("laravel_unique_job_lock_owner")
}

func (w *Worker) uniqueUntilProcessing(job *Job) bool {
	return slices.Contains(w.options.UniqueUntilProcessing, job.CommandName())
}

// releaseUniqueLock mirrors CallQueuedHandler::ensureUniqueJobLockIsReleased:
// the owner's lock is released when Laravel recorded one, any holder's
// otherwise.
func (w *Worker) releaseUniqueLock(ctx context.Context, job *Job) {
	key, owner := job.uniqueLock()
	if w.options.Cache == nil || key == "" {
		return
	}
	if err := w.options.Cache.ReleaseLock(ctx, key, owner); err != nil {
		w.logger.Error("failed to release unique job lock", "job", job.DisplayName(), "error", err)
	}
}

// releaseUniqueLockBeforeProcessing is the ShouldBeUniqueUntilProcessing
// half. Like CallQueuedHandler::uniqueJobLockShouldBeReleased, a retry
// without a recorded owner keeps its hands off the lock, which may belong to
// a newer dispatch by then.
func (w *Worker) releaseUniqueLockBeforeProcessing(ctx context.Context, job *Job) {
	if _, owner := job.uniqueLock(); job.Attempts() <= 1 || owner != "" {
		w.releaseUniqueLock(ctx, job)
	}
}
