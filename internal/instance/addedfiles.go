package instance

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/valminhq/valmin/internal/mods/installer"
	"github.com/valminhq/valmin/internal/store"
)

// AddedKind says what a group of added files looks like.
type AddedKind string

const (
	// AddedLoader is a mod framework copied in by hand.
	AddedLoader AddedKind = "loader"
	// AddedMod is a mod copied in by hand, named after its folder or library.
	AddedMod AddedKind = "mod"
	// AddedModFiles is what lies beside or belongs to an installed mod, named after the package.
	AddedModFiles AddedKind = "mod_files"
	// AddedOther is anything else, named after its folder or file.
	AddedOther AddedKind = "other"
)

// AddedGroup is a set of added files that look like one thing. The grouping guesses from names,
// so it is for showing to a person and never decides what happens to a file.
type AddedGroup struct {
	Kind AddedKind
	Name string
	// Files are slash-separated paths relative to the server root, sorted.
	Files []string
}

// AddedFiles is what a game update does with the files of a server that neither the game nor an
// installed mod placed, configs aside.
type AddedFiles struct {
	// Kept are the files the update carries over, as CarryOver does.
	Kept []AddedGroup
	// Removed are the files and links the update leaves out, links among the configs aside.
	Removed []AddedGroup
	// RemovedKnown is whether the files outside BepInEx could be compared with the game build the
	// server runs. When false, Removed holds none of them.
	RemovedKnown bool
	// ConfigLinks are the links in the config tree that lead to no file in it. The update leaves them out too.
	ConfigLinks []string
}

// FindAddedFiles lists the files added to the server in dataDir, whose installed mods are mods.
// The build it runs is read from cacheRoot to tell the game's own files apart.
func FindAddedFiles(dataDir, cacheRoot string, mods []store.InstanceMod) (AddedFiles, error) {
	managed, manifests, err := placedFiles(mods)
	if err != nil {
		return AddedFiles{}, err
	}
	live, err := os.OpenRoot(ServerDir(dataDir))
	if err != nil {
		return AddedFiles{}, fmt.Errorf("open server directory: %w", err)
	}
	defer func() { _ = live.Close() }()
	build := openInstalledBuild(dataDir, cacheRoot)
	if build != nil {
		defer func() { _ = build.Close() }()
	}

	var kept, removed []string
	err = fs.WalkDir(live.FS(), ".", func(rel string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case bootLeftover(rel), rel == ConfigDir, rel == "steamapps":
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		case d.IsDir(), managed[rel], isRootConfig(rel, d):
			return nil
		case carries(rel) && d.Type().IsRegular():
			kept = append(kept, rel)
		case carries(rel), build != nil && !holds(build, rel):
			removed = append(removed, rel)
		}
		return nil
	})
	if err != nil {
		return AddedFiles{}, fmt.Errorf("list server files: %w", err)
	}
	links, err := lostConfigLinks(dataDir)
	if err != nil {
		return AddedFiles{}, err
	}
	return AddedFiles{
		Kept: groupAdded(kept, manifests), Removed: groupAdded(removed, manifests), RemovedKnown: build != nil,
		ConfigLinks: links,
	}, nil
}

// placedFiles reads the manifests of mods: the paths they placed in the server folder, and all of each mod's by its
// name.
func placedFiles(mods []store.InstanceMod) (inServer map[string]bool, byMod map[string][]string, err error) {
	inServer, byMod = map[string]bool{}, make(map[string][]string, len(mods))
	for i := range mods {
		var manifest []installer.ManifestEntry
		if err := json.Unmarshal([]byte(mods[i].FileManifest), &manifest); err != nil {
			return nil, nil, fmt.Errorf("decode the manifest of %s: %w", mods[i].FullName, err)
		}
		placed, _ := installer.Split(manifest)
		for _, e := range placed {
			inServer[e.Path] = true
		}
		byMod[mods[i].FullName] = installer.Paths(manifest)
	}
	return inServer, byMod, nil
}

// ConfigLinks lists the links in the config tree of the server in dataDir, slash-separated and relative to the config
// directory. A server without that directory has none.
func ConfigLinks(dataDir string) ([]string, error) {
	root, err := OpenConfigDir(dataDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	return linksIn(root)
}

// linksIn lists the links of the config tree root, slash-separated.
func linksIn(root *os.Root) ([]string, error) {
	var links []string
	err := fs.WalkDir(root.FS(), ".", func(rel string, d fs.DirEntry, err error) error {
		if err == nil && d.Type()&fs.ModeSymlink != 0 {
			links = append(links, rel)
		}
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("list the links among the configs: %w", err)
	}
	return links, nil
}

// lostConfigLinks lists the links in the config tree of the server in dataDir that lead to no file in it, relative to
// the server folder. It reads the tree SaveUpdateConfigs copies.
func lostConfigLinks(dataDir string) ([]string, error) {
	root, err := openUserTree(dataDir, ConfigDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	links, err := linksIn(root)
	if err != nil {
		return nil, err
	}
	var lost []string
	for _, link := range links {
		if !installer.LinksToFile(root, link) {
			lost = append(lost, ConfigDir+"/"+link)
		}
	}
	return lost, nil
}

// openInstalledBuild opens the cached copy of the build the server runs, nil when that build is
// unknown or no longer cached. The caller closes it.
func openInstalledBuild(dataDir, cacheRoot string) *os.Root {
	id, err := InstalledBuildID(dataDir)
	if err != nil || !BuildCached(cacheRoot, id) {
		return nil
	}
	root, err := os.OpenRoot(filepath.Join(cacheRoot, id))
	if err != nil {
		return nil
	}
	return root
}

// holds reports whether root has an entry at the slash-separated path rel. One it cannot inspect
// counts as held, so it is not reported as added.
func holds(root *os.Root, rel string) bool {
	_, err := root.Lstat(filepath.FromSlash(rel))
	return !errors.Is(err, fs.ErrNotExist)
}

// isRootConfig reports whether rel is a config file at the server root, which every update keeps.
func isRootConfig(rel string, d fs.DirEntry) bool {
	return !strings.Contains(rel, "/") && d.Type().IsRegular() && strings.Contains(rel, ".cfg")
}

// groupKey names a group while its files are gathered.
type groupKey struct {
	kind AddedKind
	name string
}

// groupAdded groups files by what they look like. manifests maps each installed package to the
// paths its manifest placed. The loader comes first, then added mods, installed mods' files and
// the rest, each by name.
func groupAdded(files []string, manifests map[string][]string) []AddedGroup {
	folders := map[string][]string{}
	for _, f := range files {
		name := addedUnit(f)
		folders[name] = append(folders[name], f)
	}
	libraries := looseLibraries(folders)
	owners := aliasOwners(manifests)
	grouped := map[groupKey][]string{}
	for unit, members := range folders {
		if lib := ownLibrary(unit, libraries); lib != "" {
			unit = lib
		}
		key := classifyUnit(unit, members, libraries, owners, manifests)
		grouped[key] = append(grouped[key], members...)
	}
	out := make([]AddedGroup, 0, len(grouped))
	for key, members := range grouped {
		slices.Sort(members)
		out = append(out, AddedGroup{Kind: key.kind, Name: key.name, Files: members})
	}
	order := []AddedKind{AddedLoader, AddedMod, AddedModFiles, AddedOther}
	slices.SortFunc(out, func(a, b AddedGroup) int {
		return cmp.Or(cmp.Compare(slices.Index(order, a.Kind), slices.Index(order, b.Kind)),
			strings.Compare(a.Name, b.Name))
	})
	return out
}

// addedUnit is the path of the file or folder rel belongs to as one thing: the entry directly
// under plugins, patchers or BepInEx, or at the server root.
func addedUnit(rel string) string {
	depth := 1
	parts := strings.Split(rel, "/")
	if parts[0] == "BepInEx" && len(parts) > 1 {
		depth = 2
		if (parts[1] == "plugins" || parts[1] == "patchers") && len(parts) > 2 {
			depth = 3
		}
	}
	return strings.Join(parts[:min(depth, len(parts))], "/")
}

// looseLibraries are the units that are a library on their own, outside any mod folder.
func looseLibraries(units map[string][]string) map[string]bool {
	libs := map[string]bool{}
	for unit, members := range units {
		if members[0] == unit && isLibrary(unit) && strings.HasPrefix(unit, "BepInEx/") {
			libs[unit] = true
		}
	}
	return libs
}

// ownLibrary is the loose library that a file beside it, such as Mod.pdb or Mod.English.json,
// is named after, "" when there is none.
func ownLibrary(unit string, libraries map[string]bool) string {
	for stem := unit; ; {
		cut := strings.LastIndex(stem, ".")
		if cut <= strings.LastIndex(stem, "/") {
			return ""
		}
		stem = stem[:cut]
		if libraries[stem+".dll"] {
			return stem + ".dll"
		}
	}
}

func isLibrary(name string) bool { return strings.EqualFold(path.Ext(name), ".dll") }

// classifyUnit decides what unit, holding members, looks like. A unit with a library in it is
// an installed mod's only when the names match outright, since a similar name is as likely to be
// another mod; data is matched to an installed mod by a similar name too.
func classifyUnit(
	unit string, members []string, libraries map[string]bool, owners map[string]string, manifests map[string][]string,
) groupKey {
	if unit == "BepInEx/core" || (unit != "BepInEx" && !strings.HasPrefix(unit, "BepInEx/") && carries(members[0])) {
		return groupKey{kind: AddedLoader}
	}
	name := path.Base(unit)
	if !strings.HasPrefix(unit, "BepInEx/") {
		return groupKey{AddedOther, name}
	}
	if stem := strings.TrimSuffix(name, path.Ext(name)); stem != "" && (members[0] == unit || libraries[unit]) {
		name = stem
	}
	hasLibrary := libraries[unit] || slices.ContainsFunc(members, isLibrary)
	if _, installed := manifests[name]; installed {
		return groupKey{AddedModFiles, name}
	}
	if owner := similarMod(name, owners, !hasLibrary); owner != "" {
		return groupKey{AddedModFiles, owner}
	}
	if hasLibrary {
		return groupKey{AddedMod, name}
	}
	return groupKey{AddedOther, name}
}

// minSimilarName is the shortest name that may match as part of a longer one.
const minSimilarName = 5

// similarMod is the installed package name belongs to, "" when none or several do. name matches
// one of owners' aliases outright, with or without an author before its first dash; when partial
// is set, also when one name contains the other.
func similarMod(name string, owners map[string]string, partial bool) string {
	_, own, _ := strings.Cut(name, "-")
	keys := []string{normalisePluginName(name), normalisePluginName(own)}
	for _, key := range keys {
		if owner := owners[key]; key != "" && owner != "" {
			return owner
		}
	}
	if !partial {
		return ""
	}
	found := ""
	for alias, owner := range owners {
		if owner == "" || owner == found ||
			!slices.ContainsFunc(keys, func(key string) bool { return overlap(key, alias) }) {
			continue
		}
		if found != "" {
			return ""
		}
		found = owner
	}
	return found
}

// overlap reports whether one name is part of the other and long enough to mean something.
func overlap(a, b string) bool {
	return min(len(a), len(b)) >= minSimilarName && (strings.Contains(a, b) || strings.Contains(b, a))
}
