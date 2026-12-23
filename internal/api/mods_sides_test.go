package api

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/valminhq/valmin/internal/store"
)

func postSides(t *testing.T, rt *Server, u *store.User, labels ...modLabel) *httptest.ResponseRecorder {
	t.Helper()
	return as(rt, u, httptest.NewRequest(http.MethodPost, "/api/v1/instances/inst-a/mods/sides",
		jsonBody(t, labelModsRequest{Sides: labels})))
}

// suggestions is each installed mod's suggested label, as the mods page reads it.
func suggestions(t *testing.T, rt *Server, u *store.User) map[string]string {
	t.Helper()
	rec := as(rt, u, httptest.NewRequest(http.MethodGet, "/api/v1/instances/inst-a/mods", http.NoBody))
	var body struct {
		Mods []installedModView `json:"mods"`
	}
	decodeInto(t, rec, &body)
	out := map[string]string{}
	for i := range body.Mods {
		out[body.Mods[i].FullName] = body.Mods[i].SuggestedSide
	}
	return out
}

func TestAnUnlabelledModCarriesASuggestion(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, _ := installWorld(t, threeDeep()...)
	installClosure(t, rt, admin, "OdinPlus-OdinArchitect", "1.7.0")
	seed(t, db, `UPDATE mod_packages SET categories = '["Client-side","Server-side"]'
		WHERE full_name IN ('OdinPlus-OdinArchitect', 'ValheimModding-Jotunn')`)
	seed(t, db, `UPDATE instance_mods SET side = 'server_only' WHERE full_name = 'ValheimModding-Jotunn'`)

	got := suggestions(t, rt, admin)
	for name, want := range map[string]string{
		"OdinPlus-OdinArchitect":       store.SideClientRequired,
		"ValheimModding-Jotunn":        "",
		"denikson-BepInExPack_Valheim": "",
	} {
		if got[name] != want {
			t.Errorf("%s: suggested_side = %q, want %q", name, got[name], want)
		}
	}
}

// TestLabelModsNamesEveryOtherChange asserts accepting labels writes them, raises what the mods
// need, and answers with each label that changed without being asked for.
func TestLabelModsNamesEveryOtherChange(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, _ := installWorld(t, threeDeep()...)
	installClosure(t, rt, admin, "OdinPlus-OdinArchitect", "1.7.0")
	seed(t, db, `UPDATE instances SET state = 'running' WHERE id = 'inst-a'`)
	seed(t, db, `UPDATE instance_mods SET side = 'server_only' WHERE full_name = 'ValheimModding-Jotunn'`)

	rec := postSides(t, rt, admin,
		modLabel{"OdinPlus-OdinArchitect", store.SideClientRequired},
		modLabel{"ValheimModding-Jotunn", store.SideClientRequired},
		modLabel{"Ns-Gone", store.SideServerOnly})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%s)", rec.Code, rec.Body)
	}
	var view labelModsView
	decodeInto(t, rec, &view)
	if want := []string{"Ns-Gone", "ValheimModding-Jotunn"}; !slices.Equal(view.Skipped, want) {
		t.Errorf("skipped = %v, want %v", view.Skipped, want)
	}
	want := []modLabel{
		{"ValheimModding-Jotunn", store.SideClientRequired},
		{"denikson-BepInExPack_Valheim", store.SideClientRequired},
	}
	if !slices.Equal(view.Raised, want) {
		t.Errorf("raised = %v, want %v", view.Raised, want)
	}
	for name, row := range installedRows(t, db) {
		if row.Side != store.SideClientRequired {
			t.Errorf("%s has side %q, want client_required", name, row.Side)
		}
	}
}

func TestLabelModsRejectsWhatIsNotALabel(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, _ := installWorld(t, threeDeep()...)
	installClosure(t, rt, admin, "OdinPlus-OdinArchitect", "1.7.0")

	const mod = "OdinPlus-OdinArchitect"
	for name, labels := range map[string][]modLabel{
		"nothing named":   nil,
		"unknown":         {{mod, store.SideUnknown}},
		"not a label":     {{mod, "server-only"}},
		"one mod twice":   {{mod, store.SideServerOnly}, {mod, store.SideClientRequired}},
		"one bad of many": {{mod, store.SideServerOnly}, {"ValheimModding-Jotunn", ""}},
	} {
		if rec := postSides(t, rt, admin, labels...); rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s: status = %d, want 422 (%s)", name, rec.Code, rec.Body)
		}
	}
	for name, row := range installedRows(t, db) {
		if row.Side != store.SideUnknown {
			t.Errorf("a refused request labelled %s %q", name, row.Side)
		}
	}
}
