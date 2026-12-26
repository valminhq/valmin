package control

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/valminhq/valmin/internal/command"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/store"
)

// StepOrigin records who asked for a step's job: the schedule that fired it, the person who
// requested it, or both when a person runs a schedule by hand. Audit is the entry recorded with
// the job, nil for none.
type StepOrigin struct {
	ScheduleID  string
	RequestedBy string
	Audit       *store.AuditEntry
	// Within is what the job this is a step of has reserved, nil for none.
	Within *instance.SpaceReservation
}

// errSatisfied is returned by SubmitStep when the instance is already where the step leads, so
// there is no job to run.
var errSatisfied = errors.New("nothing to do")

// SubmitStep submits the job a lifecycle step (backup, stop, start, restart or game update)
// runs as. It returns errSatisfied when the instance is already where the step leads,
// errStepSkipped or ErrNoWorld when there is nothing for the step to do, and errWrongState when
// the instance cannot take the step from its state.
func (c *Chainer) SubmitStep(
	ctx context.Context, inst *store.Instance, step *ChainStep, origin StepOrigin,
) (*store.Job, error) {
	switch step.Type {
	case StepBackup:
		return c.Backupper.Submit(ctx, &BackupSubmission{
			Instance: inst, ContainerID: deref(inst.ContainerID), Mode: BackupQuiesced,
			RequestedBy: origin.RequestedBy, ScheduleID: origin.ScheduleID, Trigger: step.Trigger,
			Keep: step.Keep, Audit: origin.Audit, Within: origin.Within,
		})
	case StepStop:
		return c.submitStop(ctx, inst, origin)
	case StepStart:
		return c.submitStart(ctx, inst, step.AllowNewWorld, origin)
	case StepRestart:
		return c.submitRestart(ctx, inst, origin)
	case StepGameUpdate:
		return c.submitGameUpdate(ctx, inst, step, origin)
	case StepJob:
		if step.Job == nil {
			return nil, errors.New("a job step carries no job")
		}
		return step.Job(ctx, inst)
	default:
		return nil, fmt.Errorf("no job for chain step %q", step.Type)
	}
}

// backupHasWorld returns ErrNoWorld for a stopped server whose savedir holds nothing but player
// lists. A running server's backup stops it first, which writes its world. Any other file, even
// what is left of a broken world, is left to the backup job, as is a savedir that cannot be read.
func backupHasWorld(inst *store.Instance) error {
	if instance.State(inst.State) != instance.StateStopped {
		return nil
	}
	if found, err := instance.HasWorldFiles(inst.DataDir); err == nil && !found {
		return ErrNoWorld
	}
	return nil
}

// submitStop stops a running server. A stopped one satisfies the step. A stop a schedule fires
// archives the world when the instance opted in; one a person runs in a chain does not.
func (c *Chainer) submitStop(ctx context.Context, inst *store.Instance, origin StepOrigin) (*store.Job, error) {
	state := instance.State(inst.State)
	if state == instance.StateStopped {
		return nil, fmt.Errorf("%w: the server is already stopped", errSatisfied)
	}
	if state != instance.StateRunning {
		return nil, fmt.Errorf("%w: it is %s", errWrongState, state)
	}
	return c.Stopper.Submit(ctx, &StopSubmission{
		Instance: inst, ContainerID: deref(inst.ContainerID),
		RequestedBy: origin.RequestedBy, ScheduleID: origin.ScheduleID,
		Archive: origin.ScheduleID != "", Audit: origin.Audit,
	})
}

// submitStart starts a stopped server, on a world its game cannot read when allowNewWorld. A running one
// satisfies the step.
func (c *Chainer) submitStart(
	ctx context.Context, inst *store.Instance, allowNewWorld bool, origin StepOrigin,
) (*store.Job, error) {
	state, containerID := instance.State(inst.State), deref(inst.ContainerID)
	if state == instance.StateRunning {
		return nil, fmt.Errorf("%w: the server is already running", errSatisfied)
	}
	if state != instance.StateStopped || containerID == "" {
		return nil, fmt.Errorf("%w: it is %s", errWrongState, state)
	}
	return c.Starter.Submit(ctx, &StartSubmission{
		Instance: inst, ContainerID: containerID, AllowNewWorld: allowNewWorld,
		RequestedBy: origin.RequestedBy, ScheduleID: origin.ScheduleID, Audit: origin.Audit,
	})
}

// submitRestart restarts a running server.
func (c *Chainer) submitRestart(ctx context.Context, inst *store.Instance, origin StepOrigin) (*store.Job, error) {
	state, containerID := instance.State(inst.State), deref(inst.ContainerID)
	if state != instance.StateRunning {
		return nil, fmt.Errorf("%w: it is %s", errWrongState, state)
	}
	if containerID == "" {
		return nil, errors.New("the instance has no container")
	}
	return c.Restarter.Submit(ctx, &RestartSubmission{
		Instance: inst, ContainerID: containerID,
		RequestedBy: origin.RequestedBy, ScheduleID: origin.ScheduleID, Audit: origin.Audit,
	})
}

// submitGameUpdate updates the game on a stopped server; step carries a person's consent to update a
// modded one, and to a build that cannot read the world. A schedule's leaves a skipped build alone.
func (c *Chainer) submitGameUpdate(
	ctx context.Context, inst *store.Instance, step *ChainStep, origin StepOrigin,
) (*store.Job, error) {
	if state := instance.State(inst.State); state != instance.StateStopped {
		return nil, fmt.Errorf("%w: a game update needs a stopped server, and it is %s", errWrongState, state)
	}
	return c.GameUpdater.Submit(ctx, &GameUpdateSubmission{
		Instance: inst, Confirmed: step.Confirmed, AllowNewWorld: step.AllowNewWorld,
		AllowSkipped: origin.ScheduleID == "",
		RequestedBy:  origin.RequestedBy, ScheduleID: origin.ScheduleID, Audit: origin.Audit,
		Within: origin.Within,
	})
}

// runStep carries out one step of the chain in against its instance and returns the finished job it ran, nil
// for a step that needed none.
func (c *Chainer) runStep(
	ctx context.Context, jh *jobs.Handle, in *ChainSubmission, step *ChainStep,
) (*store.Job, error) {
	id := in.Instance.ID
	origin := StepOrigin{ScheduleID: in.ScheduleID, RequestedBy: in.RequestedBy, Within: in.Space}
	switch step.Type {
	case StepWait:
		if err := jh.Sleep(ctx, time.Duration(step.Seconds)*time.Second); err != nil {
			return nil, fmt.Errorf("wait %d seconds: %w", step.Seconds, err)
		}
		return nil, nil
	case StepCommand:
		return nil, c.sendCommand(ctx, jh, id, step)
	case StepWaitFor:
		return nil, c.waitFor(ctx, jh, in, step)
	}
	inst, err := c.fresh(ctx, id)
	if err != nil {
		return nil, err
	}
	if restartsAServerStoppedAllAlong(in, step, inst) {
		return nil, fmt.Errorf("%w: the server is not running", errStepSkipped)
	}
	submit := func() (*store.Job, error) { return c.SubmitStep(ctx, inst, step, origin) }
	var job *store.Job
	if step.Type == StepJob {
		// A job the code supplies waits out another holding its lock, as a rollback's steps do.
		job, err = submitStep(ctx, jh, submit)
	} else {
		job, err = submit()
	}
	if errors.Is(err, errSatisfied) {
		if step.RequireSave {
			// Something else stopped the server since the chain began, and its save is not this
			// chain's to vouch for.
			return nil, errStoppedElsewhere
		}
		jh.Log(strings.TrimPrefix(err.Error(), errSatisfied.Error()+": "))
		return nil, nil
	}
	if errors.Is(err, ErrNoWorld) {
		return nil, fmt.Errorf("%w: %w", errStepSkipped, err)
	}
	if err != nil {
		return nil, err
	}
	return c.awaitStep(ctx, jh, step, inst, job)
}

// awaitStep waits for job, the job of step on inst as it was before the step, and returns its finished row.
// It also waits for what the step owes after it: a confirmed save for a stop that requires one, and the
// server running again after the backup of a running one.
func (c *Chainer) awaitStep(
	ctx context.Context, jh *jobs.Handle, step *ChainStep, inst *store.Instance, job *store.Job,
) (*store.Job, error) {
	row, err := c.waitChildRow(ctx, jh, job)
	if err != nil {
		return nil, err
	}
	if step.RequireSave && (row.Clean == nil || !*row.Clean) {
		return nil, errUnsavedStop
	}
	if step.Type == StepBackup && instance.State(inst.State) == instance.StateRunning {
		return row, c.awaitState(ctx, jh, inst.ID, instance.StateRunning)
	}
	return row, nil
}

// restartsAServerStoppedAllAlong reports whether step is a schedule's restart of a server that is
// stopped now and was stopped when the chain began. A server an earlier step stopped, or a chain
// a person started, fails the restart instead.
func restartsAServerStoppedAllAlong(in *ChainSubmission, step *ChainStep, inst *store.Instance) bool {
	return step.Type == StepRestart && in.ScheduleID != "" &&
		instance.State(in.Instance.State) == instance.StateStopped &&
		instance.State(inst.State) == instance.StateStopped
}

// sendCommand sends one console command, retrying while the server's RCON listener comes up.
// The step is skipped when the server is not running or has no command channel, unless it must
// be sent, in which case each of those fails the step.
func (c *Chainer) sendCommand(ctx context.Context, jh *jobs.Handle, id string, step *ChainStep) error {
	inst, err := c.fresh(ctx, id)
	if err != nil {
		return err
	}
	if instance.State(inst.State) != instance.StateRunning {
		return skipOrFail(step, "the server is not running")
	}
	if c.Commands == nil {
		return skipOrFail(step, "no command channel is configured")
	}
	sendCtx, cancel := context.WithTimeout(ctx, chainCommandTimeout+defaultSendWindow)
	defer cancel()
	reply, err := c.sendWhenReady(sendCtx, jh, inst, step.Command)
	switch {
	case err == nil:
		jh.Log("sent: " + step.Command)
		if reply = strings.TrimSpace(reply); reply != "" {
			jh.Log(reply)
		}
		return nil
	case errors.Is(err, jobs.ErrCancelRequested), ctx.Err() != nil:
		return err
	case errors.Is(err, command.ErrUnsupported):
		return skipOrFail(step, "the server has no RCON mod")
	case errors.Is(err, command.ErrInvalidState):
		return skipOrFail(step, "the server is not running")
	default:
		return fmt.Errorf("%w: %w", errCommandFailed, err)
	}
}

// errStepSkipped is a step that did nothing because the server could not take it; the chain
// goes on and counts it.
var errStepSkipped = errors.New("skipped")

// skipOrFail skips a command step for reason, or fails it when it must be sent.
func skipOrFail(step *ChainStep, reason string) error {
	if step.MustSend {
		return fmt.Errorf("%w: %s", errCommandFailed, reason)
	}
	return fmt.Errorf("%w: %s", errStepSkipped, reason)
}

// fresh reads the instance row again, since a step may follow one that changed it.
func (c *Chainer) fresh(ctx context.Context, id string) (*store.Instance, error) {
	inst, err := c.DB.InstanceByID(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("read instance %s: %w", id, err)
	}
	if inst == nil {
		return nil, fmt.Errorf("instance %s is gone", id)
	}
	return inst, nil
}

// defaultSendWindow is how long a command keeps being retried while the server's RCON listener
// comes up.
const defaultSendWindow = 30 * time.Second

// sendRetryInterval is the pause between attempts of a retried send.
const sendRetryInterval = 2 * time.Second

// sendWhenReady delivers line to a running server, retrying until the send window closes while the
// listener is not up yet. A send that reached the server, a refused command and a missing or
// stopped server are not retried. A cancel of jh ends the wait.
func (c *Chainer) sendWhenReady(
	ctx context.Context, jh *jobs.Handle, inst *store.Instance, line string,
) (string, error) {
	deadline := time.Now().Add(defaultSendWindow)
	for {
		reply, err := c.Commands.Send(ctx, inst, line)
		if err == nil {
			return reply, nil
		}
		if !retryableSend(err) || time.Now().After(deadline) {
			return "", fmt.Errorf("send %q: %w", line, err)
		}
		if err := jh.Sleep(ctx, sendRetryInterval); err != nil {
			return "", fmt.Errorf("send %q: %w", line, err)
		}
	}
}

// retryableSend reports whether a failed send may succeed if tried again shortly. A send that
// failed after the command reached the server is not retried: it may already be running.
func retryableSend(err error) bool {
	return !errors.Is(err, command.ErrUnsupported) && !errors.Is(err, command.ErrInvalidCommand) &&
		!errors.Is(err, command.ErrCommandForbidden) && !errors.Is(err, command.ErrNoReply) &&
		!errors.Is(err, command.ErrInvalidState)
}

// waitFor holds the chain until a condition of the running server holds or the step's limit
// passes. A limit that passes is a warning and the chain goes on. The step is skipped when the
// server is not running, since it can reach neither condition.
func (c *Chainer) waitFor(ctx context.Context, jh *jobs.Handle, in *ChainSubmission, step *ChainStep) error {
	inst, err := c.fresh(ctx, in.Instance.ID)
	if err != nil {
		return err
	}
	if instance.State(inst.State) != instance.StateRunning || inst.ContainerID == nil {
		return fmt.Errorf("%w: the server is not running", errStepSkipped)
	}
	req := waitRequest{limit: time.Duration(step.Seconds) * time.Second, unknown: in.UnknownPlayers}
	waitCtx, release := cancelOnRequest(ctx, jh)
	defer release()
	wait := conditions[step.Condition].wait
	if wait == nil {
		return fmt.Errorf("no condition %q to wait for", step.Condition)
	}
	err = wait(c, waitCtx, jh, inst, req)
	if err != nil && ctx.Err() == nil && waitCtx.Err() != nil {
		return jobs.ErrCancelRequested
	}
	return err
}

// waitReady waits for the running server's current boot to log that it is ready.
func (c *Chainer) waitReady(ctx context.Context, jh *jobs.Handle, inst *store.Instance, req waitRequest) error {
	limit := req.limit
	ready, err := c.Streams.AwaitReady(ctx, *inst.ContainerID, limit)
	switch {
	case ctx.Err() != nil:
		return fmt.Errorf("wait for the server to be ready: %w", ctx.Err())
	case err != nil:
		return fmt.Errorf("%w: %w", errWrongState, err)
	case ready:
		jh.Log("the server is ready")
	default:
		jh.Log(fmt.Sprintf("warning: the server did not report ready within %s; continuing", limit))
	}
	return nil
}

// waitEmpty waits for the server's own player count to read zero. An unknown count keeps
// waiting unless the chain's unknown-players policy is run. It fails if the server stops while
// it waits.
func (c *Chainer) waitEmpty(ctx context.Context, jh *jobs.Handle, inst *store.Instance, req waitRequest) error {
	reader := c.Streams.Open(inst.ID, *inst.ContainerID) //nolint:contextcheck // the reader outlives this wait
	counted, stopWatch := reader.WatchPlayers()
	defer stopWatch()
	stateChanged, stopStates := c.states.subscribe(inst.ID)
	defer stopStates()
	recheck := time.NewTicker(stateRecheck)
	defer recheck.Stop()
	timer := time.NewTimer(req.limit)
	defer timer.Stop()
	for {
		if err := c.requireState(ctx, inst.ID, instance.StateRunning); err != nil {
			return fmt.Errorf("wait for no players: %w", err)
		}
		if !Occupied(instance.StateRunning, reader.Players(), req.unknown) {
			jh.Log("no players are connected")
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("wait for no players: %w", ctx.Err())
		case <-timer.C:
			jh.Log(fmt.Sprintf("warning: players were still connected after %s; continuing", req.limit))
			return nil
		case <-stateChanged:
		case <-recheck.C:
		case <-counted:
		}
	}
}
