package control

import (
	"fmt"
	"path/filepath"

	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/setupblob"
	"github.com/valminhq/valmin/internal/store"
)

// spaceFor estimates what a restore of snap on inst, of the world in the backup world unless it is nil, and of the
// game build game unless it is "", writes at its peak, from sizes that are known without unpacking anything. It
// returns a NotEnoughSpaceError when the disk of the worlds or that of the backups, either of which can be another
// than the server's, has no room for its part.
func (s *SetupJobs) spaceFor(
	inst *store.Instance, snap *SetupSnapshot, refs []store.SetupArtifactRef, world *store.Backup, game string,
) (int64, error) {
	blobs := setupblob.New(s.DataRoot)
	var files int64
	for _, ref := range refs {
		// A missing archive is another check's to report.
		if size, err := blobs.UnpackedSize(ref.SHA256); err == nil {
			files += size
		}
	}
	for _, c := range snap.ConfigFiles {
		files += c.SizeBytes
	}
	// Each file is unpacked, laid out and written to the server.
	need := 3 * files
	if world != nil {
		need += unpackedWorlds(world)
	}
	if err := s.checkDisks(inst, world); err != nil {
		return 0, err
	}
	if game != "" {
		size, _, err := s.Space.game(game)
		if err != nil {
			return 0, err
		}
		own, err := modsSize(inst)
		if err != nil {
			return 0, err
		}
		// The files the server keeps are copied to the new game.
		need += s.Space.copied(size) + own
	}
	copies, err := copiesSize(inst)
	return need + copies, err
}

// CheckSpace returns a NotEnoughSpaceError when the disk has no room to restore snap on inst, the world in the
// backup world unless it is nil, and the game build game unless it is "".
func (s *SetupJobs) CheckSpace(
	inst *store.Instance, snap *SetupSnapshot, refs []store.SetupArtifactRef, world *store.Backup, game string,
) error {
	need, err := s.spaceFor(inst, snap, refs, world, game)
	if err != nil {
		return err
	}
	return s.Space.Disk.Check(inst.DataDir, need)
}

// checkDisks returns a NotEnoughSpaceError when the disk of the worlds has no room for the one in the backup
// world, or that of the backups none for inst's.
func (s *SetupJobs) checkDisks(inst *store.Instance, world *store.Backup) error {
	if world != nil {
		if err := s.Space.Disk.Check(instance.WorldsDir(inst.DataDir), unpackedWorlds(world)); err != nil {
			return err
		}
	}
	worlds, err := worldsSize(inst)
	if err != nil {
		return err
	}
	return s.Space.Disk.Check(instance.BackupsDir(s.DataRoot), worlds)
}

// copiesSize is what a restore on inst takes at most to keep the current files and world: a copy to undo from,
// and the version to go back to, which is laid out and packed.
func copiesSize(inst *store.Instance) (int64, error) {
	mods, err := modsSize(inst)
	if err != nil {
		return 0, err
	}
	worlds, err := worldsSize(inst)
	return 3*mods + worlds, err
}

// modsSize is the size of inst's installed mods, disabled ones included, and their configs.
func modsSize(inst *store.Instance) (int64, error) {
	var size int64
	for _, dir := range []string{
		filepath.Join(instance.ServerDir(inst.DataDir), "BepInEx"), instance.ParkedModsDir(inst.DataDir),
	} {
		part, err := instance.DirSize(dir)
		if err != nil {
			return 0, fmt.Errorf("measure the installed mods: %w", err)
		}
		size += part
	}
	return size, nil
}

// worldsSize is the size of inst's worlds, which a backup of them takes at most.
func worldsSize(inst *store.Instance) (int64, error) {
	size, err := instance.DirSize(instance.WorldsDir(inst.DataDir))
	if err != nil {
		return 0, fmt.Errorf("measure the worlds: %w", err)
	}
	return size, nil
}
