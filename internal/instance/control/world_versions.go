package control

import (
	"context"
	"log/slog"

	"github.com/valminhq/valmin/internal/backup"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/store"
)

// WorldVersions records which world version older backups hold. New ones are recorded with theirs.
type WorldVersions struct {
	DB *store.DB
}

// Run reads every backup whose world version was never read, newest first, until all are read or ctx
// ends. An archive that cannot be read is passed over and tried again at the next panel start.
func (v *WorldVersions) Run(ctx context.Context) {
	unread, err := v.DB.BackupsWithoutWorldVersion(ctx)
	if err != nil {
		slog.WarnContext(ctx, "older backups' world versions not read", slog.Any("error", err))
		return
	}
	for i := range unread {
		if ctx.Err() != nil {
			return
		}
		if err := v.record(ctx, &unread[i]); err != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "backup's world version not read",
				slog.String("instance_id", unread[i].InstanceID), slog.String("backup_id", unread[i].ID),
				slog.Any("error", err))
		}
	}
}

// record reads the archive of b and records the version of its world.
func (v *WorldVersions) record(ctx context.Context, b *store.Backup) error {
	version, err := backup.ArchiveWorldVersion(ctx, b.Path, b.WorldName)
	if err != nil {
		return err
	}
	return v.DB.SetBackupWorldVersion(ctx, b.ID, version)
}

// savedWorldVersion returns the version of world in the save directory of dataDir, for a backup just
// made of it, or nil when it cannot be read, which leaves it to WorldVersions.
func savedWorldVersion(ctx context.Context, instanceID, dataDir, world string) *int {
	version, err := backup.SavedWorldVersion(instance.WorldsDir(dataDir), world)
	if err != nil {
		slog.WarnContext(ctx, "saved world's version not read",
			slog.String("instance_id", instanceID), slog.Any("error", err))
		return nil
	}
	return &version
}
