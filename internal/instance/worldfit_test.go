package instance

import "testing"

func TestFitWorld(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name         string
		world, reads int
		want         WorldFit
		known        string
	}{
		{"older than the build", 37, 42, WorldFits, "true"},
		{"the build's own", 42, 42, WorldFits, "true"},
		{"one newer", 43, 42, WorldTooNew, "false"},
		{"an unknown world", 0, 42, WorldFitUnknown, "null"},
		{"an unknown build", 42, 0, WorldFitUnknown, "null"},
		{"nothing known", 0, 0, WorldFitUnknown, "null"},
	} {
		got := FitWorld(tt.world, tt.reads)
		known := "null"
		if fits := got.Known(); fits != nil {
			known = map[bool]string{true: "true", false: "false"}[*fits]
		}
		if got != tt.want || known != tt.known {
			t.Errorf("%s: FitWorld(%d, %d) = %d (%s), want %d (%s)",
				tt.name, tt.world, tt.reads, got, known, tt.want, tt.known)
		}
	}
}
