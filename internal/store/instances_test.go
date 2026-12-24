package store

import (
	"errors"
	"testing"
)

func TestInstanceByIDNeverCarriesThePassword(t *testing.T) {
	t.Parallel()
	db := open(t)
	id := seedInstance(t, db, NewID(), 2456)

	inst, err := db.InstanceByID(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if inst == nil {
		t.Fatal("instance not found")
	}
	if inst.BasePort != 2456 {
		t.Errorf("base_port = %d, want 2456", inst.BasePort)
	}
	// Instance carries no password field at all — the struct cannot marshal one by
	// accident (11 §9), unlike a field merely tagged `json:"-"`.
}

func TestInstanceByIDMissingIsNilNotError(t *testing.T) {
	t.Parallel()
	db := open(t)
	inst, err := db.InstanceByID(t.Context(), "no-such-id")
	if err != nil {
		t.Fatal(err)
	}
	if inst != nil {
		t.Errorf("got %+v, want nil", inst)
	}
}

func TestListInstancesNilListsEverything(t *testing.T) {
	t.Parallel()
	db := open(t)
	seedInstance(t, db, NewID(), 2456)
	seedInstance(t, db, NewID(), 2461)

	got, err := db.ListInstances(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Errorf("got %d instances, want 2", len(got))
	}
}

func TestListInstancesFiltersByID(t *testing.T) {
	t.Parallel()
	db := open(t)
	a := seedInstance(t, db, NewID(), 2456)
	seedInstance(t, db, NewID(), 2461) // not in ids

	got, err := db.ListInstances(t.Context(), []string{a})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != a {
		t.Errorf("got %+v, want just %s", got, a)
	}
}

// TestListInstancesEmptySliceListsNothing is the member-with-no-grants case: an empty,
// non-nil ids slice must not be read as "no filter".
func TestListInstancesEmptySliceListsNothing(t *testing.T) {
	t.Parallel()
	db := open(t)
	seedInstance(t, db, NewID(), 2456)

	got, err := db.ListInstances(t.Context(), []string{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Errorf("got %d instances, want 0", len(got))
	}
}

func TestInstancePasswordRoundTrips(t *testing.T) {
	t.Parallel()
	db := open(t)
	id := NewID()
	exec(t, db.Writer, `
		INSERT INTO instances (
			id, name, state, data_dir, base_port, server_name, world_name, password,
			crossplay_instance_id, created_at, updated_at
		) VALUES (?, ?, 'stopped', ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, "inst-"+id, "/srv/valmin/instances/"+id, 2456,
		"Server", "World", "v1.envelope.opaque", "cp-"+id, Now(), Now())

	got, err := db.InstancePassword(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if got != "v1.envelope.opaque" {
		t.Errorf("got %q, want the stored envelope", got)
	}
}

func TestUsedBasePorts(t *testing.T) {
	t.Parallel()
	db := open(t)
	seedInstance(t, db, NewID(), 2456)
	seedInstance(t, db, NewID(), 2461)

	used, err := db.UsedBasePorts(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !used[2456] || !used[2461] || used[2466] {
		t.Errorf("used = %v, want {2456,2461}", used)
	}
}

// TestPortReservationSurvivesAStateChange asserts that a failed provision leaves base_port
// and crossplay_instance_id reserved so a retry reuses them: both are plain columns on the
// durable instance row, so a state change alone can never lose them.
func TestPortReservationSurvivesAStateChange(t *testing.T) {
	t.Parallel()
	db := open(t)
	id := seedInstance(t, db, NewID(), 2456)

	ok, err := db.UpdateInstanceState(t.Context(), id, "stopped", "error")
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Fatal("expected the CAS to succeed")
	}

	inst, err := db.InstanceByID(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if inst.BasePort != 2456 || inst.CrossplayInstanceID == "" {
		t.Errorf("got %+v, want the port and crossplay id still present", inst)
	}
}

func TestUpdateInstanceLaunchSetsRestartRequired(t *testing.T) {
	t.Parallel()
	db := open(t)
	id := seedInstance(t, db, NewID(), 2456)

	cpu := 2.5
	extra := "-logFile /dev/null"
	if err := db.UpdateInstanceLaunch(t.Context(), id, &InstanceLaunch{
		MemLimitMB: 8192, CPULimit: &cpu, ExtraArgs: &extra,
	}); err != nil {
		t.Fatal(err)
	}

	inst, err := db.InstanceByID(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if inst.MemLimitMB != 8192 || inst.CPULimit == nil || *inst.CPULimit != 2.5 {
		t.Errorf("got %+v, want the new limits applied", inst)
	}
	if inst.ExtraArgs == nil || *inst.ExtraArgs != extra {
		t.Errorf("extra_args = %v, want %q", inst.ExtraArgs, extra)
	}
	if !inst.RestartRequired {
		t.Error("restart_required not set (12 §2.5)")
	}
}

func TestUpdateInstanceLaunchMissingInstance(t *testing.T) {
	t.Parallel()
	db := open(t)
	err := db.UpdateInstanceLaunch(t.Context(), "no-such-id", &InstanceLaunch{MemLimitMB: 4096})
	if err == nil {
		t.Fatal("want ErrInstanceNotFound")
	}
}

// TestUpdateInstanceStateIsCompareAndSwap is 12 §1's exactly-two-writers rule made
// concrete: a write only lands if the row is still where the caller last saw it.
func TestUpdateInstanceStateIsCompareAndSwap(t *testing.T) {
	t.Parallel()
	db := open(t)
	id := seedInstance(t, db, NewID(), 2456) // starts 'stopped'

	ok, err := db.UpdateInstanceState(t.Context(), id, "running", "stopping")
	if err != nil {
		t.Fatal(err)
	}
	if ok {
		t.Fatal("CAS from the wrong current state must not apply")
	}

	ok, err = db.UpdateInstanceState(t.Context(), id, "stopped", "starting")
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Fatal("CAS from the correct current state must apply")
	}

	inst, err := db.InstanceByID(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if inst.State != "starting" {
		t.Errorf("state = %q, want starting", inst.State)
	}
}

// TestUpdateInstanceStateAuditedWritesOnlyWhatMoved asserts the audit row is written exactly
// when the compare-and-swap applies.
func TestUpdateInstanceStateAuditedWritesOnlyWhatMoved(t *testing.T) {
	t.Parallel()
	db := open(t)
	id := seedInstance(t, db, NewID(), 2456) // starts 'stopped'
	entry := &AuditEntry{UserID: "u", InstanceID: id, Action: AuditInstancesAcknowledge}

	for _, tc := range []struct {
		from, to string
		moved    bool
		audits   int
	}{
		{"error", "stopped", false, 0},
		{"stopped", "starting", true, 1},
	} {
		moved, err := db.UpdateInstanceStateAudited(t.Context(), id, tc.from, tc.to, entry)
		if err != nil {
			t.Fatal(err)
		}
		var audits int
		if err := db.Reader.QueryRowContext(t.Context(),
			`SELECT COUNT(*) FROM audit_log WHERE action = 'instances.acknowledge'`).Scan(&audits); err != nil {
			t.Fatal(err)
		}
		if moved != tc.moved || audits != tc.audits {
			t.Errorf("%s -> %s: moved = %v with %d audit rows, want %v with %d",
				tc.from, tc.to, moved, audits, tc.moved, tc.audits)
		}
	}
}

func newInstance(id string, basePort int) *NewInstance {
	return &NewInstance{
		ID: id, Name: "inst-" + id, DataDir: "/srv/valmin/instances/" + id, BasePort: basePort,
		ServerName: "Server " + id, WorldName: "World" + id, Password: "v1.k.n.ct",
		CrossplayInstanceID: id, MemLimitMB: 4096,
	}
}

// TestCreateInstanceInsertsARowInCreated is 12 §2.1's entry point: the row a provision job
// then claims must already exist, already `created`, before the job ever sees it.
func TestCreateInstanceInsertsARowInCreated(t *testing.T) {
	t.Parallel()
	db := open(t)
	id := NewID()
	cpu := 1.5
	row := newInstance(id, 2456)
	row.CPULimit = &cpu
	if err := db.CreateInstance(t.Context(), row); err != nil {
		t.Fatal(err)
	}

	inst, err := db.InstanceByID(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if inst == nil {
		t.Fatal("instance not found")
	}
	if inst.State != "created" {
		t.Errorf("state = %q, want created", inst.State)
	}
	if inst.CPULimit == nil || *inst.CPULimit != cpu {
		t.Errorf("cpu_limit = %v, want %v", inst.CPULimit, cpu)
	}
}

// TestCreateInstanceStoresExtraArgs asserts the launch flags a create carries land on the row,
// and that an empty string is stored as NULL.
func TestCreateInstanceStoresExtraArgs(t *testing.T) {
	t.Parallel()
	for name, extra := range map[string]string{"set": "-saveinterval 1800", "empty": ""} {
		t.Run(name, func(t *testing.T) {
			db := open(t)
			row := newInstance(NewID(), 2456)
			row.ExtraArgs = extra
			if err := db.CreateInstance(t.Context(), row); err != nil {
				t.Fatal(err)
			}
			inst, err := db.InstanceByID(t.Context(), row.ID)
			if err != nil || inst == nil {
				t.Fatalf("reload: %v", err)
			}
			if extra == "" && inst.ExtraArgs != nil ||
				extra != "" && (inst.ExtraArgs == nil || *inst.ExtraArgs != extra) {
				t.Errorf("extra_args = %v, want %q (NULL for empty)", inst.ExtraArgs, extra)
			}
		})
	}
}

// TestCreateInstanceStoresTheBackupPolicy asserts each backup field a create sets lands on the
// row and each one it leaves out keeps the column default.
func TestCreateInstanceStoresTheBackupPolicy(t *testing.T) {
	t.Parallel()
	cold, onRestart := 7, true
	cases := []struct {
		name              string
		keepCold          *int
		onRestart         *bool
		wantCold, wantHot int
		wantOnRestart     bool
	}{
		{name: "none set", wantCold: 2, wantHot: 5},
		{name: "some set", keepCold: &cold, onRestart: &onRestart, wantCold: 7, wantHot: 5, wantOnRestart: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db := open(t)
			row := newInstance(NewID(), 2456)
			row.BackupKeepCold, row.BackupOnRestart = tc.keepCold, tc.onRestart
			if err := db.CreateInstance(t.Context(), row); err != nil {
				t.Fatal(err)
			}
			inst, err := db.InstanceByID(t.Context(), row.ID)
			if err != nil || inst == nil {
				t.Fatalf("reload: %v", err)
			}
			if inst.BackupKeepCold != tc.wantCold || inst.BackupKeepHot != tc.wantHot ||
				inst.BackupOnRestart != tc.wantOnRestart {
				t.Errorf("backup policy = %d/%d/%v, want %d/%d/%v",
					inst.BackupKeepCold, inst.BackupKeepHot, inst.BackupOnRestart,
					tc.wantCold, tc.wantHot, tc.wantOnRestart)
			}
		})
	}
}

// TestCreateInstanceStoresTheWatchdog asserts the watchdog a create names lands on the row, and
// that one naming none keeps the column default.
func TestCreateInstanceStoresTheWatchdog(t *testing.T) {
	t.Parallel()
	for watchdog, want := range map[string]string{"": "off", "alert": "alert"} {
		db := open(t)
		row := newInstance(NewID(), 2456)
		row.Watchdog = watchdog
		if err := db.CreateInstance(t.Context(), row); err != nil {
			t.Fatal(err)
		}
		inst, err := db.InstanceByID(t.Context(), row.ID)
		if err != nil || inst == nil {
			t.Fatalf("reload: %v", err)
		}
		if inst.Watchdog != want {
			t.Errorf("created with watchdog %q: row has %q, want %q", watchdog, inst.Watchdog, want)
		}
	}
}

// TestCreateInstanceRejectsADuplicateName is the caller's own choice, so it is reported
// distinctly from a base_port collision (a panel-allocated value, never the caller's).
func TestCreateInstanceRejectsADuplicateName(t *testing.T) {
	t.Parallel()
	db := open(t)
	first := newInstance(NewID(), 2456)
	if err := db.CreateInstance(t.Context(), first); err != nil {
		t.Fatal(err)
	}

	second := newInstance(NewID(), 2461)
	second.Name = first.Name
	err := db.CreateInstance(t.Context(), second)
	if !errors.Is(err, ErrInstanceNameTaken) {
		t.Errorf("err = %v, want ErrInstanceNameTaken", err)
	}
}

// TestCreateInstanceRejectsADuplicateBasePort is the allocator race backstop (A6): the DB's
// UNIQUE constraint is the final authority, not the allocator's own point-in-time check.
func TestCreateInstanceRejectsADuplicateBasePort(t *testing.T) {
	t.Parallel()
	db := open(t)
	first := newInstance(NewID(), 2456)
	if err := db.CreateInstance(t.Context(), first); err != nil {
		t.Fatal(err)
	}

	second := newInstance(NewID(), 2456)
	err := db.CreateInstance(t.Context(), second)
	if !errors.Is(err, ErrBasePortTaken) {
		t.Errorf("err = %v, want ErrBasePortTaken", err)
	}
}

// TestTxUpdateInstanceStateAppliesWithinACallerTransaction is the seam a job's OnClaim/
// OnFinish hook needs (12 §6): the same CAS as UpdateInstanceState, but landing atomically
// with whatever else the caller's transaction does.
func TestTxUpdateInstanceStateAppliesWithinACallerTransaction(t *testing.T) {
	t.Parallel()
	db := open(t)
	id := seedInstance(t, db, NewID(), 2456) // starts 'stopped'

	tx, err := db.Writer.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	ok, err := TxUpdateInstanceState(t.Context(), tx, id, "stopped", "starting")
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Fatal("CAS from the correct current state must apply")
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	inst, err := db.InstanceByID(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if inst.State != "starting" {
		t.Errorf("state = %q, want starting", inst.State)
	}
}

// TestTxFinishProvisioningSetsStateAndContainer is the provision job's success path (12
// §6's Finish phase): the terminal state flip and the container id it produced land
// together, from data already in memory.
func TestTxFinishProvisioningSetsStateAndContainer(t *testing.T) {
	t.Parallel()
	db := open(t)
	id := NewID()
	if err := db.CreateInstance(t.Context(), newInstance(id, 2456)); err != nil {
		t.Fatal(err)
	}
	if ok, err := db.UpdateInstanceState(t.Context(), id, "created", "provisioning"); err != nil || !ok {
		t.Fatalf("move to provisioning: ok=%v err=%v", ok, err)
	}

	tx, err := db.Writer.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := TxFinishProvisioning(
		t.Context(),
		tx,
		id,
		"provisioning",
		"stopped",
		"container-123",
		"latest",
	); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	inst, err := db.InstanceByID(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if inst.State != "stopped" {
		t.Errorf("state = %q, want stopped", inst.State)
	}
	if inst.ContainerID == nil || *inst.ContainerID != "container-123" {
		t.Errorf("container_id = %v, want container-123", inst.ContainerID)
	}
	if inst.GameBuildID == nil || *inst.GameBuildID != "latest" {
		t.Errorf("game_build_id = %v, want latest", inst.GameBuildID)
	}
}

// TestTxFinishProvisioningFailsWhenNotInFromState guards against finishing a job whose
// instance moved out from under it — should never happen given C13's two-writer rule, but
// the CAS must still refuse rather than silently overwrite.
func TestTxFinishProvisioningFailsWhenNotInFromState(t *testing.T) {
	t.Parallel()
	db := open(t)
	id := seedInstance(t, db, NewID(), 2456) // 'stopped', not 'provisioning'

	tx, err := db.Writer.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()

	if err := TxFinishProvisioning(
		t.Context(),
		tx,
		id,
		"provisioning",
		"stopped",
		"container-123",
		"latest",
	); err == nil {
		t.Error("want an error when the instance is not in the expected from-state")
	}
}

// TestPendingRestartCoversQueuedInstallsAndClearsOnStart asserts a queued mod install reads as
// pending without setting the column, and a successful start clears the column.
func TestPendingRestartCoversQueuedInstallsAndClearsOnStart(t *testing.T) {
	t.Parallel()
	db := open(t)
	id := seedInstance(t, db, NewID(), 2456)
	pending := func() bool {
		t.Helper()
		inst, err := db.InstanceByID(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		if inst.RestartRequired {
			t.Error("restart_required set; a pending change raises no alert")
		}
		return inst.PendingRestart
	}

	if err := db.QueueModInstall(t.Context(), &QueuedModInstall{
		InstanceID: id, FullName: "Author-Mod", Version: "1.0.0",
	}); err != nil {
		t.Fatal(err)
	}
	if !pending() {
		t.Error("a queued install does not read as pending")
	}
	if _, err := db.UnqueueModInstall(t.Context(), id, "Author-Mod"); err != nil {
		t.Fatal(err)
	}
	if pending() {
		t.Error("an emptied queue still reads as pending")
	}

	if err := db.SetPendingRestart(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if !pending() {
		t.Fatal("SetPendingRestart did not set the flag")
	}
	tx, err := db.Writer.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := TxUpdateInstanceState(t.Context(), tx, id, "stopped", "starting"); err != nil {
		t.Fatal(err)
	}
	if err := TxFinishStart(t.Context(), tx, id, "starting", "running"); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if pending() {
		t.Error("a successful start left the flag set")
	}
}

// TestCloneInstanceForUpdateTest asserts a test copy is made from a running source, is hidden,
// runs on the lowered CPU limit and stops itself when idle, and that an ordinary clone still
// needs a stopped source.
func TestCloneInstanceForUpdateTest(t *testing.T) {
	t.Parallel()
	db := open(t)
	sourceID := seedInstance(t, db, NewID(), 2456)
	exec(t, db.Writer,
		`UPDATE instances SET state = 'running', public = TRUE, crossplay = TRUE,
			backup_on_restart = TRUE, watchdog = 'restart', setup_before_update = 'light',
			backup_keep_daily = 3, backup_keep_weekly = 9, game_builds_kept = 5 WHERE id = ?`,
		sourceID)

	clone := func(n *NewInstance) error {
		tx, err := db.Writer.BeginTx(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback() }()
		if err := TxCreateCloneInstance(t.Context(), tx, sourceID, n); err != nil {
			return err
		}
		return tx.Commit()
	}

	ordinary := newInstance(NewID(), 2461)
	if err := clone(ordinary); !errors.Is(err, ErrInstanceNotStopped) {
		t.Fatalf("clone of a running source = %v, want ErrInstanceNotStopped", err)
	}

	cpu := 2.0
	test := newInstance(NewID(), 2466)
	test.UpdateTest, test.CPULimit = true, &cpu
	if err := clone(test); err != nil {
		t.Fatal(err)
	}
	got, err := db.InstanceByID(t.Context(), test.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.TestOf == nil || *got.TestOf != sourceID {
		t.Errorf("test_of = %v, want %s", got.TestOf, sourceID)
	}
	if got.Public || got.Crossplay {
		t.Errorf("public = %v, crossplay = %v, want both off", got.Public, got.Crossplay)
	}
	if got.BackupKeepDaily != 3 || got.BackupKeepWeekly != 9 {
		t.Errorf("keeps %d days and %d weeks, want the source's 3 and 9", got.BackupKeepDaily, got.BackupKeepWeekly)
	}
	if got.CPULimit == nil || *got.CPULimit != cpu {
		t.Errorf("cpu_limit = %v, want %v", got.CPULimit, cpu)
	}
	if got.AutoStopMinutes != updateTestAutoStopMinutes {
		t.Errorf("auto_stop_minutes = %d, want %d", got.AutoStopMinutes, updateTestAutoStopMinutes)
	}
	if got.BackupOnRestart || got.Watchdog != "off" || got.SetupBeforeUpdate != "off" {
		t.Errorf("a test copy has backup_on_restart %v, watchdog %q and setup_before_update %q, "+
			"want off for all: it is thrown away", got.BackupOnRestart, got.Watchdog, got.SetupBeforeUpdate)
	}
	if got.GameBuildsKept != 0 {
		t.Errorf("a test copy keeps %d older game builds, want none", got.GameBuildsKept)
	}

	exec(t, db.Writer, `UPDATE instances SET state = 'stopped' WHERE id = ?`, sourceID)
	if err := clone(ordinary); err != nil {
		t.Fatal(err)
	}
	kept, err := db.InstanceByID(t.Context(), ordinary.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !kept.BackupOnRestart || kept.Watchdog != "restart" || kept.SetupBeforeUpdate != "light" {
		t.Errorf("an ordinary clone has backup_on_restart %v, watchdog %q and setup_before_update %q, "+
			"want the source's (true, restart, light)", kept.BackupOnRestart, kept.Watchdog, kept.SetupBeforeUpdate)
	}
	if kept.GameBuildsKept != 5 {
		t.Errorf("an ordinary clone keeps %d older game builds, want the source's 5", kept.GameBuildsKept)
	}
}

func TestTxMarkTestPassedIsReadBack(t *testing.T) {
	t.Parallel()
	db := open(t)
	id := seedInstance(t, db, NewID(), 2456)
	read := func() (passed bool, doubt string) {
		inst, err := db.InstanceByID(t.Context(), id)
		if err != nil || inst == nil {
			t.Fatalf("read instance: %v", err)
		}
		return inst.TestPassed, inst.TestDoubt
	}
	if passed, doubt := read(); passed || doubt != "" {
		t.Fatal("a new instance reads as having a passed test")
	}

	tx, err := db.Writer.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := TxMarkTestPassed(t.Context(), tx, id, "not_ready"); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if passed, doubt := read(); !passed || doubt != "not_ready" {
		t.Errorf("passed, doubt = %v, %q; want both recorded", passed, doubt)
	}
	if err := db.MarkTestPassed(t.Context(), id, ""); err != nil {
		t.Fatal(err)
	}
	if passed, doubt := read(); !passed || doubt != "" {
		t.Errorf("passed, doubt = %v, %q; want a clean test", passed, doubt)
	}
}
