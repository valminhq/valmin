package jobs

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/valminhq/valmin/internal/store"
)

// blockedJob submits a job that runs until the returned release is closed.
func blockedJob(t *testing.T, e *Engine, lock string) (job *store.Job, release chan struct{}) {
	t.Helper()
	release = make(chan struct{})
	j, err := e.Submit(t.Context(), &Spec{Kind: KindStart, LockKey: lock},
		func(context.Context, *Handle) Outcome {
			<-release
			return Outcome{Status: StatusSucceeded}
		})
	if err != nil {
		t.Fatal(err)
	}
	return j, release
}

// TestWaitReturnsTheJobOnceItFinishes asserts a waiter wakes on the finish event and gets the
// terminal row.
func TestWaitReturnsTheJobOnceItFinishes(t *testing.T) {
	e := New(testDB(t), "panel:boot-a", testConfig())
	j, release := blockedJob(t, e, "instance:wait")

	got := make(chan *store.Job, 1)
	go func() {
		row, err := e.wait(t.Context(), j.ID, nil, nil)
		if err != nil {
			t.Error(err)
		}
		got <- row
	}()
	time.Sleep(20 * time.Millisecond)
	close(release)

	select {
	case row := <-got:
		if row == nil || row.Status != StatusSucceeded {
			t.Fatalf("Wait = %+v, want a succeeded job", row)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Wait did not return after the job finished")
	}
}

// TestWaitReturnsAJobThatAlreadyFinished asserts a job that ended before Wait was called is
// returned without waiting for an event that already came.
func TestWaitReturnsAJobThatAlreadyFinished(t *testing.T) {
	db := testDB(t)
	e := New(db, "panel:boot-a", testConfig())
	j, err := e.Submit(t.Context(), &Spec{Kind: KindStart, LockKey: "instance:done"}, noop)
	if err != nil {
		t.Fatal(err)
	}
	waitForTerminal(t, db, j.ID)

	row, err := e.wait(t.Context(), j.ID, nil, nil)
	if err != nil || row.Status != StatusSucceeded {
		t.Fatalf("Wait = %+v, %v, want a succeeded job", row, err)
	}
}

// TestWaitReadsTheRowWhenNoEventArrives asserts a job ended without a finish event, as recovery
// does, is still noticed by the periodic re-read.
func TestWaitReadsTheRowWhenNoEventArrives(t *testing.T) {
	db := testDB(t)
	e := New(db, "panel:boot-a", testConfig())
	e.waitRecheck = 20 * time.Millisecond
	j, release := blockedJob(t, e, "instance:silent")
	t.Cleanup(func() { close(release) })

	go func() {
		time.Sleep(50 * time.Millisecond)
		if err := db.FinishJob(
			t.Context(), j.ID, StatusFailed, 0, nil, nil, nil, nil, time.Now(), nil,
		); err != nil {
			t.Error(err)
		}
	}()

	row, err := e.wait(t.Context(), j.ID, nil, nil)
	if err != nil || row.Status != StatusFailed {
		t.Fatalf("Wait = %+v, %v, want the failed job", row, err)
	}
}

// TestWaitStopsWithItsContext asserts a waiter gives up when its context ends.
func TestWaitStopsWithItsContext(t *testing.T) {
	e := New(testDB(t), "panel:boot-a", testConfig())
	j, release := blockedJob(t, e, "instance:ctx")
	t.Cleanup(func() { close(release) })

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	if _, err := e.wait(ctx, j.ID, nil, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Wait = %v, want the context's deadline", err)
	}
}

// TestWaitForAMissingJobFails asserts an unknown id is an error and not a wait.
func TestWaitForAMissingJobFails(t *testing.T) {
	e := New(testDB(t), "panel:boot-a", testConfig())
	if _, err := e.wait(t.Context(), "nope", nil, nil); !errors.Is(err, ErrJobNotFound) {
		t.Fatalf("Wait = %v, want ErrJobNotFound", err)
	}
}

// TestWaitJobRelaysTheChildsProgress asserts a waiting job's message carries the awaited job's
// after its own while it waits, and is its own again once the wait ends.
func TestWaitJobRelaysTheChildsProgress(t *testing.T) {
	db := testDB(t)
	e := New(db, "panel:boot-a", testConfig())
	step, release := make(chan struct{}), make(chan struct{})
	child, err := e.Submit(t.Context(), &Spec{Kind: KindStart, LockKey: "instance:relay"},
		func(ctx context.Context, h *Handle) Outcome {
			<-step
			h.Progress(ctx, 50, "downloading 5 MB")
			<-release
			return Outcome{Status: StatusSucceeded}
		})
	if err != nil {
		t.Fatal(err)
	}
	waited := make(chan struct{})
	parent, err := e.Submit(t.Context(), &Spec{Kind: KindChain, LockKey: "chain:relay"},
		func(ctx context.Context, h *Handle) Outcome {
			h.Progress(ctx, 30, "installing")
			if _, err := h.WaitJob(ctx, child.ID); err != nil {
				t.Error(err)
			}
			close(waited)
			<-ctx.Done()
			return Outcome{Status: StatusCancelled}
		})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	close(step)
	waitForMessage(t, db, parent.ID, "installing: downloading 5 MB")
	close(release)
	<-waited
	waitForMessage(t, db, parent.ID, "installing")
}

// waitForMessage polls job id's row until its progress message is want.
func waitForMessage(t *testing.T, db *store.DB, id, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		row, err := db.JobByID(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		if row.Message != nil && *row.Message == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("job %s message = %v, want %q", id, row.Message, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestHandleWaitsEndWhenTheJobIsCancelled asserts both of a running job's waits return
// ErrCancelRequested as soon as Engine.Cancel flags it.
func TestHandleWaitsEndWhenTheJobIsCancelled(t *testing.T) {
	db := testDB(t)
	e := New(db, "panel:boot-a", testConfig())
	e.RegisterCancelPolicy(KindChain, func(string) (bool, string) { return true, "" })
	child, releaseChild := blockedJob(t, e, "instance:child")
	t.Cleanup(func() { close(releaseChild) })

	results := make(chan error, 2)
	started := make(chan struct{})
	parent, err := e.Submit(t.Context(), &Spec{Kind: KindChain, LockKey: "chain:parent"},
		func(ctx context.Context, h *Handle) Outcome {
			close(started)
			_, err := h.WaitJob(ctx, child.ID)
			results <- err
			results <- h.Sleep(ctx, time.Hour)
			return Outcome{Status: StatusCancelled}
		})
	if err != nil {
		t.Fatal(err)
	}
	<-started
	time.Sleep(20 * time.Millisecond)
	if err := e.Cancel(t.Context(), parent.ID); err != nil {
		t.Fatal(err)
	}

	for i, what := range []string{"WaitJob", "Sleep"} {
		select {
		case err := <-results:
			if !errors.Is(err, ErrCancelRequested) {
				t.Errorf("%s = %v, want ErrCancelRequested", what, err)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s (%d) did not return after the cancel", what, i)
		}
	}
}

// TestHandleSleepEndsAfterItsDuration asserts a sleep with no cancel just waits.
func TestHandleSleepEndsAfterItsDuration(t *testing.T) {
	e := New(testDB(t), "panel:boot-a", testConfig())
	got := make(chan error, 1)
	j, err := e.Submit(t.Context(), &Spec{Kind: KindChain, LockKey: "chain:sleep"},
		func(ctx context.Context, h *Handle) Outcome {
			got <- h.Sleep(ctx, 10*time.Millisecond)
			return Outcome{Status: StatusSucceeded}
		})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-got:
		if err != nil {
			t.Fatalf("Sleep = %v, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("Sleep did not return in job %s", j.ID)
	}
}

// TestWaitUnlockedWaitsForWhatAJobStillOwes asserts a wait for a lock lasts until the job that held it has done what
// it does after it let go, and until the job that one started has ended too.
func TestWaitUnlockedWaitsForWhatAJobStillOwes(t *testing.T) {
	db := testDB(t)
	e := New(db, "panel:boot-a", testConfig())
	const key = "instance:owed"
	finish, owed, started := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var first atomic.Bool
	if _, err := e.Submit(t.Context(), &Spec{Kind: KindBackup, LockKey: "backups", LockKeys: []string{key}},
		func(context.Context, *Handle) Outcome {
			<-finish
			return Outcome{Status: StatusSucceeded, AfterFinish: func(ctx context.Context) {
				<-owed
				if _, err := e.Submit(ctx, &Spec{Kind: KindStart, LockKey: key},
					func(context.Context, *Handle) Outcome {
						<-started
						first.Store(true)
						return Outcome{Status: StatusSucceeded}
					}); err != nil {
					t.Error(err)
				}
			}}
		}); err != nil {
		t.Fatal(err)
	}
	free := make(chan error, 1)
	waiter, err := e.Submit(t.Context(), &Spec{Kind: KindChain, LockKey: "chain:owed"},
		func(ctx context.Context, h *Handle) Outcome {
			_, err := h.WaitUnlocked(ctx, key)
			free <- err
			return Outcome{Status: StatusSucceeded}
		})
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []chan struct{}{finish, owed, started} {
		select {
		case err := <-free:
			t.Fatalf("the wait ended too early: %v", err)
		case <-time.After(50 * time.Millisecond):
		}
		close(step)
	}
	if err := <-free; err != nil || !first.Load() {
		t.Errorf("wait = %v with the start done: %t", err, first.Load())
	}
	e.Shutdown(t.Context())
	row, err := e.Get(t.Context(), waiter.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := "waiting for a backup job to finish\nwaiting for a start job to finish"
	if !strings.Contains(*row.Log, want) {
		t.Errorf("log = %q, want %q", *row.Log, want)
	}
}

// TestWaitsSeeAJobThatHasLetGoOfItsLock asserts both waits last until a job that has ended and let go of its lock has
// done what it still owes.
func TestWaitsSeeAJobThatHasLetGoOfItsLock(t *testing.T) {
	const key = "instance:ended"
	for name, wait := range map[string]func(ctx context.Context, h *Handle, id string) error{
		"for the job": func(ctx context.Context, h *Handle, id string) error {
			_, err := h.WaitDone(ctx, id)
			return err
		},
		"for the lock": func(ctx context.Context, h *Handle, _ string) error {
			waited, err := h.WaitUnlocked(ctx, key)
			if err == nil && !waited {
				err = errors.New("it does not say that it waited")
			}
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := New(testDB(t), "panel:boot-a", testConfig())
			ended, owed := make(chan struct{}), make(chan struct{})
			job, err := e.Submit(t.Context(), &Spec{Kind: KindBackup, LockKey: key},
				func(context.Context, *Handle) Outcome {
					return Outcome{Status: StatusSucceeded, AfterFinish: func(context.Context) {
						close(ended)
						<-owed
					}}
				})
			if err != nil {
				t.Fatal(err)
			}
			<-ended
			free := make(chan error, 1)
			if _, err := e.Submit(t.Context(), &Spec{Kind: KindChain, LockKey: "chain:ended"},
				func(ctx context.Context, h *Handle) Outcome {
					free <- wait(ctx, h, job.ID)
					return Outcome{Status: StatusSucceeded}
				}); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-free:
				t.Errorf("the wait ended too early: %v", err)
				close(owed)
			case <-time.After(50 * time.Millisecond):
				close(owed)
				if err := <-free; err != nil {
					t.Errorf("wait = %v", err)
				}
			}
			e.Shutdown(t.Context())
		})
	}
}

// TestAWaitEndsForAJobNobodyRuns asserts a wait for a job that is still recorded as running, but whose lease ran out
// without a worker, ends with an error.
func TestAWaitEndsForAJobNobodyRuns(t *testing.T) {
	db := testDB(t)
	e := New(db, "panel:boot-a", testConfig())
	e.waitRecheck = 20 * time.Millisecond
	dead := &store.Job{ID: store.NewID(), Kind: KindBackup.String(), LockKey: "instance:dead", Payload: "{}"}
	if err := db.ClaimJob(t.Context(), dead, "panel:boot-a", time.Now().Add(100*time.Millisecond), nil); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	if _, err := e.Submit(t.Context(), &Spec{Kind: KindChain, LockKey: "chain:dead"},
		func(ctx context.Context, h *Handle) Outcome {
			_, err := h.WaitUnlocked(ctx, "instance:dead")
			ended <- err
			return Outcome{Status: StatusSucceeded}
		}); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-ended:
		if !errors.Is(err, ErrJobAbandoned) {
			t.Errorf("wait = %v, want ErrJobAbandoned", err)
		}
	case <-time.After(5 * time.Second):
		t.Error("the wait goes on for a job nobody runs")
	}
}

// TestALateLeaseIsNotTheEndOfAJob asserts a job with a worker is waited for although its lease was not renewed in time.
func TestALateLeaseIsNotTheEndOfAJob(t *testing.T) {
	e := New(testDB(t), "panel:boot-a", testConfig())
	job, release := blockedJob(t, e, "instance:late")
	defer close(release)
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		e.mu.Lock()
		h := e.handles[job.ID]
		e.mu.Unlock()
		if h != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the job never ran")
		}
	}
	past := time.Now().Add(-time.Hour)
	if e.abandoned(&store.Job{ID: job.ID, LeaseUntil: &past}) {
		t.Error("a job that still runs counts as abandoned")
	}
}
