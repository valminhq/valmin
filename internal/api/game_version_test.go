package api

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/store"
)

// TestBuildsCarryTheirGameVersion asserts the update status, the saved setups and the cache list name
// the game version of a recorded build, and answer null for one that is not recorded.
func TestBuildsCarryTheirGameVersion(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, _ := setupTestWorld(t)
	seed(t, db, `UPDATE instances SET game_build_id = '100' WHERE id = 'inst-a'`)
	if err := db.KVSet(t.Context(), instance.PublicBuildKey,
		instance.PublicBuild{BuildID: "200", ObservedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	setupTestSave(t, rt, db, admin, "saved")
	manifest, err := os.ReadFile("../instance/testdata/steam/appmanifest.acf")
	if err != nil {
		t.Fatal(err)
	}
	const cached = "21981590"
	dir := filepath.Join(instance.CacheDir(rt.instances.Cfg.Data.Root), cached, "steamapps")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "appmanifest_896660.acf"), manifest, 0o600); err != nil {
		t.Fatal(err)
	}

	type versions struct{ installed, branch, setup, cache string }
	read := func() versions {
		t.Helper()
		get := func(path string, into any) {
			t.Helper()
			rec := as(rt, admin, httptest.NewRequest(http.MethodGet, path, http.NoBody))
			if rec.Code != http.StatusOK {
				t.Fatalf("GET %s = %d %s", path, rec.Code, rec.Body)
			}
			decodeInto(t, rec, into)
		}
		text := func(s *string) string {
			if s == nil {
				return "null"
			}
			return *s
		}
		var setups struct {
			Items []setupDetailView `json:"items"`
		}
		var inventory cacheInventoryView
		get(setupsURL, &setups)
		get("/api/v1/admin/cache", &inventory)
		status := readUpdateStatus(t, rt, admin)
		got := versions{installed: text(status.InstalledVersion), branch: text(status.BranchVersion)}
		if len(setups.Items) == 1 {
			got.setup = text(setups.Items[0].GameVersion)
		}
		for i := range inventory.Items {
			if inventory.Items[i].Name == cached {
				got.cache = text(inventory.Items[i].GameVersion)
			}
		}
		return got
	}

	if got, want := read(), (versions{"null", "null", "null", "null"}); got != want {
		t.Errorf("versions of unrecorded builds = %+v, want %+v", got, want)
	}
	seed(t, db, `UPDATE saved_setups SET game_build_id = '100'`)
	for id, version := range map[string]string{"100": "1.0.21", "200": "1.0.32", cached: "0.221.12"} {
		if err := db.SaveGameBuild(t.Context(), &store.GameBuild{
			BuildID: id, GameVersion: version, WorldVersion: 42, NetworkVersion: 42,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if got, want := read(), (versions{"1.0.21", "1.0.32", "1.0.21", "0.221.12"}); got != want {
		t.Errorf("versions = %+v, want %+v", got, want)
	}
}
