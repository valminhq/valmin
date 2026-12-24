package control

import (
	"context"
	"errors"
	"fmt"
	"math/bits"
	"slices"
	"strings"
	"time"

	"github.com/valminhq/valmin/internal/errcode"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/mods/cache"
	"github.com/valminhq/valmin/internal/mods/fsutil"
	"github.com/valminhq/valmin/internal/mods/source"
	"github.com/valminhq/valmin/internal/setupblob"
	"github.com/valminhq/valmin/internal/store"
)

// CacheGrace is how long an unused cache entry is kept after it was last written or handed
// out. It covers what a job outside the prune's locks has fetched but not yet recorded, such as
// the build a server created mid-prune is cloning.
const CacheGrace = time.Hour

// CacheKind names what a cache entry holds.
type CacheKind string

const (
	CacheModArchive      CacheKind = "mod_archive"
	CacheGameBuild       CacheKind = "game_build"
	CacheSetupBlob       CacheKind = "setup_blob"
	CachePartialDownload CacheKind = "partial_download"
)

// CacheServer names a server using a cache entry.
type CacheServer struct {
	ID   string
	Name string
}

// CacheVersion names a saved setup and the server it was saved from.
type CacheVersion struct {
	ID     string
	Name   string
	Server CacheServer
	// Kept is whether the operator keeps the setup, which keeps its game build.
	Kept bool
}

// CacheEntry is one item of the panel's caches and who still uses it. An entry nothing uses
// may be pruned from PrunableAt on, which is zero while it is in use; Prunable reports that a
// prune now removes it, and ReclaimableBytes what that frees.
type CacheEntry struct {
	Kind             CacheKind
	Name             string
	Registry         string
	SizeBytes        int64
	ReclaimableBytes int64
	Servers          []CacheServer
	Setups           int
	PrunableAt       time.Time
	Prunable         bool
	// GameVersion is the version a game build states, empty when it is not known.
	GameVersion string
	// HeldFor are the servers a game build is kept for besides the ones running it: as one they ran before,
	// or for a setup the operator keeps.
	HeldFor []CacheServer
	// Versions are the saved setups made on a game build, newest first. Only a kept one keeps it.
	Versions []CacheVersion
	// DeletableAt is from when a game build no server runs can be deleted on its own, whoever keeps it. It is
	// zero for any other entry.
	DeletableAt time.Time

	usage fsutil.Usage
	// lastUsed is when the entry was last written or handed out.
	lastUsed time.Time
	// tree marks a directory, whose size is its whole tree and never shared by a hard link.
	tree bool
}

// InUse reports whether a server or a saved setup still keeps the entry.
func (e *CacheEntry) InUse() bool { return len(e.Servers) > 0 || len(e.HeldFor) > 0 || e.Setups > 0 }

// CachePruner lists the mod archive, game build and setup blob caches against what servers and
// saved setups use, and removes what nothing uses.
type CachePruner struct {
	DB       *store.DB
	Engine   *jobs.Engine
	DataRoot string
	Builds   *instance.BuildCache
	// Caches holds one zip cache per registry. Those an installer downloads through must be the
	// installer's own, whose lock and in-flight downloads a prune respects.
	Caches map[source.Source]*cache.Cache
	Now    func() time.Time
}

// newCachePruner builds the pruner over the installer's zip caches, adding one for each
// registry the installer has none for, so a disabled registry's leftovers are listed too.
func newCachePruner(d *Deps, dataRoot string, builds *instance.BuildCache) *CachePruner {
	var installed map[source.Source]*cache.Cache
	if d.Installer != nil {
		installed = d.Installer.Caches
	}
	caches := make(map[source.Source]*cache.Cache, len(source.All()))
	for _, src := range source.All() {
		if c, ok := installed[src]; ok {
			caches[src] = c
		} else {
			caches[src] = cache.New(cache.RootFor(dataRoot, src))
		}
	}
	return &CachePruner{
		DB: d.DB, Engine: d.Engine, DataRoot: dataRoot, Builds: builds, Caches: caches, Now: time.Now,
	}
}

// Submit enqueues a prune.
func (p *CachePruner) Submit(ctx context.Context, spec *jobs.Spec) (*store.Job, error) {
	return p.submit(ctx, spec, p.Run)
}

// SubmitDelete enqueues the deletion of the given game builds alone, whoever keeps them.
func (p *CachePruner) SubmitDelete(ctx context.Context, spec *jobs.Spec, builds []string) (*store.Job, error) {
	spec.Payload = map[string][]string{"builds": builds}
	return p.submit(ctx, spec, p.deleteBuilds(builds))
}

// submit enqueues run as a prune job. It holds every server's instance and chain locks, the setup artifact
// lock and the export lock, so nothing that installs, saves, restores, updates or copies cache
// files runs alongside it, and no sequence of jobs is cut between two steps.
func (p *CachePruner) submit(ctx context.Context, spec *jobs.Spec, run jobs.Runner) (*store.Job, error) {
	instances, err := p.DB.ListInstances(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("list servers: %w", err)
	}
	spec.Kind = jobs.KindCachePrune
	spec.LockKey = jobs.GlobalLockKey(jobs.KindCachePrune)
	spec.LockKeys = []string{SetupArtifactLock, jobs.GlobalLockKey(jobs.KindExport)}
	for i := range instances {
		spec.LockKeys = append(spec.LockKeys,
			jobs.InstanceLockKey(instances[i].ID), jobs.ChainLockKey(instances[i].ID))
	}
	if spec.Payload == nil {
		spec.Payload = struct{}{}
	}
	j, err := p.Engine.Submit(ctx, spec, run)
	if err != nil {
		return nil, fmt.Errorf("submit cache prune: %w", err)
	}
	return j, nil
}

// buildUse is which servers need each game build.
type buildUse struct {
	// running is the servers whose files or row carry a build, or that an interrupted update was giving it.
	running map[string][]string
	// held is the servers a build is kept for besides those: as one they ran before, as many as each asks
	// for, or for one of their kept setups.
	held map[string][]string
}

// needs reports whether a server runs the game build id or keeps it.
func (u *buildUse) needs(id string) bool { return len(u.running[id]) > 0 || len(u.held[id]) > 0 }

// readBuildUse reads which of instances need each game build.
func (p *CachePruner) readBuildUse(ctx context.Context, instances []store.Instance) (buildUse, error) {
	held, err := p.DB.HeldGameBuilds(ctx)
	if err != nil {
		return buildUse{}, err
	}
	u := buildUse{running: map[string][]string{}, held: held}
	installed := instance.InstalledBuilds(instances)
	for i := range instances {
		inst := &instances[i]
		ids := []string{installed[inst.ID], instance.StagedBuildID(inst.DataDir), deref(inst.GameBuildID)}
		slices.Sort(ids)
		for _, id := range slices.Compact(ids) {
			if id != "" {
				u.running[id] = append(u.running[id], inst.ID)
			}
		}
	}
	return u, nil
}

// GameFiles says whether the panel has a copy of a game build, and whether a prune leaves it.
type GameFiles string

const (
	// GameFilesHeld is a copy a server runs or keeps.
	GameFilesHeld GameFiles = "held"
	// GameFilesUnheld is a copy no server needs, which the next prune can remove.
	GameFilesUnheld GameFiles = "unheld"
	// GameFilesMissing is a build the panel has no copy of.
	GameFilesMissing GameFiles = "missing"
)

// GameFiles returns a lookup of the state of a game build's copy, as it is now. The lookup answers "" for a
// build that is not known.
func (p *CachePruner) GameFiles(ctx context.Context) (func(build string) GameFiles, error) {
	instances, err := p.DB.ListInstances(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("list servers: %w", err)
	}
	use, err := p.readBuildUse(ctx, instances)
	if err != nil {
		return nil, err
	}
	return func(build string) GameFiles {
		switch {
		case !instance.KnownBuildID(build):
			return ""
		case !instance.BuildCached(instance.CacheDir(p.DataRoot), build):
			return GameFilesMissing
		case use.needs(build):
			return GameFilesHeld
		default:
			return GameFilesUnheld
		}
	}, nil
}

// cacheUse is who uses what, read once per inventory or prune.
type cacheUse struct {
	buildUse
	archives map[string]*store.ArchiveUse
	blobs    map[string]int
	names    map[string]string
	versions map[string]store.GameBuild
	// savedOn is the setups made on each game build.
	savedOn map[string][]store.SetupName
}

// readUse reads what every server and saved setup uses.
func (p *CachePruner) readUse(ctx context.Context) (*cacheUse, error) {
	instances, err := p.DB.ListInstances(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("list servers: %w", err)
	}
	archives, err := p.DB.ModArchiveUse(ctx)
	if err != nil {
		return nil, err
	}
	blobs, err := p.DB.SetupArtifactUse(ctx)
	if err != nil {
		return nil, err
	}
	versions, err := p.DB.GameBuilds(ctx)
	if err != nil {
		return nil, err
	}
	builds, err := p.readBuildUse(ctx, instances)
	if err != nil {
		return nil, err
	}
	savedOn, err := p.DB.SetupsByGameBuild(ctx)
	if err != nil {
		return nil, err
	}
	u := &cacheUse{
		buildUse: builds, archives: make(map[string]*store.ArchiveUse, len(archives)), blobs: blobs,
		names: make(map[string]string, len(instances)), versions: versions, savedOn: savedOn,
	}
	for a, use := range archives {
		u.archives[archiveKey(a.Source, a.FullName+"-"+a.Version)] = use
	}
	for i := range instances {
		u.names[instances[i].ID] = instances[i].Name
	}
	return u, nil
}

// servers names the servers behind ids.
func (u *cacheUse) servers(ids []string) []CacheServer {
	out := make([]CacheServer, 0, len(ids))
	for _, id := range ids {
		out = append(out, u.server(id))
	}
	return out
}

// server names the server id, by its id when it is not known.
func (u *cacheUse) server(id string) CacheServer {
	name, ok := u.names[id]
	if !ok {
		name = id
	}
	return CacheServer{ID: id, Name: name}
}

// versionsOn names the saved setups made on the game build id.
func (u *cacheUse) versionsOn(id string) []CacheVersion {
	out := make([]CacheVersion, 0, len(u.savedOn[id]))
	for _, s := range u.savedOn[id] {
		out = append(out, CacheVersion{ID: s.ID, Name: s.Name, Server: u.server(s.InstanceID), Kept: s.Kept})
	}
	return out
}

// archiveKey keys a zip by registry and ident, the cache filename <full_name>-<version>.
func archiveKey(src, ident string) string { return src + "/" + ident }

// archive is the use of src's ident.
func (u *cacheUse) archive(src source.Source, ident string) (servers []string, setups int) {
	use := u.archives[archiveKey(src.String(), ident)]
	if use == nil {
		return nil, 0
	}
	return use.InstanceIDs, use.Setups
}

// Inventory lists every cache entry with its users and what pruning it now would free.
func (p *CachePruner) Inventory(ctx context.Context) ([]CacheEntry, error) {
	use, err := p.readUse(ctx)
	if err != nil {
		return nil, err
	}
	var entries []CacheEntry
	for _, src := range source.All() {
		zips, err := p.Caches[src].Entries()
		if err != nil {
			return nil, err
		}
		for i := range zips {
			entries = append(entries, use.zipEntry(src, &zips[i]))
		}
	}
	builds, err := p.Builds.Entries(instance.CacheDir(p.DataRoot))
	if err != nil {
		return nil, err
	}
	for i := range builds {
		entries = append(entries, use.buildEntry(&builds[i]))
	}
	blobs, err := setupblob.New(p.DataRoot).Entries()
	if err != nil {
		return nil, err
	}
	for i := range blobs {
		entries = append(entries, use.blobEntry(&blobs[i]))
	}
	markReclaimable(entries, p.Now().Add(-CacheGrace))
	return entries, nil
}

// zipEntry describes one file of src's zip cache. A zip is last used when it was downloaded or
// a cache hit touched it, both of which set its mtime.
func (u *cacheUse) zipEntry(src source.Source, z *cache.Entry) CacheEntry {
	e := CacheEntry{
		Kind:      CacheModArchive,
		Name:      z.Ident,
		Registry:  src.String(),
		SizeBytes: z.SizeBytes,
		usage:     z.Usage,
		lastUsed:  z.Modified,
	}
	if z.Partial {
		e.Kind = CachePartialDownload
	} else {
		ids, setups := u.archive(src, z.Ident)
		e.Servers, e.Setups = u.servers(ids), setups
	}
	return e
}

// buildEntry describes one directory of the game build cache, last used when it was published
// or handed out, both of which set its mtime.
func (u *cacheUse) buildEntry(b *instance.BuildEntry) CacheEntry {
	e := CacheEntry{
		Kind: CacheGameBuild, Name: b.Name, SizeBytes: b.SizeBytes, usage: b.Usage,
		lastUsed: b.Modified, tree: true,
	}
	if b.Partial {
		e.Kind = CachePartialDownload
	} else {
		e.Servers = u.servers(u.running[b.BuildID])
		e.HeldFor, e.Versions = u.servers(u.held[b.BuildID]), u.versionsOn(b.BuildID)
		e.GameVersion = u.versions[b.BuildID].GameVersion
		if len(e.Servers) == 0 {
			e.DeletableAt = b.Modified.Add(CacheGrace)
		}
	}
	return e
}

// blobEntry describes one file of the setup blob store. A setup file is judged by its ctime: the
// hard link that adds a cached zip to the store keeps the zip's mtime.
func (u *cacheUse) blobEntry(b *setupblob.Entry) CacheEntry {
	e := CacheEntry{
		Kind: CacheSetupBlob, Name: b.Name, SizeBytes: b.SizeBytes, usage: b.Usage, lastUsed: b.Changed,
	}
	if b.Partial {
		e.Kind = CachePartialDownload
	} else {
		e.Setups = u.blobs[b.Name]
	}
	return e
}

// markReclaimable sets when each unused entry becomes prunable and what pruning it now would
// free. A file's inode counts once, and only when every name linking it is prunable now, so a
// zip a setup blob also links frees nothing until both go.
func markReclaimable(entries []CacheEntry, cutoff time.Time) {
	type inodeKey struct{ device, inode uint64 }
	type inode struct {
		names, prunable, links uint64
		credited               bool
	}
	inodes := map[inodeKey]*inode{}
	key := func(e *CacheEntry) inodeKey { return inodeKey{e.usage.Device, e.usage.Inode} }
	for i := range entries {
		e := &entries[i]
		if !e.InUse() {
			e.PrunableAt = e.lastUsed.Add(CacheGrace)
		}
		e.Prunable = !e.InUse() && !e.lastUsed.After(cutoff)
		if e.tree {
			continue
		}
		n := inodes[key(e)]
		if n == nil {
			n = &inode{links: e.usage.Links}
			inodes[key(e)] = n
		}
		n.names++
		if e.Prunable {
			n.prunable++
		}
	}
	for i := range entries {
		e := &entries[i]
		if !e.Prunable {
			continue
		}
		if e.tree {
			e.ReclaimableBytes = e.SizeBytes
			continue
		}
		// The inode's size is credited to its first name only.
		if n := inodes[key(e)]; !n.credited && n.prunable == n.names && n.names >= n.links {
			e.ReclaimableBytes = e.SizeBytes
			n.credited = true
		}
	}
}

// Run removes every unused entry past its grace period: orphan setup blobs first, so a zip they
// linked becomes the last name of its bytes, then zips, then game builds and their leftovers.
// Builds are skipped while a download holds the build cache, rather than holding every server's
// lock until it ends.
func (p *CachePruner) Run(ctx context.Context, jh *jobs.Handle) jobs.Outcome {
	use, err := p.readUse(ctx)
	if err != nil {
		return jobs.Outcome{Status: jobs.StatusFailed, ErrorCode: errcode.Internal.String(), Error: err.Error()}
	}
	cutoff := p.Now().Add(-CacheGrace)
	prunable := func(inUse bool, lastUsed time.Time) bool { return !inUse && !lastUsed.After(cutoff) }
	var tally pruneTally

	referenced := make(map[string]bool, len(use.blobs))
	for digest := range use.blobs {
		referenced[digest] = true
	}
	blobs, err := setupblob.New(p.DataRoot).GC(referenced, cutoff)
	for _, b := range blobs {
		tally.add(CacheSetupBlob, b.Partial, b.FreedBytes())
	}
	if err != nil {
		return tally.failed(jh, err)
	}
	jh.Progress(ctx, 20, tally.String())

	for _, src := range source.All() {
		zips, err := p.Caches[src].Prune(func(z cache.Entry) bool {
			ids, setups := use.archive(src, z.Ident)
			return prunable(!z.Partial && (len(ids) > 0 || setups > 0), z.Modified)
		})
		for _, z := range zips {
			tally.add(CacheModArchive, z.Partial, z.FreedBytes())
		}
		if err != nil {
			return tally.failed(jh, err)
		}
	}
	jh.Progress(ctx, 50, tally.String())

	if err := p.pruneBuilds(ctx, jh, cutoff, &tally); err != nil {
		return tally.failed(jh, err)
	}
	jh.Progress(ctx, 100, tally.String())
	return jobs.Outcome{Status: jobs.StatusSucceeded}
}

// pruneBuilds removes the game builds nothing keeps that were last used at cutoff or before, and
// leftover downloads. It reads what every server keeps itself, since that can change without the server's
// lock.
func (p *CachePruner) pruneBuilds(ctx context.Context, jh *jobs.Handle, cutoff time.Time, tally *pruneTally) error {
	instances, err := p.DB.ListInstances(ctx, nil)
	if err != nil {
		return fmt.Errorf("list servers: %w", err)
	}
	use, err := p.readBuildUse(ctx, instances)
	if err != nil {
		return err
	}
	builds, err := p.Builds.Prune(ctx, instance.CacheDir(p.DataRoot), func(b instance.BuildEntry) bool {
		return !use.needs(b.BuildID) && !b.Modified.After(cutoff)
	})
	if errors.Is(err, instance.ErrBuildCacheBusy) {
		jh.Log("game builds skipped: a download is in progress")
		err = nil
	}
	for _, b := range builds {
		tally.add(CacheGameBuild, b.Partial, b.SizeBytes)
	}
	return err
}

// errNothingDeleted is a deletion of game builds refused before it removed any.
var errNothingDeleted = errors.New("nothing was deleted")

// deleteBuilds removes the given game builds, or none when one of them cannot go.
func (p *CachePruner) deleteBuilds(builds []string) jobs.Runner {
	return func(ctx context.Context, jh *jobs.Handle) jobs.Outcome {
		cutoff := p.Now().Add(-CacheGrace)
		names, err := p.deletable(ctx, builds, cutoff)
		var freed int64
		if err == nil {
			freed, err = p.removeBuilds(ctx, jh, builds, cutoff)
		}
		switch {
		case errors.Is(err, errNothingDeleted):
			return jobs.Failed(errcode.InvalidState, err)
		case err != nil:
			return jobs.Failed(errcode.Internal, err)
		}
		jh.Progress(ctx, 100, fmt.Sprintf("Deleted %s, freed %s", strings.Join(names, ", "), formatBytes(freed)))
		return jobs.Outcome{Status: jobs.StatusSucceeded}
	}
}

// removeBuilds removes the given game builds but for one handed out after cutoff, which is an error, and
// returns the space that freed. Each removed one is logged on jh.
func (p *CachePruner) removeBuilds(
	ctx context.Context, jh *jobs.Handle, builds []string, cutoff time.Time,
) (freed int64, err error) {
	removed, err := p.Builds.Prune(ctx, instance.CacheDir(p.DataRoot), func(b instance.BuildEntry) bool {
		return slices.Contains(builds, b.BuildID) && !b.Modified.After(cutoff)
	})
	for _, b := range removed {
		freed += b.SizeBytes
		jh.Log(fmt.Sprintf("deleted game build %s, %s", b.BuildID, formatBytes(b.SizeBytes)))
	}
	switch {
	case errors.Is(err, instance.ErrBuildCacheBusy):
		return 0, fmt.Errorf("%w: %w; try again once it is done", errNothingDeleted, err)
	case err != nil:
		return freed, fmt.Errorf("deleted %d of %d game builds: %w", len(removed), len(builds), err)
	case len(removed) == 0:
		return 0, fmt.Errorf("%w: a server was just given this game", errNothingDeleted)
	case len(removed) < len(builds):
		return freed, fmt.Errorf("deleted %d of %d game builds: a server was just given the others",
			len(removed), len(builds))
	}
	return freed, nil
}

// deletable names the given game builds. It returns errNothingDeleted when one is not in the cache, is run by a
// server or was used after cutoff.
func (p *CachePruner) deletable(ctx context.Context, builds []string, cutoff time.Time) ([]string, error) {
	use, err := p.readUse(ctx)
	if err != nil {
		return nil, err
	}
	cached, err := p.Builds.Entries(instance.CacheDir(p.DataRoot))
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(builds))
	for _, id := range builds {
		name := "game build " + id
		if version := use.versions[id].GameVersion; version != "" {
			name = fmt.Sprintf("game %s (build %s)", version, id)
		}
		i := slices.IndexFunc(cached, func(b instance.BuildEntry) bool { return b.BuildID == id })
		switch servers := use.servers(use.running[id]); {
		case i < 0:
			return nil, fmt.Errorf("%w: %s is not on this host", errNothingDeleted, name)
		case len(servers) > 0:
			return nil, fmt.Errorf("%w: %s runs %s", errNothingDeleted, servers[0].Name, name)
		case cached[i].Modified.After(cutoff):
			return nil, fmt.Errorf("%w: %s was used in the last hour", errNothingDeleted, name)
		}
		names = append(names, name)
	}
	return names, nil
}

// pruneTally counts what a prune removed and the space it freed.
type pruneTally struct {
	freedBytes int64
	counts     map[CacheKind]int
}

// add records one removed entry; a partial one counts as a partial download whatever held it.
func (t *pruneTally) add(kind CacheKind, partial bool, freedBytes int64) {
	if t.counts == nil {
		t.counts = map[CacheKind]int{}
	}
	if partial {
		kind = CachePartialDownload
	}
	t.counts[kind]++
	t.freedBytes += freedBytes
}

// String is the progress line: the space freed and what was removed.
func (t *pruneTally) String() string {
	return fmt.Sprintf("freed %s: %d mod archives, %d game builds, %d setup files, %d partial downloads",
		formatBytes(t.freedBytes), t.counts[CacheModArchive], t.counts[CacheGameBuild],
		t.counts[CacheSetupBlob], t.counts[CachePartialDownload])
}

// failed ends the prune on err, logging what it had already removed.
func (t *pruneTally) failed(jh *jobs.Handle, err error) jobs.Outcome {
	jh.Log(t.String())
	return jobs.Outcome{Status: jobs.StatusFailed, ErrorCode: errcode.Internal.String(), Error: err.Error()}
}

// formatBytes renders a size for a message, in binary units with one decimal.
func formatBytes(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	units := [...]string{"KiB", "MiB", "GiB", "TiB"}
	m := min((bits.Len64(uint64(n))-1)/10, len(units))
	return fmt.Sprintf("%.1f %s", float64(n)/float64(uint64(1)<<(m*10)), units[m-1])
}
