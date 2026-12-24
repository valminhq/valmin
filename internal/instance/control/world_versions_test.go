package control

import (
	"path/filepath"
	"testing"

	"github.com/valminhq/valmin/internal/backup"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/store"
)

// TestOlderBackupsGetTheirWorldVersion asserts the pass at panel start gives the backups recorded
// without a version theirs, passes over one whose archive is gone, and changes none that has one.
func TestOlderBackupsGetTheirWorldVersion(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	seedInstance(t, w, string(instance.StateStopped))
	saves := t.TempDir()
	putFile(t, saves, "worlds_local/World.fwl", "\x08\x00\x00\x00\x25\x00\x00\x00")
	archive := filepath.Join(t.TempDir(), "old.tar.gz")
	if _, err := backup.Archive(saves, archive); err != nil {
		t.Fatal(err)
	}
	for id, path := range map[string]string{"old": archive, "gone": archive + ".gone"} {
		if err := w.db.CreateBackup(t.Context(), &store.Backup{
			ID: id, InstanceID: seededInstanceID, Path: path, SizeBytes: 1, SHA256: id,
			WorldName: "World", Trigger: store.TriggerManual, Consistent: true,
		}); err != nil {
			t.Fatal(err)
		}
	}
	seed(t, w.db, `UPDATE backups SET created_at = '2026-01-01T00:00:00Z' WHERE id = 'old'`)
	version := func(id string) int {
		t.Helper()
		b, err := w.db.BackupByID(t.Context(), seededInstanceID, id)
		if err != nil || b == nil {
			t.Fatalf("BackupByID(%s) = %+v, %v", id, b, err)
		}
		if b.WorldVersion == nil {
			return -1
		}
		return *b.WorldVersion
	}

	w.c.WorldVersions.Run(t.Context())
	if version("old") != 37 || version("gone") != -1 {
		t.Errorf("versions = %d and %d, want 37 and unread", version("old"), version("gone"))
	}
	seed(t, w.db, `UPDATE backups SET world_version = 5 WHERE id = 'old'`)
	w.c.WorldVersions.Run(t.Context())
	if version("old") != 5 {
		t.Errorf("a second pass replaced the version with %d", version("old"))
	}
}
