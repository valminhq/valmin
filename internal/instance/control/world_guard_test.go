package control

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/mods/manager"
	"github.com/valminhq/valmin/internal/store"
)

// putWorld gives the seeded server a 1.0 world of version 42.
func putWorld(t *testing.T, w *world) {
	t.Helper()
	saves := instance.WorldsDir(instance.DataDir(w.cfg.Data.Root, seededInstanceID))
	putFile(t, saves, "worlds_local/World/_main.1.ok", string([]byte{42, 0, 0, 0}))
	putFile(t, saves, "worlds_local/World/_main.1.fwl2", "header")
	putFile(t, saves, "worlds_local/World/_main.1.db2", "data")
}

// TestTheInstalledGameIsReadFromATrustedSource asserts the panel's own download decides what a build
// reads, and that what one server's files claim about a build never decides for another server.
func TestTheInstalledGameIsReadFromATrustedSource(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	seedInstance(t, w, string(instance.StateStopped))
	dataDir := instance.DataDir(w.cfg.Data.Root, seededInstanceID)
	server := instance.ServerDir(dataDir)
	builds := w.c.GameBuilds
	reads := func() int { return builds.Installed(t.Context(), dataDir).WorldVersion }

	if got := reads(); got != 0 {
		t.Errorf("no game installed reads %d, want unknown", got)
	}
	putBuild(t, server, oldBuild)
	if got := reads(); got != 0 {
		t.Errorf("a game that states nothing reads %d, want unknown", got)
	}
	if err := w.db.SaveGameBuild(t.Context(), &store.GameBuild{
		BuildID: oldBuild, WorldVersion: 99, NetworkVersion: 1,
	}); err != nil {
		t.Fatal(err)
	}
	if got := reads(); got != 0 {
		t.Errorf("another server's claim is believed: reads %d, want unknown", got)
	}
	putCode(t, server, "pre-one-zero")
	if got := reads(); got != 37 {
		t.Errorf("the server's own files read %d, want 37", got)
	}
	if got := builds.Downloaded(t.Context(), oldBuild); got != (store.GameBuild{}) {
		t.Errorf("Downloaded = %+v for a build never downloaded, want unknown", got)
	}
	cached := filepath.Join(instance.CacheDir(w.cfg.Data.Root), oldBuild)
	putBuild(t, cached, oldBuild)
	putCode(t, cached, "one-zero")
	if got := builds.Downloaded(t.Context(), oldBuild).WorldVersion; got != 42 {
		t.Errorf("the download reads %d, want 42", got)
	}
	builds.Record(t.Context(), oldBuild)
	if got := reads(); got != 42 {
		t.Errorf("reads %d, want the recorded download's 42 over the server's files", got)
	}
}

// TestWorldTooNewErrorNamesOnlyWhatIsKnown asserts the refusal reads well with and without the game
// versions, and never says a game saved a world it cannot read.
func TestWorldTooNewErrorNamesOnlyWhatIsKnown(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	seedInstance(t, w, string(instance.StateStopped))
	for _, b := range []store.GameBuild{
		{BuildID: "300", GameVersion: "1.0.32", WorldVersion: 42, NetworkVersion: 42, Downloaded: true},
		{BuildID: "299", GameVersion: "0.221.12", WorldVersion: 37, NetworkVersion: 36, Downloaded: true},
	} {
		if err := w.db.SaveGameBuild(t.Context(), &b); err != nil {
			t.Fatal(err)
		}
	}
	const rest = " and would start a new, empty world. Do this."
	for _, tt := range []struct{ playedOn, game, want string }{
		{
			"300", "0.221.12",
			"This world was saved by Valheim 1.0.32 (world version 42). Valheim 0.221.12 reads up to 37" + rest,
		},
		{"299", "", "This world was saved by a newer Valheim (world version 42). This game build reads up to 37" + rest},
		{"", "", "This world was saved by a newer Valheim (world version 42). This game build reads up to 37" + rest},
	} {
		err := w.c.GameBuilds.refuse(t.Context(), 42, tt.playedOn,
			&store.GameBuild{GameVersion: tt.game, WorldVersion: 37}, "Do this.")
		var tooNew *WorldTooNewError
		if !errors.As(err, &tooNew) || err.Error() != tt.want {
			t.Errorf("refuse(played on %q) = %v, want %s", tt.playedOn, err, tt.want)
		}
	}
	if err := w.c.GameBuilds.refuse(t.Context(), 42, "", &store.GameBuild{WorldVersion: 42}, ""); err != nil {
		t.Errorf("refuse of a world that fits = %v", err)
	}
}

// TestAStartNotesAGameItCannotCheck asserts a server whose game states nothing starts, and says in the
// job log that its world went unchecked, but only when it has a world.
func TestAStartNotesAGameItCannotCheck(t *testing.T) {
	for _, tt := range []struct {
		name  string
		saved bool
	}{{"with a world", true}, {"before its first start", false}} {
		w, _ := chainWorld(t, instance.StateStopped)
		if tt.saved {
			putWorld(t, w)
		}
		inst, err := w.c.Chainer.fresh(t.Context(), seededInstanceID)
		if err != nil {
			t.Fatal(err)
		}
		job, err := w.c.Starter.Submit(t.Context(), &StartSubmission{
			Instance: inst, ContainerID: deref(inst.ContainerID),
		})
		if err != nil {
			t.Fatal(err)
		}
		final := awaitJob(t, w, job.ID)
		if final.Status != jobs.StatusSucceeded {
			t.Errorf("%s: start = %s %s, want succeeded", tt.name, final.Status, deref(final.Error))
		}
		if got := strings.Contains(deref(final.Log), "was not checked"); got != tt.saved {
			t.Errorf("%s: log %q says the world was not checked: %v, want %v", tt.name, deref(final.Log), got, tt.saved)
		}
	}
}

// TestAChainNamesARefusedRestart asserts a sequence whose restart is refused fails with the refusal's
// code and leaves the server running.
func TestAChainNamesARefusedRestart(t *testing.T) {
	w, _ := chainWorld(t, instance.StateRunning)
	server := instance.ServerDir(instance.DataDir(w.cfg.Data.Root, seededInstanceID))
	putBuild(t, server, oldBuild)
	putCode(t, server, "pre-one-zero")
	putWorld(t, w)
	job, err := submitChain(t, w, ChainStep{Type: StepRestart})
	if err != nil {
		t.Fatal(err)
	}
	final := awaitJob(t, w, job.ID)
	if final.Status != jobs.StatusFailed || deref(final.ErrorCode) != "world_too_new" {
		t.Errorf("chain = %s %q, want failed world_too_new", final.Status, deref(final.ErrorCode))
	}
	if got := instanceState(t, w); got != instance.StateRunning || countJobs(t, w, jobs.KindRestart) != 0 {
		t.Errorf("state = %s with %d restarts, want it left running", got, countJobs(t, w, jobs.KindRestart))
	}
}

// TestAnUpdateThatCannotReadTheWorldKeepsTheServer asserts a build found out only once it is downloaded
// is refused before any file changes: the server is stopped, not in error, and the backup taken first is
// listed. A server still to be rebuilt from an export is not refused the build it had.
func TestAnUpdateThatCannotReadTheWorldKeepsTheServer(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name    string
		pending bool
	}{{"an installed server", false}, {"one to be rebuilt", true}} {
		w := newWorld(t)
		seedInstance(t, w, string(instance.StateStopped))
		w.c.GameUpdater.Installer = &manager.Installer{DB: w.db}
		dataDir := instance.DataDir(w.cfg.Data.Root, seededInstanceID)
		server := instance.ServerDir(dataDir)
		putBuild(t, server, newBuild)
		putCode(t, server, "one-zero")
		putWorld(t, w)
		cached := filepath.Join(instance.CacheDir(w.cfg.Data.Root), oldBuild)
		putBuild(t, cached, oldBuild)
		putCode(t, cached, "pre-one-zero")
		if tt.pending {
			if err := instance.MarkRestorePending(dataDir); err != nil {
				t.Fatal(err)
			}
		}
		inst, err := w.c.Chainer.fresh(t.Context(), seededInstanceID)
		if err != nil {
			t.Fatal(err)
		}
		job, err := w.c.GameUpdater.Submit(t.Context(), &GameUpdateSubmission{
			Instance: inst, Confirmed: true, BuildID: oldBuild,
		})
		if err != nil {
			t.Fatal(err)
		}
		final := awaitJob(t, w, job.ID)
		if tt.pending {
			// Placing the build may fail outside the panel's own uid; what counts is that it was tried.
			if failure := deref(final.Error); failure != "" && !strings.Contains(failure, "verify the staged clone") {
				t.Errorf("%s: update = %s %q %s, want its build put back",
					tt.name, final.Status, deref(final.ErrorCode), deref(final.Error))
			}
			continue
		}
		if final.Status != jobs.StatusFailed || deref(final.ErrorCode) != "world_too_new" {
			t.Errorf("%s: update = %s %q %s, want failed world_too_new",
				tt.name, final.Status, deref(final.ErrorCode), deref(final.Error))
		}
		after, err := w.c.Chainer.fresh(t.Context(), seededInstanceID)
		if err != nil || after.State != string(instance.StateStopped) {
			t.Errorf("%s: state = %q, %v, want stopped", tt.name, after.State, err)
		}
		if got, err := instance.InstalledBuildID(dataDir); err != nil || got != newBuild {
			t.Errorf("%s: installed build = %q, %v, want %s kept", tt.name, got, err, newBuild)
		}
		backups, err := w.db.ListBackups(t.Context(), seededInstanceID, "", "", 10)
		if err != nil || len(backups) != 1 || backups[0].Trigger != store.TriggerPreUpdate {
			t.Errorf("%s: backups = %+v, %v, want the one taken before the update", tt.name, backups, err)
		}
	}
}

// TestAConfirmedUpdateIsNotRefusedItsBuild asserts an administrator's consent gets a build that cannot read
// the world past the check after its download.
func TestAConfirmedUpdateIsNotRefusedItsBuild(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	seedInstance(t, w, string(instance.StateStopped))
	w.c.GameUpdater.Installer = &manager.Installer{DB: w.db}
	putBuild(t, instance.ServerDir(instance.DataDir(w.cfg.Data.Root, seededInstanceID)), newBuild)
	putWorld(t, w)
	cached := filepath.Join(instance.CacheDir(w.cfg.Data.Root), oldBuild)
	putBuild(t, cached, oldBuild)
	putCode(t, cached, "pre-one-zero")
	inst, err := w.c.Chainer.fresh(t.Context(), seededInstanceID)
	if err != nil {
		t.Fatal(err)
	}
	job, err := w.c.GameUpdater.Submit(t.Context(), &GameUpdateSubmission{
		Instance: inst, Confirmed: true, BuildID: oldBuild, AllowNewWorld: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Placing the build may fail outside the panel's own uid; what counts is that it was tried.
	final := awaitJob(t, w, job.ID)
	if failure := deref(final.Error); failure != "" && !strings.Contains(failure, "verify the staged clone") {
		t.Errorf("update = %s %q %s, want the build placed", final.Status, deref(final.ErrorCode), failure)
	}
}

// TestASequenceDoesNotStopWhatItCannotStart asserts a scheduled stop with a start after it is refused while
// the game cannot read the world, leaving the server running, also when an update that may be skipped comes
// between them. A stop alone runs, as does a stop a person's request puts before a job that may replace the
// world.
func TestASequenceDoesNotStopWhatItCannotStart(t *testing.T) {
	stop, wait, start := ChainStep{Type: StepStop}, ChainStep{Type: StepWait, Seconds: 1}, ChainStep{Type: StepStart}
	between := ChainStep{Type: StepJob, Label: "restore a backup", Job: func(
		context.Context, *store.Instance,
	) (*store.Job, error) {
		return nil, errors.New("not restored")
	}}
	for _, tt := range []struct {
		name     string
		schedule string
		steps    []ChainStep
		stops    int
	}{
		{"stop, wait, start", "sched", []ChainStep{stop, wait, start}, 0},
		{"stop, update, start", "sched", []ChainStep{stop, {Type: StepGameUpdate}, start}, 0},
		{"stop alone", "sched", []ChainStep{stop}, 1},
		{"a person's stop, restore, start", "", []ChainStep{stop, between, start}, 1},
	} {
		w, _ := chainWorld(t, instance.StateRunning)
		server := instance.ServerDir(instance.DataDir(w.cfg.Data.Root, seededInstanceID))
		putBuild(t, server, oldBuild)
		putCode(t, server, "pre-one-zero")
		putWorld(t, w)
		if tt.schedule != "" {
			seed(t, w.db, `INSERT INTO scheduled_jobs (id, instance_id, kind, cron, payload, enabled)
				VALUES (?, ?, 'chain', '0 4 * * *', '{}', TRUE)`, tt.schedule, seededInstanceID)
		}
		inst, err := w.c.Chainer.fresh(t.Context(), seededInstanceID)
		if err != nil {
			t.Fatal(err)
		}
		job, err := w.c.Chainer.Submit(t.Context(), &ChainSubmission{
			Instance: inst, Steps: tt.steps, Kind: jobs.KindChain, ScheduleID: tt.schedule, Payload: struct{}{},
		})
		if err != nil {
			t.Fatal(err)
		}
		final := awaitJob(t, w, job.ID)
		stops, refused := countJobs(t, w, jobs.KindStop), deref(final.ErrorCode) == "world_too_new"
		running := instanceState(t, w) == instance.StateRunning
		if stops != tt.stops || refused != (tt.stops == 0) || running != refused {
			t.Errorf("%s: %d stops, chain %q, running %v, want %d stops",
				tt.name, stops, deref(final.ErrorCode), running, tt.stops)
		}
	}
}

// TestTheWatchdogLeavesAServerItCouldOnlyStop asserts a hung server whose game cannot read its world is
// reported and not restarted, and is not tried again on every pass.
func TestTheWatchdogLeavesAServerItCouldOnlyStop(t *testing.T) {
	w, notifier, beat := watchdogWorld(t, instance.WatchdogRestart)
	server := instance.ServerDir(instance.DataDir(w.cfg.Data.Root, seededInstanceID))
	putBuild(t, server, oldBuild)
	putCode(t, server, "pre-one-zero")
	putWorld(t, w)
	inst, err := w.db.InstanceByID(t.Context(), seededInstanceID)
	if err != nil {
		t.Fatal(err)
	}
	now := beat.Add(16 * time.Minute)
	hung := hungServer{mode: instance.WatchdogRestart, seen: true, anchor: beat.Add(time.Hour)}
	w.c.Supervisor.handleHang(t.Context(), inst, hung, now)
	if len(notifier.downs) != 1 || countJobs(t, w, jobs.KindRestart) != 0 {
		t.Errorf("notifications = %q, restarts = %d, want one report and no restart",
			notifier.downs, countJobs(t, w, jobs.KindRestart))
	}
	if w.c.Supervisor.hang.mayRestart(seededInstanceID, now.Add(time.Minute)) {
		t.Error("the refused restart is tried again a minute later")
	}
}
