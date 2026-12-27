package api

import (
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"testing"

	"github.com/valminhq/valmin/internal/mods/manager"
	"github.com/valminhq/valmin/internal/mods/source"
	"github.com/valminhq/valmin/internal/store"
)

// skipModOK skips version of a mod on inst-a, or allows it again when version is empty, and returns the row.
func skipModOK(t *testing.T, rt *Server, u *store.User, fullName, version string) installedModView {
	t.Helper()
	rec := patchMod(t, rt, u, fullName, map[string]any{"skip_version": version})
	if rec.Code != http.StatusOK {
		t.Fatalf("skip %s %q = %d (%s)", fullName, version, rec.Code, rec.Body)
	}
	var view installedModView
	decodeInto(t, rec, &view)
	return view
}

// targetNames is the packages Update all would move.
func targetNames(p *updatePreview) []string {
	out := make([]string, 0, len(p.Targets))
	for _, t := range p.Targets {
		out = append(out, t.FullName)
	}
	return out
}

// TestSkippingAModVersion asserts a skipped version leaves Update all with the updates that need it, that the
// list says so, that the mod can still be updated on its own, and that it is offered once allowed again.
func TestSkippingAModVersion(t *testing.T) {
	t.Parallel()
	rt, db, admin, _ := updateWorld(t)

	if v := skipModOK(t, rt, admin, "Ns-Lib", "1.1.0"); v.SkippedVersion != "1.1.0" || v.UpdateVersion != "" {
		t.Errorf("the answer = %+v, want 1.1.0 skipped and no update", v)
	}
	mods, _ := listMods(t, rt, admin)
	if v := mods["Ns-Lib"]; v.SkippedVersion != "1.1.0" || v.UpdateVersion != "" || v.HeldBackBy != nil {
		t.Errorf("Ns-Lib = %+v, want 1.1.0 skipped", v)
	}
	needs := manager.PackageVersion{FullName: "Ns-Lib", Version: "1.1.0"}
	if v := mods["Ns-Other"]; v.UpdateVersion != "1.1.0" || v.HeldBackBy == nil || *v.HeldBackBy != needs {
		t.Errorf("Ns-Other = %+v, want its update held back by Ns-Lib 1.1.0", v)
	}
	if v := mods["Ns-Only"]; v.UpdateVersion != "2.0.0" || v.HeldBackBy != nil || v.SkippedVersion != "" {
		t.Errorf("Ns-Only = %+v, want its update offered", v)
	}
	preview := previewUpdatesOf(t, rt, admin)
	if got := targetNames(&preview); !slices.Equal(got, []string{"Ns-Only"}) {
		t.Errorf("Update all takes %v, want Ns-Only alone", got)
	}

	rec := as(rt, admin, httptest.NewRequest(http.MethodPost, "/api/v1/instances/inst-a/mods/resolve",
		jsonBody(t, installBody("Ns-Other", "1.1.0"))))
	var single resolveResponse
	decodeInto(t, rec, &single)
	if i := slices.IndexFunc(single.Nodes, func(n resolvedNode) bool { return n.Skipped }); i < 0 ||
		single.Nodes[i].FullName != "Ns-Lib" {
		t.Errorf("nodes = %+v, want Ns-Lib marked as skipped", single.Nodes)
	}

	allow := httptest.NewRequest(http.MethodDelete, "/api/v1/instances/inst-a/mods/skips", http.NoBody)
	if rec := as(rt, admin, allow); rec.Code != http.StatusNoContent {
		t.Fatalf("allow every mod = %d (%s)", rec.Code, rec.Body)
	}
	if preview = previewUpdatesOf(t, rt, admin); len(preview.Targets) != 3 {
		t.Errorf("Update all takes %v after allowing them again, want all three", targetNames(&preview))
	}

	skipModOK(t, rt, admin, "Ns-Only", "2.0.0")
	if v := skipModOK(t, rt, admin, "Ns-Only", ""); v.UpdateVersion != "2.0.0" || v.SkippedVersion != "" {
		t.Errorf("the answer after allowing it = %+v, want 2.0.0 offered", v)
	}
	skips, allows := modAuditEntries(t, db, "instances.mods.skip"), auditRecordsFor(t, db, "instances.mods.allow")
	want := map[string]any{"full_name": "Ns-Lib", "version": "1.1.0"}
	if len(skips) != 2 || !reflect.DeepEqual(skips[0].Detail, want) || len(allows) != 2 {
		t.Errorf("audit: skips %+v, allows %+v; want two of each", skips, allows)
	}
}

// TestUpdateAllWithEverythingLeftOutIsAnEmptyList asserts the preview answers a list, not null, when each update
// is skipped or held back.
func TestUpdateAllWithEverythingLeftOutIsAnEmptyList(t *testing.T) {
	t.Parallel()
	rt, _, admin, _ := updateWorld(t)
	skipModOK(t, rt, admin, "Ns-Only", "2.0.0")
	skipModOK(t, rt, admin, "Ns-Lib", "1.1.0")
	if preview := previewUpdatesOf(t, rt, admin); preview.Targets == nil || len(preview.Targets) != 0 {
		t.Errorf("targets = %#v, want an empty list", preview.Targets)
	}
}

// TestASkipOfAModIsValidated asserts what a skip refuses, and that a refusal changes nothing.
func TestASkipOfAModIsValidated(t *testing.T) {
	t.Parallel()
	rt, db, admin, _ := updateWorld(t)
	for name, tt := range map[string]struct {
		mod  string
		body map[string]any
		want int
	}{
		"the installed version":  {"Ns-Only", map[string]any{"skip_version": "1.0.0"}, http.StatusUnprocessableEntity},
		"an older version":       {"Ns-Only", map[string]any{"skip_version": "0.9.0"}, http.StatusUnprocessableEntity},
		"not a version":          {"Ns-Only", map[string]any{"skip_version": "newest"}, http.StatusUnprocessableEntity},
		"a mod not installed":    {"Ns-New", map[string]any{"skip_version": "1.0.0"}, http.StatusNotFound},
		"together with enabling": {"Ns-Only", map[string]any{"skip_version": "2.0.0", "enabled": false}, http.StatusUnprocessableEntity},
	} {
		t.Run(name, func(t *testing.T) {
			if rec := patchMod(t, rt, admin, tt.mod, tt.body); rec.Code != tt.want {
				t.Errorf("PATCH = %d (%s), want %d", rec.Code, rec.Body, tt.want)
			}
		})
	}
	rec := patchMod(t, rt, admin, "Ns-Only", map[string]any{"skip_version": "1.0.0", "locked": true})
	if rec.Code != http.StatusUnprocessableEntity || installedRows(t, db)["Ns-Only"].Locked {
		t.Errorf("a refused skip together with a lock = %d, and the mod locked: %v; want 422 and unlocked",
			rec.Code, installedRows(t, db)["Ns-Only"].Locked)
	}
	if skips, err := db.UpdateSkips(t.Context(), "inst-a"); err != nil || skips.AnyMod() {
		t.Errorf("skips = %+v, %v; want none", skips, err)
	}
}

// TestARunningServerCanSkipAMod asserts a skip needs no stopped server and takes the version it covers off the
// queue of changes for the next stop.
func TestARunningServerCanSkipAMod(t *testing.T) {
	t.Parallel()
	rt, db, admin, _ := updateWorld(t)
	seed(t, db, `UPDATE instances SET state = 'running' WHERE id = 'inst-a'`)
	rec := as(rt, admin, httptest.NewRequest(http.MethodPost, "/api/v1/instances/inst-a/mods/queue",
		jsonBody(t, installBody("Ns-Only", "2.0.0"))))
	if rec.Code >= http.StatusBadRequest {
		t.Fatalf("queue = %d (%s)", rec.Code, rec.Body)
	}
	if queued, err := db.QueuedModInstalls(t.Context(), "inst-a"); err != nil || len(queued) != 1 {
		t.Fatalf("queue = %+v, %v; want the update", queued, err)
	}

	skipModOK(t, rt, admin, "Ns-Only", "2.0.0")

	if queued, err := db.QueuedModInstalls(t.Context(), "inst-a"); err != nil || len(queued) != 0 {
		t.Errorf("queue = %+v, %v; want the skipped update gone", queued, err)
	}
}

// TestAQueuedUpdateDoesNotBringASkippedVersion asserts updates queued before a skip leave the skipped version
// alone once the server stops, and one queued again in spite of the skip installs it.
func TestAQueuedUpdateDoesNotBringASkippedVersion(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		again      bool
		lib, other string
	}{
		"queued before the skip": {false, "1.0.0", "1.0.0"},
		"queued again after it":  {true, "1.1.0", "1.1.0"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rt, db, admin, _ := updateWorld(t)
			queueAllUpdates(t, rt, db, admin)
			skipModOK(t, rt, admin, "Ns-Lib", "1.1.0")
			if tt.again {
				if rec := postQueue(t, rt, admin, "Ns-Other", "1.1.0"); rec.Code != http.StatusCreated {
					t.Fatalf("queue again = %d (%s)", rec.Code, rec.Body)
				}
			}
			seed(t, db, `UPDATE instances SET state = 'stopped' WHERE id = 'inst-a'`)
			for range 4 {
				rt.instances.ctl.Supervisor.ModQueue.Drain(t.Context())
				if got := waitJob(t, rt, admin, lastJobOfKind(t, db, "mod_install")); got.Status != "succeeded" {
					t.Fatalf("queued update = %+v, want succeeded", got)
				}
			}
			if queued := listQueue(t, rt, admin); len(queued) != 0 {
				t.Errorf("queue = %+v, want empty", queued)
			}
			rows := installedRows(t, db)
			for mod, want := range map[string]string{"Ns-Only": "2.0.0", "Ns-Lib": tt.lib, "Ns-Other": tt.other} {
				if got := rows[mod].Version; got != want {
					t.Errorf("%s = %s, want %s", mod, got, want)
				}
			}
		})
	}
}

// TestABatchOfQueuedUpdatesDoesNotBringASkippedVersion asserts updates that Update all offers again, because the
// skipped mod has a newer release, do not install the skipped one when that release is not in the queue.
func TestABatchOfQueuedUpdatesDoesNotBringASkippedVersion(t *testing.T) {
	t.Parallel()
	rt, db, admin, _ := updateWorld(t)
	queueAllUpdates(t, rt, db, admin)
	skipModOK(t, rt, admin, "Ns-Lib", "1.1.0")
	if err := db.UpsertModPackages(t.Context(), []store.ModPackage{{
		Source: source.Thunderstore, FullName: "Ns-Lib", Namespace: "Ns", Name: "Lib", LatestVersion: "1.2.0",
	}}, []store.ModVersion{{
		Source: source.Thunderstore, FullName: "Ns-Lib", Version: "1.2.0", DependenciesJSON: "[]",
	}}); err != nil {
		t.Fatal(err)
	}
	preview := previewUpdatesOf(t, rt, admin)
	if got := targetNames(&preview); !slices.Contains(got, "Ns-Other") {
		t.Fatalf("Update all takes %v, want Ns-Other offered again", got)
	}

	seed(t, db, `UPDATE instances SET state = 'stopped' WHERE id = 'inst-a'`)
	for range 4 {
		rt.instances.ctl.Supervisor.ModQueue.Drain(t.Context())
		waitJob(t, rt, admin, lastJobOfKind(t, db, "mod_install"))
	}
	rows := installedRows(t, db)
	for mod, want := range map[string]string{"Ns-Only": "2.0.0", "Ns-Lib": "1.0.0", "Ns-Other": "1.0.0"} {
		if got := rows[mod].Version; got != want {
			t.Errorf("%s = %s, want %s", mod, got, want)
		}
	}
	if queued := listQueue(t, rt, admin); len(queued) != 0 {
		t.Errorf("queue = %+v, want empty", queued)
	}
}

// TestAModManagerSkipsMods asserts a member with mods.manage may skip a mod and allow it again, and one with
// only sight of the server may not.
func TestAModManagerSkipsMods(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		perms           []string
		want, wantAllow int
	}{
		"a mod manager": {[]string{"mods.manage"}, http.StatusOK, http.StatusNoContent},
		"an operator":   {nil, http.StatusForbidden, http.StatusForbidden},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rt, db, admin, member, _ := installWorld(t, twoVersions()...)
			alreadyModded(t, db)
			installClosure(t, rt, admin, "Ns-Only", "1.0.0")
			grantOperatorWith(t, db, tt.perms...)
			if rec := patchMod(t, rt, member, "Ns-Only", map[string]any{"skip_version": "2.0.0"}); rec.Code != tt.want {
				t.Errorf("skip = %d (%s), want %d", rec.Code, rec.Body, tt.want)
			}
			rec := as(rt, member,
				httptest.NewRequest(http.MethodDelete, "/api/v1/instances/inst-a/mods/skips", http.NoBody))
			if rec.Code != tt.wantAllow {
				t.Errorf("allow every mod = %d (%s), want %d", rec.Code, rec.Body, tt.wantAllow)
			}
		})
	}
}

// TestACodeNamesASkippedVersion asserts the preview of a profile code leaves a skipped version unselected, and
// marks it as skipped among the changes once it is chosen.
func TestACodeNamesASkippedVersion(t *testing.T) {
	t.Parallel()
	rt, _, admin := codeApplyWorld(t)
	serveCode(t, rt, source.Thunderstore, profileManifestOf(
		[3]string{"Ns-Only", "2.0.0", ""}, [3]string{"Ns-Fresh", "1.0.0", ""}))
	skipModOK(t, rt, admin, "Ns-Only", "2.0.0")

	marks := func(p *codePreview) map[string]bool {
		out := map[string]bool{}
		for i := range p.Nodes {
			out[p.Nodes[i].FullName] = p.Nodes[i].Skipped
		}
		return out
	}
	preview := previewOfCode(t, rt, admin, map[string]any{"code": profileKey})
	if got, want := marks(&preview), map[string]bool{"Ns-Fresh": false}; !maps.Equal(got, want) {
		t.Errorf("changes and whether each is skipped = %v, want %v", got, want)
	}
	preview = previewOfCode(t, rt, admin, map[string]any{
		"code": profileKey, "select": []string{"Ns-Only", "Ns-Fresh"},
	})
	if got, want := marks(&preview), map[string]bool{"Ns-Only": true, "Ns-Fresh": false}; !maps.Equal(got, want) {
		t.Errorf("changes with the skipped one chosen = %v, want %v", got, want)
	}
}
