package nativequeue

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/rjp2525/laravel-queue-go/v2/pkg/dialect"
	"github.com/rjp2525/laravel-queue-go/v2/pkg/internal/dbutil"
)

// FailedJobs is the app's failed jobs table, which Laravel Go and Laravel
// Rust create with the same columns. The worker writes each job that fails
// for good to it the way they do, so the app's queue:failed lists the job
// and queue:retry runs it again.
type FailedJobs struct {
	DB *sql.DB
	// Table is "failed_jobs" when empty.
	Table string
	// Connection is the app's name for the queue connection the worker
	// reads, "redis" when empty. queue:retry pushes the job back on it.
	Connection string
	// Dialect is detected from DB's driver when it's dialect.Auto. The
	// frameworks keep failed jobs in MySQL, PostgreSQL or SQLite.
	Dialect dialect.Dialect
}

func (f *FailedJobs) table() string { return cmp.Or(f.Table, "failed_jobs") }

// record writes job as failed with cause, replacing an earlier failure of
// the same job as the frameworks do.
func (f *FailedJobs) record(ctx context.Context, job *Job, cause error) error {
	id := job.ID
	if _, err := uuid.Parse(id); err != nil {
		u, err := uuid.NewV7()
		if err != nil {
			return err
		}
		id = u.String()
	}
	d := f.Dialect.Resolve(f.DB)
	failedAt := time.Now().UTC().Truncate(time.Microsecond)
	var at any = failedAt
	if d == dialect.SQLite {
		// Laravel Go's layout, which Laravel Rust also reads.
		at = failedAt.Format("2006-01-02 15:04:05.999999999")
	}

	_, err := f.DB.ExecContext(ctx, d.Rebind("DELETE FROM "+f.table()+" WHERE job_id = ?"), id)
	if err == nil {
		_, err = f.DB.ExecContext(ctx, d.Rebind("INSERT INTO "+f.table()+" (job_id, connection, queue, payload, error, failed_at) VALUES (?, ?, ?, ?, ?, ?)"),
			id, cmp.Or(f.Connection, "redis"), job.Queue, string(job.Payload), strings.ToValidUTF8(cause.Error(), "�"), at)
	}
	if err != nil {
		return fmt.Errorf("nativequeue: job %s can't be kept in %s: %w", id, f.table(), err)
	}

	return nil
}

func (f *FailedJobs) validate() error {
	if f.DB == nil {
		return errors.New("nativequeue: FailedJobs has no DB")
	}
	if err := dbutil.ValidateTableName(f.table()); err != nil {
		return fmt.Errorf("nativequeue: %w", err)
	}

	return nil
}
