package jobs

import (
	"context"
	"fmt"
	"time"

	"github.com/valminhq/valmin/internal/store"
)

// CancelPolicy reports whether a job at checkpoint may still be cancelled, and names the
// phase for the 409 when it may not. 12 §8: "points of no return are declared per kind,
// not discovered" — the engine has no opinion of its own, it only enforces whatever the
// kind declares.
type CancelPolicy func(checkpoint string) (cancellable bool, phase string)

// RegisterCancelPolicy attaches k's policy. A kind with none registered is never
// cancellable once running: 12 §8's table gives start/stop/restart/delete no interruptible
// phase at all, being seconds long.
func (e *Engine) RegisterCancelPolicy(k Kind, p CancelPolicy) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.policies[k] = p
}

// Cancellable reports whether Cancel would take a cancel of j now. One that was already asked to cancel is not.
func (e *Engine) Cancellable(j *store.Job) bool {
	switch j.Status {
	case StatusQueued:
		return true
	case StatusRunning:
		ok, _ := e.cancellableAt(Kind{j.Kind}, checkpointOf(j))
		return ok && j.CancelRequestedAt == nil
	default:
		return false
	}
}

// cancellableAt asks the policy of k about checkpoint. A kind without one is never cancellable.
func (e *Engine) cancellableAt(k Kind, checkpoint string) (cancellable bool, phase string) {
	e.mu.Lock()
	policy, ok := e.policies[k]
	e.mu.Unlock()
	if !ok {
		return false, StatusRunning
	}
	return policy(checkpoint)
}

// checkpointOf is the checkpoint j has reached, "" before the first.
func checkpointOf(j *store.Job) string {
	if j.Checkpoint == nil {
		return ""
	}
	return *j.Checkpoint
}

// Cancel is POST /jobs/{id}/cancel (12 §8). It only ever sets cancel_requested_at or, for
// a still-queued row, cancels it outright — stopping the actual work is the Runner's
// cooperative job, checked via Handle.CancelRequested at its kind's declared boundaries.
func (e *Engine) Cancel(ctx context.Context, jobID string) error {
	j, err := e.db.JobByID(ctx, jobID)
	if err != nil {
		return fmt.Errorf("cancel job %s: %w", jobID, err)
	}
	if j == nil {
		return ErrJobNotFound
	}

	switch j.Status {
	case StatusQueued:
		ok, err := e.db.CancelQueuedJob(ctx, jobID, time.Now())
		if err != nil {
			return fmt.Errorf("cancel job %s: %w", jobID, err)
		}
		if !ok {
			// Lost the race to a worker that claimed it between the read above and here.
			return ErrJobTerminal
		}
		e.broker.publish(jobID, Event{Status: StatusCancelled})
		return nil

	case StatusRunning:
		checkpoint := checkpointOf(j)
		cancellable, phase := e.cancellableAt(Kind{j.Kind}, checkpoint)
		if !cancellable {
			return &ErrNotCancellable{Phase: phase}
		}
		ok, err := e.db.RequestJobCancel(ctx, jobID, checkpoint, time.Now())
		if err != nil {
			return fmt.Errorf("cancel job %s: %w", jobID, err)
		}
		if !ok {
			// The job went on or ended meanwhile, so the policy is asked again about where it is now.
			return e.Cancel(ctx, jobID)
		}
		e.wakeCancel(jobID)
		return nil

	default:
		return ErrJobTerminal
	}
}
