package nativequeue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// ErrChain is the failure of a job that ran but whose chain can't continue.
var ErrChain = errors.New("nativequeue: the job's chain can't continue")

// ErrBatchInChain is why a chain that continues with a batch can't
// continue. This package doesn't dispatch batches.
var ErrBatchInChain = errors.New("nativequeue: batches in chains aren't supported")

type link struct {
	ID         string          `json:"id"`
	Job        string          `json:"job"`
	Data       json.RawMessage `json:"data"`
	DebounceID string          `json:"debounce_id,omitempty"`
}

// parseLink reads a chain step in either framework's shape. Laravel Go nests
// the job as {"job":{"id":...}} and Laravel Rust stores it flat.
func parseLink(raw json.RawMessage) (link, error) {
	var outer struct {
		Job   json.RawMessage `json:"job"`
		Batch json.RawMessage `json:"batch"`
	}
	if err := json.Unmarshal(raw, &outer); err != nil {
		return link{}, err
	}
	if outer.Batch != nil {
		return link{}, ErrBatchInChain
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

// next builds the payload of the chain's next job from the stored payload
// of the job that just ran. It returns ok false when there's no chain left.
// The rest of the chain is copied as stored, so the framework that wrote it
// can still read it.
func next(stored []byte, queue string) (nextQueue, id string, encoded []byte, ok bool, err error) {
	var p struct {
		Chain         map[string]json.RawMessage `json:"chain"`
		Context       json.RawMessage            `json:"context,omitempty"`
		HiddenContext json.RawMessage            `json:"hidden_context,omitempty"`
		Group         string                     `json:"group,omitempty"`
	}
	if err := json.Unmarshal(stored, &p); err != nil {
		return "", "", nil, false, err
	}
	var jobs []json.RawMessage
	if raw := p.Chain["jobs"]; raw != nil {
		if err := json.Unmarshal(raw, &jobs); err != nil {
			return "", "", nil, false, err
		}
	}
	if len(jobs) == 0 {
		return "", "", nil, false, nil
	}
	l, err := parseLink(jobs[0])
	if err != nil {
		return "", "", nil, false, err
	}

	rest := p.Chain
	if rest["jobs"], err = json.Marshal(jobs[1:]); err != nil {
		return "", "", nil, false, err
	}
	nextQueue = queue
	if raw := rest["queue"]; raw != nil {
		if err := json.Unmarshal(raw, &nextQueue); err != nil {
			return "", "", nil, false, err
		}
	}

	encoded, err = json.Marshal(struct {
		payload
		DebounceID    string                     `json:"debounce_id,omitempty"`
		Context       json.RawMessage            `json:"context,omitempty"`
		HiddenContext json.RawMessage            `json:"hidden_context,omitempty"`
		Group         string                     `json:"group,omitempty"`
		Chain         map[string]json.RawMessage `json:"chain"`
	}{
		payload:       payload{Version: payloadVersion, ID: l.ID, Job: l.Job, Data: l.Data, DispatchedAt: time.Now().Unix()},
		DebounceID:    l.DebounceID,
		Context:       p.Context,
		HiddenContext: p.HiddenContext,
		Group:         p.Group,
		Chain:         rest,
	})

	return nextQueue, l.ID, encoded, true, err
}

// dispatchNext queues the next job of j's chain, if it has one. A chain
// that can't continue fails with ErrChain. Any other error is Redis's.
func (j *Job) dispatchNext(ctx context.Context) error {
	queue, id, encoded, ok, err := next(j.Payload, j.Queue)
	if err != nil {
		return fmt.Errorf("%w: %s: %w", ErrChain, j.Name, err)
	}
	if !ok {
		return nil
	}

	return ran(push.Run(ctx, j.q.client, keys(queue), id, encoded))
}
