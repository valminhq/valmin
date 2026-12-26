package control

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/store"
)

// TestAStartRecordsWhetherThereIsAWorldToLoad asserts what each start records before the game runs: a saved world
// since just then, and none for a new world an administrator confirmed. Data that is gone, or cannot be looked for,
// does not undo what an earlier boot proved.
func TestAStartRecordsWhetherThereIsAWorldToLoad(t *testing.T) {
	t.Parallel()
	const earlier = "2026-01-01T00:00:00Z"
	for _, tt := range []struct {
		name      string
		prepare   func(t *testing.T, w *world)
		confirmed bool
		// fresh is whether the start records its own time; want is the recorded one otherwise.
		fresh bool
		want  string
		log   string
	}{
		{name: "a saved world", prepare: putWorld, fresh: true},
		{name: "a world whose data is gone", prepare: func(*testing.T, *world) {}, want: earlier},
		{name: "a confirmed new world", prepare: putWorld, confirmed: true},
		{name: "a folder that cannot be read", prepare: func(t *testing.T, w *world) {
			dir := instance.WorldsDir(instance.DataDir(w.cfg.Data.HostRoot, seededInstanceID))
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, instance.WorldsLocalDir), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}, want: earlier, log: "goes unrecorded"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w, _ := chainWorld(t, instance.StateStopped)
			tt.prepare(t, w)
			seed(t, w.db, `UPDATE instances SET world_saved_at = ? WHERE id = ?`, earlier, seededInstanceID)
			inst, err := w.c.Chainer.fresh(t.Context(), seededInstanceID)
			if err != nil {
				t.Fatal(err)
			}
			before := time.Now().Add(-time.Second)
			job, err := w.c.Starter.Submit(t.Context(), &StartSubmission{
				Instance: inst, ContainerID: deref(inst.ContainerID), AllowNewWorld: tt.confirmed,
			})
			if err != nil {
				t.Fatal(err)
			}
			final := awaitJob(t, w, job.ID)
			if final.Status != jobs.StatusSucceeded || !strings.Contains(deref(final.Log), tt.log) {
				t.Fatalf("start = %s, log %q, want succeeded and %q", final.Status, deref(final.Log), tt.log)
			}
			var saved sql.NullString
			if err := w.db.Reader.QueryRowContext(t.Context(),
				`SELECT world_saved_at FROM instances WHERE id = ?`, seededInstanceID).Scan(&saved); err != nil {
				t.Fatal(err)
			}
			if !tt.fresh {
				if saved.String != tt.want {
					t.Errorf("saved since %q, want %q", saved.String, tt.want)
				}
				return
			}
			at, err := store.ParseTime(saved.String)
			started := w.fake.Get(deref(inst.ContainerID)).StartedAt
			if err != nil || at.Before(before) || at.After(started) {
				t.Errorf("saved since %q, %v, want just before the start at %v", saved.String, err, started)
			}
		})
	}
}
