package control

import (
	"context"
	"time"

	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/store"
)

// condition is one condition of a running server a chain step can name. wait, when set, holds
// until the condition holds or limit passes; a limit that passes is logged as a warning and
// returns nil.
type condition struct {
	wait func(c *Chainer, ctx context.Context, jh *jobs.Handle, inst *store.Instance, limit time.Duration) error
}

// conditions holds every condition a chain step can name, by name.
var conditions = map[string]condition{
	ConditionReady: {wait: (*Chainer).waitReady},
	ConditionEmpty: {wait: (*Chainer).waitEmpty},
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
