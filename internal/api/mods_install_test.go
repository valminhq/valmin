package api

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/mods/installer"
	"github.com/valminhq/valmin/internal/mods/manager"
	"github.com/valminhq/valmin/internal/mods/source"
	"github.com/valminhq/valmin/internal/runtime"
	"github.com/valminhq/valmin/internal/store"
)

func modStagingRoot(dataRoot string) string {
	return filepath.Join(dataRoot, "staging", "mods")
}

// modZip builds a Thunderstore-shaped package in memory. Generated rather than committed:
// ADR-105 keeps real archives out of the repository, and these are a few hundred bytes.
func modZip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(files[name])); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// modPackageFixture is one package the fake Thunderstore CDN serves and one row of the
// cached index.
type modPackageFixture struct {
	fullName string
	version  string
	deps     []string
	files    map[string]string
}

// installWorld is lifecycleWorld with a stopped instance, a fake CDN serving each fixture's
// zip, and mod_versions rows pointing at it — everything a mod_install run needs except a
// real Docker daemon or a real Thunderstore.
func installWorld(t *testing.T, pkgs ...modPackageFixture) (
	rt *Server, db *store.DB, admin, member *store.User, dataDir string,
) {
	t.Helper()
	var fake *runtime.Fake
	rt, db, fake, admin, member = lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")
	dataDir = filepath.Join(rt.instances.Cfg.Data.HostRoot, "instances", "inst-a")

	bodies := map[string][]byte{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := bodies[strings.TrimPrefix(r.URL.Path, "/")]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)

	packages := make([]store.ModPackage, 0, len(pkgs))
	versions := make([]store.ModVersion, 0, len(pkgs))
	for _, p := range pkgs {
		ident := p.fullName + "-" + p.version
		body := modZip(t, p.files)
		bodies[ident] = body
		deps, err := json.Marshal(p.deps)
		if err != nil {
			t.Fatal(err)
		}
		versions = append(versions, store.ModVersion{
			Source:   source.Thunderstore,
			FullName: p.fullName, Version: p.version, DependenciesJSON: string(deps),
			DownloadURL: srv.URL + "/" + ident, FileSize: int64(len(body)),
		})
		// The index row too, not just the version: the BepInEx auto-install rule reads
		// latest_version off mod_packages, so a fixture with versions alone would make that
		// path fail for a reason no test meant to assert. Later fixtures for one package
		// overwrite earlier ones, so listing versions in ascending order leaves
		// latest_version on the newest.
		packages = append(packages, store.ModPackage{
			Source:   source.Thunderstore,
			FullName: p.fullName, Namespace: "ns", Name: p.fullName,
			LatestVersion: p.version, CategoriesJSON: "[]",
		})
	}
	if err := db.UpsertModPackages(t.Context(), packages, versions); err != nil {
		t.Fatal(err)
	}
	return rt, db, admin, member, dataDir
}

// threeDeep is F4's real shape, generated: OdinArchitect -> Jotunn -> the BepInEx pack.
func threeDeep() []modPackageFixture {
	return []modPackageFixture{
		{
			fullName: "OdinPlus-OdinArchitect", version: "1.7.0",
			deps:  []string{"ValheimModding-Jotunn-2.29.2"},
			files: map[string]string{"manifest.json": `{"name":"OdinArchitect"}`, "plugins/OdinArchitect.dll": "odin"},
		},
		{
			fullName: "ValheimModding-Jotunn", version: "2.29.2",
			deps:  []string{"denikson-BepInExPack_Valheim-5.4.2333"},
			files: map[string]string{"manifest.json": `{"name":"Jotunn"}`, "plugins/Jotunn.dll": "jotunn"},
		},
		{
			fullName: "denikson-BepInExPack_Valheim", version: "5.4.2333",
			files: map[string]string{
				"manifest.json": `{"name":"BepInExPack_Valheim"}`,
				"BepInExPack_Valheim/BepInEx/core/BepInEx.Preloader.dll": "preloader",
				"BepInExPack_Valheim/doorstop_libs/libdoorstop_x64.so":   "doorstop",
				"BepInExPack_Valheim/winhttp.dll":                        "winhttp",
			},
		},
	}
}

// alreadyModded marks the instance as running BepInEx. A test about install mechanics
// should not also be exercising the auto-install rule — a vanilla instance genuinely
// cannot take a mod without the framework, and that rule has its own tests.
func alreadyModded(t *testing.T, db *store.DB) {
	t.Helper()
	seed(t, db, `UPDATE instances SET modded = TRUE, bepinex_version = '5.4.2333' WHERE id = 'inst-a'`)
}

func installBody(fullName, version string) map[string]string {
	return map[string]string{"full_name": fullName, "version": version}
}

func postInstall(t *testing.T, rt *Server, u *store.User, fullName, version string) *httptest.ResponseRecorder {
	t.Helper()
	return as(rt, u, httptest.NewRequest(http.MethodPost, "/api/v1/instances/inst-a/mods",
		jsonBody(t, installBody(fullName, version))))
}

// postInstallReplacing installs with the operator's consent to overwrite files no mod owns,
// for a test whose subject is what happens after such an overwrite.
func postInstallReplacing(
	t *testing.T,
	rt *Server,
	u *store.User,
	fullName, version string,
) *httptest.ResponseRecorder {
	t.Helper()
	body := installBody(fullName, version)
	body["unowned"] = "replace"
	return as(rt, u, httptest.NewRequest(http.MethodPost, "/api/v1/instances/inst-a/mods", jsonBody(t, body)))
}

// serverTree fingerprints an instance's server/ directory the way the byte-identical
// criteria are stated.
func serverTree(t *testing.T, dataDir string) string {
	t.Helper()
	return fileTree(t, filepath.Join(dataDir, "server"))
}

// fileTree fingerprints every file under root as sorted "path sha256" lines, or "" when root
// does not exist.
func fileTree(t *testing.T, root string) string {
	t.Helper()
	var lines []string
	if _, err := os.Stat(root); os.IsNotExist(err) {
		return ""
	}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		body, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(body)
		lines = append(lines, rel+" "+hex.EncodeToString(sum[:]))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

// serverPath is a slash-separated path under an instance's server/ as a local one.
func serverPath(dataDir, rel string) string {
	return filepath.Join(dataDir, "server", filepath.FromSlash(rel))
}

func writeServerFile(t *testing.T, dataDir, rel, body string) {
	t.Helper()
	p := serverPath(dataDir, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// writeBootLog writes the BepInEx log of a boot a second from now, so a mod installed just
// before it counts as installed before the boot whatever the file clock's resolution.
func writeBootLog(t *testing.T, dataDir, body string) {
	t.Helper()
	writeServerFile(t, dataDir, "BepInEx/LogOutput.log", body)
	at := time.Now().Add(time.Second)
	if err := os.Chtimes(serverPath(dataDir, "BepInEx/LogOutput.log"), at, at); err != nil {
		t.Fatal(err)
	}
}

func installedRows(t *testing.T, db *store.DB) map[string]store.InstanceMod {
	t.Helper()
	rows, err := db.InstanceMods(t.Context(), "inst-a")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]store.InstanceMod{}
	for i := range rows {
		out[rows[i].FullName] = rows[i]
	}
	return out
}

// manifestOf decodes one installed package's recorded file manifest.
func manifestOf(t *testing.T, row *store.InstanceMod) []installer.ManifestEntry {
	t.Helper()
	var entries []installer.ManifestEntry
	if err := json.Unmarshal([]byte(row.FileManifest), &entries); err != nil {
		t.Fatalf("%s has an undecodable manifest: %v", row.FullName, err)
	}
	return entries
}

// modAuditEntry is one audit_log row of a mod action on inst-a, with its detail decoded.
type modAuditEntry struct {
	UserID string
	JobID  string
	Detail any
}

// modAuditEntries lists the audit rows of action on inst-a, oldest first.
func modAuditEntries(t *testing.T, db *store.DB, action string) []modAuditEntry {
	t.Helper()
	rows, err := db.Reader.QueryContext(t.Context(), `
		SELECT COALESCE(user_id, ''), COALESCE(job_id, ''), COALESCE(detail, '')
		FROM audit_log WHERE instance_id = 'inst-a' AND action = ? ORDER BY created_at, id`, action)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()

	var out []modAuditEntry
	for rows.Next() {
		var e modAuditEntry
		var detail string
		if err := rows.Scan(&e.UserID, &e.JobID, &detail); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(detail), &e.Detail); err != nil {
			t.Fatalf("%s detail %q is not JSON: %v", action, detail, err)
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// TestInstallAuditRecordsTheVersionMoved asserts an install request is audited with the package,
// the version it replaces (absent on a first install), the version it installs and the registry,
// and that the entry belongs to the job the request started.
func TestInstallAuditRecordsTheVersionMoved(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		before  string
		version string
		source  string
		want    map[string]any
	}{
		{
			name: "first install omits from", version: "1.0.0",
			want: map[string]any{"full_name": "Ns-Only", "to": "1.0.0", "source": ""},
		},
		{
			name: "named registry is recorded", version: "1.0.0", source: "thunderstore",
			want: map[string]any{"full_name": "Ns-Only", "to": "1.0.0", "source": "thunderstore"},
		},
		{
			name: "upgrade records the installed version and its registry", before: "1.0.0", version: "2.0.0",
			want: map[string]any{
				"full_name": "Ns-Only", "from": "1.0.0", "to": "2.0.0", "source": "thunderstore",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt, db, admin, _, _ := installWorld(t, twoVersions()...)
			alreadyModded(t, db)
			wantEntries := 1
			if tc.before != "" {
				installOK(t, rt, admin, "Ns-Only", tc.before)
				wantEntries++
			}

			rec := as(rt, admin, httptest.NewRequest(http.MethodPost, "/api/v1/instances/inst-a/mods",
				jsonBody(t, map[string]string{
					"full_name": "Ns-Only", "version": tc.version, "source": tc.source,
				})))
			if rec.Code != http.StatusAccepted {
				t.Fatalf("status = %d, want 202 (%s)", rec.Code, rec.Body)
			}
			var accepted jobView
			decodeInto(t, rec, &accepted)
			if got := waitJob(t, rt, admin, accepted.JobID); got.Status != "succeeded" {
				t.Fatalf("job = %+v, want succeeded", got)
			}

			entries := modAuditEntries(t, db, "instances.mods.install")
			if len(entries) != wantEntries {
				t.Fatalf("install audit entries = %d, want %d", len(entries), wantEntries)
			}
			got := entries[len(entries)-1]
			if got.UserID != admin.ID || got.JobID != accepted.JobID {
				t.Errorf("entry belongs to user %q job %q, want %q and %q",
					got.UserID, got.JobID, admin.ID, accepted.JobID)
			}
			if !reflect.DeepEqual(got.Detail, tc.want) {
				t.Errorf("detail = %v, want %v", got.Detail, tc.want)
			}
		})
	}
}

// TestAChainInstallIsNotAudited asserts an install a definition chain submits on its own writes
// no audit entry of its own: the operation that started the chain is what was requested.
func TestAChainInstallIsNotAudited(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, _ := installWorld(t, twoVersions()...)
	alreadyModded(t, db)

	job, err := rt.mods.install.SubmitInstall(t.Context(), instanceRow(t, db),
		domainPackage(resolveRequest{FullName: "Ns-Only", Version: "1.0.0"}), admin.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := waitJob(t, rt, admin, job.ID); got.Status != "succeeded" {
		t.Fatalf("job = %+v, want succeeded", got)
	}
	if entries := modAuditEntries(t, db, "instances.mods.install"); len(entries) != 0 {
		t.Errorf("install audit entries = %+v, want none", entries)
	}
}

// TestInstallPlacesTheWholeClosure asserts a three-deep tree installs every package, each
// with its own row and manifest, and that the two pulled in are marked dependency. The
// acceptance suite makes the same claim against the real binary.
func TestInstallPlacesTheWholeClosure(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, dataDir := installWorld(t, threeDeep()...)

	rec := postInstall(t, rt, admin, "OdinPlus-OdinArchitect", "1.7.0")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202 (%s)", rec.Code, rec.Body)
	}
	var accepted jobView
	decodeInto(t, rec, &accepted)
	if got := waitJob(t, rt, admin, accepted.JobID); got.Status != "succeeded" {
		t.Fatalf("job = %+v, want succeeded", got)
	}

	for _, want := range []string{
		"BepInEx/plugins/OdinArchitect.dll",
		"BepInEx/plugins/Jotunn.dll",
		"BepInEx/core/BepInEx.Preloader.dll",
		"doorstop_libs/libdoorstop_x64.so",
		"winhttp.dll",
	} {
		if _, err := os.Stat(serverPath(dataDir, want)); err != nil {
			t.Errorf("%s was not placed: %v", want, err)
		}
	}

	rows := installedRows(t, db)
	if len(rows) != 3 {
		t.Fatalf("instance_mods = %+v, want 3 rows", rows)
	}
	if got := rows["OdinPlus-OdinArchitect"].InstalledAs; got != store.InstalledExplicit {
		t.Errorf("OdinArchitect installed_as = %q, want explicit", got)
	}
	for _, dep := range []string{"ValheimModding-Jotunn", "denikson-BepInExPack_Valheim"} {
		if got := rows[dep].InstalledAs; got != store.InstalledDependency {
			t.Errorf("%s installed_as = %q, want dependency", dep, got)
		}
		if rows[dep].Side != store.SideUnknown {
			t.Errorf("%s side = %q; 03 §5.6 forbids the panel inferring it", dep, rows[dep].Side)
		}
	}

	// Every manifest hash must match what is actually on disk, or uninstall and rollback
	// are working from a record of something else.
	for name, row := range rows {
		var manifest []installer.ManifestEntry
		if err := json.Unmarshal([]byte(row.FileManifest), &manifest); err != nil {
			t.Fatalf("%s: manifest unreadable: %v", name, err)
		}
		if len(manifest) == 0 {
			t.Errorf("%s: empty manifest", name)
		}
		for _, e := range manifest {
			body, err := os.ReadFile(serverPath(dataDir, e.Path))
			if err != nil {
				t.Fatalf("%s: %s in the manifest is not on disk: %v", name, e.Path, err)
			}
			sum := sha256.Sum256(body)
			if got := hex.EncodeToString(sum[:]); got != e.SHA256 {
				t.Errorf("%s: %s hashes %s, manifest says %s", name, e.Path, got, e.SHA256)
			}
		}
	}

	inst, err := db.InstanceByID(t.Context(), "inst-a")
	if err != nil {
		t.Fatal(err)
	}
	if !inst.PendingRestart {
		t.Error("pending_restart is not set; ADR-012 wants the flag that says the change is not live yet")
	}
}

// TestInstallAgainstARunningInstanceIsRefused is B11 and C19: mods are applied to a stopped
// server, and a job never implicitly stops one.
func TestInstallAgainstARunningInstanceIsRefused(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, dataDir := installWorld(t, threeDeep()...)
	seed(t, db, `UPDATE instances SET state = 'running' WHERE id = 'inst-a'`)
	before := serverTree(t, dataDir)

	rec := postInstall(t, rt, admin, "OdinPlus-OdinArchitect", "1.7.0")
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409 (%s)", rec.Code, rec.Body)
	}
	if got := errCode(t, rec); got != "instance_must_be_stopped" {
		t.Errorf("code = %q, want instance_must_be_stopped", got)
	}
	if got := serverTree(t, dataDir); got != before {
		t.Error("the refused install still touched server/")
	}
	if rows := installedRows(t, db); len(rows) != 0 {
		t.Errorf("instance_mods = %+v, want none", rows)
	}
}

// failMidApply is a closure whose second package cannot be placed, and only at the moment
// files actually move. Ns-First creates the directory BepInEx/plugins/Shared/; Ns-Second
// then has to publish a *file* at that same path, and a rename onto a directory fails.
// Nothing is detectable at plan time — the path does not exist when Diff looks — so the job
// gets all the way past the manifest and into the move, which is the only place the
// rollback path is reachable from.
func failMidApply() []modPackageFixture {
	return []modPackageFixture{
		{
			fullName: "Ns-First", version: "1.0.0", deps: []string{"Ns-Second-1.0.0"},
			files: map[string]string{
				"manifest.json":             "{}",
				"plugins/Shared/inside.dll": "inside the directory Ns-First creates",
				"plugins/Old.dll":           "the replacement Ns-First brings",
			},
		},
		{
			fullName: "Ns-Second", version: "1.0.0",
			files: map[string]string{"manifest.json": "{}", "plugins/Shared": "a file, where a directory now is"},
		},
	}
}

// TestInstallRollsBackByteIdentical is the criterion the manifest-before-move ordering
// exists for. The apply fails part-way through, after the first package has already been
// written and has already replaced a file that was there before — so returning server/
// byte-identical means restoring bytes, not just deleting paths.
func TestInstallRollsBackByteIdentical(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, dataDir := installWorld(t, failMidApply()...)
	alreadyModded(t, db)

	writeServerFile(t, dataDir, "BepInEx/plugins/Old.dll", "the version the operator already had")
	writeServerFile(t, dataDir, "valheim_server.x86_64", "the game binary")
	before := serverTree(t, dataDir)

	var accepted jobView
	decodeInto(t, postInstallReplacing(t, rt, admin, "Ns-First", "1.0.0"), &accepted)
	got := waitJob(t, rt, admin, accepted.JobID)
	if got.Status != "failed" {
		t.Fatalf("job = %+v, want failed", got)
	}
	// The failure must be the move, not the plan — a job that died at 60 would satisfy every
	// assertion below without the rollback path ever running.
	if got.Progress < 85 {
		t.Fatalf("job failed at progress %d; it never reached the move phase (%+v)", got.Progress, got)
	}

	if tree := serverTree(t, dataDir); tree != before {
		t.Errorf("server/ after a rolled-back install:\n%s\nwant:\n%s", tree, before)
	}
	if rows := installedRows(t, db); len(rows) != 0 {
		t.Errorf("instance_mods = %+v, want none after a rollback", rows)
	}
}

// TestARolledBackInstallKeepsFilesItNeverDisplaced is the sharp edge of the ordering.
// Rollback reads "no backup for this manifest path" as "this path is ours, delete it".
//
// The closure applies First, Second, Third in that order. Second fails — it has to publish
// a file where First just made a directory — so Third's apply never runs, while Third's
// manifest is already recorded and names a path the operator already owns. If backups were
// taken inside each package's own apply, Third would have none, and the rollback would
// delete the operator's file. The backup pass covers the whole closure before the first
// manifest row precisely so it cannot.
func TestARolledBackInstallKeepsFilesItNeverDisplaced(t *testing.T) {
	t.Parallel()
	pkgs := []modPackageFixture{
		{
			fullName: "Ns-First", version: "1.0.0",
			deps: []string{"Ns-Second-1.0.0", "Ns-Third-1.0.0"},
			files: map[string]string{
				"manifest.json":             "{}",
				"plugins/Shared/inside.dll": "inside the directory Ns-First creates",
			},
		},
		{
			fullName: "Ns-Second", version: "1.0.0",
			files: map[string]string{"manifest.json": "{}", "plugins/Shared": "a file, where a directory now is"},
		},
		{
			fullName: "Ns-Third",
			version:  "1.0.0",
			files: map[string]string{
				"manifest.json":        "{}",
				"plugins/Operator.dll": "what Ns-Third would have installed",
			},
		},
	}
	rt, db, admin, _, dataDir := installWorld(t, pkgs...)
	alreadyModded(t, db)

	const operators = "the operator's own build, which Ns-Third never got to replace"
	writeServerFile(t, dataDir, "BepInEx/plugins/Operator.dll", operators)
	writeServerFile(t, dataDir, "valheim_server.x86_64", "the game binary")
	before := serverTree(t, dataDir)

	var accepted jobView
	decodeInto(t, postInstallReplacing(t, rt, admin, "Ns-First", "1.0.0"), &accepted)
	got := waitJob(t, rt, admin, accepted.JobID)
	if got.Status != "failed" {
		t.Fatalf("job = %+v, want failed", got)
	}
	if got.Progress < 85 {
		t.Fatalf("job failed at progress %d; it never reached the move phase (%+v)", got.Progress, got)
	}

	body, err := os.ReadFile(filepath.Join(dataDir, "server", "BepInEx", "plugins", "Operator.dll"))
	if err != nil {
		t.Fatalf("the rollback deleted a file the install never displaced: %v", err)
	}
	if string(body) != operators {
		t.Errorf("Operator.dll = %q, want the operator's own bytes %q", body, operators)
	}
	if tree := serverTree(t, dataDir); tree != before {
		t.Errorf("server/ after the rollback:\n%s\nwant:\n%s", tree, before)
	}
	if rows := installedRows(t, db); len(rows) != 0 {
		t.Errorf("instance_mods = %+v, want none after a rollback", rows)
	}
}

// TestInstallRefusesAPackageNameThatIsNotAPathSegment is B5 at the job level: the closure's
// names come from the cached index and become staging directories before Plan ever sees
// them, so a name with `..` would unpack a third-party zip outside the staging root.
func TestInstallRefusesAPackageNameThatIsNotAPathSegment(t *testing.T) {
	t.Parallel()
	pkgs := []modPackageFixture{{
		fullName: "../../../../etc/cron.d", version: "1.0.0",
		files: map[string]string{"manifest.json": "{}", "Evil.dll": "payload"},
	}}
	rt, db, admin, _, _ := installWorld(t, pkgs...)
	alreadyModded(t, db)

	var accepted jobView
	decodeInto(t, postInstall(t, rt, admin, "../../../../etc/cron.d", "1.0.0"), &accepted)
	got := waitJob(t, rt, admin, accepted.JobID)
	if got.Status != "failed" {
		t.Fatalf("job = %+v, want failed", got)
	}
	if got.ErrorCode == nil || *got.ErrorCode != "package_invalid" {
		t.Errorf("error code = %v, want package_invalid", got.ErrorCode)
	}
	if rows := installedRows(t, db); len(rows) != 0 {
		t.Errorf("instance_mods = %+v, want none", rows)
	}
}

// TestInstallOfAnAlreadyInstalledVersionIsANoOp: the resolver reports a satisfied node, so
// the job succeeds having downloaded nothing and changed nothing.
func TestInstallOfAnAlreadyInstalledVersionIsANoOp(t *testing.T) {
	t.Parallel()
	pkgs := []modPackageFixture{{
		fullName: "Ns-Only", version: "1.0.0",
		files: map[string]string{"manifest.json": "{}", "plugins/Only.dll": "only"},
	}}
	rt, db, admin, _, dataDir := installWorld(t, pkgs...)
	alreadyModded(t, db)

	first := postInstall(t, rt, admin, "Ns-Only", "1.0.0")
	var accepted jobView
	decodeInto(t, first, &accepted)
	if got := waitJob(t, rt, admin, accepted.JobID); got.Status != "succeeded" {
		t.Fatalf("first install = %+v, want succeeded", got)
	}
	after := serverTree(t, dataDir)

	second := postInstall(t, rt, admin, "Ns-Only", "1.0.0")
	decodeInto(t, second, &accepted)
	if got := waitJob(t, rt, admin, accepted.JobID); got.Status != "succeeded" {
		t.Fatalf("second install = %+v, want succeeded", got)
	}
	if got := serverTree(t, dataDir); got != after {
		t.Error("re-installing the same version changed server/")
	}
	if rows := installedRows(t, db); len(rows) != 1 {
		t.Errorf("instance_mods = %+v, want one row", rows)
	}
}

// twoVersions is one package that changes shape between releases: a file both versions
// ship, one only the old version has, one only the new one, and a config default the old
// version shipped and the new one dropped.
func twoVersions() []modPackageFixture {
	return []modPackageFixture{
		{
			fullName: "Ns-Only", version: "1.0.0",
			files: map[string]string{
				"manifest.json":    "{}",
				"plugins/Only.dll": "v1",
				"plugins/Gone.dll": "removed in v2",
				"config/Only.cfg":  "shipped default",
			},
		},
		{
			fullName: "Ns-Only", version: "2.0.0",
			files: map[string]string{
				"manifest.json":    "{}",
				"plugins/Only.dll": "v2",
				"plugins/New.dll":  "added in v2",
			},
		},
	}
}

// TestUpdateReplacesTheOldVersionsFiles covers an update: uninstall-then-install of one
// full name, in one job. The old version's files come off from its own
// manifest (B9) — anything the new version does not also ship would otherwise sit in
// BepInEx/plugins/ and be loaded, which is the orphan ADR-009 exists to prevent.
func TestUpdateReplacesTheOldVersionsFiles(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, dataDir := installWorld(t, twoVersions()...)
	alreadyModded(t, db)

	var accepted jobView
	decodeInto(t, postInstall(t, rt, admin, "Ns-Only", "1.0.0"), &accepted)
	if got := waitJob(t, rt, admin, accepted.JobID); got.Status != "succeeded" {
		t.Fatalf("first install = %+v, want succeeded", got)
	}
	// The admin edits the config the package shipped. An update must not touch it.
	writeServerFile(t, dataDir, "BepInEx/config/Only.cfg", "mine")

	decodeInto(t, postInstall(t, rt, admin, "Ns-Only", "2.0.0"), &accepted)
	if got := waitJob(t, rt, admin, accepted.JobID); got.Status != "succeeded" {
		t.Fatalf("update = %+v, want succeeded", got)
	}

	for path, want := range map[string]string{
		"BepInEx/plugins/Only.dll": "v2",
		"BepInEx/plugins/New.dll":  "added in v2",
		"BepInEx/config/Only.cfg":  "mine",
		"BepInEx/plugins/Gone.dll": "",
	} {
		body, err := os.ReadFile(serverPath(dataDir, path))
		switch {
		case want == "" && err == nil:
			t.Errorf("%s survived the update: %q", path, body)
		case want == "":
		case err != nil:
			t.Errorf("%s: %v", path, err)
		case string(body) != want:
			t.Errorf("%s = %q, want %q", path, body, want)
		}
	}

	rows := installedRows(t, db)
	if len(rows) != 1 || rows["Ns-Only"].Version != "2.0.0" {
		t.Fatalf("instance_mods = %+v, want one row at 2.0.0", rows)
	}
	var manifest []installer.ManifestEntry
	if err := json.Unmarshal([]byte(rows["Ns-Only"].FileManifest), &manifest); err != nil {
		t.Fatal(err)
	}
	for _, e := range manifest {
		if e.Path == "BepInEx/plugins/Gone.dll" {
			t.Error("the new version's manifest still names the old version's file")
		}
	}
}

// TestAnUpdateFollowsTheModsConfig: a version that ships a changed config replaces the admin's
// edited file, clears its pending copy and keeps the mod as its owner; a version that ships the
// same config leaves the admin's next edit alone.
func TestAnUpdateFollowsTheModsConfig(t *testing.T) {
	t.Parallel()
	pkg := func(version, cfg string) modPackageFixture {
		return modPackageFixture{fullName: "Ns-Only", version: version, files: map[string]string{
			"manifest.json": "{}", "plugins/Only.dll": version, "config/Only.cfg": cfg,
		}}
	}
	rt, db, admin, _, dataDir := installWorld(t,
		pkg("1.0.0", "v1 default"), pkg("2.0.0", "v2 default"), pkg("3.0.0", "v2 default"))
	alreadyModded(t, db)
	const cfg = "BepInEx/config/Only.cfg"
	install := func(version string) {
		t.Helper()
		var accepted jobView
		decodeInto(t, postInstall(t, rt, admin, "Ns-Only", version), &accepted)
		if got := waitJob(t, rt, admin, accepted.JobID); got.Status != "succeeded" {
			t.Fatalf("install %s = %+v, want succeeded", version, got)
		}
	}
	configEntry := func() installer.ManifestEntry {
		t.Helper()
		row := installedRows(t, db)["Ns-Only"]
		for _, e := range manifestOf(t, &row) {
			if e.Path == cfg {
				return e
			}
		}
		t.Fatalf("the manifest no longer names %s", cfg)
		return installer.ManifestEntry{}
	}

	install("1.0.0")
	writeServerFile(t, dataDir, cfg, "mine")
	writeServerFile(t, dataDir, cfg+".pending", "an edit left by a crash")

	install("2.0.0")
	if body, _ := os.ReadFile(serverPath(dataDir, cfg)); string(body) != "v2 default" {
		t.Errorf("after 2.0.0, %s = %q, want the mod's new version", cfg, body)
	}
	if e := configEntry(); e.Kept || e.SHA256 != hashText("v2 default") {
		t.Errorf("after 2.0.0, manifest entry = %+v, want the written v2 file", e)
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		if _, err := os.Stat(serverPath(dataDir, cfg+".pending")); errors.Is(err, os.ErrNotExist) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the pending copy survived an update that replaced its file")
		}
		time.Sleep(20 * time.Millisecond)
	}

	writeServerFile(t, dataDir, cfg, "mine again")
	install("3.0.0")
	if body, _ := os.ReadFile(serverPath(dataDir, cfg)); string(body) != "mine again" {
		t.Errorf("after 3.0.0, %s = %q, want the admin's file kept", cfg, body)
	}
	if e := configEntry(); !e.Kept || e.SHA256 != hashText("v2 default") {
		t.Errorf("after 3.0.0, manifest entry = %+v, want kept with the shipped hash", e)
	}
}

// hashText is the hex sha256 a manifest records for body.
func hashText(body string) string {
	sum := sha256.Sum256([]byte(body))
	return hex.EncodeToString(sum[:])
}

// TestAnUpdateMovesAFileBetweenTwoPackages updates B and its dependency A in one job, where
// A's new version drops Lib.dll and B's new version ships it. The move succeeds, Lib.dll holds
// B's bytes and B's manifest owns it.
func TestAnUpdateMovesAFileBetweenTwoPackages(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, dataDir := installWorld(t,
		modPackageFixture{fullName: "Ns-A", version: "1.0.0", files: map[string]string{
			"manifest.json": "{}", "plugins/A.dll": "a1", "plugins/Lib.dll": "lib from a",
		}},
		modPackageFixture{fullName: "Ns-A", version: "2.0.0", files: map[string]string{
			"manifest.json": "{}", "plugins/A.dll": "a2",
		}},
		modPackageFixture{fullName: "Ns-B", version: "1.0.0", deps: []string{"Ns-A-1.0.0"}, files: map[string]string{
			"manifest.json": "{}", "plugins/B.dll": "b1",
		}},
		modPackageFixture{fullName: "Ns-B", version: "2.0.0", deps: []string{"Ns-A-2.0.0"}, files: map[string]string{
			"manifest.json": "{}", "plugins/B.dll": "b2", "plugins/Lib.dll": "lib from b",
		}},
	)
	alreadyModded(t, db)

	var accepted jobView
	decodeInto(t, postInstall(t, rt, admin, "Ns-B", "1.0.0"), &accepted)
	if got := waitJob(t, rt, admin, accepted.JobID); got.Status != "succeeded" {
		t.Fatalf("first install = %+v, want succeeded", got)
	}
	decodeInto(t, postInstall(t, rt, admin, "Ns-B", "2.0.0"), &accepted)
	if got := waitJob(t, rt, admin, accepted.JobID); got.Status != "succeeded" {
		t.Fatalf("update = %+v, want succeeded", got)
	}

	assertServerFiles(t, dataDir, map[string]string{
		"BepInEx/plugins/Lib.dll": "lib from b",
		"BepInEx/plugins/A.dll":   "a2",
		"BepInEx/plugins/B.dll":   "b2",
	})
	rows := installedRows(t, db)
	for name, row := range rows {
		owns := slices.ContainsFunc(manifestOf(t, &row), func(e installer.ManifestEntry) bool {
			return e.Path == "BepInEx/plugins/Lib.dll"
		})
		if owns != (name == "Ns-B") {
			t.Errorf("%s owns Lib.dll = %v", name, owns)
		}
	}
}

// TestListInstalledMods is GET /instances/{id}/mods: a viewer capability, so anyone who can
// see the instance can see what is on it.
func TestListInstalledMods(t *testing.T) {
	t.Parallel()
	rt, db, admin, member, _ := installWorld(t, threeDeep()...)

	var accepted jobView
	decodeInto(t, postInstall(t, rt, admin, "OdinPlus-OdinArchitect", "1.7.0"), &accepted)
	if got := waitJob(t, rt, admin, accepted.JobID); got.Status != "succeeded" {
		t.Fatalf("install = %+v, want succeeded", got)
	}
	_ = db

	rec := as(rt, member, httptest.NewRequest(http.MethodGet, "/api/v1/instances/inst-a/mods", http.NoBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%s)", rec.Code, rec.Body)
	}
	var body struct {
		Mods []installedModView `json:"mods"`
	}
	decodeInto(t, rec, &body)
	if len(body.Mods) != 3 {
		t.Fatalf("mods = %+v, want 3", body.Mods)
	}
	if body.Mods[0].FullName > body.Mods[1].FullName {
		t.Error("rows are not ordered by full name")
	}
	for _, m := range body.Mods {
		if m.FileCount == 0 {
			t.Errorf("%s: file_count = 0", m.FullName)
		}
		if !m.Enabled {
			t.Errorf("%s: enabled = false on a fresh install", m.FullName)
		}
	}
}

// TestInstalledModViewConfigFiles asserts config_files lists, sorted and by the configs
// endpoints' names, only the flat .cfg files a package placed under BepInEx/config/, and is an
// empty array rather than null when there are none.
func TestInstalledModViewConfigFiles(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		paths []string
		want  []string
	}{
		{name: "empty manifest", paths: nil, want: []string{}},
		{name: "none", paths: []string{"BepInEx/plugins/Sailing/Sailing.dll"}, want: []string{}},
		{
			name:  "one",
			paths: []string{"BepInEx/plugins/Sailing.dll", "BepInEx/config/Author.Sailing.cfg"},
			want:  []string{"Author.Sailing.cfg"},
		},
		{
			name:  "several, sorted",
			paths: []string{"BepInEx/config/b.cfg", "BepInEx/config/a.cfg", "BepInEx/config/c.cfg"},
			want:  []string{"a.cfg", "b.cfg", "c.cfg"},
		},
		{
			name: "non-config files excluded",
			paths: []string{
				"BepInEx/plugins/Sailing.dll",
				"BepInEx/plugins/Sailing.cfg",
				"BepInEx/config/Sailing.yml",
				"BepInEx/config/Sailing/Nested.cfg",
				"BepInEx/config/Author.Sailing.cfg",
			},
			want: []string{"Author.Sailing.cfg"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			entries := make([]installer.ManifestEntry, 0, len(tc.paths))
			for _, p := range tc.paths {
				entries = append(entries, installer.ManifestEntry{Path: p, SHA256: "0"})
			}
			manifest, err := json.Marshal(entries)
			if err != nil {
				t.Fatal(err)
			}
			row := &store.InstanceMod{FullName: "Author-Sailing", FileManifest: string(manifest)}
			if got := toInstalledModView(row, nil, nil).ConfigFiles; !reflect.DeepEqual(got, tc.want) {
				t.Errorf("config_files = %#v, want %#v", got, tc.want)
			}
		})
	}
}

func TestLoadStatusWaitsForTheRunAfterAnInstall(t *testing.T) {
	run := time.Date(2026, 11, 20, 2, 48, 0, 0, time.UTC)
	load := &instance.PluginLoad{Declared: 0, ObservedAt: run}
	manifest, err := json.Marshal([]installer.ManifestEntry{
		{Path: "BepInEx/plugins/Advize-PlantEverything/PlantEverything.dll", SHA256: "0"},
	})
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name        string
		installedAt time.Time
		want        *string
	}{
		{"installed before the run it was not seen in", run.Add(-time.Hour), new(string(instance.ModNotSeen))},
		{"installed after the run", run.Add(time.Minute), new(loadPending)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			row := &store.InstanceMod{
				FullName: "Advize-PlantEverything", FileManifest: string(manifest), Enabled: true,
				InstalledAt: store.FormatTime(tc.installedAt),
			}
			got := toInstalledModView(row, nil, load).LoadStatus
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("load_status = %q, want %q", deref(got), deref(tc.want))
			}
		})
	}
}

// Asserts a mod that threw while loading is reported as crashed with its exception, not as loaded.
func TestLoadStatusOfAModThatCrashed(t *testing.T) {
	manifest, err := json.Marshal([]installer.ManifestEntry{{Path: "BepInEx/plugins/Some-Mod/Mod.dll", SHA256: "0"}})
	if err != nil {
		t.Fatal(err)
	}
	plugin := instance.LoadedPlugin{Name: "Mod", Version: "1.0.0"}
	view := toInstalledModView(&store.InstanceMod{
		FullName: "Some-Mod", FileManifest: string(manifest), Enabled: true,
	}, nil, &instance.PluginLoad{
		Declared: 1, Plugins: []instance.LoadedPlugin{plugin},
		Crashed: []instance.CrashedPlugin{{LoadedPlugin: plugin, Reason: "BoomException: boom"}},
	})
	if deref(view.LoadStatus) != LoadCrashed || deref(view.LoadError) != "BoomException: boom" {
		t.Errorf("load_status = %q, load_error = %q; want crashed with its exception",
			deref(view.LoadStatus), deref(view.LoadError))
	}
}

// Asserts a row carries at most the first few loader errors naming it, with the full count, and
// none at all when the mod was disabled or installed after the run they come from.
func TestLogErrorsComeOnlyFromARunTheModWasIn(t *testing.T) {
	run := time.Date(2026, 11, 20, 2, 48, 0, 0, time.UTC)
	load := &instance.PluginLoad{Declared: 0, ObservedAt: run}
	manifest, err := json.Marshal([]installer.ManifestEntry{
		{Path: "BepInEx/plugins/Advize-PlantEverything/PlantEverything.dll", SHA256: "0"},
	})
	if err != nil {
		t.Fatal(err)
	}
	errs := make([]instance.LoaderError, maxModLogErrors+2)
	for i := range errs {
		errs[i] = instance.LoaderError{Line: fmt.Sprintf("error %d", i), Detail: []string{}}
	}
	cases := []struct {
		name        string
		enabled     bool
		installedAt time.Time
		wantCount   int
		wantLines   int
	}{
		{"enabled and in the run", true, run.Add(-time.Hour), len(errs), maxModLogErrors},
		{"installed after the run", true, run.Add(time.Minute), 0, 0},
		{"disabled", false, run.Add(-time.Hour), 0, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			row := &store.InstanceMod{
				FullName: "Advize-PlantEverything", FileManifest: string(manifest), Enabled: tc.enabled,
				InstalledAt: store.FormatTime(tc.installedAt),
			}
			view := toInstalledModView(row, nil, load)
			withLogErrors(&view, errs)
			if view.LogErrorCount != tc.wantCount || len(view.LogErrors) != tc.wantLines {
				t.Errorf("log errors = %d listed of %d, want %d of %d",
					len(view.LogErrors), view.LogErrorCount, tc.wantLines, tc.wantCount)
			}
			if view.LogErrors == nil {
				t.Error("log_errors is null, want an empty list")
			}
			if tc.wantLines > 0 && view.LogErrors[0].Line != "error 0" {
				t.Errorf("first listed = %q, want the first in log order", view.LogErrors[0].Line)
			}
		})
	}
}

func TestInstallMissingFieldsIsValidationFailed(t *testing.T) {
	t.Parallel()
	rt, _, admin, _, _ := installWorld(t)
	rec := as(rt, admin, httptest.NewRequest(http.MethodPost, "/api/v1/instances/inst-a/mods",
		jsonBody(t, map[string]string{})))
	if rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("status = %d, want 422 (%s)", rec.Code, rec.Body)
	}
}

// TestInstallLeavesNoStagingBehind: the staging area holds a full copy of every package
// plus backups of what it displaced, and a job that does not clean up after itself fills
// the disk one install at a time.
func TestInstallLeavesNoStagingBehind(t *testing.T) {
	t.Parallel()
	rt, _, admin, _, _ := installWorld(t, threeDeep()...)

	var accepted jobView
	decodeInto(t, postInstall(t, rt, admin, "OdinPlus-OdinArchitect", "1.7.0"), &accepted)
	if got := waitJob(t, rt, admin, accepted.JobID); got.Status != "succeeded" {
		t.Fatalf("install = %+v, want succeeded", got)
	}

	root := modStagingRoot(rt.instances.Cfg.Data.Root)
	entries, err := os.ReadDir(root)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("staging root still holds %v", entries)
	}
}

// TestASweptModInstallIsRolledBack is 12 §9.4's "not resumed — roll back from the
// manifest", for the case the job could not handle itself because it was not running when
// the panel died. It plants exactly what a SIGKILL between the manifest and the end of the
// move leaves behind: rows written, backups taken, some files already replaced.
func TestASweptModInstallIsRolledBack(t *testing.T) {
	t.Parallel()
	rt, db, _, _, dataDir := installWorld(t)

	writeServerFile(t, dataDir, "BepInEx/plugins/Old.dll", "the version already installed")
	writeServerFile(t, dataDir, "valheim_server.x86_64", "the game binary")
	before := serverTree(t, dataDir)

	// What the interrupted job had already done: staged the package, backed up what it was
	// about to displace, written the row, and replaced one of the two files.
	root := modStagingRoot(rt.instances.Cfg.Data.Root)
	staging, err := os.MkdirTemp(mkdirAllT(t, root), "install-*")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(staging, "pkg", "Ns-Half"), 0o755); err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(staging, "backup", "BepInEx", "plugins")
	if err := os.MkdirAll(backup, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(
		filepath.Join(backup, "Old.dll"),
		[]byte("the version already installed"),
		0o644,
	); err != nil {
		t.Fatal(err)
	}
	writeServerFile(t, dataDir, "BepInEx/plugins/Old.dll", "the half-written replacement")
	writeServerFile(t, dataDir, "BepInEx/plugins/New.dll", "a file only the interrupted job wrote")

	manifest, err := json.Marshal([]installer.ManifestEntry{
		{Path: "BepInEx/plugins/Old.dll"}, {Path: "BepInEx/plugins/New.dll"},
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

	payload, err := json.Marshal(manager.InstallPayload{
		StagingDir: staging, FullName: "Ns-Half", Version: "1.0.0",
	})
	if err != nil {
		t.Fatal(err)
	}
	seedStaleJob(t, db, "mod_install", manager.CheckpointManifestWritten, string(payload))

	if _, err := rt.supervisor.Sweep(t.Context()); err != nil {
		t.Fatalf("sweep: %v", err)
	}

	if got := serverTree(t, dataDir); got != before {
		t.Errorf("server/ after the sweep:\n%s\nwant:\n%s", got, before)
	}
	if rows := installedRows(t, db); len(rows) != 0 {
		t.Errorf("instance_mods = %+v, want none after a rolled-back install", rows)
	}
	if _, err := os.Stat(staging); !os.IsNotExist(err) {
		t.Errorf("the staging directory survived the sweep: %v", err)
	}
}

// TestTheSweepRefusesAModStagingPathOutsideTheStagingRoot is B5 on the recovery path:
// staging_dir is a value read back out of the database and handed to a recursive delete.
func TestTheSweepRefusesAModStagingPathOutsideTheStagingRoot(t *testing.T) {
	t.Parallel()
	rt, db, _, _, dataDir := installWorld(t)
	writeServerFile(t, dataDir, "valheim_server.x86_64", "the game binary")
	elsewhere := t.TempDir()

	payload, err := json.Marshal(manager.InstallPayload{StagingDir: elsewhere, FullName: "Ns-X", Version: "1.0.0"})
	if err != nil {
		t.Fatal(err)
	}
	seedStaleJob(t, db, "mod_install", manager.CheckpointManifestWritten, string(payload))

	if _, err := rt.supervisor.Sweep(t.Context()); err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if _, err := os.Stat(elsewhere); err != nil {
		t.Errorf("the sweep removed a directory outside the staging root: %v", err)
	}
}

func mkdirAllT(t *testing.T, dir string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// seedInterruptedUpdate leaves the files, rows and staging folder of an update of Ns-Only from 1.0.0 to 2.0.0
// that was killed after it wrote its files, with its job. It returns the job's payload, the 1.0.0 row and
// server/ as it was before the update.
func seedInterruptedUpdate(t *testing.T, rt *Server, db *store.DB, dataDir string) (
	payload []byte, v1 store.InstanceMod, before string,
) {
	t.Helper()
	writeServerFile(t, dataDir, "valheim_server.x86_64", "the game binary")
	writeServerFile(t, dataDir, "BepInEx/plugins/Only.dll", "v1")
	writeServerFile(t, dataDir, "BepInEx/plugins/Gone.dll", "v1 only")
	before = serverTree(t, dataDir)

	v1Manifest, err := json.Marshal([]installer.ManifestEntry{
		{Path: "BepInEx/plugins/Only.dll"}, {Path: "BepInEx/plugins/Gone.dll"},
	})
	if err != nil {
		t.Fatal(err)
	}
	v1 = store.InstanceMod{
		Source:     source.Thunderstore,
		InstanceID: "inst-a", FullName: "Ns-Only", Version: "1.0.0",
		InstalledAs: store.InstalledExplicit, Side: "server_only", Enabled: true,
		FileManifest: string(v1Manifest), InstalledAt: "2026-09-01T00:00:00Z",
	}

	root := modStagingRoot(rt.instances.Cfg.Data.Root)
	staging, err := os.MkdirTemp(mkdirAllT(t, root), "install-*")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(staging, "pkg", "Ns-Only"), 0o755); err != nil {
		t.Fatal(err)
	}
	// What the killed update had done: saved both of v1's files, recorded the row it was
	// replacing, rewritten the row to v2, removed the stale file and written the new ones.
	writeBackupFile(t, staging, "BepInEx/plugins/Only.dll", "v1")
	writeBackupFile(t, staging, "BepInEx/plugins/Gone.dll", "v1 only")
	prev, err := json.Marshal(struct {
		Row   store.InstanceMod `json:"row"`
		Stale []string          `json:"stale"`
	}{Row: v1, Stale: []string{"BepInEx/plugins/Gone.dll"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(staging, "prev"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(staging, "prev", "Ns-Only.json"), prev, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(serverPath(dataDir, "BepInEx/plugins/Gone.dll")); err != nil {
		t.Fatal(err)
	}
	writeServerFile(t, dataDir, "BepInEx/plugins/Only.dll", "v2")
	writeServerFile(t, dataDir, "BepInEx/plugins/New.dll", "only v2 ships this")

	v2Manifest, err := json.Marshal([]installer.ManifestEntry{
		{Path: "BepInEx/plugins/Only.dll"}, {Path: "BepInEx/plugins/New.dll"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.WriteInstanceMods(t.Context(), "inst-a", []store.InstanceMod{{
		Source:     source.Thunderstore,
		InstanceID: "inst-a", FullName: "Ns-Only", Version: "2.0.0",
		InstalledAs: store.InstalledExplicit, Side: store.SideUnknown, Enabled: true,
		FileManifest: string(v2Manifest),
	}}); err != nil {
		t.Fatal(err)
	}
	payload, err = json.Marshal(manager.InstallPayload{
		StagingDir: staging, FullName: "Ns-Only", Version: "2.0.0",
	})
	if err != nil {
		t.Fatal(err)
	}
	seedStaleJob(t, db, "mod_install", manager.CheckpointManifestWritten, string(payload))
	return payload, v1, before
}

// TestTheSweepPutsBackTheRowAnInterruptedUpdateReplaced is the update's crash case. From
// manifest_written onward the row describes the *new* version, so the only record of what
// was installed a moment ago is what the job wrote into its staging area — and without
// putting that row back, the restored files would be on disk with nothing naming them,
// which is the orphan B9 exists to prevent, produced by the recovery itself.
func TestTheSweepPutsBackTheRowAnInterruptedUpdateReplaced(t *testing.T) {
	t.Parallel()
	rt, db, _, _, dataDir := installWorld(t)
	_, v1, before := seedInterruptedUpdate(t, rt, db, dataDir)
	seed(t, db, `CREATE TABLE flushes (synchronous INTEGER)`)
	seed(t, db, `CREATE TRIGGER note_flush AFTER UPDATE ON instance_mods BEGIN
		INSERT INTO flushes SELECT synchronous FROM pragma_synchronous; END`)

	if _, err := rt.supervisor.Sweep(t.Context()); err != nil {
		t.Fatalf("sweep: %v", err)
	}

	if got := serverTree(t, dataDir); got != before {
		t.Errorf("server/ after the sweep:\n%s\nwant:\n%s", got, before)
	}
	rows := installedRows(t, db)
	row, ok := rows["Ns-Only"]
	if !ok || len(rows) != 1 {
		t.Fatalf("instance_mods = %+v, want the 1.0.0 row back", rows)
	}
	if row.Version != "1.0.0" || row.FileManifest != v1.FileManifest {
		t.Errorf("restored row = %+v, want 1.0.0 with its own manifest", row)
	}
	if row.InstalledAt != v1.InstalledAt {
		t.Errorf("installed_at = %q, want the original %q", row.InstalledAt, v1.InstalledAt)
	}
	// The saved copies are gone after this, so a power cut must not undo the row.
	const full = 2
	var flushed int
	if err := db.Reader.QueryRowContext(t.Context(), `SELECT synchronous FROM flushes`).Scan(&flushed); err != nil ||
		flushed != full {
		t.Errorf("synchronous when the row was put back = %d, %v; want %d", flushed, err, full)
	}
}

// TestRecoveringAnUpdateTwiceKeepsItsFiles asserts a recovery that could not finish removing the staging
// folder does no harm when it runs again: the files and the row stay as the first one put them back.
func TestRecoveringAnUpdateTwiceKeepsItsFiles(t *testing.T) {
	t.Parallel()
	rt, db, _, _, dataDir := installWorld(t)
	payload, v1, before := seedInterruptedUpdate(t, rt, db, dataDir)
	root := modStagingRoot(rt.instances.Cfg.Data.Root)
	var job manager.InstallPayload
	if err := json.Unmarshal(payload, &job); err != nil {
		t.Fatal(err)
	}
	locked := mkdirAllT(t, filepath.Join(job.StagingDir, "pkg", "Ns-Only", "plugins"))
	if err := errors.Join(
		os.WriteFile(filepath.Join(locked, "Only.dll"), []byte("v2"), 0o644), os.Chmod(locked, 0o500),
	); err != nil {
		t.Fatal(err)
	}
	unlock := func() {
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, _ error) error {
			if d != nil && d.IsDir() {
				return os.Chmod(path, 0o755)
			}
			return nil
		})
	}
	t.Cleanup(unlock)

	for _, again := range []bool{false, true} {
		if again {
			unlock()
			seedStaleJob(t, db, "mod_install", manager.CheckpointManifestWritten, string(payload))
		}
		if _, err := rt.supervisor.Sweep(t.Context()); err != nil {
			t.Fatalf("sweep: %v", err)
		}
		if got := serverTree(t, dataDir); got != before {
			t.Errorf("server/ after the sweep (again: %v):\n%s\nwant:\n%s", again, got, before)
		}
		if got := installedRows(t, db)["Ns-Only"]; got.Version != v1.Version {
			t.Errorf("row after the sweep (again: %v) = %+v, want 1.0.0", again, got)
		}
	}
	if left, err := os.ReadDir(root); err != nil || len(left) != 0 {
		t.Errorf("staging root holds %v (%v), want nothing", left, err)
	}
}

// Asserts an install that would overwrite a file no installed mod owns writes nothing until the
// operator chooses, and that each choice does what it says: keep leaves the operator's file and
// out of the package's manifest, so an uninstall can't delete it; replace hands it to the package.
func TestAnInstallOverAnUnownedFileWaitsForTheOperatorsChoice(t *testing.T) {
	t.Parallel()
	const operators = "the operator's own build"
	tests := []struct {
		unowned       string
		wantStatus    string
		wantErrorCode string
		wantBody      string
		wantManifest  bool
	}{
		{"", "failed", "mod_unowned_files", operators, false},
		{"keep", "succeeded", "", operators, false},
		{"replace", "succeeded", "", "the package's build", true},
	}
	for _, tc := range tests {
		t.Run("unowned="+tc.unowned, func(t *testing.T) {
			t.Parallel()
			rt, db, admin, _, dataDir := installWorld(t, modPackageFixture{
				fullName: "Ns-Mod", version: "1.0.0",
				files: map[string]string{"manifest.json": "{}", "plugins/Operator.dll": "the package's build"},
			})
			alreadyModded(t, db)
			writeServerFile(t, dataDir, "BepInEx/plugins/Operator.dll", operators)

			body := installBody("Ns-Mod", "1.0.0")
			if tc.unowned != "" {
				body["unowned"] = tc.unowned
			}
			var accepted jobView
			decodeInto(t, as(rt, admin, httptest.NewRequest(http.MethodPost, "/api/v1/instances/inst-a/mods",
				jsonBody(t, body))), &accepted)
			got := waitJob(t, rt, admin, accepted.JobID)
			if got.Status != tc.wantStatus {
				t.Fatalf("job = %+v, want %s", got, tc.wantStatus)
			}
			if code := deref(got.ErrorCode); code != tc.wantErrorCode {
				t.Errorf("error_code = %q, want %q", code, tc.wantErrorCode)
			}
			if tc.wantErrorCode != "" && !strings.Contains(deref(got.Error), "BepInEx/plugins/Operator.dll") {
				t.Errorf("error = %q, want it to name the file", deref(got.Error))
			}
			path := filepath.Join(dataDir, "server", "BepInEx", "plugins", "Operator.dll")
			if b, err := os.ReadFile(path); err != nil || string(b) != tc.wantBody {
				t.Fatalf("Operator.dll = %q, %v; want %q", b, err, tc.wantBody)
			}
			row, ok := installedRows(t, db)["Ns-Mod"]
			if tc.wantStatus != "succeeded" {
				return
			}
			if !ok {
				t.Fatal("the package is not installed")
			}
			owned := slices.ContainsFunc(manifestOf(t, &row), func(e installer.ManifestEntry) bool {
				return e.Path == "BepInEx/plugins/Operator.dll"
			})
			if owned != tc.wantManifest {
				t.Errorf("manifest owns Operator.dll = %v, want %v", owned, tc.wantManifest)
			}
			if tc.unowned != "keep" {
				return
			}
			var removed jobView
			decodeInto(t, as(rt, admin, httptest.NewRequest(http.MethodDelete,
				"/api/v1/instances/inst-a/mods/Ns-Mod", http.NoBody)), &removed)
			if done := waitJob(t, rt, admin, removed.JobID); done.Status != "succeeded" {
				t.Fatalf("uninstall = %+v", done)
			}
			if b, err := os.ReadFile(path); err != nil || string(b) != operators {
				t.Errorf("after uninstall Operator.dll = %q, %v; want the operator's file kept", b, err)
			}
		})
	}
}
