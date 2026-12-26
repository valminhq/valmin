package instance

import (
	"encoding/json"
	"slices"
	"time"

	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/store"
)

const (
	// RestartStopped is the checkpoint of a restart that has stopped the server.
	RestartStopped = "stopped"
	// RestartStoppedForMods is the checkpoint of a restart that only stops the server, leaving the
	// start to the mod queue. It succeeds without having started anything.
	RestartStoppedForMods = "stopped_for_mods"
	// ChangeHistoryAge is how far back a config save still explains a start, as long as jobs are
	// kept by default.
	ChangeHistoryAge = 30 * 24 * time.Hour
)

// startKinds are the jobs that start a server, and changeKinds those that change what it runs.
var (
	startKinds  = []string{jobs.KindStart.String(), jobs.KindRestart.String()}
	changeKinds = []string{
		jobs.KindModInstall.String(), jobs.KindModUninstall.String(), jobs.KindModToggle.String(),
		jobs.KindGameUpdate.String(), jobs.KindSetupRestore.String(),
	}
)

// worldKinds are the jobs that change a server's world and nothing else.
var worldKinds = []string{
	jobs.KindRestore.String(), jobs.KindWorldImport.String(), jobs.KindWorldDelete.String(),
	jobs.KindWorldTool.String(),
}

// StartHistoryKinds lists the job kinds BootTime, ChangesBeforeStart and StartFailed read.
func StartHistoryKinds() []string {
	return slices.Concat(startKinds, changeKinds, []string{jobs.KindStop.String()})
}

// RollbackHistoryKinds lists the job kinds StandingRollback reads.
func RollbackHistoryKinds() []string {
	return slices.Concat(StartHistoryKinds(), worldKinds)
}

// StartChanges is what changed on a server before one of its starts.
type StartChanges struct {
	// Jobs are the mod changes, game updates and setup restores, newest first.
	Jobs []store.Job
	// Configs are the config files saved in the panel, each by its newest save, newest first.
	Configs []store.ConfigRevision
	// StartedSince is whether the server had started successfully with these changes before.
	StartedSince bool
	// ChangedAfter is whether something changed after the start.
	ChangedAfter bool
	// history and edits are what the changes were read from, newest first.
	history []store.Job
	edits   []store.ConfigRevision
	// since is when the successful start before the changes finished, zero without one. oldest and
	// newest are when the first and the last change were made.
	since, oldest, newest time.Time
	// known is when the record of changes begins.
	known time.Time
}

// BootTime is when the server's last start began: when its container started, or when the job was
// created for a start that failed before that. A restart that failed to stop the server started
// nothing. history holds the server's jobs of StartHistoryKinds, newest first.
func BootTime(history []store.Job, containerStarted time.Time) time.Time {
	i := slices.IndexFunc(history, func(j store.Job) bool { return slices.Contains(startKinds, j.Kind) })
	if i < 0 {
		return containerStarted
	}
	j := &history[i]
	neverStopped := j.Kind == jobs.KindRestart.String() && j.Checkpoint == nil
	if j.Status != jobs.StatusFailed || neverStopped || j.CreatedAt.Before(containerStarted) {
		return containerStarted
	}
	return j.CreatedAt
}

// ChangesBeforeStart finds what changed before the start that began at boot: the newest change
// before it and every one back to the successful start before that change. history holds the
// server's jobs of StartHistoryKinds and edits its config saves, both newest first. It returns nil
// when no change is on record.
func ChangesBeforeStart(history []store.Job, edits []store.ConfigRevision, boot time.Time) *StartChanges {
	newest, after := newestChange(history, edits, boot)
	c := &StartChanges{ChangedAfter: after, history: history, edits: edits, newest: newest}
	if newest.IsZero() {
		if after {
			return c
		}
		return nil
	}
	c.since, c.StartedSince = startBefore(history, newest, boot)
	c.known = boot.Add(-ChangeHistoryAge)
	if n := len(history); n > 0 && history[n-1].CreatedAt.After(c.known) {
		c.known = history[n-1].CreatedAt
	}
	// within reports whether a change made at a time counts, and keeps the oldest that does.
	within := func(at time.Time) bool {
		if at.Before(c.since) || at.After(boot) {
			return false
		}
		if c.oldest.IsZero() || at.Before(c.oldest) {
			c.oldest = at
		}
		return true
	}
	for i := range history {
		if at, ok := changedAt(&history[i]); ok && within(at) {
			c.Jobs = append(c.Jobs, history[i])
		}
	}
	for i := range edits {
		listed := slices.ContainsFunc(c.Configs, func(r store.ConfigRevision) bool { return r.File == edits[i].File })
		if within(edits[i].CreatedAt) && !listed {
			c.Configs = append(c.Configs, edits[i])
		}
	}
	return c
}

// newestChange is when the newest change up to boot was made, zero without one, and whether anything
// changed after boot.
func newestChange(history []store.Job, edits []store.ConfigRevision, boot time.Time) (newest time.Time, after bool) {
	note := func(at time.Time) {
		switch {
		case at.After(boot):
			after = true
		case at.After(newest):
			newest = at
		}
	}
	for i := range history {
		if at, ok := changedAt(&history[i]); ok {
			note(at)
		}
	}
	for i := range edits {
		note(edits[i].CreatedAt)
	}
	return newest, after
}

// startBefore is when the last successful start before change finished, zero without one, and
// whether the server also started successfully between change and boot.
func startBefore(history []store.Job, change, boot time.Time) (since time.Time, again bool) {
	for i := range history {
		at, ok := startedAt(&history[i])
		switch {
		case !ok || !at.Before(boot):
		case at.After(change):
			again = true
		case at.After(since):
			since = at
		}
	}
	return since, again
}

// UndoVersion is the version of the server from before the changes. When none was saved then it is
// the oldest one saved between them, and partial is true: rolling back to it keeps the changes
// before it. It is nil when there is neither, when the last change was going back to it, and when only the
// game changed, which going back to a version leaves as it is.
func (c *StartChanges) UndoVersion(versions []store.SavedSetup) (undo *store.SavedSetup, partial bool) {
	var before, between *store.SavedSetup
	var beforeAt, betweenAt time.Time
	for i := range versions {
		v := &versions[i]
		at := c.stateTime(v)
		switch {
		case !at.Before(c.newest) || at.Before(c.since) && c.changedBetween(at):
		case at.After(c.oldest):
			if between == nil || at.Before(betweenAt) {
				between, betweenAt = v, at
			}
		case before == nil || at.After(beforeAt):
			before, beforeAt = v, at
		}
	}
	undo, partial = before, false
	if before == nil {
		undo, partial = between, between != nil
	}
	if undo == nil || c.wentBackTo(undo.ID) || c.onlyGameChanged() {
		return nil, false
	}
	return undo, partial
}

// onlyGameChanged reports whether every change is a game update.
func (c *StartChanges) onlyGameChanged() bool {
	return len(c.Configs) == 0 && !slices.ContainsFunc(c.Jobs, func(j store.Job) bool {
		return j.Kind != jobs.KindGameUpdate.String()
	})
}

// changedBetween reports whether something changed between at and the start before the changes, or
// may have, because at is older than the record.
func (c *StartChanges) changedBetween(at time.Time) bool {
	if at.Before(c.known) {
		return true
	}
	between := func(changed time.Time) bool { return !changed.Before(at) && changed.Before(c.since) }
	return slices.ContainsFunc(c.history, func(j store.Job) bool {
		changed, ok := changedAt(&j)
		return ok && between(changed)
	}) || slices.ContainsFunc(c.edits, func(r store.ConfigRevision) bool { return between(r.CreatedAt) })
}

// stateTime is when the server was as v holds it. The panel saves an automatic version during the job
// that made it, or as that job finishes, of the state that job found.
func (c *StartChanges) stateTime(v *store.SavedSetup) time.Time {
	if !v.Automatic {
		return v.CreatedAt
	}
	for i := range c.history {
		j := &c.history[i]
		if !j.CreatedAt.After(v.CreatedAt) {
			return j.CreatedAt
		}
	}
	return v.CreatedAt
}

// wentBackTo reports whether the newest change was a restore of the version id with its mods and configs.
func (c *StartChanges) wentBackTo(id string) bool {
	if len(c.Jobs) == 0 || c.Jobs[0].Kind != jobs.KindSetupRestore.String() {
		return false
	}
	if at, _ := changedAt(&c.Jobs[0]); at.Before(c.newest) {
		return false
	}
	var payload struct {
		SetupID     string `json:"setup_id"`
		KeepMods    bool   `json:"keep_mods"`
		KeepConfigs bool   `json:"keep_configs"`
	}
	return json.Unmarshal([]byte(c.Jobs[0].Payload), &payload) == nil && payload.SetupID == id &&
		!payload.KeepMods && !payload.KeepConfigs
}

// StartFailed reports whether the newest start, restart or stop in history, newest first, is a
// start that failed.
func StartFailed(history []store.Job) bool {
	for i := range history {
		j := &history[i]
		if slices.Contains(startKinds, j.Kind) {
			return j.Status == jobs.StatusFailed
		}
		if j.Kind == jobs.KindStop.String() {
			return false
		}
	}
	return false
}

// StandingRollback finds the restore jobID, which has recorded its version, in history, the server's jobs of
// RollbackHistoryKinds newest first, and reports whether the newest start since then failed. The restore is nil when
// history no longer holds it and when a later job changed the server. One that worked on the world counts as a change
// even when it failed, since it can have changed something by then.
func StandingRollback(history []store.Job, jobID string) (restore *store.Job, startFailed bool) {
	for i := range history {
		j := &history[i]
		if j.ID == jobID && j.FinishedAt != nil {
			return j, StartFailed(history[:i])
		}
		_, changed := changedAt(j)
		if changed || slices.Contains(worldKinds, j.Kind) && j.Status != jobs.StatusCancelled {
			return nil, false
		}
	}
	return nil, false
}

// startedAt is when j started the server, if it did.
func startedAt(j *store.Job) (time.Time, bool) {
	if j.Checkpoint != nil && *j.Checkpoint == RestartStoppedForMods {
		return time.Time{}, false
	}
	return succeededAt(j, startKinds)
}

// changedAt is when j changed what the server runs, if it did. An install that found nothing to do
// succeeds without a checkpoint.
func changedAt(j *store.Job) (time.Time, bool) {
	if j.Kind == jobs.KindModInstall.String() && j.Checkpoint == nil {
		return time.Time{}, false
	}
	return succeededAt(j, changeKinds)
}

// succeededAt is when j finished, if it is of one of kinds and succeeded.
func succeededAt(j *store.Job, kinds []string) (time.Time, bool) {
	if j.Status != jobs.StatusSucceeded || j.FinishedAt == nil || !slices.Contains(kinds, j.Kind) {
		return time.Time{}, false
	}
	return *j.FinishedAt, true
}
