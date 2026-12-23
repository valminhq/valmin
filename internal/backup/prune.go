package backup

import (
	"fmt"
	"os"
)

// Entry is one catalogue row prune needs to judge, decoupled from store.Backup so this
// package stays free of the store and of any transaction.
type Entry struct {
	ID string
	// Path is the archive on disk, from the catalogue row and never from a request (D13).
	Path string
	// Consistent is false for a hot copy, which is counted against its own retention floor
	// (B12).
	Consistent bool
	// Snapshot marks the archive a restore, import or update takes of the world it is about to
	// replace. Snapshots are counted apart from the operator's own archives.
	Snapshot bool
	// Pinned archives are linked to saved setups. Retention neither counts nor removes them.
	Pinned bool
	// Flagged archives hold a world the world check asked the operator to look at. Unchecked ones
	// hold a world whose files it did not read. An archive can be both.
	Flagged   bool
	Unchecked bool
	// Confirmed is when a later archive last found this one still holding its world, as the
	// catalogue read it, "" for never. A deletion applies only while the catalogue still says so.
	Confirmed string
}

// Policy is one instance's retention, in archives kept per class. Zero keeps everything in
// that class: there is no spelling of "delete them all" (02 §4.4 step 7). KeepCold also caps
// safety snapshots, counted separately from the cold archives it keeps.
type Policy struct {
	KeepCold int
	KeepHot  int
}

// Prune reports which of archives fall outside policy, newest first being kept. The caller
// passes them in catalogue order — newest first — and deletes the returned rows.
//
// Cold, hot and snapshot are counted independently. Sharing one count would let a burst of
// cheap hot copies, or the snapshots restores and updates take, evict the quiesced archives
// the operator chose to keep.
//
// Each of the cold and hot classes also keeps its LastGood archives past its limit: a world that
// broke and keeps being archived must not push out the last archive whose world passed.
func Prune(archives []Entry, policy Policy) []Entry {
	var doomed []Entry
	var cold, hot, snapshots classCount
	for _, a := range archives {
		if a.Pinned {
			continue
		}
		class, limit := &cold, policy.KeepCold
		switch {
		case a.Snapshot:
			class = &snapshots
		case !a.Consistent:
			class, limit = &hot, policy.KeepHot
		}
		lastGood := !a.Snapshot && class.good.Keeps(ResultOf(a.Flagged, a.Unchecked))
		if limit <= 0 {
			continue
		}
		if class.kept < limit {
			class.kept++
			continue
		}
		if !lastGood {
			doomed = append(doomed, a)
		}
	}
	return doomed
}

// classCount is one retention class's tally during a Prune walk.
type classCount struct {
	kept int
	good LastGood
}

// LastGood finds the archives of one retention class worth keeping past its limit: the newest one
// without a warning, and the newest whose world passed, which outlasts a run of archives nothing
// could check. The zero value is ready to use.
type LastGood struct {
	sawUnflagged, sawPassed bool
}

// Keeps reports whether the next archive, whose world check says result, is one of them. Archives
// are given newest first.
func (g *LastGood) Keeps(result CheckResult) bool {
	if result == CheckAttention {
		return false
	}
	passed := result == CheckPassed
	keeps := !g.sawUnflagged || passed && !g.sawPassed
	g.sawUnflagged = true
	g.sawPassed = g.sawPassed || passed
	return keeps
}

// Remove unlinks one pruned archive. An already-absent file is not an error: the row is what
// the caller deletes next, and refusing to remove a row because its file went first would
// leave an entry nothing can clear.
func Remove(a Entry) error {
	if err := os.Remove(a.Path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove archive %s: %w", a.ID, err)
	}
	return nil
}
