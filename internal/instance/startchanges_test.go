package instance

import (
	"slices"
	"testing"
	"time"

	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/store"
)

// history builds job rows and config edits at whole minutes after a fixed instant.
type history struct {
	start time.Time
	jobs  []store.Job
	edits []store.ConfigRevision
}

func (h *history) at(minute int) time.Time { return h.start.Add(time.Duration(minute) * time.Minute) }

// ran adds a job that ran for the minute before it finished at minute, newest first as the store
// lists them.
func (h *history) ran(id string, kind jobs.Kind, status string, minute int) {
	created, finished, checkpoint := h.at(minute-1), h.at(minute), "applied"
	h.jobs = slices.Insert(h.jobs, 0, store.Job{
		ID: id, Kind: kind.String(), Status: status, Checkpoint: &checkpoint,
		CreatedAt: created, StartedAt: &created, FinishedAt: &finished,
	})
}

// stoppedForMods adds a restart that left the start to the mod queue.
func (h *history) stoppedForMods(id string, minute int) {
	h.ran(id, jobs.KindRestart, jobs.StatusSucceeded, minute)
	checkpoint := RestartStoppedForMods
	h.jobs[0].Checkpoint = &checkpoint
}

func (h *history) edited(file string, minute int) {
	h.edits = slices.Insert(h.edits, 0, store.ConfigRevision{File: file, CreatedAt: h.at(minute)})
}

// TestChangesBeforeStart asserts which changes a start is explained by: everything since the
// successful start before the newest change, and nothing that failed or came after.
func TestChangesBeforeStart(t *testing.T) {
	const ok, failed = jobs.StatusSucceeded, jobs.StatusFailed
	tests := []struct {
		name  string
		build func(h *history)
		boot  int
		want  *StartChanges
		jobs  []string
		edits []string
	}{
		{"nothing on record", func(h *history) { h.ran("s1", jobs.KindStart, ok, 1) }, 10, nil, nil, nil},
		{
			"a game and a mod update since the last start",
			func(h *history) {
				h.ran("old", jobs.KindModInstall, ok, 1)
				h.ran("s1", jobs.KindStart, ok, 5)
				h.ran("game", jobs.KindGameUpdate, ok, 7)
				h.ran("mods", jobs.KindModInstall, ok, 9)
				h.ran("backup", jobs.KindBackup, ok, 10)
				h.ran("s2", jobs.KindStart, failed, 12)
			}, 11, &StartChanges{},
			[]string{"mods", "game"},
			nil,
		},
		{
			"a start that failed does not end the search",
			func(h *history) {
				h.ran("s1", jobs.KindStart, ok, 1)
				h.ran("mods", jobs.KindModInstall, ok, 3)
				h.ran("s2", jobs.KindStart, failed, 5)
				h.ran("off", jobs.KindModToggle, ok, 7)
				h.ran("s3", jobs.KindStart, failed, 10)
			}, 9, &StartChanges{},
			[]string{"off", "mods"},
			nil,
		},
		{
			"a restart later, nothing new",
			func(h *history) {
				h.ran("s1", jobs.KindStart, ok, 1)
				h.ran("mods", jobs.KindModInstall, ok, 3)
				h.ran("s2", jobs.KindStart, ok, 6)
				h.ran("r1", jobs.KindRestart, ok, 11)
			}, 10, &StartChanges{StartedSince: true},
			[]string{"mods"},
			nil,
		},
		{
			"queued changes a restart applied",
			func(h *history) {
				h.ran("s1", jobs.KindStart, ok, 1)
				h.edited("a.cfg", 3)
				h.stoppedForMods("r1", 5)
				h.ran("mods", jobs.KindModInstall, ok, 7)
				h.ran("s2", jobs.KindStart, failed, 10)
			}, 9, &StartChanges{},
			[]string{"mods"},
			[]string{"a.cfg"},
		},
		{
			"a queued change that failed",
			func(h *history) {
				h.ran("s1", jobs.KindStart, ok, 1)
				h.edited("a.cfg", 3)
				h.stoppedForMods("r1", 5)
				h.ran("mods", jobs.KindModInstall, failed, 7)
				h.ran("s2", jobs.KindStart, failed, 10)
			}, 9, &StartChanges{}, nil,
			[]string{"a.cfg"},
		},
		{
			"an install that found nothing to do",
			func(h *history) {
				h.ran("s1", jobs.KindStart, ok, 1)
				h.ran("mods", jobs.KindModInstall, ok, 3)
				h.jobs[0].Checkpoint = nil
			}, 9, nil, nil, nil,
		},
		{
			"a change that failed",
			func(h *history) {
				h.ran("s1", jobs.KindStart, ok, 1)
				h.ran("mods", jobs.KindModInstall, failed, 3)
			}, 9, nil, nil, nil,
		},
		{
			"a config edited while the server ran",
			func(h *history) {
				h.ran("s1", jobs.KindStart, ok, 1)
				h.edited("a.cfg", 3)
				h.edited("a.cfg", 4)
				h.edited("b.cfg", 5)
				h.ran("r1", jobs.KindRestart, ok, 10)
			}, 9, &StartChanges{}, nil,
			[]string{"b.cfg", "a.cfg"},
		},
		{
			"changed again after the start",
			func(h *history) {
				h.ran("s1", jobs.KindStart, ok, 1)
				h.ran("mods", jobs.KindModInstall, ok, 3)
				h.ran("s2", jobs.KindStart, failed, 6)
				h.ran("undo", jobs.KindSetupRestore, ok, 8)
			}, 5, &StartChanges{ChangedAfter: true},
			[]string{"mods"},
			nil,
		},
		{
			"changed only after the start",
			func(h *history) { h.ran("off", jobs.KindModToggle, ok, 8) }, 5,
			&StartChanges{ChangedAfter: true}, nil, nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := &history{start: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)}
			tt.build(h)
			got := ChangesBeforeStart(h.jobs, h.edits, h.at(tt.boot))
			if got == nil || tt.want == nil {
				if (got == nil) != (tt.want == nil) {
					t.Fatalf("changes = %+v, want %+v", got, tt.want)
				}
				return
			}
			var ids, files []string
			for i := range got.Jobs {
				ids = append(ids, got.Jobs[i].ID)
			}
			for i := range got.Configs {
				files = append(files, got.Configs[i].File)
			}
			if !slices.Equal(ids, tt.jobs) || !slices.Equal(files, tt.edits) ||
				got.StartedSince != tt.want.StartedSince || got.ChangedAfter != tt.want.ChangedAfter {
				t.Errorf("jobs %q, configs %q, started since %v, changed after %v; want %q, %q, %v, %v",
					ids, files, got.StartedSince, got.ChangedAfter,
					tt.jobs, tt.edits, tt.want.StartedSince, tt.want.ChangedAfter)
			}
		})
	}
}

// TestUndoVersion asserts the way back is the version from before the changes, whoever saved it, or
// else the oldest one between them, and that partial tells the two apart.
func TestUndoVersion(t *testing.T) {
	const ok, failed = jobs.StatusSucceeded, jobs.StatusFailed
	// The panel stamps an automatic version just after the job that saved it finishes.
	auto := func(h *history, id string, minute int) store.SavedSetup {
		return store.SavedSetup{ID: id, Automatic: true, CreatedAt: h.at(minute).Add(time.Millisecond)}
	}
	byHand := func(h *history, id string, minute int) store.SavedSetup {
		return store.SavedSetup{ID: id, CreatedAt: h.at(minute)}
	}
	tests := []struct {
		name        string
		build       func(h *history) []store.SavedSetup
		want        string
		wantPartial bool
	}{
		{"saved by the first of two installs", func(h *history) []store.SavedSetup {
			h.ran("m1", jobs.KindModInstall, ok, 5)
			h.ran("m2", jobs.KindModInstall, ok, 7)
			return []store.SavedSetup{auto(h, "v2", 7), auto(h, "v1", 5)}
		}, "v1", false},
		{"saved before the last good start", func(h *history) []store.SavedSetup {
			h.jobs = nil
			h.ran("m0", jobs.KindModInstall, ok, 1)
			h.ran("s1", jobs.KindStart, ok, 3)
			h.ran("off", jobs.KindModToggle, ok, 5)
			return []store.SavedSetup{byHand(h, "hand", 2), auto(h, "v0", 1)}
		}, "hand", false},
		{"before the last good start, changed in between", func(h *history) []store.SavedSetup {
			h.jobs = nil
			h.ran("m0", jobs.KindModInstall, ok, 1)
			h.edited("a.cfg", 3)
			h.ran("s1", jobs.KindStart, ok, 4)
			h.ran("off", jobs.KindModToggle, ok, 6)
			return []store.SavedSetup{byHand(h, "hand", 2), auto(h, "v0", 1)}
		}, "", false},
		{"by the last change before the last good start", func(h *history) []store.SavedSetup {
			h.jobs = nil
			h.ran("m0", jobs.KindModInstall, ok, 1)
			h.ran("s1", jobs.KindStart, ok, 3)
			h.ran("off", jobs.KindModToggle, ok, 5)
			return []store.SavedSetup{auto(h, "v0", 1)}
		}, "", false},
		{"older than the config saves on record", func(h *history) []store.SavedSetup {
			const day = 24 * 60
			h.jobs = nil
			h.ran("s0", jobs.KindStart, ok, -40*day)
			h.ran("s1", jobs.KindStart, ok, 1)
			h.ran("off", jobs.KindModToggle, ok, 5)
			return []store.SavedSetup{byHand(h, "hand", -31*day)}
		}, "", false},
		{"older than the record", func(h *history) []store.SavedSetup {
			h.ran("off", jobs.KindModToggle, ok, 5)
			return []store.SavedSetup{byHand(h, "hand", -1)}
		}, "", false},
		{"saved after every change", func(h *history) []store.SavedSetup {
			h.ran("off", jobs.KindModToggle, ok, 5)
			return []store.SavedSetup{byHand(h, "hand", 6)}
		}, "", false},
		{"by hand before an install that saved none", func(h *history) []store.SavedSetup {
			h.ran("m1", jobs.KindModInstall, ok, 7)
			return []store.SavedSetup{byHand(h, "hand", 4), byHand(h, "older", 3)}
		}, "hand", false},
		{"by a failed update before the install", func(h *history) []store.SavedSetup {
			h.ran("m0", jobs.KindModInstall, failed, 4)
			h.ran("m1", jobs.KindModInstall, ok, 7)
			return []store.SavedSetup{auto(h, "v0", 4)}
		}, "v0", false},
		{"after a toggle that saved none", func(h *history) []store.SavedSetup {
			h.ran("off", jobs.KindModToggle, ok, 4)
			h.ran("m1", jobs.KindModInstall, ok, 7)
			h.ran("m2", jobs.KindModInstall, ok, 9)
			return []store.SavedSetup{auto(h, "v2", 9), auto(h, "v1", 7)}
		}, "v1", true},
		{"after the first save of a config saved twice", func(h *history) []store.SavedSetup {
			h.edited("a.cfg", 3)
			h.ran("m1", jobs.KindModInstall, ok, 7)
			h.edited("a.cfg", 8)
			return []store.SavedSetup{auto(h, "v1", 7)}
		}, "v1", true},
		{"config saves alone, a version by hand before them", func(h *history) []store.SavedSetup {
			h.edited("a.cfg", 4)
			return []store.SavedSetup{byHand(h, "hand", 3)}
		}, "hand", false},
		{"a game update alone", func(h *history) []store.SavedSetup {
			h.ran("game", jobs.KindGameUpdate, ok, 7)
			return []store.SavedSetup{byHand(h, "hand", 4)}
		}, "hand", false},
		{"a game update and a config save", func(h *history) []store.SavedSetup {
			h.edited("a.cfg", 5)
			h.ran("game", jobs.KindGameUpdate, ok, 7)
			return []store.SavedSetup{byHand(h, "hand", 4)}
		}, "hand", false},
		{"a game and a mod update", func(h *history) []store.SavedSetup {
			h.ran("game", jobs.KindGameUpdate, ok, 5)
			h.ran("m1", jobs.KindModInstall, ok, 7)
			return []store.SavedSetup{byHand(h, "hand", 3)}
		}, "hand", false},
		{"already gone back to", func(h *history) []store.SavedSetup {
			h.ran("m1", jobs.KindModInstall, ok, 5)
			h.ran("undo", jobs.KindSetupRestore, ok, 8)
			h.jobs[0].Payload = `{"setup_id":"v1"}`
			return []store.SavedSetup{auto(h, "v2", 8), auto(h, "v1", 5)}
		}, "", false},
		{"gone back to, but for the mods", func(h *history) []store.SavedSetup {
			h.ran("m1", jobs.KindModInstall, ok, 5)
			h.ran("undo", jobs.KindSetupRestore, ok, 8)
			h.jobs[0].Payload = `{"setup_id":"v1","keep_mods":true}`
			return []store.SavedSetup{auto(h, "v2", 8), auto(h, "v1", 5)}
		}, "v1", false},
		{"gone back to, but for the configs", func(h *history) []store.SavedSetup {
			h.edited("a.cfg", 5)
			h.ran("undo", jobs.KindSetupRestore, ok, 8)
			h.jobs[0].Payload = `{"setup_id":"hand","keep_configs":true}`
			return []store.SavedSetup{auto(h, "v2", 8), byHand(h, "hand", 4)}
		}, "hand", false},
		{"gone back to another version", func(h *history) []store.SavedSetup {
			h.ran("m1", jobs.KindModInstall, ok, 5)
			h.ran("undo", jobs.KindSetupRestore, ok, 8)
			h.jobs[0].Payload = `{"setup_id":"old"}`
			return []store.SavedSetup{auto(h, "v2", 8), auto(h, "v1", 5)}
		}, "v1", false},
		{"gone back to, then changed again", func(h *history) []store.SavedSetup {
			h.ran("m1", jobs.KindModInstall, ok, 5)
			h.ran("undo", jobs.KindSetupRestore, ok, 7)
			h.jobs[0].Payload = `{"setup_id":"v1"}`
			h.edited("a.cfg", 9)
			return []store.SavedSetup{auto(h, "v2", 7), auto(h, "v1", 5)}
		}, "v1", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := &history{start: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)}
			h.ran("s1", jobs.KindStart, ok, 1)
			versions := tt.build(h)
			got := ""
			v, partial := ChangesBeforeStart(h.jobs, h.edits, h.at(10)).UndoVersion(versions)
			if v != nil {
				got = v.ID
			}
			if got != tt.want || partial != tt.wantPartial {
				t.Errorf("undo = %q, partial %v; want %q, %v", got, partial, tt.want, tt.wantPartial)
			}
		})
	}
}

// TestBootTime asserts a start that failed before its container started began with its job, and any
// other start with its container.
func TestBootTime(t *testing.T) {
	const ok, failed = jobs.StatusSucceeded, jobs.StatusFailed
	h := &history{start: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)}
	h.ran("s1", jobs.KindStart, ok, 2)
	if got := BootTime(h.jobs, h.at(1)); !got.Equal(h.at(1)) {
		t.Errorf("boot of a start that worked = %v, want its container's start", got)
	}
	h.ran("s2", jobs.KindStart, failed, 8)
	h.jobs[0].Checkpoint = nil
	h.ran("mods", jobs.KindModInstall, ok, 9)
	for name, started := range map[string]time.Time{"never": {}, "in an earlier run": h.at(1)} {
		if got := BootTime(h.jobs, started); !got.Equal(h.at(7)) {
			t.Errorf("container started %s: boot = %v, want when the failed start began", name, got)
		}
	}
	if got := BootTime(h.jobs, h.at(8)); !got.Equal(h.at(8)) {
		t.Errorf("boot = %v, want the container's start when it follows the job", got)
	}
	h.ran("r1", jobs.KindRestart, failed, 15)
	if got := BootTime(h.jobs, h.at(8)); !got.Equal(h.at(14)) {
		t.Errorf("boot of a restart that failed after its stop = %v, want when it began", got)
	}
	h.jobs[0].Checkpoint = nil
	if got := BootTime(h.jobs, h.at(8)); !got.Equal(h.at(8)) {
		t.Errorf("boot after a restart that could not stop the server = %v, want the running start", got)
	}
	h.ran("s3", jobs.KindRestart, "running", 20)
	if got := BootTime(h.jobs, h.at(8)); !got.Equal(h.at(8)) {
		t.Errorf("boot while a restart runs = %v, want the start of the container it has not replaced", got)
	}
}

// TestStartFailed asserts a start is failed until a later start or a stop, whatever else ran since.
func TestStartFailed(t *testing.T) {
	const ok, failed = jobs.StatusSucceeded, jobs.StatusFailed
	tests := []struct {
		name  string
		build func(h *history)
		want  bool
	}{
		{"never started", func(*history) {}, false},
		{"started", func(h *history) { h.ran("s", jobs.KindStart, ok, 1) }, false},
		{"failed", func(h *history) { h.ran("s", jobs.KindStart, failed, 1) }, true},
		{"a failed restart, then a rollback", func(h *history) {
			h.ran("r", jobs.KindRestart, failed, 1)
			h.ran("u", jobs.KindSetupRestore, ok, 2)
		}, true},
		{"failed, then stopped", func(h *history) {
			h.ran("s", jobs.KindStart, failed, 1)
			h.ran("x", jobs.KindStop, ok, 2)
		}, false},
		{"failed, then started", func(h *history) {
			h.ran("s", jobs.KindStart, failed, 1)
			h.ran("s2", jobs.KindStart, ok, 2)
		}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := &history{start: time.Now()}
			tt.build(h)
			if got := StartFailed(h.jobs); got != tt.want {
				t.Errorf("StartFailed = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestStandingRollback asserts a restore stands until a later job changed the server or worked on its world, and that
// only a start after it counts.
func TestStandingRollback(t *testing.T) {
	t.Parallel()
	const ok, failed, cancelled = jobs.StatusSucceeded, jobs.StatusFailed, jobs.StatusCancelled
	restored := func(h *history) { h.ran("r", jobs.KindSetupRestore, ok, 10) }
	for name, tt := range map[string]struct {
		build               func(*history)
		stands, startFailed bool
	}{
		"nothing since": {restored, true, false},
		"a failed start before it": {
			func(h *history) { h.ran("s", jobs.KindStart, failed, 5); restored(h) }, true, false,
		},
		"a failed start since": {
			func(h *history) { restored(h); h.ran("s", jobs.KindStart, failed, 12) }, true, true,
		},
		"a start since, after a failed one": {
			func(h *history) {
				restored(h)
				h.ran("s1", jobs.KindStart, failed, 12)
				h.ran("s2", jobs.KindStart, ok, 14)
			}, true, false,
		},
		"a mod change since": {
			func(h *history) { restored(h); h.ran("m", jobs.KindModToggle, ok, 12) }, false, false,
		},
		"a mod change that failed": {
			func(h *history) { restored(h); h.ran("m", jobs.KindModInstall, failed, 12) }, true, false,
		},
		"another restore since": {
			func(h *history) { restored(h); h.ran("r2", jobs.KindSetupRestore, ok, 12) }, false, false,
		},
		"a game update since": {
			func(h *history) { restored(h); h.ran("g", jobs.KindGameUpdate, ok, 12) }, false, false,
		},
		"a world import since": {
			func(h *history) { restored(h); h.ran("w", jobs.KindWorldImport, ok, 12) }, false, false,
		},
		"a world restore that failed": {
			func(h *history) { restored(h); h.ran("w", jobs.KindRestore, failed, 12) }, false, false,
		},
		"a world tool that was cancelled": {
			func(h *history) { restored(h); h.ran("w", jobs.KindWorldTool, cancelled, 12) }, true, false,
		},
		"its files were put in place later": {
			func(h *history) { h.ran("r", jobs.KindSetupRestore, failed, 10) }, true, false,
		},
		"another restore that failed since": {
			func(h *history) { restored(h); h.ran("r2", jobs.KindSetupRestore, failed, 12) }, true, false,
		},
		"it is no longer listed": {
			func(h *history) { h.ran("s", jobs.KindStart, failed, 12) }, false, false,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := &history{start: time.Date(2026, 10, 10, 0, 0, 0, 0, time.UTC)}
			tt.build(h)
			restore, startFailed := StandingRollback(h.jobs, "r")
			if (restore != nil) != tt.stands || startFailed != tt.startFailed {
				t.Errorf("StandingRollback = %v, start failed %t, want standing %t, %t",
					restore, startFailed, tt.stands, tt.startFailed)
			}
			if restore != nil && restore.ID != "r" {
				t.Errorf("StandingRollback = job %s, want r", restore.ID)
			}
		})
	}
}
