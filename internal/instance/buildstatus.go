package instance

import (
	"strconv"

	"github.com/valminhq/valmin/internal/store"
)

// BuildStatus is an instance's installed game build against the last observed head of its
// branch. A string field is empty when it is not known.
type BuildStatus struct {
	Installed string
	// Observed is the last update check, nil when there has been none with a usable build.
	Observed *PublicBuild
	// Head is the observed build of the instance's branch, empty for a branch Steam does not list.
	Head string
	// Available is whether Head would replace Installed, nil when either is unknown.
	Available *bool
}

// ObserveBuild compares the build inst runs with observed, the last successful update check,
// or nil when there has been none.
func ObserveBuild(inst *store.Instance, observed *PublicBuild) BuildStatus {
	var s BuildStatus
	// The manifest under server/ is what the instance actually runs; the column is a cache of it
	// that a recovered swap can leave stale, and legacy rows hold a cache alias rather than a
	// build id. A row with no build never finished provisioning.
	sameBranch := false
	if inst.GameBuildID != nil {
		installed, err := InstalledBuildID(inst.DataDir)
		if err != nil {
			installed = *inst.GameBuildID
		} else if branch, err := ServerBranch(ServerDir(inst.DataDir)); err == nil {
			sameBranch = branch == inst.GameBranch
		}
		if KnownBuildID(installed) {
			s.Installed = installed
		}
	}
	if observed == nil || !KnownBuildID(observed.BuildID) || observed.ObservedAt.IsZero() {
		return s
	}
	s.Observed = observed
	if head := observed.BranchBuilds()[inst.GameBranch]; KnownBuildID(head) {
		s.Head = head
		if s.Installed != "" {
			available := updateAvailable(s.Installed, head, sameBranch)
			s.Available = &available
		}
	}
	return s
}

// updateAvailable reports whether head would replace installed. On the instance's own branch
// only a newer head counts; from another or an unknown branch, any difference does.
func updateAvailable(installed, head string, sameBranch bool) bool {
	if !sameBranch {
		return installed != head
	}
	i, _ := strconv.ParseUint(installed, 10, 64)
	h, _ := strconv.ParseUint(head, 10, 64)
	return i < h
}

// KnownBuildID reports whether id is a real Steam build id rather than a placeholder or alias.
func KnownBuildID(id string) bool {
	n, err := strconv.ParseUint(id, 10, 64)
	return err == nil && n > 0
}
