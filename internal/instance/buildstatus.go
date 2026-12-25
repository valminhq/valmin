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
	// Available is whether Head would replace Installed, nil when either is unknown. A skipped Head is not
	// available.
	Available *bool
	// Skipped is whether the server skips the update: Head would replace Installed and is a build it leaves
	// alone or, when Head is unknown, it skips a build newer than Installed that Head may be.
	Skipped bool
	// Older is whether Head, skipped or not, would replace Installed with an older build, nil when either is
	// unknown. An older build may not load the world the installed one saved.
	Older *bool
}

// ObserveBuild compares the build inst runs with observed, the last successful update check, or nil when there
// has been none, for a server that skips skips.
func ObserveBuild(inst *store.Instance, observed *PublicBuild, skips store.UpdateSkips) BuildStatus {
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
	if observed != nil && KnownBuildID(observed.BuildID) && !observed.ObservedAt.IsZero() {
		s.Observed = observed
		if head := observed.BranchBuilds()[inst.GameBranch]; KnownBuildID(head) {
			s.Head = head
		}
	}
	switch {
	case s.Head == "":
		s.Skipped = skips.BuildAfter(s.Installed)
	case s.Installed != "":
		replaces := updateAvailable(s.Installed, s.Head, sameBranch)
		older := replaces && BuildLess(s.Head, s.Installed)
		s.Skipped = replaces && skips.Build(s.Head)
		available := replaces && !s.Skipped
		s.Available, s.Older = &available, &older
	}
	return s
}

// updateAvailable reports whether head would replace installed. On the instance's own branch
// only a newer head counts; from another or an unknown branch, any difference does.
func updateAvailable(installed, head string, sameBranch bool) bool {
	if !sameBranch {
		return installed != head
	}
	return BuildLess(installed, head)
}

// BuildLess reports whether a is an older build than b. Steam's build ids are numbers that grow,
// and both must be known ones.
func BuildLess(a, b string) bool {
	x, _ := strconv.ParseUint(a, 10, 64)
	y, _ := strconv.ParseUint(b, 10, 64)
	return x < y
}

// KnownBuildID reports whether id is a real Steam build id rather than a placeholder or alias.
func KnownBuildID(id string) bool {
	n, err := strconv.ParseUint(id, 10, 64)
	return err == nil && n > 0
}
