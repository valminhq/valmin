// Package instance owns the lifecycle state machine, port allocation, and the
// game-specific log reader, pattern set and ring buffer.
//
// Specification: 12 §2, 14 §4, 03 §2, 03 §3.
package instance

import (
	"context"
	"database/sql"
	"fmt"
	"sort"

	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/store"
)

// State is one of 12 §2.1's eleven states. A plain string checked against the DB's CHECK
// constraint and against Edges below, rather than a closed registry like authz.Action: the
// transition table is what callers validate against.
type State string

const (
	StateCreated      State = "created"
	StateProvisioning State = "provisioning"
	StateStopped      State = "stopped"
	StateStarting     State = "starting"
	StateRunning      State = "running"
	StateStopping     State = "stopping"
	StateBackingUp    State = "backing_up"
	StateRestoring    State = "restoring"
	StateUpdating     State = "updating"
	StateDeleting     State = "deleting"
	StateError        State = "error"
)

// StopPayload is a stop job's payload: why the panel stopped the server, and the archive it may
// write once the server is down, named when the job is queued so a crash can be cleaned up.
type StopPayload struct {
	Reason      StopReason `json:"reason,omitempty"`
	ArchiveID   string     `json:"archive_id,omitempty"`
	ArchivePath string     `json:"archive_path,omitempty"`
}

// StopReason is what a stop that nobody asked for by hand was made for. Empty is a person's stop.
type StopReason string

const (
	StopNoPlayers StopReason = "no_players"
	StopPowerCut  StopReason = "power_cut"
)

// edge is one row of 12 §2.2's transition table.
type edge struct{ from, to State }

// Edges is 12 §2.2 transcribed in full, job-driven and observed rows alike, as one (from, to)
// adjacency. Flat rather than keyed by trigger: a caller about to write instances.state knows
// its trigger already, and the remaining question is whether the write is legal at all.
//
// Three edges are not in 12 §2.2's table but are required elsewhere in the pack:
//
//   - stopping -> starting, which `restart` enters, and §2.2 lists no row for.
//   - starting -> stopped, which 12 §9.2's recovery matrix requires verbatim; §2.2 gives
//     `starting` only `running` and `error`, leaving a crash mid-start unresolvable.
//   - backing_up -> running, which 12 §9.2's matrix has and §2.3 contradicts. The matrix is
//     what runs once the design and reality have diverged.
var edgeList = []edge{
	{StateCreated, StateProvisioning}, // provision claims
	{StateError, StateProvisioning},   // resumed setup retries a failed install
	{StateProvisioning, StateStopped}, // provision succeeds
	{StateProvisioning, StateError},   // provision fails or is cancelled
	{StateStopped, StateStarting},     // start claims
	{StateStopped, StateError},        // unrecoverable setup rollback
	{StateStarting, StateRunning},     // ready (12 §3.3)
	{StateStarting, StateError},       // readiness deadline, or the container exits
	{StateStarting, StateStopped},     // interrupted start, container never ran — see above
	{StateRunning, StateStopping},     // stop claims (also restart claims)
	{StateStopping, StateStarting},    // restart's internal continuation — see above
	{StateStopping, StateStopped},     // container exited
	{StateStopping, StateError},       // stop timeout exceeded
	{StateRunning, StateStopped},      // container exited on its own
	{StateRunning, StateError},        // OOM-kill, crash loop, or the container disappeared
	{StateStopped, StateRunning},      // container observed running; Docker wins
	{StateStopped, StateBackingUp},    // backup claims
	{StateStopped, StateRestoring},    // restore claims
	{StateStopped, StateUpdating},     // game_update claims
	{StateBackingUp, StateStopped},    // job succeeds or fails — the world was untouched
	{StateBackingUp, StateRunning},    // interrupted hot copy — see below
	{StateRestoring, StateStopped},    // job succeeds
	{StateRestoring, StateError},      // job fails — on-disk state is unproven
	{StateUpdating, StateStopped},     // job succeeds
	{StateUpdating, StateError},       // job fails
	{StateStopped, StateDeleting},     // delete claims
	{StateError, StateDeleting},       // delete claims
	{StateError, StateStopped},        // acknowledge, reconciled to stopped
	{StateError, StateRunning},        // acknowledge, reconciled to running
}

var edges = func() map[edge]bool {
	m := make(map[edge]bool, len(edgeList))
	for _, e := range edgeList {
		m[e] = true
	}
	return m
}()

// Valid reports whether the panel may ever write instances.state from from to to. deleting
// has no outgoing edges — its only successor is the row not existing at all.
func Valid(from, to State) bool { return edges[edge{from, to}] }

// StateWriter applies one compare-and-swap state update.
type StateWriter interface {
	UpdateInstanceState(ctx context.Context, id, from, to string) (bool, error)
}

// SetState validates a lifecycle edge before writing it.
func SetState(ctx context.Context, w StateWriter, id string, from, to State) (bool, error) {
	if err := ValidateTransition(from, to); err != nil {
		return false, fmt.Errorf("set instance %s state: %w", id, err)
	}
	ok, err := w.UpdateInstanceState(ctx, id, string(from), string(to))
	if err != nil {
		return false, fmt.Errorf("set instance %s state: %w", id, err)
	}
	return ok, nil
}

// SetStateTx validates a lifecycle edge and writes it inside tx.
func SetStateTx(ctx context.Context, tx *sql.Tx, id string, from, to State) (bool, error) {
	return SetState(ctx, txStateWriter{tx: tx}, id, from, to)
}

// HoldStateTx asserts inside tx that the instance is still in s, for a job claim that holds
// the lock without changing state.
func HoldStateTx(ctx context.Context, tx *sql.Tx, id string, s State) (bool, error) {
	ok, err := store.TxUpdateInstanceState(ctx, tx, id, string(s), string(s))
	if err != nil {
		return false, fmt.Errorf("assert instance %s state %s: %w", id, s, err)
	}
	return ok, nil
}

// FinishStartTx validates and writes a successful start's final edge inside tx.
func FinishStartTx(ctx context.Context, tx *sql.Tx, id string, from, to State) error {
	if err := ValidateTransition(from, to); err != nil {
		return fmt.Errorf("finish start: %w", err)
	}
	if err := store.TxFinishStart(ctx, tx, id, string(from), string(to)); err != nil {
		return fmt.Errorf("finish start state: %w", err)
	}
	return nil
}

// FinishProvisioningTx validates and writes a provisioned instance's final edge, container
// and game build inside tx.
func FinishProvisioningTx(
	ctx context.Context, tx *sql.Tx, id string, from, to State, containerID, gameBuildID string,
) error {
	if err := ValidateTransition(from, to); err != nil {
		return fmt.Errorf("finish provisioning: %w", err)
	}
	if err := store.TxFinishProvisioning(
		ctx, tx, id, string(from), string(to), containerID, gameBuildID,
	); err != nil {
		return fmt.Errorf("finish provisioning state: %w", err)
	}
	return nil
}

// SetStateAudited validates a lifecycle edge and writes it together with its audit record.
func SetStateAudited(
	ctx context.Context, db *store.DB, id string, from, to State, audit *store.AuditEntry,
) (bool, error) {
	if err := ValidateTransition(from, to); err != nil {
		return false, fmt.Errorf("set instance %s state: %w", id, err)
	}
	ok, err := db.UpdateInstanceStateAudited(ctx, id, string(from), string(to), audit)
	if err != nil {
		return false, fmt.Errorf("set instance %s state: %w", id, err)
	}
	return ok, nil
}

type txStateWriter struct{ tx *sql.Tx }

func (w txStateWriter) UpdateInstanceState(ctx context.Context, id, from, to string) (bool, error) {
	ok, err := store.TxUpdateInstanceState(ctx, w.tx, id, from, to)
	if err != nil {
		return false, fmt.Errorf("write state transition: %w", err)
	}
	return ok, nil
}

// ValidateTransition rejects an edge that is not in the lifecycle table.
func ValidateTransition(from, to State) error {
	if !Valid(from, to) {
		return fmt.Errorf("illegal instance state transition %s -> %s", from, to)
	}
	return nil
}

// requires is 12 §3.1's "Requires" column, transcribed rather than derived from Edges. It cannot
// be derived: `start` may only be claimed from `stopped`, while `starting` is also reachable
// from `stopping` as restart's internal continuation, so a reverse lookup over Edges would hand
// `start` an extra entry.
var requires = map[jobs.Kind][]State{
	// From error only when a resumed setup retries its failed install.
	jobs.KindProvision: {StateCreated, StateError},
	jobs.KindStart:     {StateStopped},
	jobs.KindStop:      {StateRunning},
	jobs.KindRestart:   {StateRunning},
	jobs.KindDelete:    {StateStopped, StateError},
	// world_import requires `stopped` and *leaves* the instance stopped (12 §3.1): it holds
	// the lock without changing state, which is what the lock is for.
	jobs.KindWorldImport: {StateStopped},
	// backup takes `running` only in hot-copy mode; the quiesced path performs its own stop
	// (12 §3.1, §3.2).
	jobs.KindBackup: {StateStopped, StateRunning},
	// restore requires `stopped` (12 §3.1) even though §3.2 permits it to stop implicitly:
	// the Requires column is what the panel enforces, and a running server is 409.
	jobs.KindRestore: {StateStopped},
	// game_update requires `stopped` and never stops a server itself: it replaces server/,
	// and a running container is holding those files open (12 §3.1, ADR-137).
	jobs.KindGameUpdate: {StateStopped},
	jobs.KindClone:      {StateStopped},
	// setup_save also reads a running server, whose mods change only while it is stopped.
	jobs.KindSetupSave:    {StateStopped, StateRunning},
	jobs.KindSetupRestore: {StateStopped},
	// world_tool stops a running server before it backs up the world.
	jobs.KindWorldTool: {StateStopped, StateRunning},
	// chain starts from either settled state and steers the instance through its steps itself.
	jobs.KindChain: {StateStopped, StateRunning},
	// update_test and update_apply steer the server through their steps like a chain does.
	jobs.KindUpdateTest:  {StateStopped, StateRunning},
	jobs.KindUpdateApply: {StateStopped, StateRunning},
	// setup_rollback stops a running server before it restores anything.
	jobs.KindSetupRollback: {StateStopped, StateRunning},
	// stop_and_restore and stop_and_update exist only to take a running server through a stop.
	jobs.KindStopAndRestore: {StateRunning},
	jobs.KindStopAndUpdate:  {StateRunning},
	jobs.KindStopAndClone:   {StateRunning},
}

// AllowedFrom returns, sorted, the states kind may be claimed from — the `allowed_states`
// of a 409 invalid_state (11 §2.5, 12 §3.1).
func AllowedFrom(kind jobs.Kind) []State {
	from := append([]State{}, requires[kind]...)
	sort.Slice(from, func(i, j int) bool { return from[i] < from[j] })
	return from
}
