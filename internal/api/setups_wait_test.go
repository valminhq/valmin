package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/instance/control"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/mods/source"
	"github.com/valminhq/valmin/internal/runtime"
	"github.com/valminhq/valmin/internal/store"
)

// waitingRollback is inst-a without the mod its saved version has, so a rollback to it has something to put back.
type waitingRollback struct {
	rt            *Server
	db            *store.DB
	admin, member *store.User
	dataDir       string
	saved         store.SavedSetup
}

// newWaitingRollback seeds a waitingRollback whose server is in state.
func newWaitingRollback(t *testing.T, state string) *waitingRollback {
	t.Helper()
	w := &waitingRollback{}
	w.rt, w.db, w.admin, w.member, w.dataDir = rollbackWorld(t, state)
	seedWorldOnDisk(t, w.db)
	w.saved = setupTestSave(t, w.rt, w.db, w.admin, "known good")
	removeSetupMod(t, w.db, w.dataDir)
	return w
}

// onUnpacked runs do once the rollback has unpacked its version, before it goes on to the server.
func (w *waitingRollback) onUnpacked(do func()) {
	w.rt.instances.ctl.SetupJobs.Reached = func(step string) {
		if step == control.RestoreUnpacked {
			do()
		}
	}
}

// whileTheRestoreWaits runs do while the restore of the running rollback waits for the lock all servers share, when
// nothing holds the server's own.
func (w *waitingRollback) whileTheRestoreWaits(t *testing.T, do func()) {
	t.Helper()
	waits, done := w.waits(t, "prune"), make(chan struct{})
	if _, err := w.rt.instances.Engine.Submit(t.Context(), &jobs.Spec{
		Kind: jobs.KindPrune, LockKey: control.SetupArtifactLock,
	}, func(context.Context, *jobs.Handle) jobs.Outcome {
		<-done
		return jobs.Outcome{Status: jobs.StatusSucceeded}
	}); err != nil {
		t.Error(err)
	}
	go func() {
		defer close(done)
		select {
		case <-waits:
			do()
		case <-time.After(10 * time.Second):
			t.Error("the restore never waited")
		}
	}()
}

// waits returns a channel that is closed when the running rollback logs that it waits for a job of kind.
func (w *waitingRollback) waits(t *testing.T, kind string) <-chan struct{} {
	t.Helper()
	waits := make(chan struct{})
	var once sync.Once
	stop := w.rt.instances.Engine.Subscribe(jobsOfKind(t, w.db, "setup_rollback")[0], func(e jobs.Event) {
		if e.LogLine == "waiting for a "+kind+" job to finish" {
			once.Do(func() { close(waits) })
		}
	})
	t.Cleanup(stop)
	return waits
}

// pause blocks until something comes from until or it is closed, or for a second when nothing ever waits.
func pause(until <-chan struct{}) {
	select {
	case <-until:
	case <-time.After(time.Second):
	}
}

// backUpPausing runs a job that takes the running inst-a through the states of a backup that stops it, and starts it
// again after it let go of the server. It holds still in the state at, or before that start when at is "", until the
// rollback waits, and returns once it is there.
func (w *waitingRollback) backUpPausing(t *testing.T, at instance.State) {
	t.Helper()
	id, there, waits := "inst-a", make(chan struct{}), w.waits(t, "backup")
	hold := func(state instance.State) {
		if state == at {
			close(there)
			pause(waits)
		}
	}
	inst, err := w.db.InstanceByID(t.Context(), id)
	if err != nil {
		t.Error(err)
		return
	}
	move := func(from, to instance.State) {
		if ok, err := instance.SetState(context.Background(), w.db, id, from, to); err != nil || !ok {
			t.Errorf("move from %s to %s = %t, %v", from, to, ok, err)
		}
		hold(to)
	}
	_, err = w.rt.instances.Engine.Submit(t.Context(), &jobs.Spec{
		Kind: jobs.KindBackup, LockKey: jobs.InstanceLockKey(id), InstanceID: &id,
	}, func(ctx context.Context, _ *jobs.Handle) jobs.Outcome {
		move(instance.StateRunning, instance.StateStopping)
		if err := w.rt.instances.Runtime.Stop(ctx, *inst.ContainerID, "SIGINT", 0); err != nil {
			t.Error(err)
		}
		move(instance.StateStopping, instance.StateStopped)
		move(instance.StateStopped, instance.StateBackingUp)
		move(instance.StateBackingUp, instance.StateStopped)
		return jobs.Outcome{Status: jobs.StatusSucceeded, AfterFinish: func(ctx context.Context) {
			hold("")
			if _, err := w.rt.instances.ctl.Starter.Submit(ctx, &control.StartSubmission{
				Instance: inst, ContainerID: *inst.ContainerID,
			}); err != nil {
				t.Errorf("start after the backup = %v", err)
			}
		}}
	})
	if err != nil {
		t.Error(err)
		return
	}
	<-there
}

// wantRolledBack checks that job put the mod back on inst-a and left the server in state with nothing left over.
func (w *waitingRollback) wantRolledBack(t *testing.T, job *jobView, state string) {
	t.Helper()
	if job.Status != jobs.StatusSucceeded {
		t.Fatalf("rollback = %s %q %q, want succeeded", job.Status, deref(job.Message), deref(job.Error))
	}
	setupTestFile(t, serverPath(w.dataDir, "BepInEx/plugins/Ns-One.dll"), "one")
	if got := instAState(t, w.db); got != state {
		t.Errorf("state = %q (%q), want %q", got, deref(job.Message), state)
	}
	w.wantNothingLeft(t)
}

// wantNothingLeft checks that no rollback folder is left.
func (w *waitingRollback) wantNothingLeft(t *testing.T) {
	t.Helper()
	if left, _ := filepath.Glob(filepath.Join(w.dataDir, ".rollback*")); len(left) != 0 {
		t.Errorf("left %v", left)
	}
}

// TestARollbackWaitsForABackup asserts a rollback that meets a backup which stops the server waits until that has
// started it again, whatever the backup is doing, and then rolls the server back and starts it.
func TestARollbackWaitsForABackup(t *testing.T) {
	t.Parallel()
	for name, at := range map[string]instance.State{
		"stopping the server": instance.StateStopping,
		"copying the world":   instance.StateBackingUp,
		"about to start it":   "",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWaitingRollback(t, "running")
			w.onUnpacked(func() { w.backUpPausing(t, at) })
			job := rollbackJob(t, w.rt, w.admin, w.saved.ID, map[string]any{"start": true})
			w.wantRolledBack(t, &job, "running")
			if n := countRows(t, w.db, `SELECT COUNT(*) FROM job_runs WHERE kind = 'stop'`); n != 1 {
				t.Errorf("%d stops, want the rollback's own", n)
			}
		})
	}
}

// TestARollbackAndARealBackupBothFinish asserts a backup asked for while a rollback prepares is taken, and the
// rollback comes after it.
func TestARollbackAndARealBackupBothFinish(t *testing.T) {
	t.Parallel()
	w := newWaitingRollback(t, "running")
	backup := ""
	w.onUnpacked(func() { backup = postBackup(t, w.rt, w.admin, "").JobID })
	job := rollbackJob(t, w.rt, w.admin, w.saved.ID, map[string]any{"start": true})
	w.wantRolledBack(t, &job, "running")
	if taken := waitJob(t, w.rt, w.admin, backup); taken.Status != jobs.StatusSucceeded {
		t.Errorf("backup = %s %q", taken.Status, deref(taken.Error))
	}
}

// TestARollbackDoesNotWaitForAStartThatFailed asserts a server that does not come back after a backup ends the
// rollback with nothing changed.
func TestARollbackDoesNotWaitForAStartThatFailed(t *testing.T) {
	t.Parallel()
	w := newWaitingRollback(t, "running")
	fake, ok := w.rt.instances.Runtime.(*runtime.Fake)
	if !ok {
		t.Fatal("no fake runtime")
	}
	fake.OnStart = func(c *runtime.FakeContainer) { c.Exit(1) }
	w.onUnpacked(func() { w.backUpPausing(t, instance.StateBackingUp) })
	job := rollbackJob(t, w.rt, w.admin, w.saved.ID, map[string]any{"start": true})
	if job.Status != jobs.StatusFailed || !strings.HasPrefix(deref(job.Error), "Nothing was changed.") {
		t.Errorf("rollback = %s %q, want it to change nothing", job.Status, deref(job.Error))
	}
	if _, err := os.Stat(serverPath(w.dataDir, "BepInEx/plugins/Ns-One.dll")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the mod is back: %v", err)
	}
	w.wantNothingLeft(t)
}

// TestARollbackCanBeCancelledWhileItWaits asserts a cancel ends the wait for a backup, changes nothing and leaves
// the backup alone.
func TestARollbackCanBeCancelledWhileItWaits(t *testing.T) {
	t.Parallel()
	w := newWaitingRollback(t, "running")
	w.onUnpacked(func() {
		waits := w.waits(t, "backup")
		id := jobsOfKind(t, w.db, "setup_rollback")[0]
		go func() {
			pause(waits)
			rec := as(w.rt, w.admin, httptest.NewRequest(http.MethodPost, "/api/v1/jobs/"+id+"/cancel", http.NoBody))
			if rec.Code != http.StatusNoContent {
				t.Errorf("cancel = %d %s, want 204", rec.Code, rec.Body)
			}
		}()
		w.backUpPausing(t, instance.StateBackingUp)
	})
	job := rollbackJob(t, w.rt, w.admin, w.saved.ID, map[string]any{"start": true})
	if job.Status != jobs.StatusCancelled || deref(job.Message) != "cancelled; nothing was changed" {
		t.Errorf("rollback = %s %q, want it cancelled", job.Status, deref(job.Message))
	}
	waitUntilRunning(t, w.db)
	w.wantNothingLeft(t)
}

// drainOften runs the mod queue every few milliseconds until the test ends, as the supervisor does every few seconds.
func (w *waitingRollback) drainOften(t *testing.T) {
	t.Helper()
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			w.rt.instances.ctl.Supervisor.ModQueue.Drain(ctx)
			time.Sleep(5 * time.Millisecond)
		}
	}()
	t.Cleanup(func() { stop(); <-done })
}

// queueRemoval queues the removal of the mod name, asked for by the administrator.
func (w *waitingRollback) queueRemoval(t *testing.T, name string) {
	t.Helper()
	if err := w.db.QueueModInstall(t.Context(), &store.QueuedModInstall{
		InstanceID: "inst-a", FullName: name, Action: store.ModQueueUninstall, RequestedBy: w.admin.ID,
	}); err != nil {
		t.Fatal(err)
	}
}

// TestARollbackWaitsForARestartWithQueuedMods asserts a server that a restart stopped for queued mod changes counts
// as running: the rollback waits until it has its changes and is started, and then rolls it back.
func TestARollbackWaitsForARestartWithQueuedMods(t *testing.T) {
	t.Parallel()
	w := newWaitingRollback(t, "running")
	setupTestMod(t, w.db, w.dataDir, "Ns-Two", source.Thunderstore, "1.0.0", "two", false, true, false, "unknown")
	w.queueRemoval(t, "Ns-Two")
	rec := as(w.rt, w.admin, httptest.NewRequest(http.MethodPost, "/api/v1/instances/inst-a/restart", http.NoBody))
	var restart jobView
	decodeInto(t, rec, &restart)
	if job := waitJob(
		t,
		w.rt,
		w.admin,
		restart.JobID,
	); job.Status != jobs.StatusSucceeded ||
		instAState(t, w.db) != "stopped" {
		t.Fatalf("restart = %+v, want it stopped for the queue", job)
	}
	grantMember(t, w.db, "mods.manage")
	seed(t, w.db, `UPDATE instance_grants SET role = 'viewer' WHERE user_id = 'u-member'`)
	if rec := rollback(t, w.rt, w.member, w.saved.ID, "", map[string]any{}); rec.Code != http.StatusForbidden {
		t.Errorf("rollback without the right to stop it = %d %s, want 403", rec.Code, rec.Body)
	}
	w.onUnpacked(func() { w.drainOften(t) })
	job := rollbackJob(t, w.rt, w.admin, w.saved.ID, map[string]any{"start": true})
	w.wantRolledBack(t, &job, "running")
	if n := countRows(t, w.db, `SELECT COUNT(*) FROM job_runs WHERE kind IN ('mod_uninstall', 'stop')`); n != 2 {
		t.Errorf("%d removals and stops, want the queue's and the rollback's", n)
	}
}

// TestAStartThatNeverComesDoesNotHoldARollback asserts a rollback waits for an owed start only so long, then rolls the
// stopped server back, says so in its log and leaves the start owed.
func TestAStartThatNeverComesDoesNotHoldARollback(t *testing.T) {
	t.Parallel()
	w := newWaitingRollback(t, "stopped")
	seed(t, w.db, `INSERT INTO queued_mod_starts (instance_id, created_at) VALUES ('inst-a', ?)`, store.Now())
	w.rt.instances.ctl.SetupRollback.Chainer.Settle = 50 * time.Millisecond
	rec := rollback(t, w.rt, w.admin, w.saved.ID, "", map[string]any{"start": true})
	var accepted jobView
	decodeInto(t, rec, &accepted)
	job := waitJob(t, w.rt, w.admin, accepted.JobID)
	w.wantRolledBack(t, &job, "stopped")
	if log := jobLog(t, w.db, job.JobID); !strings.Contains(log, "did not come; going on without it") {
		t.Errorf("log = %q, want it to say that the start did not come", log)
	}
	if n := countRows(t, w.db, `SELECT COUNT(*) FROM queued_mod_starts`); n != 1 {
		t.Errorf("%d starts are owed, want the one kept", n)
	}
}

// TestOnlyIdleTimeCountsAgainstAnOwedStart asserts the queue's jobs may take longer than a rollback waits for an owed
// start, which is counted from the end of the last one.
func TestOnlyIdleTimeCountsAgainstAnOwedStart(t *testing.T) {
	t.Parallel()
	w := newWaitingRollback(t, "stopped")
	seed(t, w.db, `INSERT INTO queued_mod_starts (instance_id, created_at) VALUES ('inst-a', ?)`, store.Now())
	const limit = 2 * time.Second
	w.rt.instances.ctl.SetupRollback.Chainer.Settle = limit
	ended := make(chan struct{})
	id := "inst-a"
	w.onUnpacked(func() {
		if _, err := w.rt.instances.Engine.Submit(t.Context(), &jobs.Spec{
			Kind: jobs.KindModInstall, LockKey: jobs.InstanceLockKey(id), InstanceID: &id,
		}, func(context.Context, *jobs.Handle) jobs.Outcome {
			time.Sleep(limit + limit/4)
			close(ended)
			return jobs.Outcome{Status: jobs.StatusSucceeded}
		}); err != nil {
			t.Error(err)
		}
	})
	go func() {
		<-ended
		// Late enough that a limit counted from the beginning has passed.
		time.Sleep(limit / 10)
		w.drainOften(t)
	}()
	job := rollbackJob(t, w.rt, w.admin, w.saved.ID, map[string]any{"start": true})
	w.wantRolledBack(t, &job, "running")
}

// TestTheModQueueLeavesAServerInARollbackAlone asserts the mod queue does nothing on a server a rollback has stopped,
// before and after the version is recorded, and keeps its changes for later.
func TestTheModQueueLeavesAServerInARollbackAlone(t *testing.T) {
	t.Parallel()
	w := newWaitingRollback(t, "running")
	setupTestMod(t, w.db, w.dataDir, "Ns-Two", source.Thunderstore, "1.0.0", "two", false, true, false, "unknown")
	saved := setupTestSave(t, w.rt, w.db, w.admin, "with two")
	setupTestMod(t, w.db, w.dataDir, "Ns-Three", source.Thunderstore, "1.0.0", "3", false, true, false, "unknown")
	w.queueRemoval(t, "Ns-Two")
	drained := map[string]bool{}
	drain := func(when string) {
		drained[when] = true
		if state := instAState(t, w.db); state != "stopped" {
			t.Errorf("state %s = %q, want stopped", when, state)
		}
		w.rt.instances.ctl.Supervisor.ModQueue.Drain(t.Context())
	}
	w.rt.instances.ctl.SetupJobs.Reached = func(step string) {
		switch step {
		case control.RestoreUnpacked:
			w.whileTheRestoreWaits(t, func() { drain("before the commit") })
		case control.RollbackRestored:
			drain("after the commit")
		}
	}
	job := rollbackJob(t, w.rt, w.admin, saved.ID, map[string]any{"start": true})
	if job.Status != jobs.StatusSucceeded || instAState(t, w.db) != "running" || len(drained) != 2 {
		t.Errorf("rollback = %s %q, drained %v", job.Status, deref(job.Error), drained)
	}
	if n := countRows(t, w.db, `SELECT COUNT(*) FROM job_runs WHERE kind = 'mod_uninstall'`); n != 0 {
		t.Errorf("the queue ran %d removals during the rollback", n)
	}
	if n := countRows(t, w.db, `SELECT COUNT(*) FROM queued_mod_installs`); n != 1 {
		t.Errorf("%d changes are queued, want the one kept", n)
	}
}

// TestAModInstalledWhileTheRestoreWaitsIsRemoved asserts a rollback takes the server as it is once it has it, so a
// mod that another job installed meanwhile leaves neither files nor a row.
func TestAModInstalledWhileTheRestoreWaitsIsRemoved(t *testing.T) {
	t.Parallel()
	w := newWaitingRollback(t, "stopped")
	w.onUnpacked(func() {
		w.whileTheRestoreWaits(t, func() {
			setupTestMod(
				t,
				w.db,
				w.dataDir,
				"Ns-Late",
				source.Thunderstore,
				"1.0.0",
				"late",
				false,
				true,
				false,
				"unknown",
			)
		})
	})
	job := rollbackJob(t, w.rt, w.admin, w.saved.ID, map[string]any{})
	w.wantRolledBack(t, &job, "stopped")
	if _, err := os.Stat(serverPath(w.dataDir, "BepInEx/plugins/Ns-Late.dll")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the late mod's file: %v, want it gone", err)
	}
	if n := countRows(t, w.db, `SELECT COUNT(*) FROM instance_mods WHERE full_name = 'Ns-Late'`); n != 0 {
		t.Error("the late mod is still recorded")
	}
}

// TestARollbackStartsWhileAnotherJobIsAtWork asserts a rollback whose job starts while another one is replacing a
// mod's files or starting the server is not refused for what that job leaves in order.
func TestARollbackStartsWhileAnotherJobIsAtWork(t *testing.T) {
	t.Parallel()
	const dll = "BepInEx/plugins/Ns-One.dll"
	container := func(t *testing.T, w *waitingRollback) string {
		t.Helper()
		inst, err := w.db.InstanceByID(t.Context(), "inst-a")
		if err != nil || inst.ContainerID == nil {
			t.Fatalf("container of the server: %v", err)
		}
		return *inst.ContainerID
	}
	for name, tt := range map[string]struct {
		during, after func(*testing.T, *waitingRollback) error
	}{
		"a mod whose files still go": {
			during: func(t *testing.T, w *waitingRollback) error {
				t.Helper()
				writeServerFile(t, w.dataDir, dll, "old")
				return nil
			},
			after: func(_ *testing.T, w *waitingRollback) error { return os.Remove(serverPath(w.dataDir, dll)) },
		},
		"a container that is not yet recorded as running": {
			during: func(t *testing.T, w *waitingRollback) error {
				t.Helper()
				return w.rt.instances.Runtime.Start(t.Context(), container(t, w))
			},
			after: func(t *testing.T, w *waitingRollback) error {
				t.Helper()
				return w.rt.instances.Runtime.Stop(t.Context(), container(t, w), "SIGINT", 0)
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWaitingRollback(t, "stopped")
			inst, err := w.db.InstanceByID(t.Context(), "inst-a")
			if err != nil {
				t.Fatal(err)
			}
			if err := tt.during(t, w); err != nil {
				t.Fatal(err)
			}
			w.onUnpacked(func() {
				if err := tt.after(t, w); err != nil {
					t.Error(err)
				}
			})
			row, err := w.rt.instances.ctl.SetupRollback.Submit(t.Context(), &control.RollbackSubmission{
				Instance: inst, RequestedBy: w.admin.ID, Payload: control.RollbackPayload{SetupID: w.saved.ID},
			})
			if err != nil {
				t.Fatal(err)
			}
			job := waitJob(t, w.rt, w.admin, row.ID)
			w.wantRolledBack(t, &job, "stopped")
		})
	}
}

// TestAJobThatGetsInBeforeAStepIsWaitedFor asserts a job that takes the server just before the rollback stops or
// starts it is waited for, also one that has moved the server on to another state, and the step is then done.
func TestAJobThatGetsInBeforeAStepIsWaitedFor(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		message string
		intrude func(w *waitingRollback, t *testing.T, waits <-chan struct{})
	}{
		"a job before the stop":  {"stopping the server", (*waitingRollback).holdServer},
		"a job before the start": {"starting the server", (*waitingRollback).holdServer},
		"a backup before the stop": {
			"stopping the server",
			func(w *waitingRollback, t *testing.T, _ <-chan struct{}) {
				t.Helper()
				postBackup(t, w.rt, w.admin, "")
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWaitingRollback(t, "running")
			w.onUnpacked(func() {
				waits := w.waits(t, "backup")
				var once sync.Once
				id := jobsOfKind(t, w.db, "setup_rollback")[0]
				t.Cleanup(w.rt.instances.Engine.Subscribe(id, func(e jobs.Event) {
					if e.Message == tt.message {
						once.Do(func() { tt.intrude(w, t, waits) })
					}
				}))
			})
			job := rollbackJob(t, w.rt, w.admin, w.saved.ID, map[string]any{"start": true})
			w.wantRolledBack(t, &job, "running")
			if n := countRows(t, w.db, `SELECT COUNT(*) FROM job_runs WHERE kind = 'backup'`); n != 1 {
				t.Errorf("%d jobs got in, want 1", n)
			}
		})
	}
}

// holdServer runs a job that has the server until something waits for it.
func (w *waitingRollback) holdServer(t *testing.T, waits <-chan struct{}) {
	t.Helper()
	id := "inst-a"
	if _, err := w.rt.instances.Engine.Submit(t.Context(), &jobs.Spec{
		Kind: jobs.KindBackup, LockKey: jobs.InstanceLockKey(id), InstanceID: &id,
	}, func(context.Context, *jobs.Handle) jobs.Outcome {
		pause(waits)
		return jobs.Outcome{Status: jobs.StatusSucceeded}
	}); err != nil {
		t.Error(err)
	}
}

// TestARollbackWaitsForAsManyJobsAsItMeets asserts a restore that meets one job after another on the lock all
// servers share gets its turn after the last.
func TestARollbackWaitsForAsManyJobsAsItMeets(t *testing.T) {
	t.Parallel()
	w := newWaitingRollback(t, "stopped")
	const holders = 6
	met := make(chan struct{}, holders)
	var hold func(ctx context.Context, left int)
	hold = func(ctx context.Context, left int) {
		if _, err := w.rt.instances.Engine.Submit(ctx, &jobs.Spec{
			Kind: jobs.KindPrune, LockKey: control.SetupArtifactLock,
		}, func(context.Context, *jobs.Handle) jobs.Outcome {
			pause(met)
			return jobs.Outcome{Status: jobs.StatusSucceeded, AfterFinish: func(ctx context.Context) {
				if left > 1 {
					hold(ctx, left-1)
				}
			}}
		}); err != nil {
			t.Error(err)
		}
	}
	w.onUnpacked(func() {
		t.Cleanup(w.rt.instances.Engine.Subscribe(jobsOfKind(t, w.db, "setup_rollback")[0], func(e jobs.Event) {
			if e.LogLine == "waiting for a prune job to finish" {
				met <- struct{}{}
			}
		}))
		hold(t.Context(), holders)
	})
	job := rollbackJob(t, w.rt, w.admin, w.saved.ID, map[string]any{})
	w.wantRolledBack(t, &job, "stopped")
	if n := countRows(
		t,
		w.db,
		`SELECT COUNT(*) FROM job_runs WHERE kind = 'prune' AND status = 'succeeded'`,
	); n != holders {
		t.Errorf("%d jobs were waited for, want %d", n, holders)
	}
}
