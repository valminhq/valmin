package jobs

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"
)

// Handle is what a Runner uses to report itself: progress, log lines, and whether
// cancellation has been requested. A Runner touches nothing else, never the engine or the
// store directly, which is what keeps the writer-pool discipline (C1, C2).
type Handle struct {
	engine *Engine
	jobID  string
	kind   Kind
	// locks are the keys the job holds, and done is closed once it has also done what it owes after it let go of them.
	locks []string
	done  chan struct{}

	mu       sync.Mutex
	progress int
	message  string
	// cancellable is whether the job still takes a cancel, which it says in every event.
	cancellable bool
	lastWriteAt time.Time
	lastWriteP  int
	lastWriteM  string
	log         *cappedLog
	// afterFinish runs once the job's Finish transaction has committed.
	afterFinish []func(context.Context)

	// cancelWake is closed, once, when Engine.Cancel flags the job.
	cancelWake chan struct{}
	cancelOnce sync.Once
}

func newHandle(e *Engine, jobID string, kind Kind, locks []string) *Handle {
	cancellable, _ := e.cancellableAt(kind, "")
	return &Handle{
		engine: e, jobID: jobID, kind: kind, cancellable: cancellable, locks: locks, done: make(chan struct{}),
		log: newCappedLog(e.cfg.LogCap), cancelWake: make(chan struct{}),
	}
}

// ID is the job's ID.
func (h *Handle) ID() string { return h.jobID }

// AfterFinish registers fn to run once the job's Finish transaction has committed, whatever its
// status, before the outcome's own AfterFinish. It never runs when that transaction fails, and
// like the outcome's it is never load-bearing.
func (h *Handle) AfterFinish(fn func(context.Context)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.afterFinish = append(h.afterFinish, fn)
}

// finished runs, in order, what AfterFinish registered.
func (h *Handle) finished(ctx context.Context) {
	h.mu.Lock()
	fns := h.afterFinish
	h.afterFinish = nil
	h.mu.Unlock()
	for _, fn := range fns {
		fn(ctx)
	}
}

// Progress records pct/message, publishes it to job.{id} in memory (12 §7), and writes the
// row for every new step but at most once per jobs.progress_interval while one step's
// percentage moves (10 §4.1). A dropped percentage is corrected by the next call in the same
// step; a dropped step message would have no such correction, so it always writes.
func (h *Handle) Progress(ctx context.Context, pct int, message string) {
	h.mu.Lock()
	h.progress, h.message = pct, message
	stepped := message != h.lastWriteM
	moved := pct != h.lastWriteP && time.Since(h.lastWriteAt) >= h.engine.cfg.ProgressInterval
	write := stepped || moved
	if write {
		h.lastWriteP, h.lastWriteM, h.lastWriteAt = pct, message, time.Now()
	}
	h.publish()
	h.mu.Unlock()

	if !write {
		return
	}
	if err := h.engine.db.UpdateJobProgress(ctx, h.jobID, pct, message); err != nil {
		slog.WarnContext(ctx, "write job progress", slog.String("job_id", h.jobID), slog.Any("error", err))
	}
}

// publish tells whoever watches the job where it is. The caller holds mu, so that events go out in the order of what
// they say.
func (h *Handle) publish() {
	h.engine.broker.publish(h.jobID, Event{
		Status: StatusRunning, Progress: h.progress, Message: h.message, Cancellable: h.cancellable,
	})
}

// reached tells whoever watches the job when its checkpoint changes whether it can be cancelled.
func (h *Handle) reached(checkpoint string) {
	cancellable, _ := h.engine.cancellableAt(h.kind, checkpoint)
	h.setCancellable(cancellable)
}

// setCancellable publishes a change of whether the job can be cancelled. Once it was asked to, it stays at no.
func (h *Handle) setCancellable(cancellable bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	select {
	case <-h.cancelWake:
		cancellable = false
	default:
	}
	if h.cancellable != cancellable {
		h.cancellable = cancellable
		h.publish()
	}
}

// Log appends one line to the in-memory tail and fans it out live. It never touches the
// database — 12 §7's log column is written exactly once, at Finish.
func (h *Handle) Log(line string) {
	h.mu.Lock()
	h.log.Append(line)
	h.mu.Unlock()
	h.engine.broker.publish(h.jobID, Event{LogLine: line})
}

// Checkpoint records a resume marker (12 §9.4). Never throttled: a run crosses only a
// handful of named checkpoints.
func (h *Handle) Checkpoint(ctx context.Context, checkpoint string) error {
	if err := h.engine.db.UpdateJobCheckpoint(ctx, h.jobID, checkpoint); err != nil {
		return fmt.Errorf("checkpoint job %s at %s: %w", h.jobID, checkpoint, err)
	}
	h.reached(checkpoint)
	return nil
}

// CheckpointDurably is Checkpoint for a step that changes files a power cut must not leave ahead of the
// database: once it returns, everything recorded so far is on the disk.
func (h *Handle) CheckpointDurably(ctx context.Context, checkpoint string) error {
	if err := h.engine.db.UpdateJobCheckpointDurably(ctx, h.jobID, checkpoint); err != nil {
		return fmt.Errorf("checkpoint job %s at %s: %w", h.jobID, checkpoint, err)
	}
	h.reached(checkpoint)
	return nil
}

// CancelRequested reports whether the job's cancel_requested_at is set. A Runner checks it
// at its kind's declared points of no return; the engine never checks on its behalf (12 §8).
func (h *Handle) CancelRequested(ctx context.Context) bool {
	j, err := h.engine.db.JobByID(ctx, h.jobID)
	if err != nil || j == nil {
		return false
	}
	return j.CancelRequestedAt != nil
}

// Cancelled is closed once this job has been asked to cancel, for a wait that selects on more
// than a job or a timer.
func (h *Handle) Cancelled() <-chan struct{} { return h.cancelWake }

func (h *Handle) snapshot() (progress int, message, log string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.progress, h.message, h.log.String()
}
