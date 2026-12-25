package control

import (
	"context"
	"fmt"
	"time"

	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/store"
)

// The conditions a chain step can name: wait_for waits on one, and only_if requires each it lists.
const (
	ConditionReady            = "ready"
	ConditionEmpty            = "empty"
	ConditionUpdateTestPassed = "update_test_passed"
	ConditionModReleased      = "mod_released_since_build"
)

// condition is one condition a chain step can name. wait, when set, holds until the condition
// holds or limit passes; a limit that passes is logged as a warning and returns nil. check, when
// set, reports at once whether the condition holds, with the reason when it does not.
type condition struct {
	wait  func(c *Chainer, ctx context.Context, jh *jobs.Handle, inst *store.Instance, req waitRequest) error
	check func(ctx context.Context, env *conditionEnv) (ok bool, reason string, err error)
}

// waitRequest is one wait for a condition: the longest it may take and the chain's
// unknown-players policy.
type waitRequest struct {
	limit   time.Duration
	unknown string
}

// conditionEnv is what a check may read: the chain, its run so far and the server as it is now.
type conditionEnv struct {
	chainer *Chainer
	in      *ChainSubmission
	run     *chainRun
	inst    *store.Instance
}

// conditions holds every condition a chain step can name, by name.
var conditions = map[string]condition{
	ConditionReady:            {wait: (*Chainer).waitReady},
	ConditionEmpty:            {wait: (*Chainer).waitEmpty, check: checkEmpty},
	ConditionUpdateTestPassed: {check: checkUpdateTestPassed},
	ConditionModReleased:      {check: checkModReleased},
}

// Occupied reports whether players may be connected to a server in state with a player count of
// players. Only a running server can be occupied; an unknown count is occupied unless unknown is
// store.UnknownPlayersRun.
func Occupied(state instance.State, players *int, unknown string) bool {
	if state != instance.StateRunning {
		return false
	}
	if players == nil {
		return unknown != store.UnknownPlayersRun
	}
	return *players > 0
}

// checkEmpty holds when nobody can be on the server, as the scheduler judges it: a stopped server
// is empty, and an unknown count follows the chain's unknown-players policy.
func checkEmpty(_ context.Context, env *conditionEnv) (ok bool, reason string, err error) {
	var players *int
	if reader := env.chainer.Streams.Reader(env.inst.ID); reader != nil {
		players = reader.Players()
	}
	unknown := env.in.UnknownPlayers
	if unknown == "" {
		unknown = store.UnknownPlayersWait
	}
	if !Occupied(instance.State(env.inst.State), players, unknown) {
		return true, "", nil
	}
	if players == nil {
		return false, "the server's player count is not known yet", nil
	}
	return false, fmt.Sprintf("%d players are connected", *players), nil
}

// checkUpdateTestPassed holds when the run's update test came out clean.
func checkUpdateTestPassed(_ context.Context, env *conditionEnv) (ok bool, reason string, err error) {
	test := env.run.test
	switch {
	case test == nil:
		return false, "no update test ran", nil
	case !test.passed:
		return false, "the update test did not pass: " + test.reason, nil
	}
	return true, "", nil
}

// checkModReleased holds when a server without mods has nothing to wait for, or when one of the
// server's mods has a release published after its branch's game build went live.
func checkModReleased(ctx context.Context, env *conditionEnv) (ok bool, reason string, err error) {
	return env.chainer.Tester.ModReleasedSince(ctx, env.inst)
}
