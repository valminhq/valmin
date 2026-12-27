package manager

import "github.com/valminhq/valmin/internal/mods/installer"

// PackageRequest is a package selection passed to domain mod operations.
type PackageRequest struct {
	FullName string `json:"full_name"`
	Version  string `json:"version"`
	Source   string `json:"source"`
}

// UpdateTarget records the version confirmed for a mod update.
type UpdateTarget struct {
	FullName    string `json:"full_name"`
	Source      string `json:"source"`
	FromVersion string `json:"from_version,omitempty"`
	Version     string `json:"version"`
}

// InstallPayload is the persisted argument of a mod installation job.
type InstallPayload struct {
	StagingDir string         `json:"staging_dir"`
	FullName   string         `json:"full_name"`
	Version    string         `json:"version"`
	Source     string         `json:"source"`
	Updates    []UpdateTarget `json:"updates,omitempty"`
	Backup     bool           `json:"backup,omitempty"`
	Minimum    bool           `json:"minimum,omitempty"`
	// SetupSaved says the setup before this update was already saved, by the game update it was
	// tested with, so the update saves only the world.
	SetupSaved bool `json:"setup_saved,omitempty"`
	// Unowned is the operator's answer for files no installed mod owns that the install would
	// overwrite. Empty refuses the install and lists them.
	Unowned installer.Unowned `json:"unowned,omitempty"`
}

// UninstallPayload records the complete authorized removal set.
type UninstallPayload struct {
	StagingDir string   `json:"staging_dir"`
	FullNames  []string `json:"full_names"`
	// Configs names the config files removed with the packages, with the copies kept of each.
	Configs []string `json:"configs,omitempty"`
}

// TogglePayload records the requested package state.
type TogglePayload struct {
	FullName string `json:"full_name"`
	Enable   bool   `json:"enable"`
}
