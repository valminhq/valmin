package store

import "testing"

// TestGameBuildsKeepTheBestReading asserts a reading of a download replaces what is recorded, one of a
// server's own files never replaces it, and an unknown build is the zero value.
func TestGameBuildsKeepTheBestReading(t *testing.T) {
	t.Parallel()
	db := open(t)
	read := func(id string) GameBuild {
		t.Helper()
		b, err := db.GameBuild(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	if got := read("100"); got != (GameBuild{}) {
		t.Errorf("GameBuild of an unknown build = %+v, want the zero value", got)
	}

	server := GameBuild{BuildID: "100", GameVersion: "0.221.12", WorldVersion: 37, NetworkVersion: 36, ItemVersion: 106}
	if err := db.SaveGameBuild(t.Context(), &server); err != nil {
		t.Fatal(err)
	}
	if got := read("100"); got != server {
		t.Errorf("GameBuild = %+v, want %+v", got, server)
	}
	cached := GameBuild{
		BuildID: "100", GameVersion: "1.0.32", WorldVersion: 42, NetworkVersion: 41, ItemVersion: 110,
		Downloaded: true,
	}
	corrected := cached
	corrected.ItemVersion = 111
	for _, b := range []GameBuild{cached, corrected, server} {
		if err := db.SaveGameBuild(t.Context(), &b); err != nil {
			t.Fatal(err)
		}
	}
	all, err := db.GameBuilds(t.Context())
	if err != nil || len(all) != 1 || all["100"] != corrected || read("100") != corrected {
		t.Errorf("GameBuilds = %+v, %v, want only %+v", all, err, corrected)
	}
}
