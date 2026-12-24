package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/valminhq/valmin/internal/command"
	"github.com/valminhq/valmin/internal/errcode"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/runtime"
	"github.com/valminhq/valmin/internal/store"
)

// TestValidateSteps asserts which fields a refused step list names.
func TestValidateSteps(t *testing.T) {
	tooMany := make([]ChainStep, MaxChainSteps+1)
	for i := range tooMany {
		tooMany[i] = ChainStep{Type: StepStop}
	}
	tests := []struct {
		name  string
		steps []ChainStep
		want  []string
	}{
		{"no steps", nil, []string{"steps"}},
		{"too many steps", tooMany, []string{"steps"}},
		{
			"every lifecycle step",
			[]ChainStep{
				{Type: StepBackup},
				{Type: StepStop},
				{Type: StepGameUpdate},
				{Type: StepStart},
				{Type: StepRestart},
			},
			nil,
		},
		{"wait in range", []ChainStep{{Type: StepWait, Seconds: 300}}, nil},
		{"wait of nothing", []ChainStep{{Type: StepWait}}, []string{"steps[0].seconds"}},
		{"wait past an hour", []ChainStep{{Type: StepWait, Seconds: MaxWaitSeconds + 1}}, []string{"steps[0].seconds"}},
		{"wait for ready", []ChainStep{{Type: StepWaitFor, Condition: ConditionReady, Seconds: 120}}, nil},
		{"wait for empty", []ChainStep{{Type: StepWaitFor, Condition: ConditionEmpty, Seconds: 600}}, nil},
		{"wait for nothing", []ChainStep{{Type: StepWaitFor, Seconds: 30}}, []string{"steps[0].condition"}},
		{
			"wait for an unknown condition",
			[]ChainStep{{Type: StepWaitFor, Condition: "sunrise", Seconds: 30}},
			[]string{"steps[0].condition"},
		},
		{
			"wait for with no limit",
			[]ChainStep{{Type: StepWaitFor, Condition: ConditionReady}},
			[]string{"steps[0].seconds"},
		},
		{
			"wait for past an hour",
			[]ChainStep{{Type: StepWaitFor, Condition: ConditionReady, Seconds: MaxWaitSeconds + 1}},
			[]string{"steps[0].seconds"},
		},
		{"command", []ChainStep{{Type: StepCommand, Command: "save"}}, nil},
		{"empty command", []ChainStep{{Type: StepCommand, Command: "  "}}, []string{"steps[0].command"}},
		{"two lines", []ChainStep{{Type: StepCommand, Command: "save\nban x"}}, []string{"steps[0].command"}},
		{
			"oversized command",
			[]ChainStep{{Type: StepCommand, Command: strings.Repeat("a", 1025)}},
			[]string{"steps[0].command"},
		},
		{"unknown type", []ChainStep{{Type: "reboot"}}, []string{"steps[0].type"}},
		{"code-built job", []ChainStep{{Type: StepJob}}, []string{"steps[0].type"}},
		{
			"every bad step is named",
			[]ChainStep{{Type: StepWait}, {Type: StepStop}, {Type: "reboot"}},
			[]string{"steps[0].seconds", "steps[2].type"},
		},
		{
			"tested update",
			[]ChainStep{
				{Type: StepTestUpdate, UpdateMods: true},
				{Type: StepCommand, Command: "say updating", OnlyIf: []string{ConditionUpdateTestPassed}},
				{
					Type: StepWaitFor, Condition: ConditionEmpty, Seconds: 600,
					OnlyIf: []string{ConditionUpdateTestPassed},
				},
				{Type: StepGameUpdate, OnlyIf: []string{ConditionUpdateTestPassed, ConditionEmpty}},
			},
			nil,
		},
		{
			"only if a mod was released",
			[]ChainStep{{Type: StepGameUpdate, OnlyIf: []string{ConditionModReleased}}},
			nil,
		},
		{
			"only if an unknown condition",
			[]ChainStep{{Type: StepStop, OnlyIf: []string{"sunrise"}}},
			[]string{"steps[0].only_if"},
		},
		{
			"only if a condition that can only be waited on",
			[]ChainStep{{Type: StepStop, OnlyIf: []string{ConditionReady}}},
			[]string{"steps[0].only_if"},
		},
		{
			"test passed without a test before",
			[]ChainStep{
				{Type: StepStop, OnlyIf: []string{ConditionUpdateTestPassed}},
				{Type: StepTestUpdate},
			},
			[]string{"steps[0].only_if"},
		},
		{
			"update after a test without requiring it passed",
			[]ChainStep{{Type: StepTestUpdate}, {Type: StepGameUpdate}},
			[]string{"steps[1].only_if"},
		},
		{
			"two tests",
			[]ChainStep{{Type: StepTestUpdate}, {Type: StepTestUpdate}},
			[]string{"steps[1].type"},
		},
		{
			"a test after the update",
			[]ChainStep{{Type: StepGameUpdate}, {Type: StepTestUpdate}},
			[]string{"steps[1].type"},
		},
		{
			"two updates",
			[]ChainStep{{Type: StepGameUpdate}, {Type: StepGameUpdate}},
			[]string{"steps[1].type"},
		},
		{
			"mod updates on a step other than a test",
			[]ChainStep{{Type: StepGameUpdate, UpdateMods: true}},
			[]string{"steps[0].update_mods"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got []string
			for _, p := range ValidateSteps(tt.steps) {
				got = append(got, p.Field)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("ValidateSteps problems = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestValidateStepsTrimsCommands asserts a command is stored without its surrounding space.
func TestValidateStepsTrimsCommands(t *testing.T) {
	steps := []ChainStep{{Type: StepCommand, Command: "  save "}}
	if problems := ValidateSteps(steps); len(problems) != 0 {
		t.Fatalf("ValidateSteps = %v, want none", problems)
	}
	if steps[0].Command != "save" {
		t.Errorf("command = %q, want %q", steps[0].Command, "save")
	}
}

// TestChainStepString asserts a step's description names its conditions and a test's mod updates.
func TestChainStepString(t *testing.T) {
	t.Parallel()
	tests := []struct {
		step ChainStep
		want string
	}{
		{ChainStep{Type: StepTestUpdate}, "test the update on a copy"},
		{ChainStep{Type: StepTestUpdate, UpdateMods: true}, "test the update on a copy, with mod updates"},
		{
			ChainStep{Type: StepCommand, Command: "say x", OnlyIf: []string{ConditionUpdateTestPassed, ConditionEmpty}},
			"send say x, only if update_test_passed and empty",
		},
	}
	for _, tt := range tests {
		if got := tt.step.String(); got != tt.want {
			t.Errorf("String(%+v) = %q, want %q", tt.step, got, tt.want)
		}
	}
}

// TestStopsServer asserts which step lists take a running server down.
func TestStopsServer(t *testing.T) {
	tests := []struct {
		name  string
		steps []ChainStep
		want  bool
	}{
		{"commands and waits", []ChainStep{{Type: StepCommand, Command: "save"}, {Type: StepWait, Seconds: 5}}, false},
		{"start only", []ChainStep{{Type: StepStart}}, false},
		{"wait for ready", []ChainStep{{Type: StepWaitFor, Condition: ConditionReady, Seconds: 60}}, false},
		{"stop", []ChainStep{{Type: StepStop}}, true},
		{"backup", []ChainStep{{Type: StepBackup}}, true},
		{"restart after a warning", []ChainStep{{Type: StepCommand, Command: "save"}, {Type: StepRestart}}, true},
		{"game update", []ChainStep{{Type: StepGameUpdate}}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := StopsServer(tt.steps); got != tt.want {
				t.Errorf("StopsServer = %v, want %v", got, tt.want)
			}
		})
	}
}

// chainWorld seeds inst-a in state with a server that is ready as soon as it starts, and a
// chainer that polls quickly.
func chainWorld(t *testing.T, state instance.State) (*world, *fakeSender) {
	t.Helper()
	w := newWorld(t)
	w.fake.OnStart = func(c *runtime.FakeContainer) { c.Stdout("Game server connected\n") }
	seedInstance(t, w, string(state))
	sender := &fakeSender{}
	w.c.Chainer.Commands = sender
	w.c.Chainer.Engine.RegisterCancelPolicy(jobs.KindChain, ChainCancelPolicy)
	return w, sender
}

func submitChain(t *testing.T, w *world, steps ...ChainStep) (*store.Job, error) {
	inst, err := w.db.InstanceByID(t.Context(), seededInstanceID)
	if err != nil {
		return nil, err
	}
	return w.c.Chainer.Submit(t.Context(), &ChainSubmission{
		Instance: inst, Steps: steps, Kind: jobs.KindChain, Payload: ChainPayload{Steps: steps},
	})
}

// awaitJob waits for a job to end and returns its row.
func awaitJob(t *testing.T, w *world, id string) *store.Job {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		got, err := w.db.JobByID(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status != "queued" && got.Status != "running" {
			return got
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("job %s did not finish", id)
	return nil
}

// containerOf is the id of the seeded instance's container.
func containerOf(t *testing.T, w *world) string {
	t.Helper()
	inst, err := w.db.InstanceByID(t.Context(), seededInstanceID)
	if err != nil {
		t.Fatal(err)
	}
	return deref(inst.ContainerID)
}

func instanceState(t *testing.T, w *world) instance.State {
	t.Helper()
	inst, err := w.db.InstanceByID(t.Context(), seededInstanceID)
	if err != nil {
		t.Fatal(err)
	}
	return instance.State(inst.State)
}

// TestChainRunsItsStepsInOrder asserts a command, a stop and a start run one after another and
// leave the server running.
func TestChainRunsItsStepsInOrder(t *testing.T) {
	w, sender := chainWorld(t, instance.StateRunning)
	runs := w.fake.Runs()

	job, err := submitChain(t, w,
		ChainStep{Type: StepCommand, Command: "save"}, ChainStep{Type: StepStop}, ChainStep{Type: StepStart})
	if err != nil {
		t.Fatal(err)
	}
	got := awaitJob(t, w, job.ID)

	if got.Status != jobs.StatusSucceeded {
		t.Fatalf("chain status = %s (%v), want succeeded", got.Status, deref(got.Error))
	}
	if !slices.Equal(sender.sent, []string{"save"}) {
		t.Errorf("sent %q, want save once", sender.sent)
	}
	if state := instanceState(t, w); state != instance.StateRunning {
		t.Errorf("instance state = %s, want running", state)
	}
	if w.fake.Runs() != runs+1 {
		t.Errorf("server started %d times by the chain, want once", w.fake.Runs()-runs)
	}
}

// TestChainStopsAtTheFirstFailedStep asserts a step that cannot run fails the chain with the
// reason, and that nothing after it runs.
func TestChainStopsAtTheFirstFailedStep(t *testing.T) {
	w, sender := chainWorld(t, instance.StateRunning)

	job, err := submitChain(t, w, ChainStep{Type: StepGameUpdate}, ChainStep{Type: StepCommand, Command: "save"})
	if err != nil {
		t.Fatal(err)
	}
	got := awaitJob(t, w, job.ID)

	if got.Status != jobs.StatusFailed || deref(got.ErrorCode) != errcode.InvalidState.String() {
		t.Fatalf("chain = %s %q, want failed invalid_state", got.Status, deref(got.ErrorCode))
	}
	if !strings.Contains(deref(got.Error), "step 1 of 2 (game_update)") {
		t.Errorf("error %q does not name the failed step", deref(got.Error))
	}
	if len(sender.sent) != 0 {
		t.Errorf("sent %q after a failed step", sender.sent)
	}
	if state := instanceState(t, w); state != instance.StateRunning {
		t.Errorf("instance state = %s, want running", state)
	}
}

// TestChainFailsWithTheCodeOfAFailedJob asserts a step's job that fails ends the chain with that
// job's code, before the next step.
func TestChainFailsWithTheCodeOfAFailedJob(t *testing.T) {
	w, _ := chainWorld(t, instance.StateRunning)
	w.fake.StopErr = errors.New("daemon unreachable")
	runs := w.fake.Runs()

	job, err := submitChain(t, w, ChainStep{Type: StepStop}, ChainStep{Type: StepStart})
	if err != nil {
		t.Fatal(err)
	}
	got := awaitJob(t, w, job.ID)

	if got.Status != jobs.StatusFailed || deref(got.ErrorCode) != errcode.Internal.String() {
		t.Fatalf("chain = %s %q, want failed internal", got.Status, deref(got.ErrorCode))
	}
	if !strings.Contains(deref(got.Error), "step 1 of 2 (stop)") {
		t.Errorf("error %q does not name the failed step", deref(got.Error))
	}
	if w.fake.Runs() != runs {
		t.Error("the start step ran after the stop failed")
	}
}

// TestChainRunsACodeBuiltJob asserts a job step submits its job against the instance as the
// previous step left it, and waits for that job before the next step.
func TestChainRunsACodeBuiltJob(t *testing.T) {
	w, _ := chainWorld(t, instance.StateRunning)
	var seen instance.State
	job, err := submitChain(t, w, ChainStep{Type: StepStop}, ChainStep{
		Type: StepJob, Label: "start it from the job step",
		Job: func(ctx context.Context, inst *store.Instance) (*store.Job, error) {
			seen = instance.State(inst.State)
			return w.c.Starter.Submit(ctx, &StartSubmission{Instance: inst, ContainerID: deref(inst.ContainerID)})
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	got := awaitJob(t, w, job.ID)

	if got.Status != jobs.StatusSucceeded {
		t.Fatalf("chain status = %s (%v), want succeeded", got.Status, deref(got.Error))
	}
	if seen != instance.StateStopped {
		t.Errorf("the job step saw the server %s, want stopped", seen)
	}
	if state := instanceState(t, w); state != instance.StateRunning {
		t.Errorf("instance state = %s, want running: the chain did not wait for the job", state)
	}
}

// TestChainStopsAtAFailedCodeBuiltJob asserts a job step that cannot submit its job fails the
// chain under its label, and the start after it never runs.
func TestChainStopsAtAFailedCodeBuiltJob(t *testing.T) {
	w, _ := chainWorld(t, instance.StateRunning)
	runs := w.fake.Runs()
	job, err := submitChain(t, w, ChainStep{Type: StepStop}, ChainStep{
		Type: StepJob, Label: "restore the backup",
		Job: func(context.Context, *store.Instance) (*store.Job, error) {
			return nil, errors.New("injected submit failure")
		},
	}, ChainStep{Type: StepStart})
	if err != nil {
		t.Fatal(err)
	}
	got := awaitJob(t, w, job.ID)

	if got.Status != jobs.StatusFailed || !strings.Contains(deref(got.Error), "step 2 of 3 (restore the backup)") {
		t.Fatalf("chain = %s %q, want failed at the job step", got.Status, deref(got.Error))
	}
	if w.fake.Runs() != runs || instanceState(t, w) != instance.StateStopped {
		t.Errorf("the server was started after a failed job step (state %s)", instanceState(t, w))
	}
}

// TestChainStopThatRequiresASave asserts a stop step that requires a save fails the chain when
// the stop does not confirm one, and when something else already stopped the server.
func TestChainStopThatRequiresASave(t *testing.T) {
	tests := []struct {
		name  string
		state instance.State
	}{
		{"stopped without a save", instance.StateRunning},
		{"stopped by something else", instance.StateStopped},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w, sender := chainWorld(t, tt.state)
			job, err := submitChain(t, w,
				ChainStep{Type: StepStop, RequireSave: true}, ChainStep{Type: StepCommand, Command: "save"})
			if err != nil {
				t.Fatal(err)
			}
			got := awaitJob(t, w, job.ID)

			if got.Status != jobs.StatusFailed || !strings.Contains(deref(got.Error), "step 1 of 2 (stop)") {
				t.Fatalf("chain = %s %q, want failed at the stop", got.Status, deref(got.Error))
			}
			if len(sender.sent) != 0 {
				t.Errorf("sent %q after a stop whose save was not confirmed", sender.sent)
			}
		})
	}
}

// TestChainGameUpdateOfAModdedServerNeedsConfirmation asserts a chain that updates a modded
// server is refused unless a person confirmed the update.
func TestChainGameUpdateOfAModdedServerNeedsConfirmation(t *testing.T) {
	w, _ := chainWorld(t, instance.StateStopped)
	inst, err := w.db.InstanceByID(t.Context(), seededInstanceID)
	if err != nil {
		t.Fatal(err)
	}
	doorstop := filepath.Join(inst.DataDir, "server", "doorstop_libs", "libdoorstop_x64.so")
	if err := os.MkdirAll(filepath.Dir(doorstop), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(doorstop, nil, 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := submitChain(t, w, ChainStep{Type: StepGameUpdate}); !errors.Is(err, ErrModdedNotConfirmed) {
		t.Errorf("unconfirmed update = %v, want ErrModdedNotConfirmed", err)
	}
	job, err := submitChain(t, w, ChainStep{Type: StepStart}, ChainStep{Type: StepGameUpdate, Confirmed: true})
	if err != nil {
		t.Fatalf("confirmed update = %v, want accepted", err)
	}
	awaitJob(t, w, job.ID)
}

// TestChainSkipsWhatAStoppedServerCannotDo asserts a command is skipped and a stop is already
// satisfied when the server is stopped.
func TestChainSkipsWhatAStoppedServerCannotDo(t *testing.T) {
	w, sender := chainWorld(t, instance.StateStopped)

	job, err := submitChain(t, w, ChainStep{Type: StepCommand, Command: "save"}, ChainStep{Type: StepStop})
	if err != nil {
		t.Fatal(err)
	}
	got := awaitJob(t, w, job.ID)

	if got.Status != jobs.StatusSucceeded {
		t.Fatalf("chain status = %s (%v), want succeeded", got.Status, deref(got.Error))
	}
	if len(sender.sent) != 0 {
		t.Errorf("sent %q to a stopped server", sender.sent)
	}
	if state := instanceState(t, w); state != instance.StateStopped {
		t.Errorf("instance state = %s, want stopped", state)
	}
	if msg := deref(got.Message); msg != "Done, 1 of 2 steps skipped" {
		t.Errorf("message = %q, want it to count the skipped command", msg)
	}
	if !strings.Contains(deref(got.Log), "step 1 skipped: the server is not running") {
		t.Errorf("log %q does not say which step was skipped and why", deref(got.Log))
	}
}

// TestChainRestartOfAStoppedServer asserts a schedule's restart step leaves a server that was
// stopped all along stopped and the chain goes on, while a person's chain, or one whose own step
// stopped the server, fails there as before.
func TestChainRestartOfAStoppedServer(t *testing.T) {
	for _, tc := range []struct {
		name       string
		scheduleID string
		from       instance.State
		steps      []ChainStep
		want       string
	}{
		{
			name: "scheduled", scheduleID: "sc-1", from: instance.StateStopped,
			steps: []ChainStep{{Type: StepRestart}}, want: jobs.StatusSucceeded,
		},
		{
			name: "by a person", from: instance.StateStopped,
			steps: []ChainStep{{Type: StepRestart}}, want: jobs.StatusFailed,
		},
		{
			name: "scheduled, after its own stop", scheduleID: "sc-1", from: instance.StateRunning,
			steps: []ChainStep{{Type: StepStop}, {Type: StepRestart}}, want: jobs.StatusFailed,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, _ := chainWorld(t, tc.from)
			if tc.scheduleID != "" {
				seed(t, w.db, `INSERT INTO scheduled_jobs (id, instance_id, kind, cron, payload, enabled)
					VALUES (?, ?, 'chain', '0 4 * * *', '{}', TRUE)`, tc.scheduleID, seededInstanceID)
			}
			inst, err := w.db.InstanceByID(t.Context(), seededInstanceID)
			if err != nil {
				t.Fatal(err)
			}
			runs := w.fake.Runs()
			job, err := w.c.Chainer.Submit(t.Context(), &ChainSubmission{
				Instance: inst, Steps: tc.steps, ScheduleID: tc.scheduleID, Kind: jobs.KindChain,
				Payload: ChainPayload{Steps: tc.steps},
			})
			if err != nil {
				t.Fatal(err)
			}
			got := awaitJob(t, w, job.ID)

			if got.Status != tc.want {
				t.Fatalf("chain status = %s (%v), want %s", got.Status, deref(got.Error), tc.want)
			}
			if tc.want == jobs.StatusSucceeded &&
				!strings.Contains(deref(got.Log), "step 1 skipped: the server is not running") {
				t.Errorf("log %q does not say the restart was skipped", deref(got.Log))
			}
			if w.fake.Runs() != runs || instanceState(t, w) != instance.StateStopped {
				t.Error("the restart step started a stopped server")
			}
		})
	}
}

// TestChainBacksUpAStoppedServerOnlyWithAWorld asserts a backup step on a stopped server whose
// save directory is empty is skipped without a job, and one with a world is archived.
func TestChainBacksUpAStoppedServerOnlyWithAWorld(t *testing.T) {
	for _, tc := range []struct {
		name        string
		world       bool
		wantSkipped bool
	}{
		{name: "no world yet", wantSkipped: true},
		{name: "a world", world: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, _ := chainWorld(t, instance.StateStopped)
			if tc.world {
				seedWorldFiles(t, w)
			}

			job, err := submitChain(t, w, ChainStep{Type: StepBackup})
			if err != nil {
				t.Fatal(err)
			}
			got := awaitJob(t, w, job.ID)

			if got.Status != jobs.StatusSucceeded {
				t.Fatalf("chain status = %s (%v), want succeeded", got.Status, deref(got.Error))
			}
			skipped := strings.Contains(deref(got.Log), "step 1 skipped: "+ErrNoWorld.Error())
			if skipped != tc.wantSkipped {
				t.Errorf("skipped = %v, want %v (log %q)", skipped, tc.wantSkipped, deref(got.Log))
			}
			backups, err := w.db.ListBackups(t.Context(), seededInstanceID, "", "", 10)
			if err != nil {
				t.Fatal(err)
			}
			if (len(backups) == 0) != tc.wantSkipped {
				t.Errorf("%d backups recorded, want one only with a world", len(backups))
			}
		})
	}
}

// TestChainKeepsABackupOutOfRetention asserts a backup step told to keep its archive records it kept
// and leaves the only other archive retention allows, while one not told to replaces that archive.
func TestChainKeepsABackupOutOfRetention(t *testing.T) {
	for _, keep := range []bool{false, true} {
		t.Run(fmt.Sprintf("keep %v", keep), func(t *testing.T) {
			w, _ := chainWorld(t, instance.StateStopped)
			seedWorldFiles(t, w)
			seed(t, w.db, `UPDATE instances SET backup_keep_cold = 1, backup_keep_daily = 0, backup_keep_weekly = 0`)
			old := filepath.Join(t.TempDir(), "old.tar.gz")
			if err := os.WriteFile(old, []byte("archive"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := w.db.CreateBackup(t.Context(), &store.Backup{
				ID: "old", InstanceID: seededInstanceID, Path: old, SHA256: "old",
				WorldName: "World", Trigger: store.TriggerManual, Consistent: true,
			}); err != nil {
				t.Fatal(err)
			}

			runChainStep(t, w, &ChainStep{Type: StepBackup, Keep: keep})

			var oldStays, newKept bool
			for _, b := range listBackups(t, w) {
				if b.ID == "old" {
					oldStays = true
				} else {
					newKept = b.Kept
				}
			}
			if newKept != keep || oldStays != keep {
				t.Errorf("new backup kept = %v, earlier one still there = %v, want both %v", newKept, oldStays, keep)
			}
		})
	}
}

// TestChainKeepsTheBackupHoldingAnUnchangedWorld asserts a backup step told to keep its archive keeps
// the earlier backup that already holds the world, and that a later step not told to leaves it kept.
func TestChainKeepsTheBackupHoldingAnUnchangedWorld(t *testing.T) {
	w, _ := chainWorld(t, instance.StateStopped)
	seedWorldFiles(t, w)
	for _, run := range []struct{ keep, want bool }{{false, false}, {true, true}, {false, true}} {
		runChainStep(t, w, &ChainStep{Type: StepBackup, Keep: run.keep})
		rows := listBackups(t, w)
		if len(rows) != 1 {
			t.Fatalf("%d backups after a step with keep %v, want the first one alone", len(rows), run.keep)
		}
		if rows[0].Kept != run.want {
			t.Errorf("after a step with keep %v the backup is kept = %v, want %v", run.keep, rows[0].Kept, run.want)
		}
	}
}

// runChainStep runs a chain of one step and fails the test unless it succeeds.
func runChainStep(t *testing.T, w *world, step *ChainStep) {
	t.Helper()
	job, err := submitChain(t, w, *step)
	if err != nil {
		t.Fatal(err)
	}
	if got := awaitJob(t, w, job.ID); got.Status != jobs.StatusSucceeded {
		t.Fatalf("chain status = %s (%v), want succeeded", got.Status, deref(got.Error))
	}
}

// listBackups returns the seeded instance's backups, newest first.
func listBackups(t *testing.T, w *world) []store.Backup {
	t.Helper()
	rows, err := w.db.ListBackups(t.Context(), seededInstanceID, "", "", 10)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

// TestChainPayloadCarriesNoConfirmation asserts neither whether a backup is kept nor an administrator's
// consent to a world the game cannot read is read from a stored chain or written to one.
func TestChainPayloadCarriesNoConfirmation(t *testing.T) {
	steps, err := ParseChainPayload(`{"steps":[
		{"type":"backup","keep":true,"Keep":true},
		{"type":"start","allow_new_world":true,"AllowNewWorld":true}]}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(steps) != 2 || steps[0].Keep || steps[1].AllowNewWorld {
		t.Errorf("steps = %+v, want a backup that is not kept and an unconfirmed start", steps)
	}
	raw, err := json.Marshal(ChainPayload{Steps: []ChainStep{
		{Type: StepBackup, Keep: true}, {Type: StepStart, AllowNewWorld: true},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"steps":[{"type":"backup"},{"type":"start"}]}`; string(raw) != want {
		t.Errorf("payload = %s, want %s", raw, want)
	}
}

// TestChainSnapshotIsOnlyARestorableWorld asserts a chain's pre-update backup step, as a world
// tool runs, becomes the chain's snapshot only when it archived the server's world.
func TestChainSnapshotIsOnlyARestorableWorld(t *testing.T) {
	for _, tc := range []struct {
		name  string
		world bool
	}{
		{name: "only a player list"},
		{name: "the server's world", world: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, _ := chainWorld(t, instance.StateStopped)
			worlds := instance.WorldsDir(instance.DataDir(w.cfg.Data.HostRoot, seededInstanceID))
			if err := os.MkdirAll(worlds, 0o755); err != nil {
				t.Fatal(err)
			}
			admins := filepath.Join(worlds, string(instance.AdminList))
			if err := os.WriteFile(admins, []byte("1\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if tc.world {
				seedWorldFiles(t, w)
			}

			job, err := submitChain(t, w, ChainStep{Type: StepBackup, Trigger: store.TriggerPreUpdate})
			if err != nil {
				t.Fatal(err)
			}
			got := awaitJob(t, w, job.ID)

			if got.Status != jobs.StatusSucceeded {
				t.Fatalf("chain status = %s (%v), want succeeded", got.Status, deref(got.Error))
			}
			if recorded := got.SnapshotBackupID != nil; recorded != tc.world {
				t.Errorf("chain snapshot recorded = %v, want %v", recorded, tc.world)
			}
		})
	}
}

// TestChainSkipsACommandAServerCannotTake asserts a command refused because the container is not
// running is skipped, so a crashed server does not stop the steps after it.
func TestChainSkipsACommandAServerCannotTake(t *testing.T) {
	w, sender := chainWorld(t, instance.StateRunning)
	sender.err = command.ErrInvalidState

	job, err := submitChain(t, w, ChainStep{Type: StepCommand, Command: "save"}, ChainStep{Type: StepStop})
	if err != nil {
		t.Fatal(err)
	}
	got := awaitJob(t, w, job.ID)

	if got.Status != jobs.StatusSucceeded {
		t.Fatalf("chain status = %s (%v), want succeeded", got.Status, deref(got.Error))
	}
	if state := instanceState(t, w); state != instance.StateStopped {
		t.Errorf("instance state = %s, want stopped: the step after the skipped command must run", state)
	}
}

// TestChainCancelsDuringAWaitAndHoldsItsLock asserts a second chain on the instance is refused
// while one runs, and that cancelling ends the wait without running the steps after it.
func TestChainCancelsDuringAWaitAndHoldsItsLock(t *testing.T) {
	w, _ := chainWorld(t, instance.StateRunning)

	job, err := submitChain(t, w, ChainStep{Type: StepWait, Seconds: 60}, ChainStep{Type: StepStop})
	if err != nil {
		t.Fatal(err)
	}
	_, err = submitChain(t, w, ChainStep{Type: StepWait, Seconds: 60})
	var conflict *store.JobConflict
	if !errors.As(err, &conflict) || conflict.JobID != job.ID {
		t.Fatalf("second chain error = %v, want a conflict with %s", err, job.ID)
	}
	if err := w.c.Chainer.Engine.Cancel(t.Context(), job.ID); err != nil {
		t.Fatal(err)
	}
	got := awaitJob(t, w, job.ID)

	if got.Status != jobs.StatusCancelled {
		t.Errorf("chain status = %s, want cancelled", got.Status)
	}
	if state := instanceState(t, w); state != instance.StateRunning {
		t.Errorf("instance state = %s, want running: the stop after the wait must not run", state)
	}
}

// TestSubmitAfterPlayers asserts no wait submits the step as its own job, and a wait submits
// one chain that warns the players, waits for them to leave and then takes the step.
func TestSubmitAfterPlayers(t *testing.T) {
	w, _ := chainWorld(t, instance.StateRunning)
	inst, err := w.db.InstanceByID(t.Context(), seededInstanceID)
	if err != nil {
		t.Fatal(err)
	}

	job, err := w.c.Chainer.SubmitAfterPlayers(t.Context(), inst, &ChainStep{Type: StepRestart}, 0, StepOrigin{})
	if err != nil {
		t.Fatal(err)
	}
	if job.Kind != jobs.KindRestart.String() {
		t.Errorf("no wait: job kind = %s, want restart", job.Kind)
	}
	if got := awaitJob(t, w, job.ID); got.Status != jobs.StatusSucceeded {
		t.Fatalf("restart status = %s (%v), want succeeded", got.Status, deref(got.Error))
	}

	job, err = w.c.Chainer.SubmitAfterPlayers(t.Context(), inst, &ChainStep{Type: StepStop}, 5, StepOrigin{})
	if err != nil {
		t.Fatal(err)
	}
	if job.Kind != jobs.KindChain.String() {
		t.Fatalf("a wait: job kind = %s, want chain", job.Kind)
	}
	steps, err := ParseChainPayload(job.Payload)
	if err != nil {
		t.Fatal(err)
	}
	want := []ChainStep{
		{Type: StepCommand, Command: "say The server stops when all players have left, or in 5 minutes at the latest."},
		{Type: StepWaitFor, Condition: ConditionEmpty, Seconds: 300},
		{Type: StepStop},
	}
	if len(steps) != len(want) {
		t.Fatalf("steps = %+v, want %+v", steps, want)
	}
	for i := range want {
		if steps[i].Type != want[i].Type || steps[i].Command != want[i].Command ||
			steps[i].Condition != want[i].Condition || steps[i].Seconds != want[i].Seconds {
			t.Errorf("step %d = %+v, want %+v", i, steps[i], want[i])
		}
	}
	if err := w.c.Chainer.Engine.Cancel(t.Context(), job.ID); err != nil {
		t.Fatal(err)
	}
	if got := awaitJob(t, w, job.ID); got.Status != jobs.StatusCancelled {
		t.Errorf("chain status = %s, want cancelled", got.Status)
	}
	if state := instanceState(t, w); state != instance.StateRunning {
		t.Errorf("instance state = %s, want running: a cancel during the wait stops nothing", state)
	}
}

// TestChainCommandRetriesWhileTheListenerComesUp asserts a command that fails because the
// server's RCON listener is not up yet is sent again, and is sent once it is.
func TestChainCommandRetriesWhileTheListenerComesUp(t *testing.T) {
	w, sender := chainWorld(t, instance.StateRunning)
	var loaded atomic.Bool
	sender.loaded = &loaded
	go func() {
		time.Sleep(100 * time.Millisecond)
		loaded.Store(true)
	}()

	job, err := submitChain(t, w, ChainStep{Type: StepCommand, Command: "save"})
	if err != nil {
		t.Fatal(err)
	}
	got := awaitJob(t, w, job.ID)

	if got.Status != jobs.StatusSucceeded {
		t.Fatalf("chain status = %s (%v), want succeeded", got.Status, deref(got.Error))
	}
	if !slices.Equal(sender.sent, []string{"save"}) {
		t.Errorf("sent %q, want save once", sender.sent)
	}
}

// TestWaitForReadyReturnsOnceTheServerIsReady asserts a wait for ready ends as soon as the
// boot has logged its ready line.
func TestWaitForReadyReturnsOnceTheServerIsReady(t *testing.T) {
	w, _ := chainWorld(t, instance.StateStopped)

	job, err := submitChain(t, w,
		ChainStep{Type: StepStart}, ChainStep{Type: StepWaitFor, Condition: ConditionReady, Seconds: 60})
	if err != nil {
		t.Fatal(err)
	}
	begun := time.Now()
	got := awaitJob(t, w, job.ID)

	if got.Status != jobs.StatusSucceeded {
		t.Fatalf("chain status = %s (%v), want succeeded", got.Status, deref(got.Error))
	}
	if took := time.Since(begun); took > 30*time.Second {
		t.Errorf("chain took %v, want it to end when the server was ready", took)
	}
	if !strings.Contains(deref(got.Log), "ready") {
		t.Errorf("log %q does not say the server was ready", deref(got.Log))
	}
}

// TestWaitForReadyContinuesAfterItsLimit asserts a server that never says it is ready delays
// the chain by the limit and no longer.
func TestWaitForReadyContinuesAfterItsLimit(t *testing.T) {
	w, sender := chainWorld(t, instance.StateStopped)
	w.fake.OnStart = nil

	job, err := submitChain(t, w,
		ChainStep{Type: StepStart},
		ChainStep{Type: StepWaitFor, Condition: ConditionReady, Seconds: 1},
		ChainStep{Type: StepCommand, Command: "save"})
	if err != nil {
		t.Fatal(err)
	}
	got := awaitJob(t, w, job.ID)

	if got.Status != jobs.StatusSucceeded {
		t.Fatalf("chain status = %s (%v), want succeeded", got.Status, deref(got.Error))
	}
	if !strings.Contains(deref(got.Log), "did not report") {
		t.Errorf("log %q does not warn that the server never reported ready", deref(got.Log))
	}
	if !slices.Equal(sender.sent, []string{"save"}) {
		t.Errorf("sent %q, want the step after the wait to run", sender.sent)
	}
}

// TestWaitForIsSkippedOnAStoppedServer asserts a wait for a condition a stopped server cannot
// reach does not hold the chain.
func TestWaitForIsSkippedOnAStoppedServer(t *testing.T) {
	w, _ := chainWorld(t, instance.StateStopped)

	job, err := submitChain(t, w, ChainStep{Type: StepWaitFor, Condition: ConditionEmpty, Seconds: 600})
	if err != nil {
		t.Fatal(err)
	}
	got := awaitJob(t, w, job.ID)

	if got.Status != jobs.StatusSucceeded {
		t.Fatalf("chain status = %s (%v), want succeeded", got.Status, deref(got.Error))
	}
	if !strings.Contains(deref(got.Log), "skipped") {
		t.Errorf("log %q does not say the wait was skipped", deref(got.Log))
	}
}

// TestWaitForEmptyEndsWhenTheLastPlayerLeaves asserts the wait follows the server's own player
// count and ends the moment it reads zero.
func TestWaitForEmptyEndsWhenTheLastPlayerLeaves(t *testing.T) {
	w, _ := chainWorld(t, instance.StateRunning)
	container := w.fake.Get(containerOf(t, w))
	container.Stdout("Connections 2 ZDOS:1  sent:0 recv:0\n")

	job, err := submitChain(t, w, ChainStep{Type: StepWaitFor, Condition: ConditionEmpty, Seconds: 600})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	if row, err := w.db.JobByID(t.Context(), job.ID); err != nil || row.Status != "running" {
		t.Fatalf("job = %+v, %v, want it still waiting while two players are connected", row, err)
	}
	container.Stdout("Connections 0 ZDOS:1  sent:0 recv:0\n")

	got := awaitJob(t, w, job.ID)
	if got.Status != jobs.StatusSucceeded {
		t.Fatalf("chain status = %s (%v), want succeeded", got.Status, deref(got.Error))
	}
}

// TestWaitForEmptyContinuesAfterItsLimit asserts players who never leave delay the chain by
// the limit and no longer.
func TestWaitForEmptyContinuesAfterItsLimit(t *testing.T) {
	w, _ := chainWorld(t, instance.StateRunning)
	w.fake.Get(containerOf(t, w)).Stdout("Connections 1 ZDOS:1  sent:0 recv:0\n")

	job, err := submitChain(t, w, ChainStep{Type: StepWaitFor, Condition: ConditionEmpty, Seconds: 1})
	if err != nil {
		t.Fatal(err)
	}
	got := awaitJob(t, w, job.ID)

	if got.Status != jobs.StatusSucceeded {
		t.Fatalf("chain status = %s (%v), want succeeded", got.Status, deref(got.Error))
	}
	if !strings.Contains(deref(got.Log), "players") {
		t.Errorf("log %q does not say players were still connected", deref(got.Log))
	}
}

// TestWaitForCancelsWithTheChain asserts cancelling a chain ends a wait for a condition.
func TestWaitForCancelsWithTheChain(t *testing.T) {
	w, _ := chainWorld(t, instance.StateRunning)
	w.fake.Get(containerOf(t, w)).Stdout("Connections 1 ZDOS:1  sent:0 recv:0\n")

	job, err := submitChain(t, w,
		ChainStep{Type: StepWaitFor, Condition: ConditionEmpty, Seconds: 600}, ChainStep{Type: StepStop})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	if err := w.c.Chainer.Engine.Cancel(t.Context(), job.ID); err != nil {
		t.Fatal(err)
	}
	got := awaitJob(t, w, job.ID)

	if got.Status != jobs.StatusCancelled {
		t.Errorf("chain status = %s, want cancelled", got.Status)
	}
	if state := instanceState(t, w); state != instance.StateRunning {
		t.Errorf("instance state = %s, want running: the stop after the wait must not run", state)
	}
}

// TestWaitForEmptyFailsWhenTheServerStops asserts a wait for no players does not sit out its
// limit when the server stops under it.
func TestWaitForEmptyFailsWhenTheServerStops(t *testing.T) {
	w, _ := chainWorld(t, instance.StateRunning)
	w.fake.Get(containerOf(t, w)).Stdout("Connections 1 ZDOS:1  sent:0 recv:0\n")

	job, err := submitChain(t, w, ChainStep{Type: StepWaitFor, Condition: ConditionEmpty, Seconds: 600})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	seed(t, w.db, `UPDATE instances SET state = 'stopped' WHERE id = ?`, seededInstanceID)
	w.c.Chainer.states.notify(seededInstanceID)

	got := awaitJob(t, w, job.ID)
	if got.Status != jobs.StatusFailed || deref(got.ErrorCode) != errcode.InvalidState.String() {
		t.Fatalf("chain = %s %q, want failed invalid_state", got.Status, deref(got.ErrorCode))
	}
}

// TestWaitForEmptyFollowsTheUnknownPlayersPolicy asserts an unknown player count ends a wait
// for no players only when the chain's policy is run.
func TestWaitForEmptyFollowsTheUnknownPlayersPolicy(t *testing.T) {
	for _, tt := range []struct {
		unknown string
		ends    bool
	}{{store.UnknownPlayersRun, true}, {store.UnknownPlayersWait, false}, {"", false}} {
		t.Run("unknown "+tt.unknown, func(t *testing.T) {
			w, _ := chainWorld(t, instance.StateRunning)
			inst, err := w.db.InstanceByID(t.Context(), seededInstanceID)
			if err != nil {
				t.Fatal(err)
			}
			steps := []ChainStep{{Type: StepWaitFor, Condition: ConditionEmpty, Seconds: 600}}
			job, err := w.c.Chainer.Submit(t.Context(), &ChainSubmission{
				Instance: inst, Steps: steps, Kind: jobs.KindChain, Payload: ChainPayload{Steps: steps},
				UnknownPlayers: tt.unknown,
			})
			if err != nil {
				t.Fatal(err)
			}
			if tt.ends {
				if got := awaitJob(t, w, job.ID); got.Status != jobs.StatusSucceeded {
					t.Errorf("chain status = %s, want succeeded", got.Status)
				}
				return
			}
			time.Sleep(300 * time.Millisecond)
			if row, err := w.db.JobByID(t.Context(), job.ID); err != nil || row.Status != "running" {
				t.Errorf("job = %+v, %v, want it still waiting on an unknown count", row, err)
			}
			_ = w.c.Chainer.Engine.Cancel(t.Context(), job.ID)
			awaitJob(t, w, job.ID)
		})
	}
}

// TestTestedUpdateSteps asserts the tested update tests first, warns and waits only after a clean
// test, warns again five minutes before a longer wait ends, caps the wait at an hour, and is a
// valid chain.
func TestTestedUpdateSteps(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		wait  time.Duration
		types []string
		waits []int
	}{
		{"no wait", 0, []string{StepTestUpdate, StepGameUpdate}, nil},
		{
			"short wait", 2 * time.Minute,
			[]string{StepTestUpdate, StepCommand, StepWaitFor, StepGameUpdate},
			[]int{120},
		},
		{
			"long wait", 20 * time.Minute,
			[]string{StepTestUpdate, StepCommand, StepWaitFor, StepCommand, StepWaitFor, StepGameUpdate},
			[]int{900, 300},
		},
		{
			"over the cap", 2 * time.Hour,
			[]string{StepTestUpdate, StepCommand, StepWaitFor, StepCommand, StepWaitFor, StepGameUpdate},
			[]int{3300, 300},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			steps := TestedUpdateSteps(true, tt.wait)
			var types []string
			var waits []int
			for i, s := range steps {
				types = append(types, s.Type)
				if s.Type == StepWaitFor {
					waits = append(waits, s.Seconds)
				}
				if i > 0 && !slices.Equal(s.OnlyIf, []string{ConditionUpdateTestPassed}) {
					t.Errorf("step %d (%s) only_if = %v, want the test passed", i, s.Type, s.OnlyIf)
				}
			}
			if !slices.Equal(types, tt.types) || !slices.Equal(waits, tt.waits) {
				t.Errorf("steps = %v %v, want %v %v", types, waits, tt.types, tt.waits)
			}
			if !steps[0].UpdateMods {
				t.Error("the test does not update mods")
			}
			if problems := ValidateSteps(steps); len(problems) != 0 {
				t.Errorf("ValidateSteps = %v, want none", problems)
			}
		})
	}
	if got := TestedUpdateSteps(false, 20*time.Minute)[1].Command; !strings.Contains(
		got,
		"restarts for a game update",
	) ||
		!strings.Contains(got, "20 minutes") {
		t.Errorf("first warning = %q, want the update and the whole wait", got)
	}
}
