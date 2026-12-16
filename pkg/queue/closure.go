package queue

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"

	"github.com/rjp2525/laravel-queue-go/v2/pkg/phpserialize"
)

const (
	// CallQueuedClosureClass is the command class of dispatch(function () {...}).
	CallQueuedClosureClass = `Illuminate\Queue\CallQueuedClosure`

	serializableClosureClass = `Laravel\SerializableClosure\SerializableClosure`
	signedClosureClass       = `Laravel\SerializableClosure\Serializers\Signed`
	nativeClosureClass       = `Laravel\SerializableClosure\Serializers\Native`
)

var (
	ErrNotClosure = errors.New("job is not a queued closure")
	// ErrInvalidClosureSignature matches Laravel's InvalidSignatureException.
	// The closure's HMAC doesn't match the APP_KEY or it came unsigned while
	// a key is set.
	ErrInvalidClosureSignature = errors.New("invalid closure signature")
	// ErrMissingClosureKey matches Laravel's MissingSecretKeyException.
	ErrMissingClosureKey = errors.New("signed closure needs WorkerOptions.Encrypter for the APP_KEY")
)

// Closure is the decoded PHP closure of a CallQueuedClosure job. Go can't run
// Code. It's there so a Go handler can tell closures apart and read what they
// captured.
type Closure struct {
	Name  string         // set with ->name() in PHP, empty otherwise
	Code  string         // the closure's PHP source
	Use   map[string]any // the use (...) variables, decoded like any PHP value
	Scope string         // the class the closure was bound to, if any
	This  *phpserialize.Object
}

// Closure decodes a queued closure job. Like Laravel, it checks the signature
// with the APP_KEY of WorkerOptions.Encrypter (the current key only) and
// rejects an unsigned closure when a key is set.
func (j *Job) Closure() (*Closure, error) {
	if j.data == nil || j.data.ClassName != CallQueuedClosureClass {
		return nil, ErrNotClosure
	}
	wrapper, ok := j.data.Properties["closure"].(*phpserialize.Object)
	if !ok {
		return nil, fmt.Errorf("%w: no closure property", ErrNotClosure)
	}
	native, _ := wrapper.Properties["serializable"].(*phpserialize.Object)
	if native != nil && native.ClassName == signedClosureClass {
		var err error
		if native, err = j.verifySignedClosure(native); err != nil {
			return nil, err
		}
	} else if j.enc != nil && wrapper.ClassName == serializableClosureClass {
		return nil, ErrInvalidClosureSignature
	}
	if native == nil || native.ClassName != nativeClosureClass {
		return nil, fmt.Errorf("%w: unexpected closure serializer", ErrNotClosure)
	}

	c := &Closure{
		Name:  phpserialize.GetString(j.data, "name"),
		Code:  phpserialize.GetString(native, "function"),
		Scope: phpserialize.GetString(native, "scope"),
		Use:   phpserialize.GetMap(native, "use"),
	}
	c.This, _ = native.Properties["this"].(*phpserialize.Object)
	return c, nil
}

func (j *Job) verifySignedClosure(signed *phpserialize.Object) (*phpserialize.Object, error) {
	if j.enc == nil {
		return nil, ErrMissingClosureKey
	}
	serialized := phpserialize.GetString(signed, "serializable")
	mac := hmac.New(sha256.New, j.enc.keys[0])
	mac.Write([]byte(serialized))
	want := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(want), []byte(phpserialize.GetString(signed, "hash"))) {
		return nil, ErrInvalidClosureSignature
	}
	decoded, err := phpserialize.Decode(serialized)
	if err != nil {
		return nil, fmt.Errorf("decode signed closure: %w", err)
	}
	native, _ := decoded.(*phpserialize.Object)
	return native, nil
}

// closureHandler routes a closure job by its ->name(), checking the closure
// before the handler runs.
func (w *Worker) closureHandler(job *Job) Handler {
	name := job.GetString("name")
	h, ok := w.handlers[name]
	if !ok || name == "" || job.CommandName() != CallQueuedClosureClass {
		return nil
	}
	return func(ctx context.Context, job *Job) error {
		if _, err := job.Closure(); err != nil {
			return err
		}
		return h(ctx, job)
	}
}
