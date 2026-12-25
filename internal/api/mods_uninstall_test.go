package api

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/valminhq/valmin/internal/mods/installer"
	"github.com/valminhq/valmin/internal/mods/manager"
	"github.com/valminhq/valmin/internal/mods/source"
	"github.com/valminhq/valmin/internal/store"
)

func deleteMod(t *testing.T, rt *Server, u *store.User, fullName, query string) *httptest.ResponseRecorder {
	t.Helper()
	return as(rt, u, httptest.NewRequest(
		http.MethodDelete, "/api/v1/instances/inst-a/mods/"+fullName+query, http.NoBody))
}

func patchMod(
	t *testing.T,
	rt *Server,
	u *store.User,
	fullName string,
	body map[string]any,
) *httptest.ResponseRecorder {
	t.Helper()
	return as(rt, u, httptest.NewRequest(
		http.MethodPatch, "/api/v1/instances/inst-a/mods/"+fullName, jsonBody(t, body)))
}

// installClosure installs a package and waits for the job, so a test about uninstalling has
// something to uninstall without repeating the install assertions.
func installClosure(t *testing.T, rt *Server, u *store.User, fullName, version string) {
	t.Helper()
	rec := postInstall(t, rt, u, fullName, version)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("install status = %d, want 202 (%s)", rec.Code, rec.Body)
	}
	var accepted jobView
	decodeInto(t, rec, &accepted)
	if got := waitJob(t, rt, u, accepted.JobID); got.Status != "succeeded" {
		t.Fatalf("install job = %+v, want succeeded", got)
	}
}

// installedConfigs is every BepInEx/config/ path the installed packages' manifests name: the
// files an uninstall leaves in place.
func installedConfigs(t *testing.T, db *store.DB) map[string]bool {
	t.Helper()
	rows, err := db.InstanceMods(t.Context(), "inst-a")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	for i := range rows {
		for _, e := range manifestOf(t, &rows[i]) {
			if installer.UserConfig(e.Path) {
				out[e.Path] = true
			}
		}
	}
	return out
}

// checkUninstalledTree asserts server/ is the before listing plus exactly the configs paths,
// whose bytes may have changed since the install placed them.
func checkUninstalledTree(t *testing.T, dataDir, before string, configs map[string]bool) {
	t.Helper()
	missing := maps.Clone(configs)
	var rest []string
	for _, line := range strings.Split(serverTree(t, dataDir), "\n") {
		if i := strings.LastIndexByte(line, ' '); i >= 0 && configs[line[:i]] {
			delete(missing, line[:i])
			continue
		}
		rest = append(rest, line)
	}
	if got := strings.Join(rest, "\n"); got != before {
		t.Errorf("server/ after uninstall, less the configs it leaves:\n%s\nbefore install:\n%s", got, before)
	}
	for p := range missing {
		t.Errorf("%s was placed by the install and removed by the uninstall; a config stays", p)
	}
}

// TestUninstallReturnsTheTreeToWhereItWas asserts that install then uninstall leaves server/
// byte-identical to where it was plus exactly the installed BepInEx/config/ files, over a
// three-deep closure whose files land in a shared BepInEx/plugins/ as well as at the server
// root.
func TestUninstallReturnsTheTreeToWhereItWas(t *testing.T) {
	t.Parallel()
	pkgs := threeDeep()
	pkgs[0].files["config/OdinArchitect.cfg"] = "the package's default"
	rt, db, admin, _, dataDir := installWorld(t, pkgs...)
	// An operator file that predates the install: the uninstall must return the tree to
	// *this*, not to empty.
	writeServerFile(t, dataDir, "valheim_server.x86_64", "the game")
	writeServerFile(t, dataDir, "BepInEx/config/Operator.cfg", "written by hand")
	before := serverTree(t, dataDir)

	installClosure(t, rt, admin, "OdinPlus-OdinArchitect", "1.7.0")
	if got := serverTree(t, dataDir); got == before {
		t.Fatal("the install changed nothing; the rest of this test proves nothing")
	}
	configs := installedConfigs(t, db)
	if !configs["BepInEx/config/OdinArchitect.cfg"] {
		t.Fatalf("installed configs = %v, want the package's own .cfg", configs)
	}

	rec := deleteMod(t, rt, admin, "OdinPlus-OdinArchitect", "?remove_orphans=true")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202 (%s)", rec.Code, rec.Body)
	}
	var accepted jobView
	decodeInto(t, rec, &accepted)
	if got := waitJob(t, rt, admin, accepted.JobID); got.Status != "succeeded" {
		t.Fatalf("uninstall job = %+v, want succeeded", got)
	}

	checkUninstalledTree(t, dataDir, before, configs)
	if rows := installedRows(t, db); len(rows) != 0 {
		t.Errorf("instance_mods = %+v, want none", rows)
	}
	inst, err := db.InstanceByID(t.Context(), "inst-a")
	if err != nil {
		t.Fatal(err)
	}
	if !inst.PendingRestart {
		t.Error("pending_restart is not set after an uninstall (ADR-012)")
	}
	// The framework package went with the orphans, so the instance is a vanilla server
	// again — and E1's plugin assertion must stop applying to it.
	if inst.Modded {
		t.Error("the instance is still marked modded after BepInEx was removed")
	}
}

// TestUninstallAuditNamesTheWholeRemovalSet asserts the entry lists every package the request
// removes: the one named, and the orphaned dependencies only when the request asked for them.
func TestUninstallAuditNamesTheWholeRemovalSet(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		query string
		want  []any
	}{
		{name: "the named package alone", want: []any{"OdinPlus-OdinArchitect"}},
		{
			name: "with its orphaned dependencies", query: "?remove_orphans=true",
			want: []any{"OdinPlus-OdinArchitect", "ValheimModding-Jotunn", "denikson-BepInExPack_Valheim"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt, db, admin, _, _ := installWorld(t, threeDeep()...)
			installClosure(t, rt, admin, "OdinPlus-OdinArchitect", "1.7.0")

			rec := deleteMod(t, rt, admin, "OdinPlus-OdinArchitect", tc.query)
			if rec.Code != http.StatusAccepted {
				t.Fatalf("status = %d, want 202 (%s)", rec.Code, rec.Body)
			}
			var accepted jobView
			decodeInto(t, rec, &accepted)
			if got := waitJob(t, rt, admin, accepted.JobID); got.Status != "succeeded" {
				t.Fatalf("uninstall job = %+v, want succeeded", got)
			}

			entries := modAuditEntries(t, db, "instances.mods.uninstall")
			if len(entries) != 1 {
				t.Fatalf("uninstall audit entries = %+v, want one", entries)
			}
			if entries[0].UserID != admin.ID || entries[0].JobID != accepted.JobID {
				t.Errorf("entry belongs to user %q job %q, want %q and %q",
					entries[0].UserID, entries[0].JobID, admin.ID, accepted.JobID)
			}
			if want := map[string]any{"full_names": tc.want}; !reflect.DeepEqual(entries[0].Detail, want) {
				t.Errorf("detail = %v, want %v", entries[0].Detail, want)
			}
		})
	}
}

// TestUninstallRefusesWhileAnotherModNeedsIt covers the dependent case. Removing a
// dependency out from under a dependent leaves the dependent installed and unloadable,
// which reads to the admin as the mod breaking rather than the panel breaking it.
func TestUninstallRefusesWhileAnotherModNeedsIt(t *testing.T) {
	t.Parallel()
	pkgs := []modPackageFixture{
		{
			fullName: "Therzie-Armory", version: "1.4.0",
			deps:  []string{"Therzie-Warfare-1.5.0"},
			files: map[string]string{"manifest.json": "{}", "Armory.dll": "armory"},
		},
		{
			fullName: "Therzie-Warfare", version: "1.5.0",
			files: map[string]string{"manifest.json": "{}", "Warfare.dll": "warfare"},
		},
	}
	rt, db, admin, _, dataDir := installWorld(t, pkgs...)
	alreadyModded(t, db)
	installClosure(t, rt, admin, "Therzie-Armory", "1.4.0")
	before := serverTree(t, dataDir)

	rec := deleteMod(t, rt, admin, "Therzie-Warfare", "")
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409 (%s)", rec.Code, rec.Body)
	}
	if got := errCode(t, rec); got != "mod_conflict" {
		t.Errorf("code = %q, want mod_conflict", got)
	}
	if !strings.Contains(rec.Body.String(), "Therzie-Armory") {
		t.Errorf("the refusal does not name the dependent: %s", rec.Body)
	}
	if got := serverTree(t, dataDir); got != before {
		t.Error("the refused uninstall still touched server/")
	}
	if rows := installedRows(t, db); len(rows) != 2 {
		t.Errorf("instance_mods = %+v, want both rows intact", rows)
	}

	// Removing the dependent first frees it, and the orphan is offered rather than taken:
	// without remove_orphans, Warfare stays behind as an explicit decision.
	var accepted jobView
	decodeInto(t, deleteMod(t, rt, admin, "Therzie-Armory", ""), &accepted)
	if got := waitJob(t, rt, admin, accepted.JobID); got.Status != "succeeded" {
		t.Fatalf("uninstalling the dependent = %+v, want succeeded", got)
	}
	rows := installedRows(t, db)
	if _, ok := rows["Therzie-Warfare"]; !ok || len(rows) != 1 {
		t.Fatalf("instance_mods = %+v, want Warfare alone", rows)
	}
	if _, err := os.Stat(serverPath(dataDir, "BepInEx/plugins/Therzie-Warfare/Warfare.dll")); err != nil {
		t.Errorf("the orphan's files were removed without being asked for: %v", err)
	}
}

// TestUninstallKeepsTheAdminsConfig asserts an uninstall removes the package's plugin and
// leaves its BepInEx/config/ file holding the admin's bytes, whether the install kept the file
// because it already existed or wrote it and the admin edited it afterwards, and that the
// installed row counts the config file in both cases.
func TestUninstallKeepsTheAdminsConfig(t *testing.T) {
	t.Parallel()
	const cfg = "BepInEx/config/Configured.cfg"
	cases := []struct {
		name          string
		beforeInstall bool
		files         int
		configFiles   int
	}{
		{name: "existing before the install", beforeInstall: true, files: 2, configFiles: 1},
		{name: "written by the install then edited", beforeInstall: false, files: 2, configFiles: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pkgs := []modPackageFixture{{
				fullName: "Ns-Configured", version: "1.0.0",
				files: map[string]string{
					"manifest.json":          "{}",
					"plugins/Configured.dll": "dll",
					"config/Configured.cfg":  "the package's default",
				},
			}}
			rt, db, admin, _, dataDir := installWorld(t, pkgs...)
			alreadyModded(t, db)
			if tc.beforeInstall {
				writeServerFile(t, dataDir, cfg, "the admin's settings")
			}
			installClosure(t, rt, admin, "Ns-Configured", "1.0.0")
			if !tc.beforeInstall {
				writeServerFile(t, dataDir, cfg, "the admin's settings")
			}
			mods, _ := listMods(t, rt, admin)
			if m := mods["Ns-Configured"]; m.FileCount != tc.files || m.ConfigFileCount != tc.configFiles {
				t.Errorf("file_count, config_file_count = %d, %d, want %d, %d",
					m.FileCount, m.ConfigFileCount, tc.files, tc.configFiles)
			}

			var accepted jobView
			decodeInto(t, deleteMod(t, rt, admin, "Ns-Configured", ""), &accepted)
			if got := waitJob(t, rt, admin, accepted.JobID); got.Status != "succeeded" {
				t.Fatalf("uninstall = %+v, want succeeded", got)
			}

			if _, err := os.Stat(serverPath(dataDir, "BepInEx/plugins/Configured.dll")); !os.IsNotExist(err) {
				t.Errorf("the package's plugin survived the uninstall: %v", err)
			}
			body, err := os.ReadFile(serverPath(dataDir, cfg))
			if err != nil {
				t.Fatalf("the admin's config was removed by the uninstall: %v", err)
			}
			if string(body) != "the admin's settings" {
				t.Errorf("config = %q, want the admin's own bytes", body)
			}
		})
	}
}

// TestUninstallRemovesItsConfigsWhenAsked asserts the installed list offers the config files a
// mod's plugin wrote, and remove_configs takes those and the copies kept of them, leaving the
// configs of the mods that stay and the operator's own.
func TestUninstallRemovesItsConfigsWhenAsked(t *testing.T) {
	t.Parallel()
	rt, _, admin, _, dataDir := installWorld(t, threeDeep()...)
	installClosure(t, rt, admin, "OdinPlus-OdinArchitect", "1.7.0")
	const own = "BepInEx/config/com.odinplus.odinarchitect.cfg"
	writeServerFile(t, dataDir, own, "## Settings file was created by plugin OdinArchitect v1.7.0\n")
	writeServerFile(t, dataDir, own+".bak", "an earlier version")
	writeServerFile(t, dataDir, "BepInEx/config/com.jotunn.jotunn.cfg", "jotunn")
	writeServerFile(t, dataDir, "BepInEx/config/Operator.cfg", "written by hand")

	mods, _ := listMods(t, rt, admin)
	if got := mods["OdinPlus-OdinArchitect"].LeftoverConfigs; !reflect.DeepEqual(
		got,
		[]string{"com.odinplus.odinarchitect.cfg"},
	) {
		t.Errorf("leftover_configs = %v, want the plugin's own file", got)
	}

	var accepted jobView
	decodeInto(t, deleteMod(t, rt, admin, "OdinPlus-OdinArchitect", "?remove_configs=true"), &accepted)
	if got := waitJob(t, rt, admin, accepted.JobID); got.Status != "succeeded" {
		t.Fatalf("uninstall = %+v, want succeeded", got)
	}
	for _, gone := range []string{own, own + ".bak"} {
		if _, err := os.Lstat(serverPath(dataDir, gone)); !os.IsNotExist(err) {
			t.Errorf("%s survived the uninstall (err %v)", gone, err)
		}
	}
	for _, kept := range []string{"BepInEx/config/com.jotunn.jotunn.cfg", "BepInEx/config/Operator.cfg"} {
		if _, err := os.Lstat(serverPath(dataDir, kept)); err != nil {
			t.Errorf("%s was removed: %v", kept, err)
		}
	}
}

// TestUninstallRestoresEverythingWhenAConfigWillNotGo asserts a config that cannot be removed
// fails the job and puts the package's files back.
func TestUninstallRestoresEverythingWhenAConfigWillNotGo(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions, so the removal cannot be made to fail")
	}
	rt, _, admin, _, dataDir := installWorld(t, threeDeep()...)
	installClosure(t, rt, admin, "OdinPlus-OdinArchitect", "1.7.0")
	writeServerFile(t, dataDir, "BepInEx/config/com.odinplus.odinarchitect.cfg", "settings")
	after := serverTree(t, dataDir)

	locked := serverPath(dataDir, "BepInEx/config")
	if err := os.Chmod(locked, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })

	var accepted jobView
	decodeInto(t, deleteMod(t, rt, admin, "OdinPlus-OdinArchitect", "?remove_configs=true"), &accepted)
	if got := waitJob(t, rt, admin, accepted.JobID); got.Status != "failed" {
		t.Fatalf("uninstall = %+v, want failed", got)
	}
	if err := os.Chmod(locked, 0o755); err != nil {
		t.Fatal(err)
	}
	if tree := serverTree(t, dataDir); tree != after {
		t.Errorf("the failed uninstall did not put the tree back:\n%s\nwant:\n%s", tree, after)
	}
}

// TestUninstallReadsNoPlacementHeuristic asserts uninstall is manifest-driven, in the
// strongest form available: the package is gone from the index and its zip from the cache, so no
// heuristic could be re-run even if the code wanted to — and a file sitting in the
// package's own directory that the manifest does not name survives, which a heuristic
// re-run (delete the directory the rules say this package owns) would have taken.
func TestUninstallReadsNoPlacementHeuristic(t *testing.T) {
	t.Parallel()
	pkgs := []modPackageFixture{{
		fullName: "Ns-Loose", version: "1.0.0",
		files: map[string]string{"manifest.json": "{}", "Loose.dll": "loose"},
	}}
	rt, db, admin, _, dataDir := installWorld(t, pkgs...)
	alreadyModded(t, db)
	installClosure(t, rt, admin, "Ns-Loose", "1.0.0")

	writeServerFile(t, dataDir, "BepInEx/plugins/Ns-Loose/Notes.txt", "left by the admin")
	seed(t, db, `DELETE FROM mod_versions`)
	seed(t, db, `DELETE FROM mod_packages`)
	if err := os.RemoveAll(filepath.Join(rt.instances.Cfg.Data.Root, "cache")); err != nil {
		t.Fatal(err)
	}

	var accepted jobView
	decodeInto(t, deleteMod(t, rt, admin, "Ns-Loose", ""), &accepted)
	if got := waitJob(t, rt, admin, accepted.JobID); got.Status != "succeeded" {
		t.Fatalf("uninstall = %+v, want succeeded", got)
	}
	if _, err := os.Stat(serverPath(dataDir, "BepInEx/plugins/Ns-Loose/Loose.dll")); err == nil {
		t.Error("the package's own file survived the uninstall")
	}
	body, err := os.ReadFile(serverPath(dataDir, "BepInEx/plugins/Ns-Loose/Notes.txt"))
	if err != nil || string(body) != "left by the admin" {
		t.Errorf("a file the manifest does not name was removed: %q, %v", body, err)
	}
}

// TestUninstallRestoresWhatItRemovedWhenOneFileWillNotGo is 12 §9.4's "not resumed — rolls
// back", from the inside: the job saves every file before it removes any, so a package that
// will not come off leaves the ones already removed put back rather than a server missing
// half a closure.
func TestUninstallRestoresWhatItRemovedWhenOneFileWillNotGo(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions, so the removal cannot be made to fail")
	}
	rt, db, admin, _, dataDir := installWorld(t, threeDeep()...)
	installClosure(t, rt, admin, "OdinPlus-OdinArchitect", "1.7.0")
	after := serverTree(t, dataDir)

	// The BepInEx pack is removed after the two plugins, and a read-only parent directory
	// makes exactly one of its files undeletable while leaving it readable — so the backup
	// pass succeeds and the removal is what fails.
	locked := serverPath(dataDir, "doorstop_libs")
	if err := os.Chmod(locked, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })

	var accepted jobView
	decodeInto(t, deleteMod(t, rt, admin, "OdinPlus-OdinArchitect", "?remove_orphans=true"), &accepted)
	got := waitJob(t, rt, admin, accepted.JobID)
	if got.Status != "failed" {
		t.Fatalf("uninstall = %+v, want failed", got)
	}
	// The job must have failed *while removing*, not while saving: a failure in the backup
	// pass removes nothing, and every assertion below would then hold for the wrong reason.
	if got.Progress < 60 {
		t.Fatalf("the job failed at progress %d, before it began removing anything", got.Progress)
	}
	if err := os.Chmod(locked, 0o755); err != nil {
		t.Fatal(err)
	}
	if tree := serverTree(t, dataDir); tree != after {
		t.Errorf("the failed uninstall did not put the tree back:\n%s\nwant:\n%s", tree, after)
	}
	if rows := installedRows(t, db); len(rows) != 3 {
		t.Errorf("instance_mods = %+v, want all three rows still there", rows)
	}
}

// TestUninstallAgainstARunningInstanceIsRefused is B11 and C19 on the removal path: a job
// never implicitly stops a server, and BepInEx only reads the plugin directory at startup
// anyway.
func TestUninstallAgainstARunningInstanceIsRefused(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, dataDir := installWorld(t, threeDeep()...)
	installClosure(t, rt, admin, "OdinPlus-OdinArchitect", "1.7.0")
	after := serverTree(t, dataDir)
	seed(t, db, `UPDATE instances SET state = 'running' WHERE id = 'inst-a'`)

	rec := deleteMod(t, rt, admin, "OdinPlus-OdinArchitect", "")
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409 (%s)", rec.Code, rec.Body)
	}
	if got := errCode(t, rec); got != "instance_must_be_stopped" {
		t.Errorf("code = %q, want instance_must_be_stopped", got)
	}
	if tree := serverTree(t, dataDir); tree != after {
		t.Error("the refused uninstall still touched server/")
	}
}

// TestUninstallOfSomethingNotInstalledIs404 is D2 / ADR-038: a resource that is not there
// reads as absent, not as forbidden or as a validation failure.
func TestUninstallOfSomethingNotInstalledIs404(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, _ := installWorld(t, threeDeep()...)
	alreadyModded(t, db)

	if rec := deleteMod(t, rt, admin, "Ns-Absent", ""); rec.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404 (%s)", rec.Code, rec.Body)
	}
}

// TestPatchTagsAMod is 03 §5.6: the admin says what a mod is for, because Thunderstore
// metadata does not, and a fresh install is therefore `unknown`.
func TestPatchTagsAMod(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, _ := installWorld(t, threeDeep()...)
	installClosure(t, rt, admin, "OdinPlus-OdinArchitect", "1.7.0")
	if got := installedRows(t, db)["OdinPlus-OdinArchitect"].Side; got != store.SideUnknown {
		t.Fatalf("a fresh install's side = %q, want unknown", got)
	}

	rec := patchMod(t, rt, admin, "OdinPlus-OdinArchitect", map[string]any{"side": "client_required"})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%s)", rec.Code, rec.Body)
	}
	var view installedModView
	decodeInto(t, rec, &view)
	if view.Side != "client_required" {
		t.Errorf("response side = %q, want client_required", view.Side)
	}
	rows := installedRows(t, db)
	if got := rows["OdinPlus-OdinArchitect"].Side; got != "client_required" {
		t.Errorf("stored side = %q, want client_required", got)
	}
	// The closure follows a side tag (ADR-175), which TestTaggingAModTagsItsDependencies
	// is about.
	if got := rows["ValheimModding-Jotunn"].Side; got != "client_required" {
		t.Errorf("the dependency has side %q, want client_required", got)
	}
	// enabled is independent of side: patching one must not blank the other.
	if !rows["OdinPlus-OdinArchitect"].Enabled {
		t.Error("patching side turned the mod off")
	}
	// Disabling is a job now (Q37), and it must not touch the label either.
	toggleMod(t, rt, admin, "OdinPlus-OdinArchitect", false)
	rows = installedRows(t, db)
	if rows["OdinPlus-OdinArchitect"].Enabled {
		t.Error("enabled was not stored")
	}
	if got := rows["OdinPlus-OdinArchitect"].Side; got != "client_required" {
		t.Errorf("disabling reset side to %q", got)
	}
	// Disabling carries nowhere: a dependency stays enabled.
	if !rows["ValheimModding-Jotunn"].Enabled {
		t.Error("disabling a mod disabled its dependency")
	}
}

// TestPatchTagsAModOnARunningInstance. `side` is a label nothing on disk reads, so the
// stopped-server requirement that install and uninstall owe BepInEx (B11) is not its own: an
// operator finds out which mods their players need while the server is up, and that is the
// moment the tag is worth recording. `enabled` moves files and is refused there instead.
func TestPatchTagsAModOnARunningInstance(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, _ := installWorld(t, threeDeep()...)
	installClosure(t, rt, admin, "OdinPlus-OdinArchitect", "1.7.0")
	seed(t, db, `UPDATE instances SET state = 'running' WHERE id = 'inst-a'`)

	rec := patchMod(t, rt, admin, "OdinPlus-OdinArchitect", map[string]any{
		"side": "client_required",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%s)", rec.Code, rec.Body)
	}
	if got := installedRows(t, db)["OdinPlus-OdinArchitect"].Side; got != "client_required" {
		t.Errorf("side = %q, want client_required", got)
	}
	var state string
	if err := db.Reader.QueryRowContext(t.Context(),
		`SELECT state FROM instances WHERE id = 'inst-a'`).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != "running" {
		t.Errorf("the tag request changed state to %q, want running", state)
	}
}

// TestTaggingAModTagsItsDependencies is ADR-175. A client that needs OdinArchitect needs
// Jotunn and the BepInEx pack it loads under, and a profile assembled from tags applied one
// package at a time is one an operator ships with a package missing.
func TestTaggingAModTagsItsDependencies(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, _ := installWorld(t, threeDeep()...)
	installClosure(t, rt, admin, "OdinPlus-OdinArchitect", "1.7.0")

	rec := patchMod(t, rt, admin, "OdinPlus-OdinArchitect", map[string]any{
		"side": "client_required",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%s)", rec.Code, rec.Body)
	}
	rows := installedRows(t, db)
	for _, name := range []string{
		"OdinPlus-OdinArchitect", "ValheimModding-Jotunn", "denikson-BepInExPack_Valheim",
	} {
		if got := rows[name].Side; got != "client_required" {
			t.Errorf("%s has side %q, want client_required", name, got)
		}
	}
}

// TestASharedDependencyKeepsTheStrongerClaim. The tags disagree about a package two parents
// both pull in, and the disagreement is not a conflict: a mod one parent merely offers to a
// client and another requires is required. A cascade therefore only ever raises a tag, which
// is also why the mod named in the request is the one thing it can lower.
func TestASharedDependencyKeepsTheStrongerClaim(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, _ := installWorld(t, threeDeep()...)
	installClosure(t, rt, admin, "OdinPlus-OdinArchitect", "1.7.0")

	if rec := patchMod(t, rt, admin, "OdinPlus-OdinArchitect", map[string]any{
		"side": "client_required",
	}); rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%s)", rec.Code, rec.Body)
	}
	if rec := patchMod(t, rt, admin, "ValheimModding-Jotunn", map[string]any{
		"side": "client_optional",
	}); rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%s)", rec.Code, rec.Body)
	}

	rows := installedRows(t, db)
	if got := rows["ValheimModding-Jotunn"].Side; got != "client_optional" {
		t.Errorf("the mod named in the request has side %q, want client_optional", got)
	}
	if got := rows["denikson-BepInExPack_Valheim"].Side; got != "client_required" {
		t.Errorf("a weaker parent lowered a shared dependency to %q", got)
	}
}

// TestTaggingServerOnlyCarriesDown. server_only outranks untagged: it is a statement, and the
// export reads it to keep the package out of a client profile (04 §3).
func TestTaggingServerOnlyCarriesDown(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, _ := installWorld(t, threeDeep()...)
	installClosure(t, rt, admin, "OdinPlus-OdinArchitect", "1.7.0")

	if rec := patchMod(t, rt, admin, "OdinPlus-OdinArchitect", map[string]any{
		"side": "server_only",
	}); rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%s)", rec.Code, rec.Body)
	}
	if got := installedRows(t, db)["ValheimModding-Jotunn"].Side; got != "server_only" {
		t.Errorf("Jotunn has side %q, want server_only", got)
	}
}

// TestPatchRejectsWhatItCannotStore. The four values are 04 §2's CHECK constraint, and an
// empty body is a request that says nothing — both are answered by the API rather than by a
// constraint violation surfacing as a 500.
func TestPatchRejectsWhatItCannotStore(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, _ := installWorld(t, threeDeep()...)
	installClosure(t, rt, admin, "OdinPlus-OdinArchitect", "1.7.0")

	for _, body := range []map[string]any{
		{"side": "server-only"},
		{"side": ""},
		{},
	} {
		rec := patchMod(t, rt, admin, "OdinPlus-OdinArchitect", body)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("PATCH %v = %d, want 422 (%s)", body, rec.Code, rec.Body)
		}
	}
	if rec := patchMod(
		t,
		rt,
		admin,
		"Ns-Absent",
		map[string]any{"side": "server_only"},
	); rec.Code != http.StatusNotFound {
		t.Errorf("patching a mod that is not installed = %d, want 404 (%s)", rec.Code, rec.Body)
	}
	if got := installedRows(t, db)["OdinPlus-OdinArchitect"].Side; got != store.SideUnknown {
		t.Errorf("a rejected PATCH still changed side to %q", got)
	}
}

// writeBackupFile plants a file in a job's staging backup area, as the job itself would
// have before it removed or replaced the original.
func writeBackupFile(t *testing.T, staging, rel, body string) {
	t.Helper()
	p := filepath.Join(staging, "backup", filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestTheSweepRestoresAnInterruptedUninstall is 12 §9.4 for mod_uninstall: not resumed,
// rolled back. The rows are deleted only in the job's Finish transaction, so a panel killed
// mid-removal still has them — and putting the files back from what the job saved is the
// whole of the recovery. A config file the manifest names is left alone when the backup holds
// no copy of it, since an uninstall never saves one, and put back when it does, since a job
// interrupted under an earlier build saved and removed it.
func TestTheSweepRestoresAnInterruptedUninstall(t *testing.T) {
	t.Parallel()
	rt, db, _, _, dataDir := installWorld(t)

	writeServerFile(t, dataDir, "valheim_server.x86_64", "the game binary")
	writeServerFile(t, dataDir, "BepInEx/plugins/Half.dll", "installed")
	writeServerFile(t, dataDir, "BepInEx/plugins/Also.dll", "installed too")
	writeServerFile(t, dataDir, "BepInEx/config/Half.cfg", "the admin's settings")
	writeServerFile(t, dataDir, "BepInEx/config/Saved.cfg", "the admin's saved settings")
	before := serverTree(t, dataDir)

	root := modStagingRoot(rt.instances.Cfg.Data.Root)
	staging, err := os.MkdirTemp(mkdirAllT(t, root), "uninstall-*")
	if err != nil {
		t.Fatal(err)
	}
	// What the killed job had done: saved three files, then removed two of them.
	writeBackupFile(t, staging, "BepInEx/plugins/Half.dll", "installed")
	writeBackupFile(t, staging, "BepInEx/plugins/Also.dll", "installed too")
	writeBackupFile(t, staging, "BepInEx/config/Saved.cfg", "the admin's saved settings")
	for _, rel := range []string{"BepInEx/plugins/Half.dll", "BepInEx/config/Saved.cfg"} {
		if err := os.Remove(serverPath(dataDir, rel)); err != nil {
			t.Fatal(err)
		}
	}

	manifest, err := json.Marshal([]installer.ManifestEntry{
		{Path: "BepInEx/plugins/Half.dll"},
		{Path: "BepInEx/plugins/Also.dll"},
		{Path: "BepInEx/config/Half.cfg"},
		{Path: "BepInEx/config/Saved.cfg"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.WriteInstanceMods(t.Context(), "inst-a", []store.InstanceMod{{
		Source:     source.Thunderstore,
		InstanceID: "inst-a", FullName: "Ns-Half", Version: "1.0.0",
		InstalledAs: store.InstalledExplicit, Side: store.SideUnknown, Enabled: true,
		FileManifest: string(manifest),
	}}); err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(manager.UninstallPayload{StagingDir: staging, FullNames: []string{"Ns-Half"}})
	if err != nil {
		t.Fatal(err)
	}
	seedStaleJob(t, db, "mod_uninstall", manager.CheckpointSaved, string(payload))

	if _, err := rt.supervisor.Sweep(t.Context()); err != nil {
		t.Fatalf("sweep: %v", err)
	}

	if got := serverTree(t, dataDir); got != before {
		t.Errorf("server/ after the sweep:\n%s\nwant:\n%s", got, before)
	}
	if rows := installedRows(t, db); len(rows) != 1 {
		t.Errorf("instance_mods = %+v, want the row of the mod that is back on disk", rows)
	}
	if _, err := os.Stat(staging); !os.IsNotExist(err) {
		t.Errorf("the staging directory survived the sweep: %v", err)
	}
}

// TestTheSweepRemovesNothingAnUninstallHadNotSaved asserts recovering an interrupted uninstall never deletes
// a file: not one it had not copied yet, and not one an earlier recovery already put back.
func TestTheSweepRemovesNothingAnUninstallHadNotSaved(t *testing.T) {
	t.Parallel()
	const first, second = "BepInEx/plugins/One.dll", "BepInEx/plugins/Two.dll"
	for _, tt := range []struct {
		name       string
		checkpoint string
		saved      []string
		staging    bool
	}{
		{"killed before the first copy", "", nil, true},
		{"killed between two copies", "", []string{first}, true},
		{"killed after an earlier recovery", manager.CheckpointSaved, nil, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			rt, db, _, _, dataDir := installWorld(t)
			writeServerFile(t, dataDir, first, "one")
			writeServerFile(t, dataDir, second, "two")
			before := serverTree(t, dataDir)
			manifest, err := json.Marshal([]installer.ManifestEntry{{Path: first}, {Path: second}})
			if err != nil {
				t.Fatal(err)
			}
			if err := db.WriteInstanceMods(t.Context(), "inst-a", []store.InstanceMod{{
				Source: source.Thunderstore, InstanceID: "inst-a", FullName: "Ns-Two", Version: "1.0.0",
				InstalledAs: store.InstalledExplicit, Side: store.SideUnknown, Enabled: true,
				FileManifest: string(manifest),
			}}); err != nil {
				t.Fatal(err)
			}
			staging := filepath.Join(modStagingRoot(rt.instances.Cfg.Data.Root), "uninstall-1")
			if tt.staging {
				mkdirAllT(t, staging)
			}
			for _, rel := range tt.saved {
				writeBackupFile(t, staging, rel, "one")
			}
			payload, err := json.Marshal(manager.UninstallPayload{StagingDir: staging, FullNames: []string{"Ns-Two"}})
			if err != nil {
				t.Fatal(err)
			}
			seedStaleJob(t, db, "mod_uninstall", tt.checkpoint, string(payload))

			if _, err := rt.supervisor.Sweep(t.Context()); err != nil {
				t.Fatalf("sweep: %v", err)
			}
			if got := serverTree(t, dataDir); got != before {
				t.Errorf("server/ after the sweep:\n%s\nwant:\n%s", got, before)
			}
			if _, err := os.Stat(staging); !os.IsNotExist(err) {
				t.Errorf("the staging directory survived the sweep: %v", err)
			}
		})
	}
}

// TestTheSweepRefusesAnUninstallStagingPathOutsideTheStagingRoot is B5 on the second
// recovery path, for the same reason as the first: staging_dir comes out of a database
// column and feeds a recursive delete.
func TestTheSweepRefusesAnUninstallStagingPathOutsideTheStagingRoot(t *testing.T) {
	t.Parallel()
	rt, db, _, _, dataDir := installWorld(t)
	writeServerFile(t, dataDir, "valheim_server.x86_64", "the game binary")
	elsewhere := t.TempDir()

	payload, err := json.Marshal(manager.UninstallPayload{StagingDir: elsewhere, FullNames: []string{"Ns-X"}})
	if err != nil {
		t.Fatal(err)
	}
	seedStaleJob(t, db, "mod_uninstall", manager.CheckpointSaved, string(payload))

	if _, err := rt.supervisor.Sweep(t.Context()); err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if _, err := os.Stat(elsewhere); err != nil {
		t.Errorf("the sweep removed a directory outside the staging root: %v", err)
	}
}

// listMods is GET /instances/{id}/mods with the load-verification half of the response.
func listMods(t *testing.T, rt *Server, u *store.User) (
	mods map[string]installedModView, load *pluginLoadView,
) {
	t.Helper()
	rec := as(rt, u, httptest.NewRequest(http.MethodGet, "/api/v1/instances/inst-a/mods", http.NoBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%s)", rec.Code, rec.Body)
	}
	var body struct {
		Mods       []installedModView `json:"mods"`
		PluginLoad *pluginLoadView    `json:"plugin_load"`
	}
	decodeInto(t, rec, &body)
	mods = map[string]installedModView{}
	for i := range body.Mods {
		mods[body.Mods[i].FullName] = body.Mods[i]
	}
	return mods, body.PluginLoad
}

func statusOf(t *testing.T, mods map[string]installedModView, fullName string) string {
	t.Helper()
	m, ok := mods[fullName]
	if !ok {
		t.Fatalf("%s is not in the list", fullName)
	}
	if m.LoadStatus == nil {
		return "null"
	}
	return *m.LoadStatus
}

// TestLoadVerificationReportsWhatBootedAndWhatDidNot covers load verification on the route
// that carries it: a plugin BepInEx named reports `loaded`, one
// installed on disk that no line names reports `not_seen`, and the instance is untouched by
// either — 12 §2's "mods failed to load" is a warning about a server that is up, never a
// state change (ADR-043).
func TestLoadVerificationReportsWhatBootedAndWhatDidNot(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, dataDir := installWorld(t, threeDeep()...)
	installClosure(t, rt, admin, "OdinPlus-OdinArchitect", "1.7.0")

	// Before any boot there is no chainloader run to compare against, and saying "not
	// loading" about a server that has never been started is the false alarm the null case
	// exists to prevent.
	mods, load := listMods(t, rt, admin)
	if load != nil {
		t.Errorf("plugin_load = %+v before the server has ever booted", load)
	}
	for _, name := range []string{"OdinPlus-OdinArchitect", "ValheimModding-Jotunn"} {
		if got := statusOf(t, mods, name); got != "null" {
			t.Errorf("%s load_status = %q before a boot; want null", name, got)
		}
	}

	// One plugin, singular in the count line (E9): Jotunn loaded, OdinArchitect did not.
	writeBootLog(t, dataDir,
		"[Message:   BepInEx] Chainloader started\n"+
			"[Info   :   BepInEx] 1 plugin to load\n"+
			"[Info   :   BepInEx] Loading [Jotunn 2.29.2]\n"+
			"[Message:   BepInEx] Chainloader startup complete\n")
	seed(t, db, `UPDATE instances SET state = 'running' WHERE id = 'inst-a'`)

	mods, load = listMods(t, rt, admin)
	if got := statusOf(t, mods, "ValheimModding-Jotunn"); got != LoadLoaded {
		t.Errorf("Jotunn load_status = %q, want loaded", got)
	}
	if got := statusOf(t, mods, "OdinPlus-OdinArchitect"); got != LoadNotSeen {
		t.Errorf("OdinArchitect load_status = %q, want not_seen — it is on disk and no line named it", got)
	}
	// The framework package is never named by a Loading line; reporting it not_seen would be
	// a permanent warning about the thing that makes mods work at all.
	if got := statusOf(t, mods, manager.BepInExPack); got != "null" {
		t.Errorf("the BepInEx pack load_status = %q, want null", got)
	}
	if load == nil {
		t.Fatal("plugin_load is null after a boot that printed a chainloader run")
	}
	if load.Declared == nil || *load.Declared != 1 || load.Loaded != 1 {
		t.Errorf("plugin_load = %+v, want 1 declared and 1 named", load)
	}
	if load.Discrepancy != nil {
		t.Errorf("discrepancy = %q; one declared and one named agree", *load.Discrepancy)
	}
	if load.ObservedAt == "" {
		t.Error("observed_at is empty; the boot the result came from is not identified")
	}

	inst, err := db.InstanceByID(t.Context(), "inst-a")
	if err != nil {
		t.Fatal(err)
	}
	if inst.State != "running" {
		t.Errorf("state = %q; a mod that did not load never moves the instance (12 §2)", inst.State)
	}
}

// TestLoadVerificationSurfacesADiscrepancy asserts a count mismatch is surfaced: BepInEx saying
// it will load two and naming one is reported as the disagreement it is, not resolved
// toward either number.
func TestLoadVerificationSurfacesADiscrepancy(t *testing.T) {
	t.Parallel()
	rt, _, admin, _, dataDir := installWorld(t, threeDeep()...)
	installClosure(t, rt, admin, "OdinPlus-OdinArchitect", "1.7.0")
	writeBootLog(t, dataDir,
		"[Info   :   BepInEx] 2 plugins to load\n"+
			"[Info   :   BepInEx] Loading [Jotunn 2.29.2]\n")

	_, load := listMods(t, rt, admin)
	if load == nil || load.Discrepancy == nil {
		t.Fatalf("plugin_load = %+v; the count line and the plugin lines disagree", load)
	}
	if load.Declared == nil || *load.Declared != 2 || load.Loaded != 1 {
		t.Errorf("plugin_load = %+v; both numbers must survive the disagreement", load)
	}
}

// TestLoadVerificationNamesTheModThatFailed is Q38 on the route: a plugin the chainloader
// said it could not load reports `failed` with the loader's own line, even though the loader
// named it `Loading [...]` on the way to the exception, and a failure is not counted as a load.
func TestLoadVerificationNamesTheModThatFailed(t *testing.T) {
	t.Parallel()
	rt, _, admin, _, dataDir := installWorld(t, threeDeep()...)
	installClosure(t, rt, admin, "OdinPlus-OdinArchitect", "1.7.0")
	writeBootLog(t, dataDir,
		"[Info   :   BepInEx] 2 plugins to load\n"+
			"[Info   :   BepInEx] Loading [Jotunn 2.29.2]\n"+
			"[Info   :   BepInEx] Loading [OdinArchitect 1.7.0]\n"+
			"[Error  :   BepInEx] Error loading [OdinArchitect 1.7.0] : "+
			"Could not load type 'Jotunn.Managers.PieceManager'\n"+
			"[Message:   BepInEx] Chainloader startup complete\n")

	mods, load := listMods(t, rt, admin)
	if got := statusOf(t, mods, "OdinPlus-OdinArchitect"); got != LoadFailed {
		t.Fatalf("OdinArchitect load_status = %q, want failed", got)
	}
	failed := mods["OdinPlus-OdinArchitect"].LoadError
	want := "Error loading [OdinArchitect 1.7.0] : Could not load type 'Jotunn.Managers.PieceManager'"
	if failed == nil || *failed != want {
		t.Errorf("load_error = %v, want the loader's line without its level tag", failed)
	}
	if got := statusOf(t, mods, "ValheimModding-Jotunn"); got != LoadLoaded {
		t.Errorf("Jotunn load_status = %q, want loaded", got)
	}
	if mods["ValheimModding-Jotunn"].LoadError != nil {
		t.Error("a loaded mod carries a load_error")
	}
	if load == nil || load.Loaded != 1 || load.Failed != 1 {
		t.Errorf("plugin_load = %+v, want 1 loaded and 1 failed", load)
	}
	if load != nil && load.Discrepancy != nil {
		t.Errorf("discrepancy = %q; both declared plugins are accounted for", *load.Discrepancy)
	}
}
