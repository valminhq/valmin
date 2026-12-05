package control

import (
	"strings"
	"testing"
	"time"

	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/store"
)

// TestOccupied asserts only a running server can be occupied, and an unknown count follows the
// schedule.
func TestOccupied(t *testing.T) {
	t.Parallel()
	zero, two := 0, 2
	tests := []struct {
		name    string
		state   instance.State
		players *int
		unknown string
		want    bool
	}{
		{"running, empty", instance.StateRunning, &zero, store.UnknownPlayersWait, false},
		{"running, two players", instance.StateRunning, &two, store.UnknownPlayersRun, true},
		{"running, unknown, wait", instance.StateRunning, nil, store.UnknownPlayersWait, true},
		{"running, unknown, run", instance.StateRunning, nil, store.UnknownPlayersRun, false},
		{"stopped, two players", instance.StateStopped, &two, store.UnknownPlayersWait, false},
		{"stopped, unknown, wait", instance.StateStopped, nil, store.UnknownPlayersWait, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := Occupied(tt.state, tt.players, tt.unknown); got != tt.want {
				t.Errorf("Occupied = %v, want %v", got, tt.want)
			}
		})
	}
}

// checkCondition runs the named condition's check against the seeded instance as it is now.
func checkCondition(
	t *testing.T, w *world, name string, in *ChainSubmission, run *chainRun,
) (ok bool, reason string) {
	t.Helper()
	inst, err := w.db.InstanceByID(t.Context(), seededInstanceID)
	if err != nil {
		t.Fatal(err)
	}
	if in == nil {
		in = &ChainSubmission{Instance: inst}
	}
	ok, reason, err = conditions[name].check(t.Context(),
		&conditionEnv{chainer: w.c.Chainer, in: in, run: run, inst: inst})
	if err != nil {
		t.Fatalf("check %s: %v", name, err)
	}
	return ok, reason
}

// TestCheckEmpty asserts a stopped server is empty, a running one only with a count of zero, and
// an unknown count is empty only under the chain's run policy.
func TestCheckEmpty(t *testing.T) {
	tests := []struct {
		name    string
		state   instance.State
		log     string
		unknown string
		want    bool
	}{
		{"stopped", instance.StateStopped, "", "", true},
		{"running, unknown count", instance.StateRunning, "", "", false},
		{"running, unknown count, wait", instance.StateRunning, "", store.UnknownPlayersWait, false},
		{"running, unknown count, run", instance.StateRunning, "", store.UnknownPlayersRun, true},
		{"running, nobody", instance.StateRunning, "Connections 0 ZDOS:1  sent:0 recv:0\n", "", true},
		{
			"running, two players",
			instance.StateRunning,
			"Connections 2 ZDOS:1  sent:0 recv:0\n",
			store.UnknownPlayersRun,
			false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w, _ := chainWorld(t, tt.state)
			if tt.log != "" {
				reader := w.c.Chainer.Streams.Open(seededInstanceID, containerOf(t, w))
				w.fake.Get(containerOf(t, w)).Stdout(tt.log)
				deadline := time.Now().Add(5 * time.Second)
				for reader.Players() == nil && time.Now().Before(deadline) {
					time.Sleep(10 * time.Millisecond)
				}
			}
			inst, err := w.db.InstanceByID(t.Context(), seededInstanceID)
			if err != nil {
				t.Fatal(err)
			}
			in := &ChainSubmission{Instance: inst, UnknownPlayers: tt.unknown}
			ok, reason := checkCondition(t, w, ConditionEmpty, in, &chainRun{})
			if ok != tt.want {
				t.Errorf("empty(%s) = %v (%q), want %v", tt.name, ok, reason, tt.want)
			}
			if !ok && reason == "" {
				t.Error("empty does not hold and gives no reason")
			}
		})
	}
}

// TestCheckUpdateTestPassed asserts the condition holds only after the run's test passed.
func TestCheckUpdateTestPassed(t *testing.T) {
	w, _ := chainWorld(t, instance.StateStopped)
	tests := []struct {
		name       string
		test       *runTest
		want       bool
		wantReason string
	}{
		{"no test", nil, false, "no update test ran"},
		{"not passed", &runTest{reason: "a mod failed"}, false, "the update test did not pass: a mod failed"},
		{"passed", &runTest{passed: true}, true, ""},
	}
	for _, tt := range tests {
		ok, reason := checkCondition(t, w, ConditionUpdateTestPassed, nil, &chainRun{test: tt.test})
		if ok != tt.want || reason != tt.wantReason {
			t.Errorf("update_test_passed(%s) = %v, %q, want %v, %q", tt.name, ok, reason, tt.want, tt.wantReason)
		}
	}
}

// TestCheckModReleased asserts a server without mods has nothing to wait for, and a modded one
// needs a mod release after its branch's build went live.
func TestCheckModReleased(t *testing.T) {
	live := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name       string
		modded     bool
		live       time.Time
		released   time.Time
		want       bool
		wantReason string
	}{
		{"no mod framework", false, time.Time{}, time.Time{}, true, ""},
		{"build time unknown", true, time.Time{}, live.Add(time.Hour), false, "went live is not known yet"},
		{
			"mod released before the build",
			true,
			live,
			live.Add(-time.Hour),
			false,
			"no mod of this server has a release since",
		},
		{"mod released after the build", true, live, live.Add(time.Hour), true, ""},
		{"no dated mod", true, live, time.Time{}, false, "has a known release date"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w, _ := chainWorld(t, instance.StateStopped)
			if tt.modded {
				writeDoorstop(t, instance.DataDir(w.cfg.Data.HostRoot, seededInstanceID))
			}
			if !tt.live.IsZero() {
				observeBuild(t, w, "100", tt.live)
			}
			if !tt.released.IsZero() {
				installDatedMod(t, w, "A-Mod", tt.released)
			}
			ok, reason := checkCondition(t, w, ConditionModReleased, nil, &chainRun{})
			if ok != tt.want || !strings.Contains(reason, tt.wantReason) || (reason == "") != (tt.wantReason == "") {
				t.Errorf(
					"mod_released_since_build(%s) = %v, %q, want %v, %q",
					tt.name,
					ok,
					reason,
					tt.want,
					tt.wantReason,
				)
			}
		})
	}
}
