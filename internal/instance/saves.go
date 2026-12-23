package instance

import (
	"strconv"
	"time"

	"github.com/valminhq/valmin/internal/runtime"
)

// statusInterval is how often the game logs the status line behind EventConnections.
const statusInterval = 10 * time.Minute

// missedSaves is how many world saves in a row a server may miss before its saves are overdue.
const missedSaves = 2

// saveSettle is how long a log stream must have been open before what it says about saves counts:
// a stream opened after a daemon restart reads the whole boot again first.
const saveSettle = time.Minute

// SaveHealth is whether a server keeps saving its world.
type SaveHealth int

const (
	// SavesUnknown is a server whose log is not being read, or not yet read up to date.
	SavesUnknown SaveHealth = iota
	// SavesOnTime is a server that has not missed enough saves to say anything.
	SavesOnTime
	// SavesOverdue is a server that finished no save while it should have made missedSaves.
	SavesOverdue
)

// Saves reports whether the server p describes keeps saving its world. It counts the game's own
// status lines rather than the clock, so a suspended host or a hung server is not a missed save.
func (p *Pulse) Saves(now time.Time) SaveHealth {
	if p.Open.IsZero() || now.Sub(p.Open) < saveSettle {
		return SavesUnknown
	}
	if p.BeatsSinceSave >= overdueBeats(p.SaveInterval) {
		return SavesOverdue
	}
	return SavesOnTime
}

// overdueBeats is how many status lines without a finished save make a server's saves overdue. The
// first can come right after a save, so one more is asked for than the missed saves span.
func overdueBeats(interval time.Duration) int {
	span := missedSaves * interval
	return int((span+statusInterval-1)/statusInterval) + 1
}

// saveInterval is how often c's server saves its world, from the -saveinterval in its own argv or
// the game's default without one. A value that is not a positive number of seconds counts as the
// default, and of several the longest counts.
func saveInterval(c *runtime.Container) time.Duration {
	var longest time.Duration
	for i, arg := range c.Spec.Cmd {
		if arg != "-saveinterval" {
			continue
		}
		seconds := int64(Saves.SaveIntervalSeconds)
		if i+1 < len(c.Spec.Cmd) {
			if n, err := strconv.ParseInt(c.Spec.Cmd[i+1], 10, 32); err == nil && n > 0 {
				seconds = n
			}
		}
		longest = max(longest, time.Duration(seconds)*time.Second)
	}
	if longest == 0 {
		return time.Duration(Saves.SaveIntervalSeconds) * time.Second
	}
	return longest
}
