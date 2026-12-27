package store

import (
	"context"
	"database/sql"
	"testing"
	"time"
)

// worldRecord reads what is recorded of instance id's world: since when it is saved, and when the server
// opened a new one instead, each zero for never.
func worldRecord(t *testing.T, db *DB, id string) (saved, notLoaded time.Time) {
	t.Helper()
	inst, err := db.InstanceByID(t.Context(), id)
	if err != nil || inst == nil {
		t.Fatalf("read the instance: %v, %v", inst, err)
	}
	if inst.WorldNotLoadedAt != nil {
		notLoaded = *inst.WorldNotLoadedAt
	}
	var raw sql.NullString
	if err := db.Reader.QueryRowContext(t.Context(),
		`SELECT world_saved_at FROM instances WHERE id = ?`, id).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if raw.Valid {
		if saved, err = ParseTime(raw.String); err != nil {
			t.Fatal(err)
		}
	}
	return saved, notLoaded
}

// TestAMissingWorldIsLostOnlyWhenItWasSavedBefore asserts the missing world of a boot is reported when a
// save is known from before that line, and only then, and that the first such report stays.
func TestAMissingWorldIsLostOnlyWhenItWasSavedBefore(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	db := open(t)
	id, other := seedInstance(t, db, NewID(), 2456), seedInstance(t, db, NewID(), 2461)
	missing := func(when time.Time) bool {
		t.Helper()
		lost, err := db.NoteWorldMissing(t.Context(), id, when)
		if err != nil {
			t.Fatal(err)
		}
		return lost
	}

	if missing(at) {
		t.Error("a world never known to be saved was reported")
	}
	if err := db.NoteWorldSaved(t.Context(), id, at.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if missing(at) {
		t.Error("a missing world from before the first save was reported")
	}
	if err := db.NoteWorldSaved(t.Context(), id, at.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if saved, _ := worldRecord(t, db, id); !saved.Equal(at.Add(time.Minute)) {
		t.Errorf("saved since %v, want the first save", saved)
	}
	lostAt := at.Add(2 * time.Minute)
	if !missing(lostAt) {
		t.Error("a world saved before it went missing was not reported")
	}
	if missing(lostAt) || missing(at.Add(3*time.Hour)) {
		t.Error("the same loss, or a later one, was reported as a new one")
	}
	if _, notLoaded := worldRecord(t, db, id); !notLoaded.Equal(lostAt) {
		t.Errorf("not loaded since %v, want the first time, %v", notLoaded, lostAt)
	}
	if saved, notLoaded := worldRecord(t, db, other); !saved.IsZero() || !notLoaded.IsZero() {
		t.Errorf("another server's record is %v, %v, want none", saved, notLoaded)
	}
}

// TestAStartLeavesALossStanding asserts what a start records, a saved world or one that is to be new, replaces
// the time of the save without touching the report of an earlier loss.
func TestAStartLeavesALossStanding(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	db := open(t)
	id := seedInstance(t, db, NewID(), 2456)
	if err := db.SetWorldSaved(t.Context(), id, at); err != nil {
		t.Fatal(err)
	}
	if lost, err := db.NoteWorldMissing(t.Context(), id, at.Add(time.Minute)); err != nil || !lost {
		t.Fatalf("NoteWorldMissing = %v, %v", lost, err)
	}
	if err := db.SetWorldSaved(t.Context(), id, at.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if saved, notLoaded := worldRecord(t, db, id); !saved.Equal(at.Add(time.Hour)) ||
		!notLoaded.Equal(at.Add(time.Minute)) {
		t.Errorf("after SetWorldSaved: saved %v, not loaded %v", saved, notLoaded)
	}
	if err := db.ExpectNewWorld(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if saved, notLoaded := worldRecord(t, db, id); !saved.IsZero() || !notLoaded.Equal(at.Add(time.Minute)) {
		t.Errorf("after ExpectNewWorld: saved %v, not loaded %v", saved, notLoaded)
	}
}

// TestAReplacedWorldHasNoPast asserts another world in place of a server's own ends the report of the one
// before, and is not itself taken for saved until a start finds it.
func TestAReplacedWorldHasNoPast(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	db := open(t)
	id := seedInstance(t, db, NewID(), 2456)
	if err := db.SetWorldSaved(t.Context(), id, at); err != nil {
		t.Fatal(err)
	}
	if _, err := db.NoteWorldMissing(t.Context(), id, at.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	want := WorldPlayed{ModsFingerprint: "mods", GameBuild: "90"}
	if err := db.InTx(t.Context(), func(ctx context.Context, tx *sql.Tx) error {
		return TxSetWorldReplaced(ctx, tx, id, want)
	}); err != nil {
		t.Fatal(err)
	}
	if saved, notLoaded := worldRecord(t, db, id); !saved.IsZero() || !notLoaded.IsZero() {
		t.Errorf("the replaced world left %v, %v, want nothing", saved, notLoaded)
	}
	if got, err := db.WorldPlayed(t.Context(), id); err != nil || got != want {
		t.Errorf("WorldPlayed = %+v, %v, want %+v", got, err, want)
	}
}

// TestALossAfterAReplacedWorldIsANewAlert asserts another world in place of a lost one closes the alert with it,
// so losing that one too, before any scan ran, opens an alert of its own that is sent like the first.
func TestALossAfterAReplacedWorldIsANewAlert(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	db := open(t)
	id, other := seedInstance(t, db, NewID(), 2456), seedInstance(t, db, NewID(), 2461)
	for _, server := range []string{id, other} {
		loseWorld(t, db, server, at)
	}
	lost := []ObservedCondition{
		{Kind: ConditionWorldNotLoaded, InstanceID: &id},
		{Kind: "save_overdue", InstanceID: &id},
		{Kind: ConditionWorldNotLoaded, InstanceID: &other},
	}
	if diff, err := db.ReconcileConditions(t.Context(), lost, at); err != nil || len(diff.Opened) != 3 {
		t.Fatalf("first loss: %+v, %v", diff, err)
	}
	if err := db.InTx(t.Context(), func(ctx context.Context, tx *sql.Tx) error {
		return TxSetWorldReplaced(ctx, tx, id, WorldPlayed{})
	}); err != nil {
		t.Fatal(err)
	}
	conditions, err := db.OpenConditions(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(conditions) != 2 {
		t.Errorf("open conditions = %+v, want the server's other one and the other server's", conditions)
	}
	// A scan that looked before the world was replaced still holds the old loss.
	if diff, err := db.ReconcileConditions(t.Context(), lost, at.Add(time.Minute)); err != nil ||
		len(diff.Opened) != 0 {
		t.Errorf("a scan from before the new world: %+v, %v, want nothing opened", diff, err)
	}
	loseWorld(t, db, id, at.Add(time.Hour))
	diff, err := db.ReconcileConditions(t.Context(), lost, at.Add(time.Hour))
	if err != nil || len(diff.Opened) != 1 || diff.Opened[0].Kind != ConditionWorldNotLoaded {
		t.Errorf("second loss: %+v, %v, want one newly opened", diff, err)
	}
}

// loseWorld records that the server id had a saved world just before at and opened a new one then.
func loseWorld(t *testing.T, db *DB, id string, at time.Time) {
	t.Helper()
	if err := db.SetWorldSaved(t.Context(), id, at.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if lost, err := db.NoteWorldMissing(t.Context(), id, at); err != nil || !lost {
		t.Fatalf("NoteWorldMissing = %v, %v, want the loss recorded", lost, err)
	}
}

// TestAKeptWorldIsItsOwn asserts keeping the new world ends the alert about the lost one for good, also when the
// log line of that loss is read again, and that losing the kept one is reported.
func TestAKeptWorldIsItsOwn(t *testing.T) {
	t.Parallel()
	at := time.Now().UTC().Add(-time.Hour)
	db := open(t)
	id, other := seedInstance(t, db, NewID(), 2456), seedInstance(t, db, NewID(), 2461)
	for _, server := range []string{id, other} {
		loseWorld(t, db, server, at)
	}
	lost := []ObservedCondition{
		{Kind: ConditionWorldNotLoaded, InstanceID: &id}, {Kind: ConditionWorldNotLoaded, InstanceID: &other},
	}
	if _, err := db.ReconcileConditions(t.Context(), lost, at); err != nil {
		t.Fatal(err)
	}
	audit := &AuditEntry{InstanceID: id, Action: AuditInstancesWorldsKeep, Detail: "{}"}
	keep := func() bool {
		t.Helper()
		kept, err := db.KeepNewWorld(t.Context(), id, audit)
		if err != nil {
			t.Fatal(err)
		}
		return kept
	}

	if !keep() {
		t.Error("KeepNewWorld = false, want the loss ended")
	}
	if keep() {
		t.Error("KeepNewWorld = true with no loss to end")
	}
	var audited int
	if err := db.Reader.QueryRowContext(t.Context(),
		`SELECT COUNT(*) FROM audit_log WHERE instance_id = ?`, id).Scan(&audited); err != nil || audited != 1 {
		t.Errorf("%d audit entries, %v, want one for the world kept", audited, err)
	}
	conditions, err := db.OpenConditions(t.Context())
	if err != nil || len(conditions) != 1 || *conditions[0].InstanceID != other {
		t.Errorf("open conditions = %+v, %v, want only the other server's", conditions, err)
	}
	if again, err := db.NoteWorldMissing(t.Context(), id, at); err != nil || again {
		t.Errorf("the same line read again: %v, %v, want no loss", again, err)
	}
	if again, err := db.NoteWorldMissing(t.Context(), id, time.Now().Add(time.Hour)); err != nil || !again {
		t.Errorf("losing the kept world: %v, %v, want a loss", again, err)
	}
}

// TestKeepingAWorldLeavesAnotherNewOneExpected asserts keeping the new world after a start that is to make yet
// another one does not turn that one into a loss.
func TestKeepingAWorldLeavesAnotherNewOneExpected(t *testing.T) {
	t.Parallel()
	at := time.Now().UTC().Add(-time.Hour)
	db := open(t)
	id := seedInstance(t, db, NewID(), 2456)
	loseWorld(t, db, id, at)
	if err := db.ExpectNewWorld(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	audit := &AuditEntry{InstanceID: id, Action: AuditInstancesWorldsKeep, Detail: "{}"}
	if kept, err := db.KeepNewWorld(t.Context(), id, audit); err != nil || !kept {
		t.Fatalf("KeepNewWorld = %v, %v, want the loss ended", kept, err)
	}
	for _, when := range []time.Time{at, time.Now().Add(time.Hour)} {
		if lost, err := db.NoteWorldMissing(t.Context(), id, when); err != nil || lost {
			t.Errorf("a world missing at %v: %v, %v, want no loss", when, lost, err)
		}
	}
}
