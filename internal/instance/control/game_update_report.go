package control

import (
	"fmt"
	"strings"

	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/mods/semver"
	"github.com/valminhq/valmin/internal/store"
)

// gameChange is the game build a server ran and the one an update gives it. from has no build id when the
// one it ran is not known.
type gameChange struct{ from, to store.GameBuild }

// reinstalls reports whether the update installs the build the server already ran.
func (c *gameChange) reinstalls() bool { return c.from.BuildID == c.to.BuildID }

// goesBack reports whether the update installs an older game, by build number when the versions do not tell.
func (c *gameChange) goesBack() bool {
	if c.from.BuildID == "" {
		return false
	}
	from, fromKnown := semver.ParseVersion(c.from.GameVersion)
	to, toKnown := semver.ParseVersion(c.to.GameVersion)
	if order := semver.Compare(to, from); fromKnown && toKnown && order != 0 {
		return order < 0
	}
	return instance.BuildLess(c.to.BuildID, c.from.BuildID)
}

// setupName names the setup saved before the change, with the game's version where it is known.
func (c *gameChange) setupName() string {
	version := c.to.GameVersion
	switch {
	case c.reinstalls() && version == "":
		return "Before reinstalling the game"
	case c.reinstalls():
		return "Before reinstalling game " + version
	case version == "":
		return "Before updating the game"
	case c.goesBack():
		return "Before going back to game " + version
	default:
		return "Before updating to game " + version
	}
}

// String says what changed, by build number when the versions do not tell the two apart.
func (c *gameChange) String() string {
	from, to := c.from.GameVersion, c.to.GameVersion
	unknown := c.from.BuildID == ""
	if to == "" || (!unknown && !c.reinstalls() && (from == "" || from == to)) {
		from, to = "build "+c.from.BuildID, "build "+c.to.BuildID
	}
	switch {
	case unknown:
		return "Game updated to " + to
	case c.reinstalls():
		return "Game reinstalled: " + to
	default:
		return fmt.Sprintf("Game updated from %s to %s", from, to)
	}
}

// report is the update's result: what changed, which version holds the server as it was, and what could not
// be saved or deleted. gameLeft reports that the replaced game's folder is still on disk.
func (r *gameUpdateRun) report(gameLeft bool) string {
	parts := []string{r.change.String()}
	switch {
	case r.unsaved != nil:
		parts = append(parts, "No version was saved: "+r.unsaved.Error())
		if r.world != nil {
			parts = append(parts, "The world backup was taken")
		}
	case r.version.finish != nil:
		parts = append(parts, "Saved first: “"+r.version.name+"”")
	case r.version.name != "":
		parts = append(parts, "The server was already saved as “"+r.version.name+"”")
	}
	switch {
	case gameLeft && r.lastCopy:
		parts = append(parts, "The game it replaced could not be deleted, and Valmin has no other copy of it",
			"Move or delete "+setAsideGame+" before the next update")
	case gameLeft:
		parts = append(parts, "The game it replaced could not be deleted, so delete "+setAsideGame+
			" before the next update")
	case r.lastCopy:
		parts = append(parts, "Valmin had no copy of the game it replaced, so that game is gone")
	}
	return strings.Join(parts, ". ") + "."
}
