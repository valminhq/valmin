package backup

import (
	"fmt"
	"os"
	"time"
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
	// Pinned archives are linked to saved setups, kept by the operator or being uploaded. Retention
	// neither counts nor removes them.
	Pinned bool
	// At is when the archive was last known to hold the world, which places it in a day and a week.
	At time.Time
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
//
// KeepDaily and KeepWeekly also keep one cold archive for each of that many earlier days and
// weeks that have one. Zero turns either off.
type Policy struct {
	KeepCold   int
	KeepHot    int
	KeepDaily  int
	KeepWeekly int
}

// Prune reports which of archives fall outside policy, newest first being kept. The caller
// passes them in catalogue order — newest first — and deletes the returned rows.
//
// Cold, hot and snapshot are counted independently. Sharing one count would let a burst of
// cheap hot copies, or the snapshots restores and updates take, evict the quiesced archives
// the operator chose to keep.
//
// Each of the cold and hot classes also keeps its LastGood archives past its limit: a world that
// broke and keeps being archived must not push out the last archive whose world passed. The cold
// class also keeps the archives that stand for the policy's days and weeks.
func Prune(archives []Entry, policy Policy) []Entry {
	var doomed []Entry
	var cold, hot, snapshots classCount
	days := calendarTier{limit: policy.KeepDaily, period: dayOf}
	weeks := calendarTier{limit: policy.KeepWeekly, period: weekOf}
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
		spared := !a.Snapshot && class.good.Keeps(ResultOf(a.Flagged, a.Unchecked))
		if class == &cold {
			// Both are asked, since each keeps a tally of its own.
			day, week := days.keeps(&a), weeks.keeps(&a)
			spared = spared || day || week
		}
		if limit <= 0 {
			continue
		}
		if class.kept < limit {
			class.kept++
			continue
		}
		if !spared {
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

// calendarTier finds the archives that stand for the most recent calendar periods having one: the
// newest unflagged archive of each. The period of the newest archive is kept beside the limit, so
// the limit always counts periods that are over.
type calendarTier struct {
	limit int
	// period numbers the period an instant falls in, never 0.
	period func(time.Time) int
	// current is the newest archive's period, last the one most recently stood for, and kept how
	// many earlier ones are.
	current, last, kept int
}

// keeps reports whether the next archive stands for its period. Archives are given newest first.
func (t *calendarTier) keeps(a *Entry) bool {
	period := t.period(a.At.UTC())
	if t.current == 0 {
		t.current = period
	}
	if t.limit <= 0 || a.Flagged || period == t.last {
		return false
	}
	if period != t.current {
		if t.kept == t.limit {
			return false
		}
		t.kept++
	}
	t.last = period
	return true
}

// dayOf numbers the calendar day at falls on.
func dayOf(at time.Time) int { return at.Year()*1000 + at.YearDay() }

// weekOf numbers the ISO week at falls in.
func weekOf(at time.Time) int {
	year, week := at.ISOWeek()
	return year*100 + week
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
func Remove(a *Entry) error {
	if err := os.Remove(a.Path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove archive %s: %w", a.ID, err)
	}
	return nil
}
