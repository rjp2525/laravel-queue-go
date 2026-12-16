package nativequeue

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"time"
)

// ErrChain is the failure of a job that ran but whose chain can't continue.
var ErrChain = errors.New("nativequeue: the job's chain can't continue")

// stored is what the worker reads of a job's payload to continue its chain
// and its batch.
type stored struct {
	Chain         chain           `json:"chain"`
	Batch         string          `json:"batch,omitempty"`
	Context       json.RawMessage `json:"context,omitempty"`
	HiddenContext json.RawMessage `json:"hidden_context,omitempty"`
	Group         string          `json:"group,omitempty"`
}

// chain is the rest of a chain or a batch's job as stored, so the fields
// this package doesn't read survive.
type chain map[string]json.RawMessage

// str is the string field key of c, or "" when it's missing or null.
func (c chain) str(key string) string {
	var s string
	_ = json.Unmarshal(c[key], &s)

	return s
}

func (c chain) links() ([]json.RawMessage, error) {
	var links []json.RawMessage
	if raw := c["jobs"]; raw != nil {
		if err := json.Unmarshal(raw, &links); err != nil {
			return nil, err
		}
	}

	return links, nil
}

// first splits c into its first step and the rest of it. ok is false when
// c has no steps left.
func (c chain) first() (l link, rest chain, ok bool, err error) {
	links, err := c.links()
	if err != nil || len(links) == 0 {
		return link{}, nil, false, err
	}
	if l, err = parseLink(links[0]); err != nil {
		return link{}, nil, false, err
	}
	rest = maps.Clone(c)
	if rest == nil {
		rest = chain{}
	}
	rest["jobs"], err = json.Marshal(links[1:])

	return l, rest, true, err
}

// memberIDs are the IDs that c's steps have as members of a batch.
func (c chain) memberIDs() ([]string, error) {
	links, err := c.links()
	if err != nil {
		return nil, err
	}
	ids := make([]string, len(links))
	for i, raw := range links {
		l, err := parseLink(raw)
		if err != nil {
			return nil, err
		}
		ids[i] = l.ID
	}

	return ids, nil
}

func (c chain) callbacks(key string) []json.RawMessage {
	var callbacks []json.RawMessage
	_ = json.Unmarshal(c[key], &callbacks)

	return callbacks
}

// link is a step of a chain: a job, or a batch when Batch is set.
type link struct {
	ID         string          `json:"id"`
	Job        string          `json:"job"`
	Data       json.RawMessage `json:"data"`
	DebounceID string          `json:"debounce_id,omitempty"`
	Batch      json.RawMessage `json:"-"`
}

// parseLink reads a chain step in either framework's shape. Laravel Go nests
// the job as {"job":{"id":...}} and Laravel Rust stores it flat. Both store a
// batch as {"batch":{"id":...}}.
func parseLink(raw json.RawMessage) (link, error) {
	var outer struct {
		Job   json.RawMessage `json:"job"`
		Batch json.RawMessage `json:"batch"`
	}
	if err := json.Unmarshal(raw, &outer); err != nil {
		return link{}, err
	}
	if outer.Batch != nil {
		var b struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(outer.Batch, &b); err != nil {
			return link{}, err
		}
		if b.ID == "" {
			return link{}, errors.New("a chained batch has no id")
		}

		return link{ID: b.ID, Batch: outer.Batch}, nil
	}
	if len(outer.Job) > 0 && outer.Job[0] == '{' {
		raw = outer.Job
	}
	var l link
	if err := json.Unmarshal(raw, &l); err != nil {
		return link{}, err
	}
	if l.ID == "" || l.Job == "" {
		return link{}, errors.New("a chained job has no id or name")
	}

	return l, nil
}

// payload builds the payload of l, the first job of a chain whose rest is
// rest, as a member of batch when batch isn't "". The chain is copied as
// stored, so the framework that wrote it can still read it.
func (s *stored) payload(l link, rest chain, batch string) ([]byte, error) {
	return json.Marshal(struct {
		payload
		DebounceID    string          `json:"debounce_id,omitempty"`
		Context       json.RawMessage `json:"context,omitempty"`
		HiddenContext json.RawMessage `json:"hidden_context,omitempty"`
		Group         string          `json:"group,omitempty"`
		Chain         chain           `json:"chain"`
		Batch         string          `json:"batch,omitempty"`
	}{
		payload:       payload{Version: payloadVersion, ID: l.ID, Job: l.Job, Data: l.Data, DispatchedAt: time.Now().Unix()},
		DebounceID:    l.DebounceID,
		Context:       s.Context,
		HiddenContext: s.HiddenContext,
		Group:         cmp.Or(rest.str("group"), s.Group),
		Chain:         rest,
		Batch:         batch,
	})
}

// dispatchChain dispatches the first step of c, as a member of batch when
// batch isn't "". A job goes on the chain's queue, or job's queue when it
// has none. A chain that can't be read fails with ErrChain. Any other error
// is Redis's or the database's.
func (w *Worker) dispatchChain(ctx context.Context, job *Job, s *stored, c chain, batch string) error {
	l, rest, ok, err := c.first()
	if err != nil {
		return chainError(job, err)
	}
	if !ok {
		return nil
	}
	if l.Batch != nil {
		return w.dispatchBatch(ctx, job, s, l.Batch, rest, batch)
	}
	encoded, err := s.payload(l, rest, batch)
	if err != nil {
		return chainError(job, err)
	}

	return ran(push.Run(ctx, w.q.client, keys(cmp.Or(rest.str("queue"), job.Queue)), l.ID, encoded))
}

func chainError(job *Job, err error) error {
	return fmt.Errorf("%w: %s: %w", ErrChain, job.Name, err)
}
