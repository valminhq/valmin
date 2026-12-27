package control

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/store"
)

// TestABackupKeptWhileAnotherIsMadeSurvivesIt asserts an archive the operator keeps after a backup
// job selected it for removal stays, row and file, while one nobody kept goes.
func TestABackupKeptWhileAnotherIsMadeSurvivesIt(t *testing.T) {
	w := newWorld(t)
	seedInstance(t, w, string(instance.StateStopped))
	seed(t, w.db, `UPDATE instances SET backup_keep_cold = 1, backup_keep_daily = 0, backup_keep_weekly = 0`)
	archive := func(id string) *store.Backup {
		t.Helper()
		b := &store.Backup{
			ID: id, InstanceID: seededInstanceID, Path: filepath.Join(t.TempDir(), id), SHA256: id,
			WorldName: "World", Trigger: store.TriggerManual, Consistent: true,
		}
		if err := os.WriteFile(b.Path, []byte("archive"), 0o600); err != nil {
			t.Fatal(err)
		}
		return b
	}
	chosen, other, row := archive("chosen"), archive("other"), archive("new")
	for _, b := range []*store.Backup{chosen, other} {
		if err := w.db.CreateBackup(t.Context(), b); err != nil {
			t.Fatal(err)
		}
	}
	inst, err := w.db.InstanceByID(t.Context(), seededInstanceID)
	if err != nil {
		t.Fatal(err)
	}
	pruner := &Pruner{DB: w.db}
	pruned, err := pruner.Select(t.Context(), inst, row)
	if err != nil || len(pruned) != 2 {
		t.Fatalf("Select = %v, %v, want both earlier archives", pruned, err)
	}

	seed(t, w.db, `UPDATE backups SET kept = TRUE WHERE id = 'chosen'`)
	jobLog(t, w, func(ctx context.Context, jh *jobs.Handle) error {
		tx, err := w.db.Writer.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		if err := finishBackup(jh, seededInstanceID, false, row, nil, pruned, false)(ctx, tx); err != nil {
			return err
		}
		return tx.Commit()
	})
	pruner.Cleanup(seededInstanceID, pruned)(t.Context())

	for b, want := range map[*store.Backup]bool{chosen: true, other: false} {
		got, err := w.db.BackupByID(t.Context(), seededInstanceID, b.ID)
		if err != nil {
			t.Fatal(err)
		}
		_, statErr := os.Stat(b.Path)
		if (got != nil) != want || (statErr == nil) != want {
			t.Errorf("%s: catalogued %v, on disk %v, want both %v", b.ID, got != nil, statErr == nil, want)
		}
	}
}
