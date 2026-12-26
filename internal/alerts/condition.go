// Package alerts reports which operational conditions are true of the panel's instances right
// now. The operations inbox renders that answer; the alert rules dispatch on its edges.
//
// Evaluation is a pure function over a snapshot. Gathering it, persisting the diff and sending
// anything belong to the caller.
package alerts

import (
	"slices"
	"strconv"
	"time"

	"github.com/valminhq/valmin/internal/store"
)

// Kind is a condition kind, the same closed registry jobs.Kind and authz.Action use. The wire
// name reaches webhook payloads and the inbox, so it is a published contract and never renamed.
type Kind struct{ name string }

// String is the wire form, stored in alert_conditions.kind.
func (k Kind) String() string { return k.name }

// MarshalJSON renders the kind as its wire name.
func (k Kind) MarshalJSON() ([]byte, error) { return []byte(strconv.Quote(k.name)), nil }

var (
	// KindJobFailed is a failed job no later run of its kind has superseded.
	KindJobFailed = Kind{"job_failed"}
	// KindLowDisk is free space below the alarm floor. Host-level: every data directory shares
	// one filesystem, so a per-instance reading is the same number repeated (03 §3.4).
	KindLowDisk = Kind{"low_disk"}
	// KindStaleBackup is an enabled backup schedule not producing archives. Measured against
	// the backups, not the schedule: last_run_at advances even for a tick that skipped (12 §11).
	KindStaleBackup = Kind{"stale_backup"}
	// KindUncleanStop is a stop that did not reach the save-complete line (12 §3.4, ADR-065).
	// It clears on the next clean stop, not the next start.
	KindUncleanStop = Kind{"unclean_stop"}
	// KindRestartRequired is a change waiting for the restart that applies it (ADR-012, B11).
	KindRestartRequired = Kind{"restart_required"}
	// KindUpdateAvailable is an installed game build behind the observed public branch.
	KindUpdateAvailable = Kind{"update_available"}
	// KindInstanceError is an instance parked in `error`. It outlives the job that caused it,
	// which retention eventually prunes.
	KindInstanceError = Kind{"instance_error"}
	// KindCrashLoop is repeated unexpected stops in a window. Counted from recorded incidents
	// because a server that crashes and restarts between scans is never observed down.
	KindCrashLoop = Kind{"crash_loop"}
	// KindJobStuck is a job running longer than its threshold. It reports only; the lease is
	// the engine's business (12 §6).
	KindJobStuck = Kind{"job_stuck"}
	// KindBackupAttention is a server with an archive the world check flagged and no later one
	// cleared, as store.FlaggedLatest decides. Acknowledging or deleting that archive clears it too.
	KindBackupAttention = Kind{"backup_attention"}
	// KindModsFailed is a server whose latest boot could not load some of its mods. It clears on
	// the next boot that loads them all.
	KindModsFailed = Kind{"mods_failed"}
	// KindModUpdates is a server with newer versions of its mods in the catalogue. It is only
	// evaluated for servers a rule of its kind covers.
	KindModUpdates = Kind{"mod_updates"}
	// KindSaveOverdue is a running server that has stopped finishing world saves. It clears on the
	// next finished save, or once the server stops or starts again.
	KindSaveOverdue = Kind{"save_overdue"}
	// KindWorldNotLoaded is a server that started a new world although it had a saved one. It clears once
	// another world takes that one's place or someone keeps the new one, not on the next start, which loads
	// the new world without trouble. It is not reported for a copy made to test an update.
	KindWorldNotLoaded = Kind{store.ConditionWorldNotLoaded}
)

// Event kinds are one-off events a rule can route rather than conditions a scan evaluates. They
// have no open or resolved edge, and reach only the destinations of a matching rule.
var (
	// KindPowerCut is a planned power cut close enough that every running server is about to
	// stop. Host-level.
	KindPowerCut = Kind{"power_cut"}
	// KindSignInsBlocked is an account whose sign-ins were refused after too many failures
	// from anywhere. Host-level.
	KindSignInsBlocked = Kind{"sign_ins_blocked"}
	// KindServerStarted is a start or restart that left the server running.
	KindServerStarted = Kind{"server_started"}
	// KindServerStopped is a stop the panel made, by hand, by auto-stop or for a power cut. A
	// server that stops on its own is instance_down instead.
	KindServerStopped = Kind{"server_stopped"}
	// KindInstanceDown is a server that stopped or restarted on its own.
	KindInstanceDown = Kind{"instance_down"}
	// KindGameUpdated is a game update, or tested updates, applied to a server.
	KindGameUpdated = Kind{"game_updated"}
	// KindUpdateTestFinished is an update test on a copy of a server that ended, passed or not.
	KindUpdateTestFinished = Kind{"update_test_finished"}
	// KindBackupFailed is a backup job that failed, each time one does.
	KindBackupFailed = Kind{"backup_failed"}
	// KindNewGameBuild is a public game build the panel has not seen before. Host-level.
	KindNewGameBuild = Kind{"new_game_build"}
)

// Game event kinds are events ValminEye reports from inside the game. A rule renders them through
// its template.
var (
	KindPlayerJoined     = Kind{"player_joined"}
	KindPlayerLeft       = Kind{"player_left"}
	KindBossDefeated     = Kind{"boss_defeated"}
	KindBossFightStarted = Kind{"boss_fight_started"}
	KindBossFightEnded   = Kind{"boss_fight_ended"}
	KindRaidStarted      = Kind{"raid_started"}
	KindRaidEnded        = Kind{"raid_ended"}
)

var all = []Kind{
	KindJobFailed, KindLowDisk, KindStaleBackup, KindUncleanStop, KindRestartRequired,
	KindUpdateAvailable, KindInstanceError, KindCrashLoop, KindJobStuck, KindBackupAttention,
	KindModsFailed, KindModUpdates, KindSaveOverdue, KindWorldNotLoaded,
}

var gameEvents = []Kind{
	KindPlayerJoined, KindPlayerLeft, KindBossDefeated, KindBossFightStarted, KindBossFightEnded,
	KindRaidStarted, KindRaidEnded,
}

var events = slices.Concat(
	[]Kind{
		KindPowerCut, KindSignInsBlocked, KindServerStarted, KindServerStopped, KindInstanceDown,
		KindGameUpdated, KindUpdateTestFinished, KindBackupFailed, KindNewGameBuild,
	}, gameEvents)

// ParseKind resolves a condition or event kind name to its constant. An unresolved name is the
// caller's cue to answer 422.
func ParseKind(name string) (Kind, bool) {
	for _, k := range RuleKinds() {
		if k.name == name {
			return k, true
		}
	}
	return Kind{}, false
}

// Kinds returns every condition kind.
func Kinds() []Kind { return append([]Kind(nil), all...) }

// RuleKinds returns every kind a rule can route: the conditions, then the one-off events.
func RuleKinds() []Kind { return slices.Concat(all, events) }

// HostWide reports whether k never concerns one server, so a rule for it cannot name one.
func HostWide(k Kind) bool {
	return k == KindLowDisk || k == KindPowerCut || k == KindSignInsBlocked || k == KindNewGameBuild
}

// Condition is one thing currently believed true. InstanceID is empty for a host-level
// condition.
type Condition struct {
	Kind       Kind
	InstanceID string
	// Detail is the kind's own fields, rendered into notifications and the inbox row. Nothing
	// branches on it.
	Detail map[string]string
}

// The keys of Condition.Detail. Open conditions are stored with their detail, so a key is
// never renamed.
const (
	DetailFree      = "Free"
	DetailAlarm     = "Alarm"
	DetailInstalled = "Installed"
	DetailAvailable = "Available"
	DetailStops     = "Stops"
	DetailWindow    = "Window"
	DetailJob       = "Job"
	DetailReason    = "Reason"
	DetailEvery     = "Every"
	DetailLast      = "Last"
	DetailRunning   = "Running"
	DetailBackup    = "Backup"
	DetailMods      = "Mods"
	DetailCount     = "Count"
	DetailMemLimit  = "MemLimitMB"
	DetailStarted   = "Started"
	DetailSince     = "Since"
)

// Params are a kind's thresholds. Zero fields read as the defaults, so a rule written before a
// threshold existed keeps working. The wire form belongs to the API, not to this struct.
type Params struct {
	// CrashCount is how many unexpected stops inside CrashWindow make a crash loop.
	CrashCount  int
	CrashWindow time.Duration
	// StuckAfter is how long a job may run before the panel reports it.
	StuckAfter time.Duration
	// StaleFactor multiplies a backup schedule's interval to get the age at which its archives
	// are stale. Above 1, so one missed run is not an incident.
	StaleFactor float64
}

// Defaults fills every unset field, chosen to stay quiet on a healthy panel.
func (p Params) Defaults() Params {
	if p.CrashCount <= 0 {
		p.CrashCount = 3
	}
	if p.CrashWindow <= 0 {
		p.CrashWindow = 30 * time.Minute
	}
	if p.StuckAfter <= 0 {
		p.StuckAfter = time.Hour
	}
	if p.StaleFactor <= 1 {
		p.StaleFactor = 2
	}
	return p
}

// Resolver answers which thresholds apply to one instance's copy of one kind, so a noisy server
// can be tuned alone. Returning the zero Params means the defaults.
type Resolver func(kind Kind, instanceID string) Params

// IncidentRetention is how long an observed incident counts towards crash-loop and error
// conditions.
const IncidentRetention = 24 * time.Hour
