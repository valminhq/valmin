package api

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/valminhq/valmin/internal/store"
)

// TestPatchSetupBeforeUpdateValues asserts setup_before_update accepts full, light and off,
// refuses anything else with 422, leaves the row unchanged after a refusal, and audits a change.
func TestPatchSetupBeforeUpdateValues(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, value string
		ok          bool
	}{
		{"full", "full", true},
		{"light", "light", true},
		{"off", "off", true},
		{"empty", "", false},
		{"upper case", "FULL", false},
		{"unknown", "none", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rt, db, admin, _ := world(t)
			rec := patchInstance(t, rt, admin, map[string]any{"setup_before_update": tt.value})
			want := http.StatusUnprocessableEntity
			if tt.ok {
				want = http.StatusOK
			}
			if rec.Code != want {
				t.Fatalf("status = %d, want %d (%s)", rec.Code, want, rec.Body)
			}
			inst, err := db.InstanceByID(t.Context(), "inst-a")
			if err != nil {
				t.Fatal(err)
			}
			wantStored := "full"
			if tt.ok {
				wantStored = tt.value
			}
			if inst.SetupBeforeUpdate != wantStored || inst.RestartRequired {
				t.Errorf("setup_before_update = %q, restart_required = %v, want %q and false",
					inst.SetupBeforeUpdate, inst.RestartRequired, wantStored)
			}
			rows := auditRecordsFor(t, db, "instances.settings.update")
			wantRows := 0
			if tt.ok && tt.value != "full" {
				wantRows = 1
			}
			if len(rows) != wantRows {
				t.Fatalf("audit rows = %d, want %d", len(rows), wantRows)
			}
			if wantRows == 1 {
				want := `{"changes":[{"field":"setup_before_update","from":"full","to":"` + tt.value + `"}]}`
				if got := deref(rows[0].Detail); got != want {
					t.Errorf("detail = %s\nwant     %s", got, want)
				}
			}
		})
	}
}

// TestSetupBeforeUpdateNeedsSetupsManage asserts a member who may change the server's settings
// still may not change which setups the panel saves.
func TestSetupBeforeUpdateNeedsSetupsManage(t *testing.T) {
	t.Parallel()
	rt, db, _, member := world(t)
	raw, err := json.Marshal([]string{"instance.settings", "mods.manage"})
	if err != nil {
		t.Fatal(err)
	}
	seed(t, db, `UPDATE instance_grants SET role = 'operator', perms = ?
		WHERE user_id = 'u-member' AND instance_id = 'inst-a'`, string(raw))
	rec := patchInstance(t, rt, member, map[string]any{"setup_before_update": "off"})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("patch = %d, want 403 (%s)", rec.Code, rec.Body)
	}
}

// TestPatchSetupRetention asserts the automatic setup counts accept 1 to 100 and 0 to 100 and the older
// game builds 0 to 10, that anything else is a 422 that leaves the row unchanged, that a count the body
// leaves out stays, and that each needs setups.manage.
func TestPatchSetupRetention(t *testing.T) {
	t.Parallel()
	kept := func(versions, worlds, builds int) store.SetupRetention {
		return store.SetupRetention{Versions: versions, Worlds: worlds, Builds: builds}
	}
	defaults := kept(10, 3, 2)
	tests := []struct {
		name string
		body map[string]any
		ok   bool
		want store.SetupRetention
	}{
		{"both", map[string]any{"setup_versions_kept": 20, "setup_worlds_kept": 0}, true, kept(20, 0, 2)},
		{"versions only", map[string]any{"setup_versions_kept": 100}, true, kept(100, 3, 2)},
		{"worlds only", map[string]any{"setup_worlds_kept": 5}, true, kept(10, 5, 2)},
		{"builds only", map[string]any{"game_builds_kept": 10}, true, kept(10, 3, 10)},
		{"no builds", map[string]any{"game_builds_kept": 0}, true, kept(10, 3, 0)},
		{"no versions", map[string]any{"setup_versions_kept": 0}, false, defaults},
		{"too many worlds", map[string]any{"setup_worlds_kept": 101}, false, defaults},
		{"negative worlds", map[string]any{"setup_worlds_kept": -1}, false, defaults},
		{"too many builds", map[string]any{"game_builds_kept": 11}, false, defaults},
		{"negative builds", map[string]any{"game_builds_kept": -1}, false, defaults},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			rt, db, admin, _ := world(t)
			rec := patchInstance(t, rt, admin, tt.body)
			want := http.StatusUnprocessableEntity
			if tt.ok {
				want = http.StatusOK
			}
			if rec.Code != want {
				t.Fatalf("status = %d, want %d (%s)", rec.Code, want, rec.Body)
			}
			inst, err := db.InstanceByID(t.Context(), "inst-a")
			if err != nil {
				t.Fatal(err)
			}
			got := store.SetupRetention{
				Versions: inst.SetupVersionsKept, Worlds: inst.SetupWorldsKept, Builds: inst.GameBuildsKept,
			}
			if got != tt.want {
				t.Errorf("kept = %+v, want %+v", got, tt.want)
			}
		})
	}

	rt, db, _, member := world(t)
	raw, err := json.Marshal([]string{"instance.settings", "mods.manage", "backups.restore"})
	if err != nil {
		t.Fatal(err)
	}
	seed(t, db, `UPDATE instance_grants SET role = 'operator', perms = ?
		WHERE user_id = 'u-member' AND instance_id = 'inst-a'`, string(raw))
	for _, field := range []string{"setup_versions_kept", "setup_worlds_kept", "game_builds_kept"} {
		if rec := patchInstance(t, rt, member, map[string]any{field: 1}); rec.Code != http.StatusForbidden {
			t.Errorf("member patch of %s = %d, want 403 (%s)", field, rec.Code, rec.Body)
		}
	}
}

// TestPatchSetupRetentionAppliesAllCountsTogether asserts a save that raises the older game builds kept and
// lowers the automatic setups keeps the setup of the older build, and that lowering the builds alone lets
// it go at once.
func TestPatchSetupRetentionAppliesAllCountsTogether(t *testing.T) {
	t.Parallel()
	rt, db, admin, _ := world(t)
	seed(t, db, `UPDATE instances SET game_builds_kept = 0, game_build_id = '20' WHERE id = 'inst-a'`)
	seed(t, db, `INSERT INTO instance_builds (instance_id, build_id, left_at) VALUES ('inst-a', '10', ?)`, store.Now())
	for i, build := range []string{"10", "20"} {
		if err := db.SaveSetup(t.Context(), &store.SavedSetup{
			ID: "on-" + build, InstanceID: "inst-a", Name: build, SnapshotJSON: "{}", GameBuildID: build,
			Automatic: true, CreatedAt: time.Date(2026, 1, 1, i, 0, 0, 0, time.UTC),
		}, nil); err != nil {
			t.Fatal(err)
		}
	}
	for _, tt := range []struct {
		body map[string]any
		want []string
	}{
		{map[string]any{"game_builds_kept": 2, "setup_versions_kept": 1}, []string{"on-20", "on-10"}},
		{map[string]any{"game_builds_kept": 0}, []string{"on-20"}},
	} {
		if rec := patchInstance(t, rt, admin, tt.body); rec.Code != http.StatusOK {
			t.Fatalf("patch %v = %d (%s)", tt.body, rec.Code, rec.Body)
		}
		setups, err := db.ListSetups(t.Context(), "inst-a")
		if err != nil {
			t.Fatal(err)
		}
		got := make([]string, 0, len(setups))
		for i := range setups {
			got = append(got, setups[i].ID)
		}
		if !slices.Equal(got, tt.want) {
			t.Errorf("setups after %v = %v, want %v", tt.body, got, tt.want)
		}
	}
}
