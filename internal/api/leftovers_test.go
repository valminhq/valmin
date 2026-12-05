package api

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/store"
)

// seedLeftover leaves what deleting server "gone" with its worlds kept leaves behind: a world
// under its data directory, one backup archive, and the audit entry of the delete.
func seedLeftover(t *testing.T, rt *Server, db *store.DB) (dataDir, backupDir string) {
	t.Helper()
	dataDir = instance.DataDir(rt.instances.Cfg.Data.Root, "gone")
	local := filepath.Join(instance.WorldsDir(dataDir), instance.WorldsLocalDir)
	if err := os.MkdirAll(local, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(local, "Dvalin.db"), dbBytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(local, "Dvalin.fwl"), fwlBytes(37, "Dvalin"), 0o600); err != nil {
		t.Fatal(err)
	}
	backupDir = backupsDirFor(rt, "gone")
	writeBackupArchive(t, filepath.Join(backupDir, "old.tar.gz"), archiveWorld{"Dvalin", dbBytes()})
	if err := db.WriteAuditLog(t.Context(), &store.AuditEntry{
		InstanceID: "gone", InstanceName: "Old friends", Action: store.AuditInstancesDelete,
	}); err != nil {
		t.Fatal(err)
	}
	return dataDir, backupDir
}

// listLeftovers reads GET /admin/leftovers as u.
func listLeftovers(t *testing.T, rt *Server, u *store.User) []leftover {
	t.Helper()
	rec := as(rt, u, httptest.NewRequest(http.MethodGet, "/api/v1/admin/leftovers", http.NoBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET leftovers: status = %d, want 200 (%s)", rec.Code, rec.Body)
	}
	var page struct {
		Items []leftover `json:"items"`
	}
	decodeInto(t, rec, &page)
	return page.Items
}

// A deleted server's files are listed with its recorded name, worlds and sizes; a live server's
// files and an unclaimed container's data directory are not.
func TestLeftoversListsOnlyWhatDeletedServersLeft(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")
	writeBackupArchive(t, filepath.Join(backupsDirFor(rt, "inst-a"), "live.tar.gz"),
		archiveWorld{"World", dbBytes()})
	createAdoptableOrphan(t, rt, fake, false)
	seedLeftover(t, rt, db)

	items := listLeftovers(t, rt, admin)
	if len(items) != 1 {
		t.Fatalf("items = %+v, want only gone", items)
	}
	got := items[0]
	if got.InstanceID != "gone" || got.Name != "Old friends" || got.DeletedAt == nil {
		t.Errorf("item = %+v, want gone named Old friends with its deletion time", got)
	}
	if len(got.Worlds) != 1 || got.Worlds[0] != "Dvalin" || got.Backups != 1 {
		t.Errorf("item = %+v, want world Dvalin and one backup", got)
	}
	if got.WorldsBytes == 0 || got.BackupsBytes == 0 || got.SizeBytes < got.WorldsBytes+got.BackupsBytes {
		t.Errorf("item = %+v, want its sizes", got)
	}
}

// Deleting a leftover removes both of its trees and is audited. An id that is not listed answers
// 404 and loses nothing, and a non-administrator does not see the route.
func TestRemoveLeftoverDeletesOnlyListedLeftovers(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, member := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")
	_, orphanDir, marker := createAdoptableOrphan(t, rt, fake, false)
	dataDir, backupDir := seedLeftover(t, rt, db)
	liveDir := instance.DataDir(rt.instances.Cfg.Data.Root, "inst-a")

	del := func(u *store.User, id string) int {
		return as(rt, u, httptest.NewRequest(
			http.MethodDelete, "/api/v1/admin/leftovers/"+id, http.NoBody)).Code
	}
	for _, id := range []string{"inst-a", adoptionInstanceID, "unknown", "gone%2F.."} {
		if code := del(admin, id); code != http.StatusNotFound {
			t.Errorf("DELETE %s: status = %d, want 404", id, code)
		}
	}
	if code := del(member, "gone"); code != http.StatusNotFound {
		t.Errorf("a member: status = %d, want 404", code)
	}
	for _, path := range []string{liveDir, orphanDir, marker, dataDir, backupDir} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("%s was touched by a refused delete: %v", path, err)
		}
	}

	if code := del(admin, "gone"); code != http.StatusNoContent {
		t.Fatalf("DELETE gone: status = %d, want 204", code)
	}
	for _, path := range []string{dataDir, backupDir} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("%s survived the delete: %v", path, err)
		}
	}
	if items := listLeftovers(t, rt, admin); len(items) != 0 {
		t.Errorf("items after delete = %+v, want none", items)
	}
	var outcome, instanceID, instanceName string
	if err := db.Reader.QueryRowContext(t.Context(),
		`SELECT outcome, instance_id, instance_name FROM audit_log WHERE action = 'leftovers.delete'`,
	).Scan(&outcome, &instanceID, &instanceName); err != nil {
		t.Fatal(err)
	}
	if outcome != store.AuditSucceeded {
		t.Errorf("audit outcome = %q, want %q", outcome, store.AuditSucceeded)
	}
	// Filed under the deleted server, beside the entry of its delete.
	if instanceID != "gone" || instanceName != "Old friends" {
		t.Errorf("audit entry is filed under %q (%q), want gone (Old friends)", instanceID, instanceName)
	}
}

// A deleted server that left only backups, or only its data directory, is listed and removed.
func TestLeftoverWithOneTreeIsListedAndRemoved(t *testing.T) {
	t.Parallel()
	rt, _, _, admin, _ := lifecycleWorld(t)
	writeBackupArchive(t, filepath.Join(backupsDirFor(rt, "only-backups"), "old.tar.gz"),
		archiveWorld{"Dvalin", dbBytes()})
	dataDir := instance.DataDir(rt.instances.Cfg.Data.Root, "only-data")
	if err := os.MkdirAll(instance.WorldsDir(dataDir), 0o750); err != nil {
		t.Fatal(err)
	}

	items := listLeftovers(t, rt, admin)
	ids := map[string]leftover{}
	for _, item := range items {
		ids[item.InstanceID] = item
	}
	if len(items) != 2 || ids["only-backups"].Backups != 1 || ids["only-data"].Backups != 0 {
		t.Fatalf("items = %+v, want only-backups with one archive and only-data with none", items)
	}
	for id := range ids {
		rec := as(rt, admin, httptest.NewRequest(http.MethodDelete, "/api/v1/admin/leftovers/"+id, http.NoBody))
		if rec.Code != http.StatusNoContent {
			t.Errorf("DELETE %s: status = %d, want 204 (%s)", id, rec.Code, rec.Body)
		}
	}
	if items := listLeftovers(t, rt, admin); len(items) != 0 {
		t.Errorf("items after delete = %+v, want none", items)
	}
}

// A leftover whose data directory is a symlink is not listed and cannot be deleted, so the panel
// never promises to remove what the link points to.
func TestLeftoverWithASymlinkedDataDirectoryIsLeftAlone(t *testing.T) {
	t.Parallel()
	rt, _, _, admin, _ := lifecycleWorld(t)
	backupDir := backupsDirFor(rt, "gone")
	writeBackupArchive(t, filepath.Join(backupDir, "old.tar.gz"), archiveWorld{"Dvalin", dbBytes()})
	outside := t.TempDir()
	marker := filepath.Join(outside, "keep")
	if err := os.WriteFile(marker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := instance.DataDir(rt.instances.Cfg.Data.Root, "gone")
	if err := os.MkdirAll(filepath.Dir(link), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}

	if items := listLeftovers(t, rt, admin); len(items) != 0 {
		t.Errorf("items = %+v, want none", items)
	}
	rec := as(rt, admin, httptest.NewRequest(http.MethodDelete, "/api/v1/admin/leftovers/gone", http.NoBody))
	if rec.Code != http.StatusNotFound {
		t.Errorf("DELETE gone: status = %d, want 404 (%s)", rec.Code, rec.Body)
	}
	for _, path := range []string{link, backupDir, marker} {
		if _, err := os.Lstat(path); err != nil {
			t.Errorf("%s was touched: %v", path, err)
		}
	}
}
