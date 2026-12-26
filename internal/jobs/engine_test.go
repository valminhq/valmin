package jobs

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/valminhq/valmin/internal/store"
	"github.com/valminhq/valmin/internal/store/storetest"
)

func testDB(t *testing.T) *store.DB {
	t.Helper()
	return storetest.Open(t)
}

func testConfig() Config {
	return Config{
		LeaseTTL:         60 * time.Millisecond,
		ProgressInterval: time.Millisecond,
		LogCap:           64 << 10,
		RetentionDays:    30,
	}
}

func noop(_ context.Context, _ *Handle) Outcome { return Outcome{Status: "succeeded"} }

func TestShutdownWaitsForActiveJobsAndRejectsNewWork(t *testing.T) {
	e := New(testDB(t), "panel:boot-a", testConfig())
	started := make(chan struct{})
	release := make(chan struct{})
	if _, err := e.Submit(t.Context(), &Spec{Kind: KindStart, LockKey: "instance:drain"},
		func(context.Context, *Handle) Outcome {
			close(started)
			<-release
			return Outcome{Status: "succeeded"}
		}); err != nil {
		t.Fatal(err)
	}
	<-started

	drained := make(chan struct{})
	go func() {
		e.Shutdown(t.Context())
		close(drained)
	}()
	for {
		e.workersMu.Lock()
		draining := e.draining
		e.workersMu.Unlock()
		if draining {
			break
		}
		time.Sleep(time.Millisecond)
	}
	select {
	case <-drained:
		t.Fatal("Shutdown returned while a job was active")
	case <-time.After(20 * time.Millisecond):
	}

	if _, err := e.Submit(
		t.Context(), &Spec{Kind: KindStart, LockKey: "instance:new"}, noop,
	); !errors.Is(err, ErrShuttingDown) {
		t.Errorf("Submit during shutdown = %v, want ErrShuttingDown", err)
	}
	close(release)
	select {
	case <-drained:
	case <-time.After(2 * time.Second):
		t.Fatal("Shutdown did not return after the active job finished")
	}
}

func TestShutdownDeadlineCancelsActiveJobs(t *testing.T) {
	e := New(testDB(t), "panel:boot-a", testConfig())
	cancelled := make(chan struct{})
	if _, err := e.Submit(t.Context(), &Spec{Kind: KindStart, LockKey: "instance:cancel"},
		func(ctx context.Context, _ *Handle) Outcome {
			<-ctx.Done()
			close(cancelled)
			return Outcome{Status: "failed"}
		}); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	e.Shutdown(ctx)
	select {
	case <-cancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("active job did not observe shutdown cancellation")
	}
}

// TestSubmitRejectsSecondHolder asserts that two concurrent submissions on the same lock
// produce one job row and one conflict carrying its id (ADR-030).
func TestSubmitRejectsSecondHolder(t *testing.T) {
	e := New(testDB(t), "panel:boot-a", testConfig())
	block := make(chan struct{})
	started := make(chan struct{}, 2)

	blocking := func(_ context.Context, _ *Handle) Outcome {
		started <- struct{}{}
		<-block
		return Outcome{Status: "succeeded"}
	}

	var wg sync.WaitGroup
	results := make([]error, 2)
	jobs := make([]*store.Job, 2)
	for i := range 2 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			j, err := e.Submit(t.Context(), &Spec{Kind: KindStart, LockKey: "instance:race"}, blocking)
			jobs[i], results[i] = j, err
		}(i)
	}
	wg.Wait()
	close(block)

	var successes, conflicts int
	var conflict *store.JobConflict
	for i := range 2 {
		switch {
		case results[i] == nil:
			successes++
		case errors.As(results[i], &conflict):
			conflicts++
		default:
			t.Fatalf("unexpected error: %v", results[i])
		}
	}
	if successes != 1 || conflicts != 1 {
		t.Fatalf("successes=%d conflicts=%d, want 1 and 1", successes, conflicts)
	}

	var winner *store.Job
	for _, j := range jobs {
		if j != nil {
			winner = j
		}
	}
	if conflict.JobID != winner.ID || conflict.Kind != "start" {
		t.Errorf("conflict = %+v, want job %s (start)", conflict, winner.ID)
	}
	<-started // the winner's runner always sends before blocking on release
}

func TestSubmitMultipleLocksIsAtomicOnConflict(t *testing.T) {
	db := testDB(t)
	e := New(db, "panel:boot-a", testConfig())

	release := make(chan struct{})
	started := make(chan struct{})
	holder, err := e.Submit(t.Context(), &Spec{
		Kind: KindStart, LockKey: InstanceLockKey("source"),
	}, func(context.Context, *Handle) Outcome {
		close(started)
		<-release
		return Outcome{Status: "succeeded"}
	})
	if err != nil {
		t.Fatal(err)
	}
	<-started
	defer func() {
		close(release)
		waitForTerminal(t, db, holder.ID)
	}()

	_, err = e.Submit(t.Context(), &Spec{
		Kind:     KindClone,
		LockKey:  InstanceLockKey("destination"),
		LockKeys: []string{InstanceLockKey("source")},
	}, noop)
	var conflict *store.JobConflict
	if !errors.As(err, &conflict) {
		t.Fatalf("Submit() error = %v, want *store.JobConflict", err)
	}
	if conflict.JobID != holder.ID {
		t.Errorf("conflict job = %q, want %q", conflict.JobID, holder.ID)
	}

	probe, err := e.Submit(t.Context(), &Spec{
		Kind: KindStart, LockKey: InstanceLockKey("destination"),
	}, noop)
	if err != nil {
		t.Fatalf("destination lock leaked after failed multi-lock claim: %v", err)
	}
	waitForTerminal(t, db, probe.ID)
}

func TestSubmitMultipleLocksReleasesEveryLock(t *testing.T) {
	db := testDB(t)
	e := New(db, "panel:boot-a", testConfig())

	release := make(chan struct{})
	started := make(chan struct{})
	clone, err := e.Submit(t.Context(), &Spec{
		Kind:     KindClone,
		LockKey:  InstanceLockKey("destination"),
		LockKeys: []string{InstanceLockKey("source")},
	}, func(context.Context, *Handle) Outcome {
		close(started)
		<-release
		return Outcome{Status: "succeeded"}
	})
	if err != nil {
		t.Fatal(err)
	}
	<-started

	for _, instanceID := range []string{"source", "destination"} {
		_, err := e.Submit(t.Context(), &Spec{
			Kind: KindStart, LockKey: InstanceLockKey(instanceID),
		}, noop)
		var conflict *store.JobConflict
		if !errors.As(err, &conflict) {
			t.Errorf("probe %q error = %v, want *store.JobConflict", instanceID, err)
		}
		if conflict != nil && conflict.JobID != clone.ID {
			t.Errorf("probe %q conflicts with job %q, want %q", instanceID, conflict.JobID, clone.ID)
		}
	}

	close(release)
	waitForTerminal(t, db, clone.ID)

	for _, instanceID := range []string{"source", "destination"} {
		probe, err := e.Submit(t.Context(), &Spec{
			Kind: KindStart, LockKey: InstanceLockKey(instanceID),
		}, noop)
		if err != nil {
			t.Errorf("probe %q after finish: %v", instanceID, err)
			continue
		}
		waitForTerminal(t, db, probe.ID)
	}
}

// TestWorkRunsOutsideAnyTransaction is the instrumented check that C1 holds: nothing calls
// Docker, the filesystem or the network between BEGIN and COMMIT on the
// writer pool. Proven structurally here: while the Runner is still running (after Submit
// returned, so the Claim transaction has already committed), a completely unrelated write
// against the same single-connection writer pool must not block — if Claim's transaction
// were still open, this UPDATE would deadlock against the same connection.
func TestWorkRunsOutsideAnyTransaction(t *testing.T) {
	db := testDB(t)
	e := New(db, "panel:boot-a", testConfig())

	inWork := make(chan struct{})
	release := make(chan struct{})
	runner := func(ctx context.Context, h *Handle) Outcome {
		close(inWork)
		<-release
		return Outcome{Status: "succeeded"}
	}

	_, err := e.Submit(t.Context(), &Spec{Kind: KindStart, LockKey: "instance:txn"}, runner)
	if err != nil {
		t.Fatal(err)
	}
	<-inWork

	done := make(chan error, 1)
	go func() {
		_, err := db.Writer.ExecContext(t.Context(), `INSERT INTO kv (key, value, updated_at) VALUES (?, ?, ?)`,
			"probe", "1", store.Now())
		done <- err
	}()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("concurrent write while work runs: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("concurrent write blocked — the claim transaction is still open during work")
	}
	close(release)
}

// TestLeaseLossAbandonsWithoutTerminalStatus is C17: a worker whose lease_owner changes out
// from under it stops and writes no terminal status.
func TestLeaseLossAbandonsWithoutTerminalStatus(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db := testDB(t)
		cfg := testConfig()
		e := New(db, "panel:boot-a", cfg)

		var sawCancel atomic.Bool
		started := make(chan struct{})
		runner := func(ctx context.Context, h *Handle) Outcome {
			close(started)
			<-ctx.Done()
			sawCancel.Store(true)
			return Outcome{Status: "succeeded"} // must never reach the database
		}

		j, err := e.Submit(t.Context(), &Spec{Kind: KindStart, LockKey: "instance:lease"}, runner)
		if err != nil {
			t.Fatal(err)
		}
		<-started

		// Simulate the crash-recovery sweep taking the row over under a different boot.
		if _, err := db.Writer.ExecContext(t.Context(),
			`UPDATE job_runs SET lease_owner = ? WHERE id = ?`, "panel:boot-b", j.ID); err != nil {
			t.Fatal(err)
		}

		// A full lease period on the bubble's clock is several renewal ticks, and Wait
		// returns once the runner and run() have done everything that follows from them.
		time.Sleep(cfg.LeaseTTL)
		synctest.Wait()

		if !sawCancel.Load() {
			t.Fatal("runner never observed lease loss")
		}
		got, err := db.JobByID(t.Context(), j.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status != "running" {
			t.Errorf("status = %q, want running (no terminal status written)", got.Status)
		}
	})
}

// TestLogCappedAtFinish asserts that a job producing far more than jobs.log_cap of output
// ends with exactly one, bounded log value.
func TestLogCappedAtFinish(t *testing.T) {
	db := testDB(t)
	cfg := testConfig()
	cfg.LogCap = 1024
	e := New(db, "panel:boot-a", cfg)

	line := strings.Repeat("x", 100)
	runner := func(ctx context.Context, h *Handle) Outcome {
		for range 200 { // 200 * ~101 bytes ~= 20 KiB, far past the 1 KiB cap
			h.Log(line)
		}
		return Outcome{Status: "succeeded"}
	}

	j, err := e.Submit(t.Context(), &Spec{Kind: KindStart, LockKey: "instance:log"}, runner)
	if err != nil {
		t.Fatal(err)
	}
	waitForTerminal(t, db, j.ID)

	got, err := db.JobByID(t.Context(), j.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Log == nil {
		t.Fatal("log not persisted")
	}
	if len(*got.Log) > cfg.LogCap {
		t.Errorf("log length = %d, want <= %d", len(*got.Log), cfg.LogCap)
	}
	if !strings.Contains(*got.Log, "truncated") {
		t.Error("log does not carry the truncation marker")
	}
}

// TestCancelPastPointOfNoReturn asserts a cancel is refused past the point of no return.
func TestCancelPastPointOfNoReturn(t *testing.T) {
	db := testDB(t)
	e := New(db, "panel:boot-a", testConfig())
	e.RegisterCancelPolicy(KindProvision, func(checkpoint string) (bool, string) {
		return checkpoint == "", "cloned" // only cancellable before the first checkpoint
	})

	block := make(chan struct{})
	runner := func(ctx context.Context, h *Handle) Outcome {
		<-block
		return Outcome{Status: "succeeded"}
	}
	j, err := e.Submit(t.Context(), &Spec{Kind: KindProvision, LockKey: "instance:cancel"}, runner)
	if err != nil {
		t.Fatal(err)
	}
	defer close(block)

	if _, err := db.Writer.ExecContext(t.Context(),
		`UPDATE job_runs SET checkpoint = ? WHERE id = ?`, "cloned", j.ID); err != nil {
		t.Fatal(err)
	}

	err = e.Cancel(t.Context(), j.ID)
	var notCancellable *ErrNotCancellable
	if !errors.As(err, &notCancellable) {
		t.Fatalf("cancel past checkpoint: got %v, want *ErrNotCancellable", err)
	}
	if notCancellable.Phase != "cloned" {
		t.Errorf("phase = %q, want cloned", notCancellable.Phase)
	}
}

// TestACancelThatComesTooLateIsRefused asserts a job that passes its point of no return while a cancel is being
// decided is not marked as cancelled.
func TestACancelThatComesTooLateIsRefused(t *testing.T) {
	db := testDB(t)
	e := New(db, "panel:boot-a", testConfig())
	started, release := make(chan *Handle, 1), make(chan struct{})
	var h *Handle
	e.RegisterCancelPolicy(KindProvision, func(checkpoint string) (bool, string) {
		if checkpoint == "" && h != nil {
			if err := h.Checkpoint(t.Context(), "past"); err != nil {
				t.Error(err)
			}
			return true, ""
		}
		return checkpoint == "", "the end"
	})
	j, err := e.Submit(t.Context(), &Spec{Kind: KindProvision, LockKey: "instance:late"},
		func(_ context.Context, jh *Handle) Outcome {
			started <- jh
			<-release
			return Outcome{Status: StatusSucceeded}
		})
	if err != nil {
		t.Fatal(err)
	}
	h = <-started
	var refused *ErrNotCancellable
	if err := e.Cancel(t.Context(), j.ID); !errors.As(err, &refused) || refused.Phase != "the end" {
		t.Errorf("cancel = %v, want it refused", err)
	}
	if h.CancelRequested(t.Context()) {
		t.Error("the job is asked to cancel all the same")
	}
	close(release)
	e.Shutdown(t.Context())
}

// TestCancelBeforePointOfNoReturn is the same policy's other branch.
func TestCancelBeforePointOfNoReturn(t *testing.T) {
	db := testDB(t)
	e := New(db, "panel:boot-a", testConfig())
	e.RegisterCancelPolicy(KindProvision, func(checkpoint string) (bool, string) {
		return checkpoint == "", "cloned"
	})

	block := make(chan struct{})
	runner := func(ctx context.Context, h *Handle) Outcome {
		<-block
		return Outcome{Status: "cancelled"}
	}
	j, err := e.Submit(t.Context(), &Spec{Kind: KindProvision, LockKey: "instance:cancel2"}, runner)
	if err != nil {
		t.Fatal(err)
	}
	defer close(block)

	if err := e.Cancel(t.Context(), j.ID); err != nil {
		t.Fatalf("cancel before checkpoint: %v", err)
	}
	got, err := db.JobByID(t.Context(), j.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.CancelRequestedAt == nil {
		t.Error("cancel_requested_at not set")
	}
}

// TestAJobSaysWhetherItCanBeCancelled asserts the row and the live events of a job agree on whether a cancel is still
// taken: until its point of no return, again once it is past it, and never after one was asked for or at the end.
func TestAJobSaysWhetherItCanBeCancelled(t *testing.T) {
	db := testDB(t)
	e := New(db, "panel:boot-a", testConfig())
	e.RegisterCancelPolicy(
		KindProvision,
		func(checkpoint string) (bool, string) { return checkpoint != "past", "the end" },
	)
	var mu sync.Mutex
	var live []bool
	last := func() (cancellable bool, events int) {
		mu.Lock()
		defer mu.Unlock()
		if len(live) == 0 {
			return false, 0
		}
		return live[len(live)-1], len(live)
	}
	var id string
	check := func(when string, want bool) {
		t.Helper()
		row, err := e.Get(t.Context(), id)
		if err != nil {
			t.Error(err)
			return
		}
		if got := e.Cancellable(row); got != want {
			t.Errorf("%s: the row says %t, want %t", when, got, want)
		}
		if got, _ := last(); got != want {
			t.Errorf("%s: the last event says %t, want %t", when, got, want)
		}
	}
	started, checked := make(chan struct{}), make(chan struct{})
	j, err := e.Submit(t.Context(), &Spec{Kind: KindProvision, LockKey: "instance:tells"},
		func(ctx context.Context, h *Handle) Outcome {
			<-started
			h.Progress(ctx, 10, "preparing")
			check("at first", true)
			for _, step := range []struct {
				checkpoint string
				write      func(context.Context, string) error
				want       bool
			}{{"past", h.Checkpoint, false}, {"", h.Checkpoint, true}, {"past", h.CheckpointDurably, false}, {"", h.Checkpoint, true}} {
				if err := step.write(ctx, step.checkpoint); err != nil {
					t.Error(err)
				}
				check("at checkpoint "+step.checkpoint, step.want)
			}
			_, before := last()
			if err := h.Checkpoint(ctx, "before"); err != nil {
				t.Error(err)
			}
			if _, now := last(); now != before {
				t.Error("a checkpoint that changes nothing for a cancel sent an event")
			}
			if err := e.Cancel(ctx, h.ID()); err != nil {
				t.Error(err)
			}
			check("once cancelled", false)
			h.Progress(ctx, 20, "stopping")
			check("while it stops", false)
			if err := h.Checkpoint(ctx, "after"); err != nil {
				t.Error(err)
			}
			check("at a later checkpoint", false)
			close(checked)
			return Outcome{Status: StatusCancelled}
		})
	if err != nil {
		t.Fatal(err)
	}
	id = j.ID
	t.Cleanup(e.Subscribe(id, func(ev Event) {
		mu.Lock()
		defer mu.Unlock()
		if ev.LogLine == "" {
			live = append(live, ev.Cancellable)
		}
	}))
	close(started)
	<-checked
	waitForTerminal(t, db, id)
	check("at the end", false)
}

// TestTheEndOfAJobTakesNoCancel asserts the event that ends a job says no, for a job that took a cancel until then.
func TestTheEndOfAJobTakesNoCancel(t *testing.T) {
	e := New(testDB(t), "panel:boot-a", testConfig())
	e.RegisterCancelPolicy(KindProvision, func(string) (bool, string) { return true, "" })
	release, events := make(chan struct{}), make(chan Event, 10)
	j, err := e.Submit(t.Context(), &Spec{Kind: KindProvision, LockKey: "instance:ends"},
		func(ctx context.Context, h *Handle) Outcome {
			<-release
			h.Progress(ctx, 50, "working")
			return Outcome{Status: StatusSucceeded}
		})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.Subscribe(j.ID, func(ev Event) { events <- ev }))
	close(release)
	for _, want := range []Event{
		{Status: StatusRunning, Progress: 50, Message: "working", Cancellable: true},
		{Status: StatusSucceeded, Progress: 50},
	} {
		select {
		case got := <-events:
			if got != want {
				t.Errorf("event = %+v, want %+v", got, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("no event %+v", want)
		}
	}
}

// TestOnlyAKindWithAPolicyCanBeCancelled asserts the row of a running job without one says no, and a queued job of
// any kind says yes, as Cancel does.
func TestOnlyAKindWithAPolicyCanBeCancelled(t *testing.T) {
	e := New(testDB(t), "panel:boot-a", testConfig())
	for status, want := range map[string]bool{StatusQueued: true, StatusRunning: false, StatusFailed: false} {
		if got := e.Cancellable(&store.Job{Kind: KindStart.String(), Status: status}); got != want {
			t.Errorf("a %s job without a policy: %t, want %t", status, got, want)
		}
	}
}

// TestSubmitAndRunSucceeds is the straightforward path, exercised once end to end so the
// happy path is not only proven by teardown of the harder tests above.
func TestSubmitAndRunSucceeds(t *testing.T) {
	db := testDB(t)
	e := New(db, "panel:boot-a", testConfig())

	j, err := e.Submit(t.Context(), &Spec{Kind: KindStart, LockKey: "instance:ok"}, noop)
	if err != nil {
		t.Fatal(err)
	}
	waitForTerminal(t, db, j.ID)

	got, err := db.JobByID(t.Context(), j.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "succeeded" {
		t.Errorf("status = %q, want succeeded", got.Status)
	}

	// The lock must be released: a second submission on the same key now succeeds.
	if _, err := e.Submit(t.Context(), &Spec{Kind: KindStart, LockKey: "instance:ok"}, noop); err != nil {
		t.Fatalf("re-submit after finish: %v", err)
	}
}

// TestHandleAfterFinishRunsOnceTheFinishCommitted asserts what a runner registers with
// Handle.AfterFinish runs once the job's terminal status is committed, ahead of the outcome's
// own AfterFinish.
func TestHandleAfterFinishRunsOnceTheFinishCommitted(t *testing.T) {
	db := testDB(t)
	e := New(db, "panel:boot-a", testConfig())
	var mu sync.Mutex
	var order []string
	note := func(step string) {
		mu.Lock()
		defer mu.Unlock()
		order = append(order, step)
	}
	done := make(chan struct{})
	runner := func(_ context.Context, h *Handle) Outcome {
		h.AfterFinish(func(ctx context.Context) {
			job, err := db.JobByID(ctx, h.jobID)
			if err != nil || job == nil {
				note("handle without its job")
				return
			}
			note("handle after " + job.Status)
		})
		return Outcome{Status: StatusSucceeded, AfterFinish: func(context.Context) {
			note("outcome")
			close(done)
		}}
	}

	if _, err := e.Submit(t.Context(), &Spec{Kind: KindStart, LockKey: "instance:after"}, runner); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the outcome's AfterFinish never ran")
	}

	mu.Lock()
	defer mu.Unlock()
	if want := []string{"handle after succeeded", "outcome"}; strings.Join(order, ",") != strings.Join(want, ",") {
		t.Errorf("after-finish order = %v, want %v", order, want)
	}
}

// TestAFailedJobKeepsItsErrorCodeAndMessage is what the job row is for after the fact: the
// code the SPA translates, the message an operator reads, and the log that explains it. A
// job that says nothing stores NULL for each, which the API renders as absent rather than
// as an empty error.
func TestAFailedJobKeepsItsErrorCodeAndMessage(t *testing.T) {
	db := testDB(t)
	e := New(db, "panel:boot-a", testConfig())

	failing := func(_ context.Context, h *Handle) Outcome {
		h.Log("world file missing on disk")
		return Outcome{Status: "failed", ErrorCode: "world_missing", Error: "the world Dedicated is not on disk"}
	}
	failed, err := e.Submit(t.Context(), &Spec{Kind: KindStart, LockKey: "instance:fail"}, failing)
	if err != nil {
		t.Fatal(err)
	}
	quiet, err := e.Submit(t.Context(), &Spec{Kind: KindStart, LockKey: "instance:quiet"}, noop)
	if err != nil {
		t.Fatal(err)
	}
	waitForTerminal(t, db, failed.ID)
	waitForTerminal(t, db, quiet.ID)

	got, err := db.JobByID(t.Context(), failed.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "failed" {
		t.Errorf("status = %q, want failed", got.Status)
	}
	if got.ErrorCode == nil || *got.ErrorCode != "world_missing" {
		t.Errorf("error_code = %v, want world_missing", got.ErrorCode)
	}
	if got.Error == nil || *got.Error != "the world Dedicated is not on disk" {
		t.Errorf("error = %v, want the runner's message", got.Error)
	}
	if got.Log == nil || !strings.Contains(*got.Log, "world file missing on disk") {
		t.Errorf("log = %v, want the line the runner wrote", got.Log)
	}

	clean, err := db.JobByID(t.Context(), quiet.ID)
	if err != nil {
		t.Fatal(err)
	}
	if clean.ErrorCode != nil || clean.Error != nil || clean.Log != nil {
		t.Errorf("a silent success stored error_code=%v error=%v log=%v; want NULL for each",
			clean.ErrorCode, clean.Error, clean.Log)
	}
}

func waitForTerminal(t *testing.T, db *store.DB, jobID string) {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		j, err := db.JobByID(t.Context(), jobID)
		if err != nil {
			t.Fatal(err)
		}
		if j != nil && j.Status != "running" {
			return
		}
		select {
		case <-deadline:
			t.Fatal("job never reached a terminal status")
		case <-time.After(5 * time.Millisecond):
		}
	}
}

// TestStateIsAnnouncedAfterEachTransactionCommits is 14 §4.4 from the engine's side: the
// panel's live state topic is fed from exactly two moments here, and both are after a
// commit.
//
// It also pins where those moments are. Announcing from inside OnClaim or OnFinish
// would announce a transition that can still roll back, and on a lossless topic the client
// gets no correction it can distinguish from the original.
func TestStateIsAnnouncedAfterEachTransactionCommits(t *testing.T) {
	db := testDB(t)
	e := New(db, "panel:boot-a", testConfig())

	var mu sync.Mutex
	var announced []string
	e.Announce(func(_ context.Context, instanceID string) {
		mu.Lock()
		defer mu.Unlock()
		// The row has to be readable as its new state by the time this runs, or the
		// publisher would announce what the transaction was about to undo.
		announced = append(announced, instanceID)
	})

	instanceID := "inst-a"
	if _, err := db.Writer.ExecContext(context.Background(), `INSERT INTO instances (
		id, name, state, data_dir, base_port, server_name, world_name, password,
		crossplay_instance_id, created_at, updated_at
	) VALUES (?, 'a', 'stopped', '/srv/a', 2456, 'A', 'W', 'v1.k.n.c', 'cp-a', ?, ?)`,
		instanceID, store.Now(), store.Now()); err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	_, err := e.Submit(context.Background(), &Spec{
		Kind: KindStart, LockKey: "instance:" + instanceID,
		InstanceID: &instanceID, InstanceName: "a",
	}, func(context.Context, *Handle) Outcome {
		mu.Lock()
		atClaim := len(announced)
		mu.Unlock()
		if atClaim != 1 {
			t.Errorf("the claim announced %d times, want 1", atClaim)
		}
		close(done)
		return Outcome{Status: "succeeded"}
	})
	if err != nil {
		t.Fatal(err)
	}
	<-done

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(announced)
		mu.Unlock()
		if n == 2 {
			return
		}
		time.Sleep(time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	t.Fatalf("announcements = %v, want one at claim and one at finish", announced)
}

// TestAGlobalJobAnnouncesNothing: a job with no instance has no instance state to publish,
// and calling the publisher with an empty id would make it read a row that cannot exist.
func TestAGlobalJobAnnouncesNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := New(testDB(t), "panel:boot-a", testConfig())
		var calls atomic.Int64
		e.Announce(func(context.Context, string) { calls.Add(1) })

		if _, err := e.Submit(t.Context(), &Spec{
			Kind: KindStart, LockKey: "global:test",
		}, noop); err != nil {
			t.Fatal(err)
		}
		// Every goroutine the job started has finished or is parked, so an announcement
		// that was going to happen has happened.
		synctest.Wait()
		if got := calls.Load(); got != 0 {
			t.Errorf("a global job announced %d instance transitions", got)
		}
	})
}

// TestProgressWritesEveryStepInsideTheThrottleWindow is the throttle's boundary. It exists
// to spare the single writer a firehose of percentage changes (10 §4.1, C2), and the
// percentages it drops are recoverable — a later call carries a later number. A step
// *message* is not: a job that reports "creating directories" and then blocks for ten
// minutes inside the next step has told the operator the wrong thing with no correction
// coming.
func TestProgressWritesEveryStepInsideTheThrottleWindow(t *testing.T) {
	db := testDB(t)
	cfg := testConfig()
	// Long enough that the throttle certainly engages, rather than racing it.
	cfg.ProgressInterval = time.Minute
	e := New(db, "panel:boot-a", cfg)

	stepped := make(chan struct{})
	release := make(chan struct{})
	runner := func(ctx context.Context, h *Handle) Outcome {
		h.Progress(ctx, 2, "creating directories")
		h.Progress(ctx, 10, "downloading game files")
		close(stepped)
		<-release
		return Outcome{Status: "succeeded"}
	}

	j, err := e.Submit(t.Context(), &Spec{Kind: KindProvision, LockKey: "instance:throttle"}, runner)
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	<-stepped
	defer close(release)

	// Read while the runner is still inside the step. Finish writes the final progress from
	// the handle's snapshot, so a row read afterwards would report the value this asserts
	// never reached it.
	row, err := db.JobByID(t.Context(), j.ID)
	if err != nil {
		t.Fatalf("JobByID: %v", err)
	}
	got := ""
	if row.Message != nil {
		got = *row.Message
	}
	if got != "downloading game files" {
		t.Errorf("row message = %q, want the step the job is actually in", got)
	}
	if row.Progress != 10 {
		t.Errorf("row progress = %d, want 10", row.Progress)
	}
}

// TestProgressThrottlesRepeatsOfOneStep is the other half: the firehose the throttle is for.
// A step that reports a moving percentage under one message — a clone, a download — must
// still reach the writer at most once per interval.
func TestProgressThrottlesRepeatsOfOneStep(t *testing.T) {
	db := testDB(t)
	cfg := testConfig()
	cfg.ProgressInterval = time.Minute
	e := New(db, "panel:boot-a", cfg)

	stepped := make(chan struct{})
	release := make(chan struct{})
	runner := func(ctx context.Context, h *Handle) Outcome {
		for pct := 20; pct <= 60; pct += 10 {
			h.Progress(ctx, pct, "cloning game files")
		}
		close(stepped)
		<-release
		return Outcome{Status: "succeeded"}
	}

	j, err := e.Submit(t.Context(), &Spec{Kind: KindProvision, LockKey: "instance:firehose"}, runner)
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	<-stepped
	defer close(release)

	row, err := db.JobByID(t.Context(), j.ID)
	if err != nil {
		t.Fatalf("JobByID: %v", err)
	}
	if row.Progress != 20 {
		t.Errorf("row progress = %d, want 20 — four later percentages under one message "+
			"must have been throttled", row.Progress)
	}
}

func auditRecords(t *testing.T, db *store.DB) []store.AuditRecord {
	t.Helper()
	rows, err := db.ListAuditLog(t.Context(), &store.AuditFilter{}, "", "", 50)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func jobRunCount(t *testing.T, db *store.DB) int {
	t.Helper()
	var n int
	if err := db.Reader.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM job_runs`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestSubmitWritesTheAuditEntryWithTheJobID(t *testing.T) {
	db := testDB(t)
	e := New(db, "panel:boot-a", testConfig())
	audit := &store.AuditEntry{
		UserID: "u1", ActorName: "ada", InstanceID: "i1", InstanceName: "alpha",
		Action: store.AuditInstancesStart, Detail: `{"k":"v"}`, IP: "203.0.113.9",
	}

	j, err := e.Submit(t.Context(), &Spec{Kind: KindStart, LockKey: "instance:audited", Audit: audit}, noop)
	if err != nil {
		t.Fatal(err)
	}
	waitForTerminal(t, db, j.ID)

	rows := auditRecords(t, db)
	if len(rows) != 1 {
		t.Fatalf("audit rows = %d, want 1", len(rows))
	}
	rec := rows[0]
	if rec.JobID == nil || *rec.JobID != j.ID {
		t.Errorf("job_id = %v, want %s", rec.JobID, j.ID)
	}
	if rec.Action != "instances.start" || rec.Detail == nil || *rec.Detail != `{"k":"v"}` ||
		rec.IP == nil || *rec.IP != "203.0.113.9" {
		t.Errorf("row = %+v, want the spec's action, detail and ip", rec)
	}
	if rec.Actor == nil || *rec.Actor != "ada" || rec.Instance == nil || *rec.Instance != "alpha" {
		t.Errorf("actor = %v, instance = %v, want ada, alpha", rec.Actor, rec.Instance)
	}
	if rec.Outcome == nil || *rec.Outcome != store.AuditRequested {
		t.Errorf("stored outcome = %v, want %s", rec.Outcome, store.AuditRequested)
	}
	if rec.JobStatus == nil || *rec.JobStatus != "succeeded" {
		t.Errorf("job status = %v, want succeeded", rec.JobStatus)
	}
	if audit.JobID != "" {
		t.Errorf("the caller's entry was given job id %q; the engine must write a copy", audit.JobID)
	}
}

func TestSubmitWithoutAuditWritesNoEntry(t *testing.T) {
	db := testDB(t)
	e := New(db, "panel:boot-a", testConfig())

	claimed := false
	j, err := e.Submit(t.Context(), &Spec{
		Kind: KindStart, LockKey: "instance:plain",
		OnClaim: func(context.Context, *sql.Tx) error { claimed = true; return nil },
	}, noop)
	if err != nil {
		t.Fatal(err)
	}
	waitForTerminal(t, db, j.ID)

	if !claimed {
		t.Error("OnClaim did not run when there was no audit entry")
	}
	if rows := auditRecords(t, db); len(rows) != 0 {
		t.Errorf("audit rows = %d, want 0", len(rows))
	}
}

func TestSubmitRunsOnClaimBeforeTheAuditEntry(t *testing.T) {
	for _, tc := range []struct {
		name        string
		onClaimErr  error
		wantAudit   int
		wantJobRows int
	}{
		{"both succeed", nil, 1, 1},
		{"a failing OnClaim writes no entry and no job", errors.New("state flip refused"), 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := testDB(t)
			e := New(db, "panel:boot-a", testConfig())

			auditRowsSeen := -1
			spec := &Spec{
				Kind: KindStart, LockKey: "instance:ordered",
				Audit: &store.AuditEntry{UserID: "u1", Action: store.AuditInstancesStart},
				OnClaim: func(ctx context.Context, tx *sql.Tx) error {
					err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_log`).Scan(&auditRowsSeen)
					if err != nil {
						return err
					}
					return tc.onClaimErr
				},
			}
			j, err := e.Submit(t.Context(), spec, noop)
			if !errors.Is(err, tc.onClaimErr) {
				t.Fatalf("Submit() error = %v, want %v", err, tc.onClaimErr)
			}
			if j != nil {
				waitForTerminal(t, db, j.ID)
			}

			if auditRowsSeen != 0 {
				t.Errorf("OnClaim saw %d audit rows, want 0: the entry is written after the hook", auditRowsSeen)
			}
			if got := len(auditRecords(t, db)); got != tc.wantAudit {
				t.Errorf("audit rows = %d, want %d", got, tc.wantAudit)
			}
			if got := jobRunCount(t, db); got != tc.wantJobRows {
				t.Errorf("job rows = %d, want %d", got, tc.wantJobRows)
			}
		})
	}
}

func TestSubmitConflictLeavesNoAuditEntry(t *testing.T) {
	for _, tc := range []struct {
		name string
		spec Spec
	}{
		{
			"primary lock held",
			Spec{Kind: KindStop, LockKey: InstanceLockKey("held")},
		},
		{
			"supplemental lock held",
			Spec{Kind: KindClone, LockKey: InstanceLockKey("free"), LockKeys: []string{InstanceLockKey("held")}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := testDB(t)
			e := New(db, "panel:boot-a", testConfig())

			release := make(chan struct{})
			started := make(chan struct{})
			holder, err := e.Submit(t.Context(), &Spec{Kind: KindStart, LockKey: InstanceLockKey("held")},
				func(context.Context, *Handle) Outcome {
					close(started)
					<-release
					return Outcome{Status: "succeeded"}
				})
			if err != nil {
				t.Fatal(err)
			}
			<-started
			defer func() {
				close(release)
				waitForTerminal(t, db, holder.ID)
			}()

			spec := tc.spec
			spec.Audit = &store.AuditEntry{UserID: "u1", Action: store.AuditInstancesStop}
			_, err = e.Submit(t.Context(), &spec, noop)
			var conflict *store.JobConflict
			if !errors.As(err, &conflict) {
				t.Fatalf("Submit() error = %v, want *store.JobConflict", err)
			}

			if rows := auditRecords(t, db); len(rows) != 0 {
				t.Errorf("audit rows = %d after a rejected submission, want 0", len(rows))
			}
			if got := jobRunCount(t, db); got != 1 {
				t.Errorf("job rows = %d, want only the holder's", got)
			}
		})
	}
}

// TestSubmitRollsBackTheClaimWhenTheAuditEntryCannotBeWritten makes the entry's insert fail
// with a duplicate id: the job row and its lock must not survive without their audit entry.
func TestSubmitRollsBackTheClaimWhenTheAuditEntryCannotBeWritten(t *testing.T) {
	db := testDB(t)
	e := New(db, "panel:boot-a", testConfig())
	if err := db.WriteAuditLog(
		t.Context(),
		&store.AuditEntry{ID: "taken", Action: store.AuditInstancesStop},
	); err != nil {
		t.Fatal(err)
	}

	_, err := e.Submit(t.Context(), &Spec{
		Kind: KindStart, LockKey: "instance:rollback",
		Audit: &store.AuditEntry{ID: "taken", UserID: "u1", Action: store.AuditInstancesStart},
	}, noop)
	if err == nil {
		t.Fatal("Submit() succeeded although its audit entry could not be written")
	}
	var conflict *store.JobConflict
	if errors.As(err, &conflict) {
		t.Fatalf("Submit() error = %v, want a write failure, not a lock conflict", err)
	}

	if got := jobRunCount(t, db); got != 0 {
		t.Errorf("job rows = %d, want 0", got)
	}
	if rows := auditRecords(t, db); len(rows) != 1 {
		t.Errorf("audit rows = %d, want only the earlier one", len(rows))
	}
	j, err := e.Submit(t.Context(), &Spec{Kind: KindStart, LockKey: "instance:rollback"}, noop)
	if err != nil {
		t.Fatalf("the lock leaked after the failed claim: %v", err)
	}
	waitForTerminal(t, db, j.ID)
}

// TestSubmitRefusesDiskWorkBelowTheFloor asserts a kind that needs room is refused while the
// data root is below its floor and accepted once space is freed, and that other kinds always run.
func TestSubmitRefusesDiskWorkBelowTheFloor(t *testing.T) {
	db := testDB(t)
	free := uint64(10)
	cfg := testConfig()
	cfg.FreeSpace = func() (uint64, error) { return free, nil }
	cfg.FreeSpaceFloor = 100
	e := New(db, "panel:boot-a", cfg)

	_, err := e.Submit(t.Context(), &Spec{Kind: KindBackup, LockKey: "instance:full"}, noop)
	var lowDisk *LowDiskError
	if !errors.As(err, &lowDisk) || lowDisk.Free != 10 || lowDisk.Floor != 100 {
		t.Fatalf("backup below the floor = %v, want LowDiskError{10, 100}", err)
	}
	stop, err := e.Submit(t.Context(), &Spec{Kind: KindStop, LockKey: "instance:full"}, noop)
	if err != nil {
		t.Fatalf("stop below the floor: %v", err)
	}
	waitForTerminal(t, db, stop.ID)

	free = 1000
	if _, err := e.Submit(t.Context(), &Spec{Kind: KindBackup, LockKey: "instance:full"}, noop); err != nil {
		t.Fatalf("backup after space was freed: %v", err)
	}
}

// fakeSpace is disk space that is refused with full, and counts what happens to it.
type fakeSpace struct {
	full                          error
	reserved, released, cancelled atomic.Int32
}

func (s *fakeSpace) Reserve() error { s.reserved.Add(1); return s.full }
func (s *fakeSpace) Release()       { s.released.Add(1) }
func (s *fakeSpace) Cancel()        { s.cancelled.Add(1) }

// TestAJobHoldsItsSpaceUntilItEnds asserts space is reserved before a job exists, refuses the job when it is not
// free, and is given back when the job ends or could not be claimed.
func TestAJobHoldsItsSpaceUntilItEnds(t *testing.T) {
	db := testDB(t)
	e := New(db, "panel:boot-a", testConfig())
	errFull := errors.New("full")
	if _, err := e.Submit(t.Context(), &Spec{
		Kind: KindBackup, LockKey: "instance:a", Space: &fakeSpace{full: errFull},
	}, noop); !errors.Is(err, errFull) {
		t.Fatalf("Submit without space = %v, want %v", err, errFull)
	}
	if held, err := db.HeldLockKeys(t.Context()); err != nil || len(held) != 0 {
		t.Fatalf("locks of a refused job = %v, %v", held, err)
	}

	space, run := &fakeSpace{}, make(chan struct{})
	j, err := e.Submit(t.Context(), &Spec{Kind: KindBackup, LockKey: "instance:a", Space: space},
		func(context.Context, *Handle) Outcome { <-run; return Outcome{Status: StatusSucceeded} })
	if err != nil {
		t.Fatal(err)
	}
	second := &fakeSpace{}
	var conflict *store.JobConflict
	if _, err := e.Submit(t.Context(), &Spec{
		Kind: KindBackup, LockKey: "instance:a", Space: second,
	}, noop); !errors.As(err, &conflict) {
		t.Fatalf("Submit on a held lock = %v, want a conflict", err)
	}
	if second.reserved.Load() != 1 || second.cancelled.Load() != 1 {
		t.Errorf("a job that lost its claim reserved %d times and cancelled %d, want 1 and 1",
			second.reserved.Load(), second.cancelled.Load())
	}
	if _, err := e.Submit(t.Context(), &Spec{
		Kind: KindBackup, LockKey: "instance:b", LockKeys: []string{"instance:a"}, Space: &fakeSpace{full: errFull},
	}, noop); !errors.As(err, &conflict) || conflict.JobID != j.ID {
		t.Errorf("Submit without space beside the job in its way = %v, want a conflict with that job", err)
	}
	if space.reserved.Load() != 1 || space.released.Load() != 0 {
		t.Errorf("a running job reserved %d times and released %d, want 1 and 0",
			space.reserved.Load(), space.released.Load())
	}
	close(run)
	waitForTerminal(t, db, j.ID)
	for deadline := time.Now().Add(5 * time.Second); space.released.Load() == 0; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("a finished job still holds its space")
		}
	}
}

// TestEveryKindDeclaresItsDiskUse asserts no kind is missing from the disk-room table.
func TestEveryKindDeclaresItsDiskUse(t *testing.T) {
	for _, k := range Kinds() {
		if _, ok := needsDiskRoom[k]; !ok {
			t.Errorf("kind %s does not say whether it needs disk room", k)
		}
	}
}

func TestPrependFinishRunsBeforeOutcomeFinish(t *testing.T) {
	var order []string
	first := func(context.Context, *sql.Tx) error { order = append(order, "first"); return nil }

	failed := Outcome{Status: StatusFailed}.PrependFinish(first)
	if failed.OnFinish == nil {
		t.Fatal("a failed outcome dropped the prepended finish")
	}
	if err := failed.OnFinish(t.Context(), nil); err != nil {
		t.Fatal(err)
	}

	then := func(context.Context, *sql.Tx) error { order = append(order, "then"); return nil }
	ok := Outcome{Status: StatusSucceeded, OnFinish: then}.PrependFinish(first)
	if err := ok.OnFinish(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if len(order) != 3 || order[1] != "first" || order[2] != "then" {
		t.Errorf("order = %v, want the prepended finish before the outcome's own", order)
	}
	if out := (Outcome{Status: StatusSucceeded}).PrependFinish(nil); out.OnFinish != nil {
		t.Error("a nil finish still installed a hook")
	}
}

// TestAJobKnowsWhichOneItIsAStepOf asserts a job submitted by the work of another is recorded as a step of the
// outermost one, and one submitted after that has ended, by what it set off, as a job of its own.
func TestAJobKnowsWhichOneItIsAStepOf(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	e := New(db, "panel:boot-a", testConfig())
	t.Cleanup(func() { e.Shutdown(context.Background()) })
	submit := func(ctx context.Context, name string, run Runner) string {
		t.Helper()
		j, err := e.Submit(ctx, &Spec{Kind: KindStart, LockKey: "instance:" + name}, run)
		if err != nil {
			t.Fatal(err)
		}
		return j.ID
	}
	var left context.Context
	ids, done := make(chan string, 3), make(chan struct{})
	outer := submit(t.Context(), "outer", func(ctx context.Context, h *Handle) Outcome {
		left = ctx
		step := submit(ctx, "step", func(ctx context.Context, _ *Handle) Outcome {
			ids <- submit(ctx, "inner", noop)
			close(done)
			return Outcome{Status: StatusSucceeded}
		})
		ids <- step
		<-done
		return Outcome{Status: StatusSucceeded, AfterFinish: func(ctx context.Context) {
			ids <- submit(ctx, "after", noop)
		}}
	})
	parents := map[string]string{}
	names := map[string]string{}
	for range 3 {
		id := <-ids
		job, err := db.JobByID(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		names[job.LockKey] = id
		if job.ParentID != nil {
			parents[job.LockKey] = *job.ParentID
		}
	}
	want := map[string]string{"instance:step": outer, "instance:inner": outer}
	if len(names) != 3 || !maps.Equal(parents, want) {
		t.Errorf("parents = %v of %v, want %v and none for the one after it", parents, names, want)
	}

	// Something the job set off that acts once it has ended.
	for ended := false; !ended; time.Sleep(time.Millisecond) {
		e.mu.Lock()
		ended = e.handles[outer] == nil
		e.mu.Unlock()
	}
	late := make(chan string, 1)
	own := submit(context.WithoutCancel(left), "late", func(ctx context.Context, _ *Handle) Outcome {
		late <- submit(ctx, "late-step", noop)
		return Outcome{Status: StatusSucceeded}
	})
	for id, want := range map[string]string{own: "", <-late: own} {
		job, err := db.JobByID(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		got := ""
		if job.ParentID != nil {
			got = *job.ParentID
		}
		if got != want {
			t.Errorf("parent of %s = %q, want %q", job.LockKey, got, want)
		}
	}
}
