package api

import (
	"errors"
	"maps"
	"net/http"
	"strings"
	"testing"

	"github.com/valminhq/valmin/internal/instance/control"
	"github.com/valminhq/valmin/internal/store"
)

// updateAllOK applies every update the preview offers on inst-a.
func updateAllOK(t *testing.T, rt *Server, u *store.User) {
	t.Helper()
	rec := postUpdates(t, rt, u, previewUpdatesOf(t, rt, u).Targets)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("update all = %d (%s)", rec.Code, rec.Body)
	}
	var accepted jobView
	decodeInto(t, rec, &accepted)
	if job := waitJob(t, rt, u, accepted.JobID); job.Status != "succeeded" {
		t.Fatalf("update job = %+v, want succeeded", job)
	}
}

// automaticSetup is the id of inst-a's automatic setup called name.
func automaticSetup(t *testing.T, db *store.DB, name string) string {
	t.Helper()
	setups := automaticSetups(t, db)
	for i := range setups {
		if strings.HasPrefix(setups[i].Name, name) {
			return setups[i].ID
		}
	}
	t.Fatalf("no automatic setup %q", name)
	return ""
}

// skippedMods is which of versions inst-a skips, by mod.
func skippedMods(t *testing.T, db *store.DB, versions map[string]string) map[string]string {
	t.Helper()
	skips, err := db.UpdateSkips(t.Context(), "inst-a")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for mod, version := range versions {
		if skips.Mod(mod, version) {
			out[mod] = version
		}
	}
	return out
}

// updatedVersions is what Update all moves updateWorld's mods to.
var updatedVersions = map[string]string{"Ns-Only": "2.0.0", "Ns-Other": "1.1.0", "Ns-Lib": "1.1.0"}

// TestUndoingAnUpdateSkipsIt asserts a rollback names the versions it leaves, skips exactly those, so that
// nothing offers them again, and that undoing the rollback ends the skips.
func TestUndoingAnUpdateSkipsIt(t *testing.T) {
	t.Parallel()
	rt, db, admin, _ := updateWorld(t)
	updateAllOK(t, rt, admin)
	undo := automaticSetup(t, db, "Before updating")

	preview := setupTestPreview(t, rt, admin, undo)
	named := map[string]string{}
	for _, s := range preview.Skips {
		named[s.FullName] = s.Version
	}
	if !maps.Equal(named, updatedVersions) {
		t.Errorf("the preview skips %v, want %v", named, updatedVersions)
	}
	if got := skippedMods(t, db, updatedVersions); len(got) != 0 {
		t.Errorf("skipped %v before the rollback", got)
	}

	job := setupTestRestore(t, rt, admin, undo, preview.ETag)
	if job.Status != "succeeded" {
		t.Fatalf("rollback = %+v, want succeeded", job)
	}
	if got := skippedMods(t, db, updatedVersions); !maps.Equal(got, updatedVersions) {
		t.Errorf("skipped %v after the rollback, want %v", got, updatedVersions)
	}
	if offered := previewUpdatesOf(t, rt, admin); len(offered.Targets) != 0 {
		t.Errorf("Update all takes %v after the rollback, want nothing", targetNames(&offered))
	}

	redo := automaticSetup(t, db, "Before rolling back")
	preview = setupTestPreview(t, rt, admin, redo)
	if preview.Skips == nil || len(preview.Skips) != 0 {
		t.Errorf("undoing the rollback skips %#v, want an empty list", preview.Skips)
	}
	if job := setupTestRestore(t, rt, admin, redo, preview.ETag); job.Status != "succeeded" {
		t.Fatalf("undoing the rollback = %+v, want succeeded", job)
	}
	if got := skippedMods(t, db, updatedVersions); len(got) != 0 {
		t.Errorf("skipped %v after undoing the rollback, want nothing", got)
	}
}

// TestAFailedRollbackSkipsNothing asserts a rollback that puts the files back changes no skip.
func TestAFailedRollbackSkipsNothing(t *testing.T) {
	t.Parallel()
	rt, db, admin, _ := updateWorld(t)
	updateAllOK(t, rt, admin)
	undo := automaticSetup(t, db, "Before updating")
	preview := setupTestPreview(t, rt, admin, undo)
	rt.instances.ctl.SetupJobs.Apply = func(*store.Instance, string, control.SetupFiles, control.SetupFiles) error {
		return errors.New("injected file-write failure")
	}
	if job := setupTestRestore(t, rt, admin, undo, preview.ETag); job.Status != "failed" {
		t.Fatalf("rollback = %+v, want failed", job)
	}
	if got := skippedMods(t, db, updatedVersions); len(got) != 0 {
		t.Errorf("skipped %v after a failed rollback, want nothing", got)
	}
}

// TestARollbackDropsQueuedInstallsOfWhatItUndoes asserts installs queued before a rollback do not bring back a mod
// it lowered or removed, and that the queue keeps every other change.
func TestARollbackDropsQueuedInstallsOfWhatItUndoes(t *testing.T) {
	t.Parallel()
	rt, db, admin, _ := updateWorld(t)
	before := setupTestSave(t, rt, db, admin, "known good")
	updateAllOK(t, rt, admin) // Also installs Ns-New, which the saved setup does not hold.
	for _, q := range []store.QueuedModInstall{
		{FullName: "Ns-Only", Version: "3.0.0"},
		{FullName: "Ns-New", Version: "2.0.0"},
		{FullName: "Ns-Fresh", Version: "1.0.0"},
		{FullName: "Ns-Other", Action: store.ModQueueUninstall},
	} {
		q.InstanceID, q.RequestedBy = "inst-a", admin.ID
		if err := db.QueueModInstall(t.Context(), &q); err != nil {
			t.Fatal(err)
		}
	}
	preview := setupTestPreview(t, rt, admin, before.ID)
	job := setupTestRestore(t, rt, admin, before.ID, preview.ETag)
	if job.Status != "succeeded" {
		t.Fatalf("rollback = %+v, want succeeded", job)
	}
	queued, err := db.QueuedModInstalls(t.Context(), "inst-a")
	if err != nil {
		t.Fatal(err)
	}
	left := map[string]string{}
	for i := range queued {
		left[queued[i].FullName] = string(queued[i].Action)
	}
	if want := map[string]string{"Ns-Fresh": "install", "Ns-Other": "uninstall"}; !maps.Equal(left, want) {
		t.Errorf("queue = %v, want %v", left, want)
	}
	log := jobRow(t, db, job.JobID).Log
	if log == nil || !strings.Contains(*log, "dropped the queued install of Ns-Only 3.0.0") ||
		strings.Count(*log, "dropped the queued install") != 2 {
		t.Errorf("job log %v does not name exactly what left the queue", log)
	}
}

// TestLoweringAModpackSkipsOnlyThePack asserts a modpack moved down is skipped at the version it had, and the
// members it moves along are not.
func TestLoweringAModpackSkipsOnlyThePack(t *testing.T) {
	t.Parallel()
	rt, db, admin, _ := packWorld(t)
	installOK(t, rt, admin, "Ns-Pack", "2.0.0")
	member := installedRows(t, db)["Ns-A"].Version
	installOK(t, rt, admin, "Ns-Pack", "1.0.0")
	if after := installedRows(t, db)["Ns-A"].Version; after == member {
		t.Fatalf("Ns-A stayed at %s, want it moved with the pack", after)
	}
	if got := skippedMods(t, db, map[string]string{"Ns-Pack": "2.0.0", "Ns-A": member}); !maps.Equal(
		got, map[string]string{"Ns-Pack": "2.0.0"}) {
		t.Errorf("skipped %v, want the pack alone", got)
	}
}

// TestLoweringAModSkipsTheVersionLeft asserts moving one mod down by hand skips the version it had, a failed
// move does not, and installing that version again ends the skip.
func TestLoweringAModSkipsTheVersionLeft(t *testing.T) {
	t.Parallel()
	rt, db, admin, _ := updateWorld(t)
	installOK(t, rt, admin, "Ns-Only", "2.0.0")
	only := map[string]string{"Ns-Only": "2.0.0"}

	installOK(t, rt, admin, "Ns-Only", "1.0.0")
	if got := skippedMods(t, db, updatedVersions); !maps.Equal(got, only) {
		t.Errorf("skipped %v after lowering Ns-Only, want %v", got, only)
	}

	installOK(t, rt, admin, "Ns-Only", "2.0.0")
	if got := skippedMods(t, db, updatedVersions); len(got) != 0 {
		t.Errorf("skipped %v after installing it again, want nothing", got)
	}

	installOK(t, rt, admin, "Ns-Other", "1.1.0")
	rec := postInstall(t, rt, admin, "Ns-Lib", "1.0.0")
	if rec.Code == http.StatusAccepted {
		var accepted jobView
		decodeInto(t, rec, &accepted)
		if job := waitJob(t, rt, admin, accepted.JobID); job.Status != "failed" {
			t.Fatalf("lowering a needed mod = %+v, want failed", job)
		}
	}
	if got := skippedMods(t, db, updatedVersions); len(got) != 0 {
		t.Errorf("skipped %v after a refused downgrade, want nothing", got)
	}
}
