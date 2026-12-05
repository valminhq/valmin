package api

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"

	apierr "github.com/valminhq/valmin/internal/api/errors"
	"github.com/valminhq/valmin/internal/authz"
	"github.com/valminhq/valmin/internal/errcode"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/instance/control"
	"github.com/valminhq/valmin/internal/mods/fsutil"
	"github.com/valminhq/valmin/internal/store"
)

// leftover is what a deleted server left in the data root: its data directory with the worlds,
// and its backup archives. Name and DeletedAt come from the audit entry of the delete and are
// empty when there is none.
type leftover struct {
	InstanceID   string   `json:"instance_id"`
	Name         string   `json:"name"`
	DeletedAt    *string  `json:"deleted_at"`
	Worlds       []string `json:"worlds"`
	WorldsBytes  uint64   `json:"worlds_bytes"`
	Backups      int      `json:"backups"`
	BackupsBytes uint64   `json:"backups_bytes"`
	SizeBytes    uint64   `json:"size_bytes"`

	dataDir   string
	backupDir string
}

// leftoverRoutes registers the listing and removal of what deleted servers left on disk.
func leftoverRoutes(rt *routeTable, h *Instances) {
	rt.Handle("GET /api/v1/admin/leftovers", http.HandlerFunc(h.leftovers))
	rt.Handle("DELETE /api/v1/admin/leftovers/{instance_id}", http.HandlerFunc(h.removeLeftover))
}

// listLeftovers finds the directories under instances/ and backups/ that no server row claims,
// largest first, leaving out an unclaimed container's, which recovering it brings back. A tree
// that cannot be read is logged and left out; a database error fails the whole listing.
func (h *Instances) listLeftovers(ctx context.Context) ([]leftover, error) {
	ids, err := h.leftoverCandidates(ctx)
	if err != nil {
		return nil, err
	}
	found := []leftover{}
	for id := range ids {
		inst, err := h.DB.InstanceByID(ctx, id)
		if err != nil {
			return nil, fmt.Errorf("look up server %s: %w", id, err)
		}
		if inst != nil {
			continue
		}
		item, err := h.measureLeftover(id)
		if err != nil {
			// One unreadable directory must not hide or block the rest.
			slog.WarnContext(ctx, "leftover data not measured; not listed",
				slog.String("instance_id", id), slog.Any("error", err))
			continue
		}
		name, deletedAt, err := h.DB.DeletedInstanceName(ctx, id)
		if err != nil {
			return nil, err
		}
		item.Name = name
		if !deletedAt.IsZero() {
			at := store.FormatTime(deletedAt)
			item.DeletedAt = &at
		}
		found = append(found, item)
	}
	slices.SortFunc(found, func(a, b leftover) int {
		return cmp.Or(cmp.Compare(b.SizeBytes, a.SizeBytes), cmp.Compare(a.InstanceID, b.InstanceID))
	})
	return found, nil
}

// leftoverCandidates is every directory name under instances/ and backups/ except those an
// unclaimed container carries. Some may still belong to a server; the caller checks.
func (h *Instances) leftoverCandidates(ctx context.Context) (map[string]bool, error) {
	root := h.Cfg.Data.Root
	ids := map[string]bool{}
	for _, dir := range []string{instance.InstancesDir(root), instance.BackupsDir(root)} {
		entries, err := os.ReadDir(dir)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("read %s: %w", dir, err)
		}
		for _, e := range entries {
			if e.IsDir() {
				ids[e.Name()] = true
			}
		}
	}
	orphans, err := control.ListOrphans(ctx, h.DB, h.Runtime)
	if err != nil {
		return nil, err
	}
	for _, o := range orphans {
		delete(ids, o.InstanceID)
	}
	return ids, nil
}

// measureLeftover reads the worlds, archive count and sizes of deleted server id from disk. A tree
// that is a symlink is refused: measuring follows it, but removing it would only unlink it.
func (h *Instances) measureLeftover(id string) (leftover, error) {
	item := leftover{
		InstanceID: id, Worlds: []string{},
		dataDir:   instance.DataDir(h.Cfg.Data.Root, id),
		backupDir: filepath.Join(instance.BackupsDir(h.Cfg.Data.Root), id),
	}
	for _, tree := range []string{item.dataDir, item.backupDir} {
		if info, err := os.Lstat(tree); err == nil && info.Mode()&os.ModeSymlink != 0 {
			return leftover{}, fmt.Errorf("%s is a symbolic link", tree)
		}
	}
	usage, err := instance.DiskUsage(item.dataDir, item.backupDir)
	if err != nil {
		return leftover{}, err
	}
	dataBytes, err := instance.TreeBytes(item.dataDir)
	if err != nil {
		return leftover{}, err
	}
	item.WorldsBytes, item.BackupsBytes = usage.Worlds, usage.Backups
	item.SizeBytes = dataBytes + usage.Backups

	worlds, err := instance.ListWorlds(item.dataDir)
	if err != nil {
		return leftover{}, err
	}
	for _, w := range worlds {
		item.Worlds = append(item.Worlds, w.Name)
	}
	if info, err := os.Stat(item.backupDir); err == nil && info.IsDir() {
		archives, err := orphanedArchives(item.backupDir, id)
		if err != nil {
			return leftover{}, err
		}
		item.Backups = len(archives)
	}
	return item, nil
}

// leftovers is GET /admin/leftovers. It needs panel.settings, which a member sees as absent,
// like the cache inventory it is shown beside.
func (h *Instances) leftovers(w http.ResponseWriter, r *http.Request) {
	u, ok := caller(w, r)
	if !ok {
		return
	}
	if !h.Authz.Can(r.Context(), u, authz.PanelSettings, "") {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	found, err := h.listLeftovers(r.Context())
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	JSON(w, r, http.StatusOK, NewPage(found, nil))
}

// removeLeftover is DELETE /admin/leftovers/{instance_id}: it removes a deleted server's data
// directory and backup archives. The id is matched against the listing and never joined onto a
// path, so a live server, an unclaimed container's data or an unknown id answers 404.
func (h *Instances) removeLeftover(w http.ResponseWriter, r *http.Request) {
	u, ok := caller(w, r)
	if !ok {
		return
	}
	if !h.Authz.Can(r.Context(), u, authz.PanelSettings, "") {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	found, err := h.listLeftovers(r.Context())
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	i := slices.IndexFunc(found, func(l leftover) bool { return l.InstanceID == r.PathValue("instance_id") })
	if i < 0 {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	item := found[i]

	auditID := store.NewID()
	if err := h.DB.WriteAuditLog(r.Context(), &store.AuditEntry{
		ID: auditID, UserID: u.ID, InstanceID: item.InstanceID, InstanceName: item.Name,
		Action: store.AuditLeftoversDelete,
		Detail: store.AuditDetail(struct {
			InstanceID string `json:"instance_id"`
			Name       string `json:"name"`
		}{item.InstanceID, item.Name}),
		Outcome: store.AuditRequested, IP: clientIP(r.Context()),
	}); err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	err = h.removeLeftoverFiles(&item)
	outcome := store.AuditSucceeded
	if err != nil {
		outcome = store.AuditFailed
	}
	if outcomeErr := h.DB.SetAuditOutcome(context.WithoutCancel(r.Context()), auditID, outcome); outcomeErr != nil {
		slog.ErrorContext(r.Context(), "leftover removal audit outcome not recorded",
			slog.String("audit_id", auditID), slog.Any("error", outcomeErr))
	}
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// removeLeftoverFiles removes item's data directory and backup directory, each only after
// checking it lies inside its root.
func (h *Instances) removeLeftoverFiles(item *leftover) error {
	for _, tree := range []struct{ root, dir string }{
		{instance.InstancesDir(h.Cfg.Data.Root), item.dataDir},
		{instance.BackupsDir(h.Cfg.Data.Root), item.backupDir},
	} {
		if !fsutil.Within(tree.root, tree.dir) {
			return fmt.Errorf("refusing path %s outside %s", tree.dir, tree.root)
		}
		if err := os.RemoveAll(tree.dir); err != nil {
			return fmt.Errorf("remove %s: %w", tree.dir, err)
		}
	}
	return nil
}
