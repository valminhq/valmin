package control

import (
	"compress/gzip"
	"context"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/mods/manager"
	"github.com/valminhq/valmin/internal/runtime"
	"github.com/valminhq/valmin/internal/store"
)

// fillDisk leaves free bytes on every disk.
func fillDisk(w *world, free uint64) {
	w.c.Space.Disk.Free = func(string) (uint64, error) { return free, nil }
}

// seedWritten seeds a server in state with a world, a mod and the old game, and a backup of the world, and lets
// copies of files take space.
func seedWritten(t *testing.T, w *world, state instance.State) (inst *store.Instance, b *store.Backup) {
	t.Helper()
	seedInstance(t, w, string(state))
	seedWorldFiles(t, w)
	seed(t, w.db, `UPDATE instances SET game_build_id = ? WHERE id = ?`, oldBuild, seededInstanceID)
	dataDir := instance.DataDir(w.cfg.Data.Root, seededInstanceID)
	putBuild(t, instance.ServerDir(dataDir), oldBuild)
	putFile(t, instance.ServerDir(dataDir), "BepInEx/plugins/a.dll", strings.Repeat("m", 1000))
	putBuild(t, filepath.Join(instance.CacheDir(w.cfg.Data.Root), newBuild), newBuild)
	putFile(t, filepath.Join(instance.CacheDir(w.cfg.Data.Root), newBuild), "game.bin", strings.Repeat("g", 100_000))
	observeBuild(t, w, newBuild, time.Now())
	w.c.Space.SharesBlocks = func(_, _ string) bool { return false }
	archive := filepath.Join(t.TempDir(), "backup.tar.gz")
	f, err := os.Create(archive)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	if _, err := gz.Write([]byte(strings.Repeat("w", 50_000))); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(gz.Close(), f.Close()); err != nil {
		t.Fatal(err)
	}
	inst, err = w.c.Chainer.fresh(t.Context(), seededInstanceID)
	if err != nil {
		t.Fatal(err)
	}
	return inst, &store.Backup{ID: "b", InstanceID: inst.ID, Path: archive, SizeBytes: 60, WorldName: "World"}
}

// spaceNeeds is how each kind of job is asked for, and the least it writes for what seedWritten seeds.
func spaceNeeds(w *world, inst *store.Instance, b *store.Backup) map[string]struct {
	least  int64
	submit func(context.Context) (*store.Job, error)
} {
	return map[string]struct {
		least  int64
		submit func(context.Context) (*store.Job, error)
	}{
		"backup": {1, func(ctx context.Context) (*store.Job, error) {
			return w.c.Backupper.Submit(ctx, &BackupSubmission{Instance: inst, Mode: BackupQuiesced})
		}},
		"restore": {50_000, func(ctx context.Context) (*store.Job, error) {
			return w.c.Restorer.Submit(ctx, inst, b, "", nil, nil)
		}},
		"game update": {103_000, func(ctx context.Context) (*store.Job, error) {
			return w.c.GameUpdater.Submit(ctx, &GameUpdateSubmission{Instance: inst, Confirmed: true})
		}},
		"new server": {100_000, func(ctx context.Context) (*store.Job, error) {
			return w.c.Provisioner.Submit(ctx, &ProvisionRun{
				InstanceID: "new", Name: "new", DataDir: instance.DataDir(w.cfg.Data.Root, "new"),
			}, instance.StateCreated)
		}},
		"copy": {1000, func(ctx context.Context) (*store.Job, error) {
			return w.c.Cloner.Submit(ctx, &CloneRun{Source: inst, Destination: &store.Instance{
				ID: "copy", Name: "copy", DataDir: instance.DataDir(w.cfg.Data.Root, "copy"),
			}})
		}},
		"update test": {104_000, func(ctx context.Context) (*store.Job, error) {
			return w.c.UpdateTester.Submit(ctx, &UpdateTestSubmission{Instance: inst, Game: true})
		}},
	}
}

// TestJobsAreRefusedWithoutRoomForWhatTheyWrite asserts each job that writes a lot is refused, before it exists
// and with the server as it was, when the disk has less free than it writes, or when another job has reserved
// what it needs, and that a refused one holds nothing.
func TestJobsAreRefusedWithoutRoomForWhatTheyWrite(t *testing.T) {
	t.Parallel()
	names := []string{"backup", "restore", "game update", "new server", "copy", "update test"}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			inst, b := seedWritten(t, w, instance.StateStopped)
			job := spaceNeeds(w, inst, b)[name]
			const plenty = 1 << 40
			fillDisk(w, plenty)
			other, err := w.c.Space.Disk.Reserve(inst.DataDir, plenty-job.least+1)
			if err != nil {
				t.Fatal(err)
			}
			for _, when := range []string{"beside another job", "on a full disk"} {
				var full *instance.NotEnoughSpaceError
				if _, err := job.submit(t.Context()); !errors.As(err, &full) {
					t.Fatalf("Submit %s = %v, want a refusal for want of space", when, err)
				}
				if full.NeedBytes < job.least {
					t.Errorf("it needs %d bytes, want at least %d", full.NeedBytes, job.least)
				}
				other.Release()
				fillDisk(w, uint64(job.least)-1)
			}
			if held, err := w.db.HeldLockKeys(t.Context()); err != nil || len(held) != 0 {
				t.Errorf("locks held after the refusals = %v, %v", held, err)
			}
			if now, err := w.c.Chainer.fresh(t.Context(), inst.ID); err != nil || now.State != inst.State {
				t.Errorf("server = %+v, %v, want it still %s", now, err, inst.State)
			}
			if free, err := w.c.Space.Disk.Unreserved(inst.DataDir); err != nil || free != uint64(job.least)-1 {
				t.Errorf("unreserved = %d, %v, want nothing held", free, err)
			}
		})
	}
}

// heldAt records how much space is held each time an update asks Docker about the server.
type heldAt struct {
	runtime.Runtime
	look func()
}

// Inspect looks, and answers as the wrapped runtime does.
func (h *heldAt) Inspect(ctx context.Context, id string) (runtime.Container, error) {
	h.look()
	return h.Runtime.Inspect(ctx, id)
}

// TestAGameUpdateGivesBackWhatItHasWritten asserts an update holds all it writes while it backs up the world,
// nothing more once only the swap is left, and nothing once it has ended.
func TestAGameUpdateGivesBackWhatItHasWritten(t *testing.T) {
	if os.Getuid() != instance.WantCloneUID {
		t.Skip("a successful game update requires uid 10000; run make test-integration-as-panel")
	}
	w := newWorld(t)
	inst, _ := seedWritten(t, w, instance.StateStopped)
	w.c.GameUpdater.Installer = &manager.Installer{DB: w.db}
	const free = 1 << 40
	fillDisk(w, free)
	need, err := w.c.GameUpdater.space(t.Context(), inst, newBuild)
	if err != nil {
		t.Fatal(err)
	}
	if need.backup == 0 || need.download != 0 || need.clone < 100_000 || need.mods != 3000 {
		t.Fatalf("need = %+v, want the world, no download, the game and three times the mod", need)
	}
	// Without its copy the game is downloaded first.
	if err := os.RemoveAll(filepath.Join(instance.CacheDir(w.cfg.Data.Root), newBuild)); err != nil {
		t.Fatal(err)
	}
	downloads(t, w)
	if need, err = w.c.GameUpdater.space(t.Context(), inst, newBuild); err != nil || need.download != assumedGameSize {
		t.Fatalf("need of a game to download = %+v, %v", need, err)
	}
	var held []int64
	// Only the update's runner looks, one call after the other.
	w.c.Worlds.Runtime = &heldAt{Runtime: w.fake, look: func() {
		left, err := w.c.Space.Disk.Unreserved(inst.DataDir)
		if err != nil {
			t.Error(err)
		}
		held = append(held, free-int64(left))
	}}
	w.c.GameUpdater.Runtime = w.c.Worlds.Runtime
	updateSeeded(t, w)
	if len(held) < 2 || held[0] != need.total() || held[len(held)-1] != 0 {
		t.Errorf("held = %v, want %d at first and 0 before the swap", held, need.total())
	}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		left, err := w.c.Space.Disk.Unreserved(inst.DataDir)
		if err == nil && left == free {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("unreserved at the end = %d, %v, want %d", left, err, free)
		}
	}
}

// TestAnUpdateHoldsOnlyItsLaterPhases asserts each phase of a game update leaves held what the ones after it write.
func TestAnUpdateHoldsOnlyItsLaterPhases(t *testing.T) {
	t.Parallel()
	run := &gameUpdateRun{inst: &store.Instance{}, need: updateSpace{
		installSpace: installSpace{download: 10, clone: 100}, backup: 1, mods: 1000,
	}}
	want := []int64{1100, 1100, 1000, 1000, 0}
	for i, phase := range run.phases(t.Context(), nil) {
		if phase.left != want[i] {
			t.Errorf("held after %q = %d, want %d", phase.message, phase.left, want[i])
		}
	}
}

// TestAGameNobodyHasIsCountedAsLargeAsAnyOther asserts the download of an unknown game counts with the size of
// the largest one there is, or with a usual size, less what an interrupted download left, and a copy counts only
// where it takes space.
func TestAGameNobodyHasIsCountedAsLargeAsAnyOther(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	space, server := w.c.Space, filepath.Join(w.cfg.Data.Root, "a-server")
	var from, to string
	space.SharesBlocks = func(src, dst string) bool { from, to = src, dst; return false }
	const usual = int64(assumedGameSize)
	if got, err := space.install(newBuild, "", server); err != nil || got != (installSpace{usual, usual, usual}) {
		t.Errorf("without any game = %+v, %v, want %d throughout", got, err, usual)
	}
	cache := instance.CacheDir(w.cfg.Data.Root)
	if from != cache || to != server {
		t.Errorf("asked for a copy from %s to %s, want from the game cache to the server", from, to)
	}
	servers := instance.InstancesDir(w.cfg.Data.Root)
	if _, err := space.clone(&store.Instance{DataDir: server}); err != nil ||
		from != instance.ServerDir(server) || to != servers {
		t.Errorf("clone asked for a copy from %s to %s, %v, want from the server to the servers' folder", from, to, err)
	}
	const part = 1 << 20
	putFile(t, filepath.Join(cache, newBuild+".part"), "a", strings.Repeat("g", part))
	putFile(t, filepath.Join(cache, "branch-public.part"), "a", strings.Repeat("g", 3*part))
	// SteamCMD gives a file its full size before it has written it.
	if err := os.Truncate(filepath.Join(cache, "branch-public.part", "a"), usual); err != nil {
		t.Fatal(err)
	}
	if got, err := space.install(
		newBuild,
		"",
		server,
	); err != nil ||
		got != (installSpace{usual, usual - 3*part, usual}) {
		t.Errorf("with a part of it = %+v, %v, want the rest downloaded", got, err)
	}
	if got, err := space.install(newBuild, "beta", server); err != nil || got.download != usual-part {
		t.Errorf("with a part of the build = %+v, %v, want that less", got, err)
	}
	putBuild(t, filepath.Join(cache, oldBuild), oldBuild)
	putFile(t, filepath.Join(cache, oldBuild), "game.bin", strings.Repeat("g", 5*part))
	putFile(t, filepath.Join(cache, "half", "steamapps"), "part", strings.Repeat("g", 90_000))
	got, err := space.install(newBuild, "beta", server)
	if err != nil || got.game < 5*part || got.game > 6*part || got.clone != got.game || got.download != got.game-part {
		t.Errorf("beside a game of 5 MiB = %+v, %v, want its size", got, err)
	}
	space.SharesBlocks = func(_, _ string) bool { return true }
	if got, err := space.install(oldBuild, "", server); err != nil || got.download != 0 || got.clone != 0 {
		t.Errorf("a game the panel holds, with shared blocks = %+v, %v, want nothing written", got, err)
	}
}

// TestADownloadGivesBackWhatIsOnTheDisk asserts the space of a download shrinks as it arrives, for every job that
// waits for it.
func TestADownloadGivesBackWhatIsOnTheDisk(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	fillDisk(w, 10_000)
	need := installSpace{game: 5000, download: 5000}
	plan := func() *instance.SpaceReservation {
		return w.c.Space.Disk.Plan("/data", 0).Sharing("game", need.download)
	}
	first, second := plan(), plan()
	if err := errors.Join(first.Reserve(), second.Reserve()); err != nil {
		t.Fatal(err)
	}
	need.written(first)(4000)
	if left, err := w.c.Space.Disk.Unreserved("/data"); err != nil || left != 9000 {
		t.Errorf("unreserved after 4000 of 5000 bytes = %d, %v, want 9000", left, err)
	}
}

// TestAnArchiveStatesItsUnpackedSize asserts a restore counts the world unpacked, and the archive when it cannot
// be read.
func TestAnArchiveStatesItsUnpackedSize(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	_, b := seedWritten(t, w, instance.StateStopped)
	if got := unpackedWorlds(b); got != 50_000 {
		t.Errorf("unpacked size = %d, want 50000", got)
	}
	b.Path += ".gone"
	if got := unpackedWorlds(b); got != b.SizeBytes {
		t.Errorf("size of a missing archive = %d, want %d", got, b.SizeBytes)
	}
}

// TestAScheduleKeepsTheServerUpWithoutRoom asserts a sequence does not stop a running server unless the disk has
// room for all that its later steps write, which it then holds, and that a scheduled update test without room is
// skipped with that reason.
func TestAScheduleKeepsTheServerUpWithoutRoom(t *testing.T) {
	t.Parallel()
	for name, types := range map[string][]string{
		"a backup":               {StepBackup, StepStart},
		"an update":              {StepGameUpdate, StepStart},
		"a backup and an update": {StepBackup, StepGameUpdate, StepStart},
		"a test":                 {StepTestUpdate, StepStart},
		"a test and an update":   {StepTestUpdate, StepGameUpdate, StepStart},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			inst, _ := seedWritten(t, w, instance.StateRunning)
			inst.BackupOnRestart = true
			worlds, err := worldsSize(inst)
			if err != nil {
				t.Fatal(err)
			}
			update, err := w.c.GameUpdater.space(t.Context(), inst, "")
			if err != nil {
				t.Fatal(err)
			}
			clone, err := w.c.Space.clone(inst)
			if err != nil {
				t.Fatal(err)
			}
			// The archive of the stop itself does not count: a stop does without when there is no room.
			var want int64
			run := &chainRun{}
			for _, typ := range types {
				run.after = append(run.after, ChainStep{Type: typ})
				switch typ {
				case StepBackup:
					want += worlds
				case StepTestUpdate:
					want += clone.total() + update.total()
				case StepGameUpdate:
					// The update is made on a copy first, and then on the server.
					want += update.own()
					if !slices.Contains(types, StepTestUpdate) {
						want += clone.total() + update.total()
					}
				}
			}
			fillDisk(w, uint64(want)-1)
			in := &ChainSubmission{Instance: inst, ScheduleID: "s"}
			var full *instance.NotEnoughSpaceError
			if err := w.c.Chainer.stopLeadsSomewhere(t.Context(), in, inst, run); !errors.As(err, &full) {
				t.Errorf("a stop before %s with a byte too little = %v, want a refusal", name, err)
			}
			fillDisk(w, uint64(want))
			if err := w.c.Chainer.stopLeadsSomewhere(t.Context(), in, inst, run); err != nil {
				t.Errorf("a stop before %s with room = %v", name, err)
			}
			if left, err := w.c.Space.Disk.Unreserved(inst.DataDir); err != nil || left != 0 {
				t.Errorf("unreserved during the stop = %d, %v, want it all held", left, err)
			}
			in.Space.Release()
		})
	}
	w := newWorld(t)
	inst, _ := seedWritten(t, w, instance.StateRunning)
	fillDisk(w, 0)
	in := &ChainSubmission{Instance: inst, ScheduleID: "s"}
	_, reason, err := w.c.Chainer.reserveTest(t.Context(), in, inst)
	if err != nil || !strings.Contains(reason, "not enough free disk space") {
		t.Errorf("a scheduled test without room = %q, %v, want it skipped for that", reason, err)
	}
}

// TestAStepUsesWhatItsSequenceReserved asserts each kind of job runs as a step on a disk its sequence has
// reserved all of.
func TestAStepUsesWhatItsSequenceReserved(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	inst, b := seedWritten(t, w, instance.StateStopped)
	const free = 1 << 40
	fillDisk(w, free)
	downloads(t, w)
	type within = *instance.SpaceReservation
	step := func(typ string) func(within) (*store.Job, error) {
		return func(all within) (*store.Job, error) {
			next := &ChainStep{Type: typ, Confirmed: true}
			return w.c.Chainer.SubmitStep(t.Context(), inst, next, StepOrigin{Within: all})
		}
	}
	for name, submit := range map[string]func(within) (*store.Job, error){
		"backup":      step(StepBackup),
		"game update": step(StepGameUpdate),
		"restore": func(all within) (*store.Job, error) {
			return w.c.Restorer.Submit(t.Context(), inst, b, "", nil, all)
		},
		"copy": func(all within) (*store.Job, error) {
			return w.c.Cloner.Submit(t.Context(), &CloneRun{Source: inst, Within: all, Destination: &store.Instance{
				ID: "copy", Name: "copy", BasePort: 2500, DataDir: instance.DataDir(w.cfg.Data.Root, "copy"),
			}})
		},
		"a sequence's backup": func(all within) (job *store.Job, err error) {
			err = inJob(t, w, func(ctx context.Context, jh *jobs.Handle) error {
				job, err = w.c.Chainer.runStep(ctx, jh, &ChainSubmission{Instance: inst, Space: all},
					&ChainStep{Type: StepBackup})
				return err
			})
			return job, err
		},
	} {
		all, err := w.c.Space.Disk.Reserve(inst.DataDir, free)
		if err != nil {
			t.Fatal(err)
		}
		if job, err := submit(all); err != nil {
			t.Errorf("%s within the reservation = %v, want it accepted", name, err)
		} else {
			awaitJob(t, w, job.ID)
		}
		all.Release()
		for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
			if left, err := w.c.Space.Disk.Unreserved(inst.DataDir); err == nil && left == free {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s still holds space after it ended", name)
			}
		}
		seed(t, w.db, `UPDATE instances SET state = 'stopped' WHERE id = ?`, seededInstanceID)
	}
}

// TestEveryDiskIsChecked asserts a job is refused when only the disk of the backups is full.
func TestEveryDiskIsChecked(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	inst, b := seedWritten(t, w, instance.StateStopped)
	backups := instance.BackupsDir(w.cfg.Data.Root)
	w.c.Space.Disk.Free = func(dir string) (uint64, error) {
		if dir == backups {
			return 0, nil
		}
		return 1 << 40, nil
	}
	for _, name := range []string{"backup", "restore", "game update", "copy", "update test"} {
		var full *instance.NotEnoughSpaceError
		if _, err := spaceNeeds(w, inst, b)[name].submit(t.Context()); !errors.As(err, &full) {
			t.Errorf("%s with a full backups disk = %v, want a refusal", name, err)
		}
	}
}

// TestAStopArchiveLeavesReservedSpaceAlone asserts a stop gives up its archive when other jobs need the room.
func TestAStopArchiveLeavesReservedSpaceAlone(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.c.Backupper.FreeSpaceFloor = 100
	fillDisk(w, 1000)
	inst := &store.Instance{DataDir: instance.DataDir(w.cfg.Data.Root, "a")}
	if reason := w.c.Backupper.noRoom(inst); reason != "" {
		t.Errorf("noRoom with 1000 bytes free = %q, want none", reason)
	}
	world := filepath.Join(instance.WorldsDir(inst.DataDir), "worlds_local")
	putFile(t, world, "World.db", strings.Repeat("w", 1001))
	if w.c.Backupper.noRoom(inst) == "" {
		t.Error("noRoom for a world larger than the free space is empty, want a reason")
	}
	if err := os.RemoveAll(world); err != nil {
		t.Fatal(err)
	}
	if _, err := w.c.Space.Disk.Reserve(w.cfg.Data.Root, 950); err != nil {
		t.Fatal(err)
	}
	if w.c.Backupper.noRoom(inst) == "" {
		t.Error("noRoom beside a reservation of 950 bytes is empty, want a reason")
	}
}

// downloads makes the fake's SteamCMD name newBuild as the newest one, and install it into the folder it is given.
func downloads(t *testing.T, w *world) {
	t.Helper()
	w.fake.OnStart = func(c *runtime.FakeContainer) {
		c.Stdout("\"" + instance.AppID + "\"\n{\n\t\"depots\"\n\t{\n\t\t\"branches\"\n\t\t{\n\t\t\t\"public\"\n" +
			"\t\t\t{\n\t\t\t\t\"buildid\"\t\t\"" + newBuild + "\"\n\t\t\t}\n\t\t}\n\t}\n}\n")
		for _, bind := range c.Spec.Binds {
			if bind.ContainerPath == "/out" {
				putBuild(t, bind.HostPath, newBuild)
			}
		}
		c.Exit(0)
	}
}

// TestAnInstallationGivesBackWhatItHasWritten asserts a new server holds the download only until the game is
// there, and its own copy only until that is made.
func TestAnInstallationGivesBackWhatItHasWritten(t *testing.T) {
	if os.Getuid() != instance.WantCloneUID {
		t.Skip("copying a server requires uid 10000; run make test-integration-as-panel")
	}
	w := newWorld(t)
	w.c.Space.SharesBlocks = func(_, _ string) bool { return false }
	const free = 1 << 40
	fillDisk(w, free)
	downloads(t, w)
	p := w.c.Provisioner
	run := &ProvisionRun{InstanceID: "new", DataDir: instance.DataDir(w.cfg.Data.Root, "new")}
	run.need = installSpace{game: 1000, download: 1000, clone: 100}
	run.space = w.c.Space.Disk.Plan(p.DataRoot, 100).Sharing("game", 1000)
	if err := errors.Join(run.space.Reserve(), instance.EnsureInstanceDirs(run.DataDir)); err != nil {
		t.Fatal(err)
	}
	held := func(after string, want uint64) {
		if left, err := w.c.Space.Disk.Unreserved(run.DataDir); err != nil || free-left != want {
			t.Errorf("held %s = %d, %v, want %d", after, free-left, err, want)
		}
	}
	job, err := w.c.Provisioner.Engine.Submit(t.Context(), &jobs.Spec{Kind: jobs.KindProvision, LockKey: "x"},
		func(ctx context.Context, jh *jobs.Handle) jobs.Outcome {
			held("at first", 1100)
			if out, stop := p.provisionBuildCache(ctx, jh, run); stop {
				return out
			}
			held("after the download", 100)
			if out, stop := p.provisionClone(ctx, jh, run); stop {
				return out
			}
			held("after the copy", 0)
			return jobs.Outcome{Status: jobs.StatusSucceeded}
		})
	if err != nil {
		t.Fatal(err)
	}
	if got := awaitJob(t, w, job.ID); got.Status != jobs.StatusSucceeded {
		t.Fatalf("installation = %s %q", got.Status, deref(got.Error))
	}
}

// TestACopyGivesBackWhatItHasWritten asserts a copy of a server holds only its world once the files are copied.
func TestACopyGivesBackWhatItHasWritten(t *testing.T) {
	if os.Getuid() != instance.WantCloneUID {
		t.Skip("copying a server requires uid 10000; run make test-integration-as-panel")
	}
	w := newWorld(t)
	inst, _ := seedWritten(t, w, instance.StateStopped)
	const free = 1 << 40
	fillDisk(w, free)
	need, err := w.c.Space.clone(inst)
	if err != nil {
		t.Fatal(err)
	}
	worlds := 2 * need.worlds
	var held []int64
	w.c.Worlds.Runtime = &heldAt{Runtime: w.fake, look: func() {
		left, err := w.c.Space.Disk.Unreserved(inst.DataDir)
		if err != nil {
			t.Error(err)
		}
		held = append(held, free-int64(left))
	}}
	job, err := w.c.Cloner.Submit(t.Context(), &CloneRun{
		Source: inst, ArchiveID: "seed", ArchivePath: filepath.Join(t.TempDir(), "seed.tar.gz"),
		Destination: &store.Instance{
			ID: "copy", Name: "copy", BasePort: 2500, DataDir: instance.DataDir(w.cfg.Data.Root, "copy"),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	got := awaitJob(t, w, job.ID)
	if len(held) == 0 || held[0] != worlds || worlds == 0 {
		t.Errorf("held while the world is copied = %v (%s %q), want %d", held, got.Status, deref(got.Error), worlds)
	}
}

// TestAnUpdateTestCountsTheCopyAndItsUpdate asserts a test needs room for both, or for the copy alone when it
// leaves out the game.
func TestAnUpdateTestCountsTheCopyAndItsUpdate(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	inst, _ := seedWritten(t, w, instance.StateStopped)
	clone, err := w.c.Space.clone(inst)
	if err != nil {
		t.Fatal(err)
	}
	update, err := w.c.GameUpdater.space(t.Context(), inst, "")
	if err != nil {
		t.Fatal(err)
	}
	for game, need := range map[bool]int64{true: clone.total() + update.total(), false: clone.total()} {
		space, err := w.c.UpdateTester.plan(t.Context(), inst, game)
		if err != nil {
			t.Fatal(err)
		}
		fillDisk(w, uint64(need))
		if err := space.Check(); err != nil {
			t.Errorf("with the game %v and exactly enough = %v", game, err)
		}
		fillDisk(w, uint64(need)-1)
		var full *instance.NotEnoughSpaceError
		if err := space.Check(); !errors.As(err, &full) {
			t.Errorf("with the game %v and a byte less = %v, want a refusal", game, err)
		}
	}
}

// TestAnUpdateTestCopiesTheGameToItsCopy asserts a test, asked for or scheduled, counts the game of its copy although
// a copy into the tested server's own folder would take no space.
func TestAnUpdateTestCopiesTheGameToItsCopy(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	inst, _ := seedWritten(t, w, instance.StateStopped)
	cache := instance.CacheDir(w.cfg.Data.Root)
	nothing := func(_, _ string) bool { return false }
	toItself := func(_, to string) bool { return to == inst.DataDir }
	theGame := func(from, _ string) bool { return from == cache }
	const plenty = 1 << 40
	fillDisk(w, plenty)
	held := func(plan func() (*instance.SpaceReservation, error), free func(from, to string) bool) uint64 {
		t.Helper()
		w.c.Space.SharesBlocks = free
		space, err := plan()
		if err != nil {
			t.Fatal(err)
		}
		if err := space.Reserve(); err != nil {
			t.Fatal(err)
		}
		defer space.Release()
		left, err := w.c.Space.Disk.Unreserved(inst.DataDir)
		if err != nil {
			t.Fatal(err)
		}
		return plenty - left
	}
	for name, plan := range map[string]func() (*instance.SpaceReservation, error){
		"asked for": func() (*instance.SpaceReservation, error) {
			return w.c.UpdateTester.plan(t.Context(), inst, true)
		},
		"scheduled": func() (*instance.SpaceReservation, error) {
			return w.c.Chainer.planAfterStop(t.Context(), inst, &chainRun{after: []ChainStep{{Type: StepTestUpdate}}})
		},
	} {
		want, without := held(plan, nothing), held(plan, theGame)
		if got := held(plan, toItself); got != want || got <= without {
			t.Errorf("%s: held %d, want %d with the game of the copy, which is %d without", name, got, want, without)
		}
	}
}

// belowFloor gives the job engine a free-space floor that *low says the disk is below.
func belowFloor(low *atomic.Bool) func(*jobs.Config) {
	return func(cfg *jobs.Config) {
		cfg.FreeSpaceFloor = 100
		cfg.FreeSpace = func() (uint64, error) {
			if low.Load() {
				return 99, nil
			}
			return 100, nil
		}
	}
}

// TestASequenceGoesOnBelowTheFloor asserts each step that may follow a stop runs on a disk that fell below the
// free-space floor meanwhile, when its job holds the space for it, and that the same job on its own is refused.
func TestASequenceGoesOnBelowTheFloor(t *testing.T) {
	t.Parallel()
	var low atomic.Bool
	low.Store(true)
	w := newWorld(t, belowFloor(&low))
	inst, b := seedWritten(t, w, instance.StateStopped)
	downloads(t, w)
	type within = *instance.SpaceReservation
	step := func(typ string) func(within) (*store.Job, error) {
		return func(all within) (*store.Job, error) {
			next := &ChainStep{Type: typ, Confirmed: true}
			return w.c.Chainer.SubmitStep(t.Context(), inst, next, StepOrigin{Within: all})
		}
	}
	installer := &manager.Installer{DB: w.db, Engine: w.c.Chainer.Engine, DataRoot: w.cfg.Data.Root}
	for name, submit := range map[string]func(within) (*store.Job, error){
		"backup":      step(StepBackup),
		"game update": step(StepGameUpdate),
		"restore": func(all within) (*store.Job, error) {
			return w.c.Restorer.Submit(t.Context(), inst, b, "", nil, all)
		},
		"copy": func(all within) (*store.Job, error) {
			return w.c.Cloner.Submit(t.Context(), &CloneRun{Source: inst, Within: all, Destination: &store.Instance{
				ID: "copy", Name: "copy", BasePort: 2500, DataDir: instance.DataDir(w.cfg.Data.Root, "copy"),
			}})
		},
		"mod update": func(all within) (*store.Job, error) {
			return installer.Submit(t.Context(), &manager.InstallSubmission{
				Instance: inst, Payload: &manager.InstallPayload{}, Admitted: all != nil,
			})
		},
		"a rollback's restore": func(all within) (*store.Job, error) {
			sub := &SetupRestoreSubmission{Instance: inst, Setup: &store.SavedSetup{ID: "s"}}
			if all != nil {
				sub.Rollback = "the rollback"
			}
			return w.c.SetupJobs.SubmitRestore(t.Context(), sub)
		},
	} {
		var tooLow *jobs.LowDiskError
		if _, err := submit(nil); !errors.As(err, &tooLow) {
			t.Errorf("%s on its own below the floor = %v, want a refusal", name, err)
		}
		all, err := w.c.Space.Disk.Reserve(inst.DataDir, 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		if job, err := submit(all); err != nil {
			t.Errorf("%s as a step below the floor = %v, want it accepted", name, err)
		} else {
			awaitJob(t, w, job.ID)
		}
		all.Release()
		seed(t, w.db, `UPDATE instances SET state = 'stopped' WHERE id = ?`, seededInstanceID)
	}
}

// TestAnApplyChecksTheFloorBeforeTheStop asserts a tested update leaves a running server alone on a disk below the
// floor, be it an update of the game or of mods, and goes on when its sequence holds the space.
func TestAnApplyChecksTheFloorBeforeTheStop(t *testing.T) {
	t.Parallel()
	var low atomic.Bool
	low.Store(true)
	w := newWorld(t, belowFloor(&low))
	inst, _ := seedWritten(t, w, instance.StateRunning)
	w.c.UpdateTester.Installer = &manager.Installer{DB: w.db, Engine: w.c.Chainer.Engine, DataRoot: w.cfg.Data.Root}
	apply := func(p UpdateApplyPayload, in *ChainSubmission) error {
		return inJob(t, w, func(ctx context.Context, jh *jobs.Handle) error {
			_, err := w.c.UpdateTester.applyCopy(ctx, jh, inst, &p, in, func(int, string) {})
			return err
		})
	}
	var tooLow *jobs.LowDiskError
	mods := []manager.UpdateTarget{{FullName: "a-b", Version: "1.0.0"}}
	for name, p := range map[string]UpdateApplyPayload{"game": {BuildID: newBuild}, "mods": {Mods: mods}} {
		if err := apply(p, &ChainSubmission{Instance: inst}); !errors.As(err, &tooLow) {
			t.Errorf("an update of the %s below the floor = %v, want a refusal", name, err)
		}
		if state := stateOf(t, w.db); state != string(instance.StateRunning) {
			t.Fatalf("state after a refused update of the %s = %s, want running", name, state)
		}
	}
	all, err := w.c.Space.Disk.Reserve(inst.DataDir, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	w.fake.OnStop = saveOnStop
	err = apply(UpdateApplyPayload{Mods: mods}, &ChainSubmission{Instance: inst, Space: all})
	if errors.As(err, &tooLow) {
		t.Errorf("an update its sequence holds the space for = %v, want it let past the floor", err)
	}
}

// TestAnApplyHoldsItsSpaceDuringTheStop asserts a tested update still runs when others take all the space that is
// free while its server stops.
func TestAnApplyHoldsItsSpaceDuringTheStop(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	inst, _ := seedWritten(t, w, instance.StateRunning)
	fillDisk(w, 1<<30)
	stopped := false
	w.fake.OnStop = func(c *runtime.FakeContainer) {
		saveOnStop(c)
		stopped = true
		left, err := w.c.Space.Disk.Unreserved(inst.DataDir)
		if err != nil {
			t.Error(err)
		}
		if _, err := w.c.Space.Disk.Reserve(inst.DataDir, int64(left)); err != nil {
			t.Error(err)
		}
	}
	err := inJob(t, w, func(ctx context.Context, jh *jobs.Handle) error {
		_, err := w.c.UpdateTester.applyCopy(ctx, jh, inst, &UpdateApplyPayload{BuildID: newBuild},
			&ChainSubmission{Instance: inst}, func(int, string) {})
		return err
	})
	var full *instance.NotEnoughSpaceError
	if !stopped || errors.As(err, &full) {
		t.Errorf("apply on a disk that filled up during the stop = %v (stopped %t), want it not refused", err, stopped)
	}
}

// TestAScheduledTestHoldsAllItWrites asserts a scheduled update test reserves the copy and its update at once, that
// both fit into that on a disk that has nothing else, and that a disk below the floor skips the test.
func TestAScheduledTestHoldsAllItWrites(t *testing.T) {
	t.Parallel()
	var low atomic.Bool
	w := newWorld(t, belowFloor(&low))
	inst, _ := seedWritten(t, w, instance.StateRunning)
	w.c.UpdateTester.Installer = &manager.Installer{DB: w.db, Engine: w.c.Chainer.Engine, DataRoot: w.cfg.Data.Root}
	w.c.GameUpdater.Installer = w.c.UpdateTester.Installer
	w.c.UpdateTester.ReadyTimeout = 50 * time.Millisecond
	downloads(t, w)
	all, err := w.c.UpdateTester.plan(t.Context(), inst, true)
	if err != nil {
		t.Fatal(err)
	}
	const plenty = 1 << 40
	fillDisk(w, plenty)
	if err := all.Reserve(); err != nil {
		t.Fatal(err)
	}
	left, err := w.c.Space.Disk.Unreserved(inst.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	all.Release()
	fillDisk(w, plenty-left)

	in := &ChainSubmission{Instance: inst, ScheduleID: "s"}
	low.Store(true)
	if space, reason, err := w.c.Chainer.reserveTest(t.Context(), in, inst); err != nil || space != nil ||
		!strings.Contains(reason, "below the floor") {
		t.Errorf("a test below the floor = %v, %q, %v, want it skipped for that", space, reason, err)
	}
	low.Store(false)
	var test *runTest
	if err := inJob(t, w, func(ctx context.Context, jh *jobs.Handle) (err error) {
		test, err = w.c.Chainer.testUpdate(ctx, jh, in, false)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if test.result == nil || strings.Contains(test.reason, "disk space") {
		t.Errorf("a test on a disk with just enough = %q, want it to run", test.reason)
	}
	if now, err := w.c.Space.Disk.Unreserved(inst.DataDir); err != nil || now != plenty-left {
		t.Errorf("unreserved after the test = %d, %v, want all of %d", now, err, plenty-left)
	}
}

// TestASequenceGivesItsSpaceBack asserts nothing is held once a scheduled sequence that reserved space has ended.
func TestASequenceGivesItsSpaceBack(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	inst, _ := seedWritten(t, w, instance.StateRunning)
	const free = 1 << 30
	fillDisk(w, free)
	held := false
	w.fake.OnStop = func(c *runtime.FakeContainer) {
		saveOnStop(c)
		left, err := w.c.Space.Disk.Unreserved(inst.DataDir)
		held = err == nil && left < free
	}
	// The backup is skipped, so the sequence still holds its space at the end.
	job, err := submitScheduledChain(t, w, ChainStep{Type: StepStop},
		ChainStep{Type: StepBackup, OnlyIf: []string{ConditionUpdateTestPassed}})
	if err != nil {
		t.Fatal(err)
	}
	awaitJob(t, w, job.ID)
	if !held {
		t.Error("nothing was held during the stop")
	}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		left, err := w.c.Space.Disk.Unreserved(inst.DataDir)
		if err == nil && left == free {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("unreserved after the sequence = %d, %v, want %d", left, err, free)
		}
	}
}

// TestASecondStopReservesOnlyWhatIsNew asserts a sequence that stops its server twice does not count its later
// steps twice, and that one with nothing left to write but the stop's own archive needs no room.
func TestASecondStopReservesOnlyWhatIsNew(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	inst, _ := seedWritten(t, w, instance.StateRunning)
	inst.BackupOnRestart = true
	in := &ChainSubmission{Instance: inst, ScheduleID: "s"}
	run := &chainRun{after: []ChainStep{{Type: StepStart}, {Type: StepStop}, {Type: StepGameUpdate}, {Type: StepStart}}}
	fillDisk(w, 1<<40)
	if err := w.c.Chainer.stopLeadsSomewhere(t.Context(), in, inst, run); err != nil {
		t.Fatal(err)
	}
	left, err := w.c.Space.Disk.Unreserved(inst.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	fillDisk(w, 1<<40-left)
	run.after = run.after[2:]
	if err := w.c.Chainer.stopLeadsSomewhere(t.Context(), in, inst, run); err != nil {
		t.Errorf("the second stop on a disk with room for the update = %v", err)
	}
	if left, err := w.c.Space.Disk.Unreserved(inst.DataDir); err != nil || left != 0 {
		t.Errorf("unreserved after it = %d, %v, want the update held", left, err)
	}
	in.Space.Release()
	fillDisk(w, 0)
	observeBuild(t, w, oldBuild, time.Now())
	if err := w.c.Chainer.stopLeadsSomewhere(t.Context(), &ChainSubmission{Instance: inst}, inst, run); err != nil {
		t.Errorf("a stop with no update to install on a full disk = %v, want it allowed", err)
	}
}

// TestAnInterruptedCopyCountsForTheNext asserts an installation that goes on after a restart fits beside its own
// unfinished copy, which it deletes, even below the floor, and then holds the space of the whole copy.
func TestAnInterruptedCopyCountsForTheNext(t *testing.T) {
	t.Parallel()
	var low atomic.Bool
	low.Store(true)
	w := newWorld(t, belowFloor(&low))
	seedWritten(t, w, instance.StateProvisioning)
	downloads(t, w)
	run := &ProvisionRun{
		InstanceID: seededInstanceID, Name: "a", DataDir: instance.DataDir(w.cfg.Data.Root, "resumed"),
		GameBranch: instance.PublicBranch,
	}
	size, _, err := w.c.Space.game(newBuild)
	if err != nil {
		t.Fatal(err)
	}
	const done = 64 << 10
	putFile(t, run.copyStaging(), "game.bin", strings.Repeat("g", done))
	fillDisk(w, uint64(size-done))
	if err := w.c.Provisioner.plan(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	if err := run.space.Reserve(); err != nil {
		t.Fatalf("with room for the rest of the copy = %v", err)
	}
	if err := run.clearPartialCopy(); err != nil || exists(run.copyStaging()) {
		t.Errorf("clearPartialCopy = %v, still there %t", err, exists(run.copyStaging()))
	}
	// A disk may show the deleted bytes as free only later, which is not held against the installation.
	fillDisk(w, uint64(size))
	if left, err := w.c.Space.Disk.Unreserved(run.DataDir); err != nil || left != 0 {
		t.Errorf("unreserved = %d, %v, want the whole copy held", left, err)
	}
	run.GiveUp()
	job, err := w.c.Provisioner.Submit(t.Context(), run, instance.StateProvisioning)
	if err != nil {
		t.Fatalf("an installation that goes on below the floor = %v, want it accepted", err)
	}
	awaitJob(t, w, job.ID)
}

// TestAnInterruptedCopyIsClearedFirst asserts an installation gives none of the space of its unfinished copy away
// before it copies the game again.
func TestAnInterruptedCopyIsClearedFirst(t *testing.T) {
	if os.Getuid() != instance.WantCloneUID {
		t.Skip("an installation requires uid 10000; run make test-integration-as-panel")
	}
	cp, err := exec.LookPath("cp")
	if err != nil {
		t.Skip("no cp on this host")
	}
	// A cp that waits before it copies, so that the reservation can be looked at.
	slowCopy(t, "sleep 1; "+cp+" \"$@\"")
	w := newWorld(t)
	seedWritten(t, w, instance.StateProvisioning)
	downloads(t, w)
	run := &ProvisionRun{
		InstanceID: seededInstanceID, Name: "a", DataDir: instance.DataDir(w.cfg.Data.Root, "resumed"),
		GameBranch: instance.PublicBranch,
	}
	putFile(t, run.copyStaging(), "game.bin", strings.Repeat("g", 64<<10))
	const free = 1 << 40
	fillDisk(w, free)
	job, err := w.c.Provisioner.Submit(t.Context(), run, instance.StateProvisioning)
	if err != nil {
		t.Fatal(err)
	}
	awaitHeld(t, w, free, run.need.clone)
	awaitJob(t, w, job.ID)
}

// slowCopy puts a cp in front of the host's that runs script instead.
func slowCopy(t *testing.T, script string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "cp"), []byte("#!/bin/sh\n"+script+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// awaitHeld waits until exactly want of the disk's free bytes are held.
func awaitHeld(t *testing.T, w *world, free, want int64) {
	t.Helper()
	held := map[int64]bool{}
	for deadline := time.Now().Add(8 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		left, err := w.c.Space.Disk.Unreserved(w.cfg.Data.Root)
		if err != nil {
			t.Fatal(err)
		}
		held[free-int64(left)] = true
		if held[want] {
			return
		}
	}
	t.Errorf("held %v, want %d at some time", slices.Collect(maps.Keys(held)), want)
}

// TestACopyGivesSpaceBackWhileItRuns asserts a game update and a copy of a server hold less while their files are
// still being copied.
func TestACopyGivesSpaceBackWhileItRuns(t *testing.T) {
	if os.Getuid() != instance.WantCloneUID {
		t.Skip("copying a server requires uid 10000; run make test-integration-as-panel")
	}
	cp, err := exec.LookPath("cp")
	if err != nil {
		t.Skip("no cp on this host")
	}
	// A cp that has copied everything but takes longer to end than the copy is looked at.
	slowCopy(t, cp+" \"$@\" && sleep 2.5")
	for _, name := range []string{"copy", "game update"} {
		w := newWorld(t)
		inst, b := seedWritten(t, w, instance.StateStopped)
		putFile(t, instance.ServerDir(inst.DataDir), "game.bin", strings.Repeat("g", 100_000))
		w.c.GameUpdater.Installer = &manager.Installer{DB: w.db}
		downloads(t, w)
		const free = 1 << 40
		fillDisk(w, free)
		clone, err := w.c.Space.clone(inst)
		if err != nil {
			t.Fatal(err)
		}
		update, err := w.c.GameUpdater.space(t.Context(), inst, "")
		if err != nil {
			t.Fatal(err)
		}
		want := clone.left(99)
		if name == "game update" {
			want = update.clone/100 + update.mods
		}
		job, err := spaceNeeds(w, inst, b)[name].submit(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		awaitHeld(t, w, free, want)
		awaitJob(t, w, job.ID)
	}
}

// TestACopyHoldsWhatIsLeftOfIt asserts a copy of a server gives back the space of the files it has copied.
func TestACopyHoldsWhatIsLeftOfIt(t *testing.T) {
	t.Parallel()
	need := cloneSpace{files: 1000, parked: 100, worlds: 10}
	for pct, want := range map[int]int64{0: 1120, 50: 620, 100: 120} {
		if got := need.left(pct); got != want {
			t.Errorf("left at %d%% = %d, want %d", pct, got, want)
		}
	}
}

// TestAnUpdateWithoutRoomSaysSo asserts a tested update that is not applied for want of space is announced with that
// reason, and leaves the server running.
func TestAnUpdateWithoutRoomSaysSo(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	inst, _ := seedWritten(t, w, instance.StateRunning)
	fillDisk(w, 0)
	test := &runTest{passed: true, copyID: seedTestCopy(t, w, true, time.Now()), modsAtClone: map[string]string{}}
	putBuild(t, instance.ServerDir(instance.DataDir(w.cfg.Data.HostRoot, test.copyID)), newBuild)
	err := inJob(t, w, func(ctx context.Context, jh *jobs.Handle) error {
		return w.c.Chainer.applyTested(ctx, jh, &ChainSubmission{Instance: inst}, &chainRun{test: test})
	})
	var full *instance.NotEnoughSpaceError
	if !errors.As(err, &full) || !strings.Contains(test.notApplied, "not enough free disk space") {
		t.Errorf("applyTested on a full disk = %v, not applied because %q; want the space named", err, test.notApplied)
	}
	if state := stateOf(t, w.db); state != string(instance.StateRunning) {
		t.Errorf("state = %s, want running", state)
	}
}

// TestATestCopyInTheWayTakesNoRoom asserts a sequence before a backup and an update is not refused for the room of
// a test that a copy in the way will have skipped, and counts what an old copy it replaces frees, which the
// sequence then holds.
func TestATestCopyInTheWayTakesNoRoom(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name      string
		scheduled bool
		failed    bool
	}{{"a person's", false, false}, {"one that failed", true, true}, {"one to replace", true, false}} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			inst, _ := seedWritten(t, w, instance.StateRunning)
			run := &chainRun{after: []ChainStep{{Type: StepBackup}, {Type: StepGameUpdate}, {Type: StepStart}}}
			fillDisk(w, 1<<40)
			in := &ChainSubmission{Instance: inst, ScheduleID: "s"}
			held := func() int64 {
				left, err := w.c.Space.Disk.Unreserved(inst.DataDir)
				if err != nil {
					t.Fatal(err)
				}
				return 1<<40 - int64(left)
			}
			if err := w.c.Chainer.stopLeadsSomewhere(t.Context(), in, inst, run); err != nil {
				t.Fatal(err)
			}
			all := held()
			in.Space.Release()
			in.Space = nil

			id := seedTestCopy(t, w, tt.scheduled, time.Now().Add(time.Hour))
			seed(t, w.db, `UPDATE instances SET test_failed = ? WHERE id = ?`, tt.failed, id)
			const old = 700
			server := instance.ServerDir(instance.DataDir(w.cfg.Data.HostRoot, id))
			putFile(t, server, "game.bin", strings.Repeat("g", old))
			if err := w.c.Chainer.stopLeadsSomewhere(t.Context(), in, inst, run); err != nil {
				t.Fatal(err)
			}
			want, err := worldsSize(inst)
			if err != nil {
				t.Fatal(err)
			}
			if tt.scheduled && !tt.failed {
				want = all - old
			}
			if got := held(); got != want {
				t.Errorf("held during the stop = %d, want %d of %d", got, want, all)
			}
			if tt.failed || !tt.scheduled {
				return
			}
			if err := inJob(t, w, func(ctx context.Context, jh *jobs.Handle) error {
				_, err := w.c.Chainer.clearLeftoverCopy(ctx, jh, in, inst)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			if got := held(); got != all {
				t.Errorf("held once the old copy is gone = %d, want %d", got, all)
			}
		})
	}
}
