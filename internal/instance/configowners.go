package instance

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"strings"

	modconfig "github.com/valminhq/valmin/internal/mods/config"
	"github.com/valminhq/valmin/internal/mods/fsutil"
	"github.com/valminhq/valmin/internal/mods/installer"
	"github.com/valminhq/valmin/internal/store"
)

// ConfigPlugins maps each `.cfg` file in an instance's config directory to the plugin its header
// names. A server with no config directory has none; anything that is not a regular file is
// left out.
func ConfigPlugins(dataDir string) (map[string]string, error) {
	root, err := OpenConfigDir(dataDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil, fmt.Errorf("list config files: %w", err)
	}
	plugins := map[string]string{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".cfg") {
			continue
		}
		raw, _, err := fsutil.ReadRegularIn(root, e.Name())
		if errors.Is(err, fsutil.ErrNotRegular) {
			continue
		}
		if err != nil {
			return nil, err
		}
		plugins[e.Name()] = modconfig.Parse(raw).Schema(e.Name()).Plugin
	}
	return plugins, nil
}

// InstalledManifests maps each installed package to its manifest paths.
func InstalledManifests(rows []store.InstanceMod) map[string][]string {
	manifests := make(map[string][]string, len(rows))
	for i := range rows {
		manifests[rows[i].FullName] = ManifestPaths(rows[i].FileManifest)
	}
	return manifests
}

// ManifestPaths is the paths of a stored file manifest. One that will not decode has none, so
// its package claims config files by name only.
func ManifestPaths(raw string) []string {
	var manifest []installer.ManifestEntry
	_ = json.Unmarshal([]byte(raw), &manifest)
	return installer.Paths(manifest)
}
