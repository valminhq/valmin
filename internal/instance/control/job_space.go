package control

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/valminhq/valmin/internal/errcode"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/store"
)

// assumedGameSize is taken for a game that no server has and the panel has never downloaded.
const assumedGameSize = 2 << 30

// JobSpace estimates what jobs write under one data root, for them to reserve before anything changes.
type JobSpace struct {
	Disk     *instance.DiskSpace
	DataRoot string
	// SharesBlocks reports whether a file copied from one folder to another takes no space.
	SharesBlocks func(from, to string) bool
}

// newJobSpace opens the account for dataRoot, with nothing reserved.
func newJobSpace(dataRoot string) *JobSpace {
	return &JobSpace{Disk: &instance.DiskSpace{}, DataRoot: dataRoot, SharesBlocks: instance.SharesBlocks}
}

// copied is what a copy of size bytes of files from one folder to another takes: nothing where the disk shares
// their blocks.
func (s *JobSpace) copied(size int64, from, to string) int64 {
	if s.SharesBlocks(from, to) {
		return 0
	}
	return size
}

// game is the size of build, or of the largest game there is to go by when the panel holds no copy of it, and
// whether it holds one.
func (s *JobSpace) game(build string) (size int64, cached bool, err error) {
	cache := instance.CacheDir(s.DataRoot)
	if instance.BuildCached(cache, build) {
		size, err = instance.DirSize(filepath.Join(cache, build))
		return size, true, err
	}
	entries, err := os.ReadDir(cache)
	if err != nil && !os.IsNotExist(err) {
		return 0, false, fmt.Errorf("list the game builds: %w", err)
	}
	for _, e := range entries {
		if !instance.BuildCached(cache, e.Name()) {
			continue
		}
		other, err := instance.DirSize(filepath.Join(cache, e.Name()))
		if err != nil {
			return 0, false, err
		}
		size = max(size, other)
	}
	if size == 0 {
		size = assumedGameSize
	}
	return size, false, nil
}

// downloading is the key under which jobs share the download of the build of a branch: they run one download
// between them.
func downloading(branch string) string { return "download of branch " + branch }

// installSpace is what putting a game on a server writes: the download, but for what an interrupted one left, and
// the server's own copy. game is the size of the whole game.
type installSpace struct{ game, download, clone int64 }

// written returns what a download calls with the bytes it has put on disk so far, to give them back in space.
func (i installSpace) written(space *instance.SpaceReservation) func(bytes int64) {
	return func(bytes int64) { space.KeepShared(i.game - bytes) }
}

// install estimates putting build, "" for one that is not known, on the server of branch in dataDir.
func (s *JobSpace) install(build, branch, dataDir string) (installSpace, error) {
	size, cached, err := s.game(build)
	if err != nil {
		return installSpace{}, err
	}
	in := installSpace{game: size, clone: s.copied(size, instance.CacheDir(s.DataRoot), dataDir)}
	if cached {
		return in, nil
	}
	in.download = size
	for _, part := range instance.PartialDownloads(instance.CacheDir(s.DataRoot), build, branch) {
		done, err := instance.AllocatedSize(part)
		if err != nil {
			return installSpace{}, err
		}
		in.download = min(in.download, max(size-done, 0))
	}
	return in, nil
}

// onCopy is u for the update of a test copy, whose game goes where new servers are made.
func (s *JobSpace) onCopy(u updateSpace) updateSpace {
	u.clone = s.copied(u.game, instance.CacheDir(s.DataRoot), instance.InstancesDir(s.DataRoot))
	return u
}

// updateSpace is what a game update still writes in each of its stages.
type updateSpace struct {
	installSpace
	backup, mods int64
}

func (u updateSpace) total() int64 { return u.own() + u.download }

// own is all but the download, which updates of the same branch share.
func (u updateSpace) own() int64 { return u.backup + u.clone + u.mods }

// with is u and then v, which take one download between them.
func (u updateSpace) with(v updateSpace) updateSpace {
	u.backup, u.clone, u.mods = u.backup+v.backup, u.clone+v.clone, u.mods+v.mods
	u.download = max(u.download, v.download)
	return u
}

// update estimates a game update of inst to build, "" for one that is not known.
func (s *JobSpace) update(inst *store.Instance, build string) (updateSpace, error) {
	var u updateSpace
	var err error
	if u.backup, err = worldsSize(inst); err != nil {
		return u, err
	}
	if u.installSpace, err = s.install(build, inst.GameBranch, inst.DataDir); err != nil {
		return u, err
	}
	mods, err := modsSize(inst)
	// The mods are put on the new game, and kept in the version saved before it: laid out and packed.
	u.mods = 3 * mods
	return u, err
}

// cloneSpace is what a copy of a server writes: its files, its disabled mods, and its worlds as an archive and
// unpacked.
type cloneSpace struct{ files, parked, worlds int64 }

func (c cloneSpace) total() int64 { return c.left(0) }

// left is what is still to be written once pct percent of the files are copied, which comes first.
func (c cloneSpace) left(pct int) int64 { return c.files*int64(100-pct)/100 + c.parked + 2*c.worlds }

// clone estimates a copy of the server inst.
func (s *JobSpace) clone(inst *store.Instance) (cloneSpace, error) {
	server, err := instance.DirSize(instance.ServerDir(inst.DataDir))
	if err != nil {
		return cloneSpace{}, fmt.Errorf("measure the server: %w", err)
	}
	parked, err := instance.DirSize(instance.ParkedModsDir(inst.DataDir))
	if err != nil {
		return cloneSpace{}, fmt.Errorf("measure the disabled mods: %w", err)
	}
	worlds, err := worldsSize(inst)
	files := s.copied(server, instance.ServerDir(inst.DataDir), instance.InstancesDir(s.DataRoot))
	return cloneSpace{files: files, parked: parked, worlds: worlds}, err
}

// backups is where the archives go, which can be on a disk of their own.
func (s *JobSpace) backups() string { return instance.BackupsDir(s.DataRoot) }

// unpackedWorlds is the size of the worlds in the archive of b, which its last bytes state, or of the archive
// itself when they cannot be read.
func unpackedWorlds(b *store.Backup) int64 {
	f, err := os.Open(b.Path)
	if err != nil {
		return b.SizeBytes
	}
	defer func() { _ = f.Close() }()
	var size [4]byte
	if _, err := f.Seek(-int64(len(size)), io.SeekEnd); err != nil {
		return b.SizeBytes
	}
	if _, err := io.ReadFull(f, size[:]); err != nil {
		return b.SizeBytes
	}
	return max(b.SizeBytes, int64(binary.LittleEndian.Uint32(size[:])))
}

// Plan is the reservation of a backup of inst, which writes at most the size of its worlds.
func (b *Backupper) Plan(inst *store.Instance) (*instance.SpaceReservation, error) {
	worlds, err := worldsSize(inst)
	if err != nil {
		return nil, err
	}
	return b.Space.Disk.Plan(b.Space.backups(), worlds), nil
}

// Plan is the reservation of a restore of b on inst: a backup of its worlds, and those of b unpacked.
func (r *Restorer) Plan(inst *store.Instance, b *store.Backup) (*instance.SpaceReservation, error) {
	worlds, err := worldsSize(inst)
	if err != nil {
		return nil, err
	}
	unpacked := unpackedWorlds(b)
	return r.Space.Disk.Plan(inst.DataDir, worlds+unpacked).
		Also(r.Space.backups(), worlds).Also(instance.WorldsDir(inst.DataDir), unpacked), nil
}

// Plan is the reservation of a copy of source.
func (c *Cloner) Plan(source *store.Instance) (*instance.SpaceReservation, error) {
	need, err := c.Space.clone(source)
	return c.plan(need), err
}

func (c *Cloner) plan(need cloneSpace) *instance.SpaceReservation {
	return c.Space.Disk.Plan(c.Space.DataRoot, need.total()).Also(c.Space.backups(), need.worlds)
}

// Plan is the reservation of an update of inst to build, "" for the newest one of its branch.
func (g *GameUpdater) Plan(
	ctx context.Context, inst *store.Instance, build string,
) (*instance.SpaceReservation, error) {
	need, err := g.space(ctx, inst, build)
	return g.plan(inst, need), err
}

func (g *GameUpdater) plan(inst *store.Instance, need updateSpace) *instance.SpaceReservation {
	return g.Space.Disk.Plan(inst.DataDir, need.own()).Sharing(downloading(inst.GameBranch), need.download).
		Also(g.Space.backups(), need.backup)
}

// space estimates the update of inst to build, or with build "" to the newest one of its branch, as the last
// update check found it.
func (g *GameUpdater) space(ctx context.Context, inst *store.Instance, build string) (updateSpace, error) {
	if build == "" {
		status, err := ObserveGame(ctx, g.DB, inst)
		if err != nil {
			return updateSpace{}, err
		}
		build = status.Head
	}
	return g.Space.update(inst, build)
}

// Reserve sets aside what run writes, so that the server is not created without room for it. The caller calls
// run.GiveUp when run is not submitted after all.
func (p *Provisioner) Reserve(ctx context.Context, run *ProvisionRun) error {
	if err := p.Engine.CheckDiskRoom(jobs.KindProvision); err != nil {
		return err
	}
	if err := p.plan(ctx, run); err != nil {
		return err
	}
	return run.space.Reserve()
}

// GiveUp gives back what Reserve set aside for a run that was not submitted.
func (run *ProvisionRun) GiveUp() { run.space.Cancel() }

// copyStaging is the folder the server's copy of the game is made in.
func (run *ProvisionRun) copyStaging() string {
	return instance.CloneStaging(instance.ServerDir(run.DataDir))
}

// clearPartialCopy deletes the copy an interrupted run left. The space it took is reserved for the new one first,
// so that no other job gets it.
func (run *ProvisionRun) clearPartialCopy() error {
	if run.partialCopy == 0 {
		return nil
	}
	run.space.Grow(min(run.partialCopy, run.need.clone))
	if err := os.RemoveAll(run.copyStaging()); err != nil {
		return fmt.Errorf("delete the unfinished copy of the game: %w", err)
	}
	return nil
}

// plan estimates what run writes: the newest game of its branch, and the server's own copy, but for what an
// interrupted run left of either.
func (p *Provisioner) plan(ctx context.Context, run *ProvisionRun) error {
	status, err := ObserveGame(ctx, p.DB, &store.Instance{
		ID: run.InstanceID, DataDir: run.DataDir, GameBranch: run.GameBranch,
	})
	if err != nil {
		return err
	}
	need, err := p.Space.install(status.Head, run.GameBranch, run.DataDir)
	if err != nil {
		return err
	}
	if _, err := instance.InstalledBuildID(run.DataDir); err == nil {
		need.clone = 0
	}
	// The run deletes it before it copies the game again.
	if run.partialCopy, err = instance.AllocatedSize(run.copyStaging()); err != nil {
		return err
	}
	run.need = need
	run.space = p.Space.Disk.Plan(p.DataRoot, max(need.clone-run.partialCopy, 0)).
		Sharing(downloading(run.GameBranch), need.download)
	return nil
}

// plan is the reservation of an update test of src: the copy and, with game, its update.
func (t *UpdateTester) plan(
	ctx context.Context, src *store.Instance, game bool,
) (*instance.SpaceReservation, error) {
	clone, err := t.Cloner.Space.clone(src)
	if err != nil {
		return nil, err
	}
	var update updateSpace
	if game {
		if update, err = t.GameUpdater.space(ctx, src, ""); err != nil {
			return nil, err
		}
		update = t.GameUpdater.Space.onCopy(update)
	}
	return t.sumPlan(src, clone, update), nil
}

// sumPlan is the reservation of a copy of src and of updates that write update together.
func (t *UpdateTester) sumPlan(src *store.Instance, clone cloneSpace, update updateSpace) *instance.SpaceReservation {
	update.backup += clone.worlds
	update.mods += clone.files + clone.parked + clone.worlds
	return t.GameUpdater.plan(src, update)
}

// planAfterStop is the reservation of all that a scheduled run's steps after a stop of inst write. The archive
// the stop takes itself is not part of it, for the stop does without when there is no room. A step whose kind of
// job the disk is too full for is a jobs.LowDiskError.
func (c *Chainer) planAfterStop(
	ctx context.Context, inst *store.Instance, run *chainRun,
) (*instance.SpaceReservation, error) {
	var clone cloneSpace
	var all updateSpace
	tested := run.test != nil
	for i := range run.after {
		typ := run.after[i].Type
		if typ == StepBackup {
			worlds, err := worldsSize(inst)
			if err := errors.Join(err, c.Engine.CheckDiskRoom(jobs.KindBackup)); err != nil {
				return nil, err
			}
			all = all.with(updateSpace{backup: worlds})
		}
		if typ != StepGameUpdate && (typ != StepTestUpdate || tested) {
			continue
		}
		need, err := c.updateStepSpace(ctx, inst, run)
		if err != nil {
			return nil, err
		}
		// An update that was not tested yet is made on a copy first.
		if !tested && need != (updateSpace{}) {
			var freed int64
			if clone, freed, err = c.testCopySpace(ctx, inst); err != nil {
				return nil, err
			}
			all = all.with(c.GameUpdater.Space.onCopy(need))
			all.mods -= freed
		}
		tested = true
		if typ == StepGameUpdate {
			all = all.with(need)
		}
	}
	return c.Tester.sumPlan(inst, clone, all), nil
}

// testCopySpace is what a new test copy of inst writes, and how much of that deleting the one it replaces frees.
func (c *Chainer) testCopySpace(ctx context.Context, inst *store.Instance) (clone cloneSpace, freed int64, err error) {
	if clone, err = c.Tester.Cloner.Space.clone(inst); err != nil {
		return clone, 0, err
	}
	old, _, err := c.leftoverCopy(ctx, inst)
	if err != nil || old == nil {
		return clone, 0, err
	}
	freed, err = c.Tester.Cloner.Space.freedBy(old)
	return clone, min(freed, clone.left(0)-clone.worlds), err
}

// freedBy is what deleting the server inst gives back at least.
func (s *JobSpace) freedBy(inst *store.Instance) (int64, error) {
	size, err := s.clone(inst)
	return size.files + size.parked + size.worlds, err
}

// updateStepSpace is what a scheduled game update of run writes for inst, nothing when no update is due or a copy
// is in the way of testing it.
func (c *Chainer) updateStepSpace(
	ctx context.Context, inst *store.Instance, run *chainRun,
) (updateSpace, error) {
	due, err := c.updateDue(ctx, inst, run)
	if err != nil || !due {
		return updateSpace{}, err
	}
	if run.test == nil {
		if _, reason, err := c.leftoverCopy(ctx, inst); err != nil || reason != "" {
			return updateSpace{}, err
		}
	}
	if err := c.Engine.CheckDiskRoom(jobs.KindGameUpdate); err != nil {
		return updateSpace{}, err
	}
	return c.GameUpdater.space(ctx, inst, "")
}

// reserveTest sets aside what an update test of src inside the chain in writes. Without room it returns the
// reason to skip the test instead.
func (c *Chainer) reserveTest(
	ctx context.Context, in *ChainSubmission, src *store.Instance,
) (space *instance.SpaceReservation, reason string, err error) {
	if in.Space == nil {
		err = c.Engine.CheckDiskRoom(jobs.KindUpdateTest)
	}
	if err == nil {
		if space, err = c.Tester.plan(ctx, src, true); err == nil {
			err = space.Within(in.Space).Reserve()
		}
	}
	var full interface{ Code() errcode.Code }
	if errors.As(err, &full) && full.Code() == errcode.InsufficientDisk {
		return nil, err.Error(), nil
	}
	return space, "", err
}
