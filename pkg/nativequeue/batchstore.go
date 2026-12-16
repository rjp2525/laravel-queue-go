package nativequeue

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/rjp2525/laravel-queue-go/v2/pkg/dialect"
	"github.com/rjp2525/laravel-queue-go/v2/pkg/internal/dbutil"
)

// Batches keeps Laravel Go and Laravel Rust batches in the app's database,
// in the tables both frameworks create: one row per batch in job_batches and
// one per job in job_batch_jobs.
type Batches struct {
	db               *sql.DB
	table, jobsTable string
	dialect          dialect.Dialect
}

// NewBatches returns the batches kept in table and jobsTable on db. Empty
// names mean job_batches and job_batch_jobs, the frameworks' defaults.
func NewBatches(db *sql.DB, table, jobsTable string, d dialect.Dialect) (*Batches, error) {
	table, jobsTable = cmp.Or(table, "job_batches"), cmp.Or(jobsTable, "job_batch_jobs")
	for _, name := range []string{table, jobsTable} {
		if err := dbutil.ValidateTableName(name); err != nil {
			return nil, fmt.Errorf("nativequeue: %w", err)
		}
	}

	return &Batches{db: db, table: table, jobsTable: jobsTable, dialect: d.Resolve(db)}, nil
}

// A batch's job is pending until it runs, then succeeded, failed or skipped.
const (
	memberPending   = "pending"
	memberSucceeded = "succeeded"
	memberFailed    = "failed"
	memberSkipped   = "skipped"
)

// reached says which callbacks the end of a batch's job makes due.
type reached struct {
	then, catch, finally, cancelled bool
	options                         batchOptions
}

const batchChunk = 200

func (b *Batches) q(query string) string { return b.dialect.Rebind(query) }

// now is the time to store. SQLite gets the text Laravel Rust writes, which
// Laravel Go reads too.
func (b *Batches) now() any {
	t := time.Now().UTC()
	if b.dialect == dialect.SQLite {
		return t.Format("2006-01-02T15:04:05.000000000-07:00")
	}

	return t
}

func (b *Batches) tx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}

	return tx.Commit()
}

// create stores the batch with members pending, unless it's already stored,
// as Laravel Rust's store does. It reports whether it stored it.
func (b *Batches) create(ctx context.Context, spec *batchSpec, members []string) (created bool, err error) {
	err = b.tx(ctx, func(tx *sql.Tx) error {
		var one int
		err := tx.QueryRowContext(ctx, b.q(`SELECT 1 FROM `+b.table+` WHERE id = ?`), spec.id).Scan(&one)
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		now := b.now()
		var finished any
		if len(members) == 0 {
			finished = now
		}
		_, err = tx.ExecContext(ctx, b.q(`INSERT INTO `+b.table+` (id, name, total_jobs, pending_jobs, failed_jobs, options, created_at, finished_at) VALUES (?, ?, ?, ?, 0, ?, ?, ?)`),
			spec.id, spec.name, len(members), len(members), string(spec.options), now, finished)
		if err != nil {
			return err
		}
		created = true
		for chunk := range slices.Chunk(members, batchChunk) {
			args := make([]any, 0, 2*len(chunk))
			for _, member := range chunk {
				args = append(args, spec.id, member)
			}
			values := strings.TrimSuffix(strings.Repeat(`(?, ?, 'pending'), `, len(chunk)), ", ")
			if _, err := tx.ExecContext(ctx, b.q(`INSERT INTO `+b.jobsTable+` (batch_id, job_id, status) VALUES `+values), args...); err != nil {
				return err
			}
		}

		return nil
	})

	return created, err
}

// record records that member of the batch id ended as to. rest are the
// members of its chain that won't run now, which a failure or a skip skips
// and a retried failure's success brings back. It returns nil when member
// was already recorded or the batch is gone. This is the record and reach
// of both frameworks' stores.
func (b *Batches) record(ctx context.Context, id, member, to string, rest []string) (*reached, error) {
	var due *reached
	err := b.tx(ctx, func(tx *sql.Tx) error {
		changed, err := b.move(ctx, tx, id, []string{member}, memberPending, to)
		if err != nil {
			return err
		}
		retried := false
		if to == memberSucceeded && changed == 0 {
			if changed, err = b.move(ctx, tx, id, []string{member}, memberFailed, to); err != nil {
				return err
			}
			retried = changed > 0
		}
		var skipped, revived int64
		switch {
		case to == memberFailed || to == memberSkipped:
			skipped, err = b.move(ctx, tx, id, rest, memberPending, memberSkipped)
		case retried:
			revived, err = b.move(ctx, tx, id, rest, memberSkipped, memberPending)
		}
		if err != nil || changed == 0 && skipped == 0 {
			return err
		}

		var failedBy int64
		switch {
		case to == memberFailed:
			failedBy = changed
		case retried:
			failedBy = -1
		}
		pendingBy := skipped - revived
		if to != memberFailed {
			pendingBy += changed
		}
		_, err = tx.ExecContext(ctx, b.q(`UPDATE `+b.table+` SET pending_jobs = pending_jobs - ?, failed_jobs = failed_jobs + ? WHERE id = ?`), pendingBy, failedBy, id)
		if err != nil {
			return err
		}

		var pending, failed int64
		var cancelled, finished bool
		var options string
		err = tx.QueryRowContext(ctx, b.q(`SELECT pending_jobs, failed_jobs, CASE WHEN cancelled_at IS NULL THEN 0 ELSE 1 END, CASE WHEN finished_at IS NULL THEN 0 ELSE 1 END, options FROM `+b.table+` WHERE id = ?`), id).
			Scan(&pending, &failed, &cancelled, &finished, &options)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		r := &reached{}
		if err := json.Unmarshal([]byte(options), &r.options); err != nil {
			return fmt.Errorf("nativequeue: the options of the batch %s can't be read: %w", id, err)
		}

		now := b.now()
		failedNow := to == memberFailed && changed > 0
		if failedNow && !r.options.AllowFailures && !cancelled {
			if _, err := tx.ExecContext(ctx, b.q(`UPDATE `+b.table+` SET cancelled_at = ? WHERE id = ?`), now, id); err != nil {
				return err
			}
			cancelled = true
		}
		finishedNow := pending-failed == 0
		if finishedNow != finished {
			var finishedAt any
			if finishedNow {
				finishedAt = now
			}
			if _, err := tx.ExecContext(ctx, b.q(`UPDATE `+b.table+` SET finished_at = ? WHERE id = ?`), finishedAt, id); err != nil {
				return err
			}
		}
		r.then = !cancelled && pending+pendingBy > 0 && pending == 0
		r.catch = failedNow && failed-failedBy == 0
		r.finally = finishedNow && !finished
		r.cancelled = cancelled
		due = r

		return nil
	})

	return due, err
}

func (b *Batches) move(ctx context.Context, tx *sql.Tx, id string, members []string, from, to string) (int64, error) {
	var moved int64
	for chunk := range slices.Chunk(members, batchChunk) {
		args := []any{to, id, from}
		for _, member := range chunk {
			args = append(args, member)
		}
		in := strings.TrimSuffix(strings.Repeat("?, ", len(chunk)), ", ")
		res, err := tx.ExecContext(ctx, b.q(`UPDATE `+b.jobsTable+` SET status = ? WHERE batch_id = ? AND status = ? AND job_id IN (`+in+`)`), args...)
		if err != nil {
			return moved, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return moved, err
		}
		moved += n
	}

	return moved, nil
}

func (b *Batches) cancelled(ctx context.Context, id string) (bool, error) {
	var cancelled bool
	err := b.db.QueryRowContext(ctx, b.q(`SELECT CASE WHEN cancelled_at IS NULL THEN 0 ELSE 1 END FROM `+b.table+` WHERE id = ?`), id).Scan(&cancelled)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}

	return cancelled, err
}

// find returns the batch, or nil when it's gone.
func (b *Batches) find(ctx context.Context, id string) (*Batch, error) {
	batch := &Batch{ID: id}
	var name sql.NullString
	var created, cancelledAt, finishedAt timeValue
	err := b.db.QueryRowContext(ctx, b.q(`SELECT name, total_jobs, pending_jobs, failed_jobs, created_at, cancelled_at, finished_at FROM `+b.table+` WHERE id = ?`), id).
		Scan(&name, &batch.TotalJobs, &batch.PendingJobs, &batch.FailedJobs, &created, &cancelledAt, &finishedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	batch.Name = name.String
	if created.t != nil {
		batch.CreatedAt = *created.t
	}
	batch.CancelledAt, batch.FinishedAt = cancelledAt.t, finishedAt.t

	return batch, nil
}

// timeValue scans a timestamp that a driver returns as a time or, like
// SQLite's, as text.
type timeValue struct{ t *time.Time }

func (v *timeValue) Scan(src any) error {
	switch src := src.(type) {
	case nil:
		v.t = nil
		return nil
	case time.Time:
		v.t = &src
		return nil
	case []byte:
		return v.Scan(string(src))
	case string:
		for _, layout := range []string{time.RFC3339Nano, "2006-01-02 15:04:05.999999999Z07:00", "2006-01-02 15:04:05.999999999", "2006-01-02T15:04:05.999999999"} {
			if t, err := time.ParseInLocation(layout, src, time.UTC); err == nil {
				v.t = &t
				return nil
			}
		}
	}

	return fmt.Errorf("nativequeue: %v isn't a time", src)
}
