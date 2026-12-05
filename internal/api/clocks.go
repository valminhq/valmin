package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/valminhq/valmin/internal/command"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/instance/control"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/scheduler"
	"github.com/valminhq/valmin/internal/store"
)

func (s *Schedules) announce(sc *store.Schedule) {
	if s.Hub != nil && sc.InstanceID != nil {
		s.Hub.PublishMaintenance(*sc.InstanceID)
	}
}

func (s *Schedules) Occupied(ctx context.Context, sc *store.Schedule) bool {
	spec, ok := scheduleKinds[sc.Kind]
	if !ok || sc.InstanceID == nil {
		return false
	}
	if spec.chain {
		steps, err := control.ParseChainPayload(sc.Payload)
		if err != nil {
			return false
		}
		spec = spec.forSteps(steps)
	}
	if !spec.playerAware {
		return false
	}
	inst, err := s.DB.InstanceByID(ctx, *sc.InstanceID)
	if err != nil {
		slog.WarnContext(ctx, "scheduled run held: instance could not be read",
			slog.String("schedule_id", sc.ID), slog.Any("error", err))
		return true
	}
	if inst == nil {
		return false
	}
	var players *int
	if reader := s.Instances.Streams.Reader(inst.ID); reader != nil {
		players = reader.Players()
	}
	return control.Occupied(instance.State(inst.State), players, sc.UnknownPlayers)
}

func (s *Schedules) Warn(ctx context.Context, sc *store.Schedule, left time.Duration) bool {
	if sc.InstanceID == nil {
		return true
	}
	inst, err := s.DB.InstanceByID(ctx, *sc.InstanceID)
	if err != nil {
		slog.WarnContext(ctx, "players not warned: instance could not be read",
			slog.String("schedule_id", sc.ID), slog.String("instance_id", *sc.InstanceID), slog.Any("error", err))
		return false
	}
	if inst == nil {
		return true
	}
	steps, err := scheduledSteps(sc)
	if err != nil {
		slog.WarnContext(ctx, "players not warned: the schedule's steps could not be read",
			slog.String("schedule_id", sc.ID), slog.Any("error", err))
		return true
	}
	return s.Instances.say(ctx, inst, control.PlayerWarning(steps, left))
}

func (h *Instances) say(ctx context.Context, inst *store.Instance, line string) bool {
	if h.Commands == nil {
		return true
	}
	ctx, cancel := context.WithTimeout(ctx, warnTimeout)
	defer cancel()
	_, err := h.Commands.Send(ctx, inst, "say "+line)
	switch {
	case err == nil:
		slog.InfoContext(ctx, "players warned", slog.String("instance_id", inst.ID), slog.String("line", line))
	case errors.Is(err, command.ErrUnsupported), errors.Is(err, command.ErrInvalidState):
	default:
		slog.WarnContext(ctx, "players could not be warned",
			slog.String("instance_id", inst.ID), slog.Any("error", err))
		return false
	}
	return true
}

const warnTimeout = 15 * time.Second

func (s *Schedules) Enqueue(ctx context.Context, sc *store.Schedule) error {
	spec, ok := scheduleKinds[sc.Kind]
	if !ok {
		return fmt.Errorf("schedule %s names kind %q, which this build cannot run", sc.ID, sc.Kind)
	}
	if err := s.submitter().Enqueue(ctx, sc, spec.runs(), spec.global); err != nil {
		return fmt.Errorf("enqueue schedule %s: %w", sc.ID, err)
	}
	return nil
}

func (s *Schedules) submitter() *scheduler.Submitter {
	return &scheduler.Submitter{
		DB:             s.DB,
		SubmitGlobal:   s.submitScheduledGlobal,
		SubmitInstance: s.submitScheduledInstance,
	}
}

func (s *Schedules) submitScheduledGlobal(ctx context.Context, sc *store.Schedule, kind jobs.Kind) error {
	switch kind {
	case jobs.KindPrune:
		_, err := s.Instances.ctl.Pruner.Submit(ctx, sc.ID)
		if err != nil {
			return fmt.Errorf("submit scheduled prune: %w", err)
		}
		return nil
	case jobs.KindUpdateCheck:
		_, err := s.Instances.ctl.UpdateChecker.Submit(ctx, sc.ID)
		if err != nil {
			return fmt.Errorf("submit scheduled update check: %w", err)
		}
		return nil
	case jobs.KindAlertScan:
		_, err := s.Instances.alerts.Submit(ctx, sc.ID)
		if err != nil {
			return fmt.Errorf("submit scheduled alert scan: %w", err)
		}
		return nil
	default:
		return fmt.Errorf("no runner for global kind %s", kind)
	}
}

// submitScheduledInstance submits what a due instance schedule runs.
func (s *Schedules) submitScheduledInstance(ctx context.Context, sc *store.Schedule, inst *store.Instance) error {
	_, err := s.submitSchedule(ctx, sc, inst, control.StepOrigin{ScheduleID: sc.ID})
	return err
}

// submitSchedule submits what instance schedule sc runs on inst, attributed to origin. A chain
// or a game update runs as a chain job; a backup or restart is its one step, submitted as that
// step's own job.
func (s *Schedules) submitSchedule(
	ctx context.Context, sc *store.Schedule, inst *store.Instance, origin control.StepOrigin,
) (*store.Job, error) {
	switch sc.Kind {
	case jobs.KindUpdateTest.String():
		return s.submitUpdateTest(ctx, sc, inst, origin)
	case jobs.KindGameUpdate.String():
		return s.submitTestedUpdate(ctx, sc, inst, origin)
	}
	steps, err := scheduledSteps(sc)
	if err != nil {
		return nil, err
	}
	chainer := s.Instances.ctl.Chainer
	if sc.Kind == jobs.KindChain.String() {
		return chainer.Submit(ctx, &control.ChainSubmission{
			Instance: inst, Steps: steps, ScheduleID: origin.ScheduleID, RequestedBy: origin.RequestedBy,
			Audit: origin.Audit, Kind: jobs.KindChain, Payload: control.ChainPayload{Steps: steps},
			UnknownPlayers: sc.UnknownPlayers,
		})
	}
	return chainer.SubmitStep(ctx, inst, &steps[0], origin)
}

// errNothingToTest is an update test with no game or mod update to try.
var errNothingToTest = errors.New("no game or mod updates are pending")

// updateNotDueError is a scheduled update with nothing to test now, and why.
type updateNotDueError struct{ reason string }

func (e *updateNotDueError) Error() string { return e.reason }

// submitTestedUpdate queues the run of game update schedule sc on inst: test the update on a
// copy, then warn and wait for players when sc waits for them and the clock started the run,
// and apply a clean copy. A run
// with no newer build to test, or held back by wait_for_mod_release, is refused with an
// *updateNotDueError, which the scheduler records as a skip.
func (s *Schedules) submitTestedUpdate(
	ctx context.Context, sc *store.Schedule, inst *store.Instance, origin control.StepOrigin,
) (*store.Job, error) {
	opts := readUpdateSchedule(sc)
	status, err := observeUpdateStatus(ctx, s.DB, inst)
	if err != nil {
		return nil, err
	}
	switch {
	case status.UpdateAvailable == nil:
		return nil, &updateNotDueError{"the newest build of this server's branch is not known yet"}
	case !*status.UpdateAvailable:
		return nil, &updateNotDueError{"the game is current"}
	}
	if err := s.requireModRelease(ctx, inst, opts.WaitForModRelease); err != nil {
		return nil, err
	}
	var wait time.Duration
	if sc.WaitForEmpty && origin.RequestedBy == "" {
		wait = sc.MaxDeferral
	}
	steps := control.TestedUpdateSteps(opts.UpdateMods, wait)
	return s.Instances.ctl.Chainer.Submit(ctx, &control.ChainSubmission{
		Instance: inst, Steps: steps, ScheduleID: origin.ScheduleID, RequestedBy: origin.RequestedBy,
		Audit: origin.Audit, Kind: jobs.KindUpdateTest, Payload: control.ChainPayload{Steps: steps},
		UnknownPlayers: sc.UnknownPlayers,
	})
}

// requireModRelease refuses with an *updateNotDueError when gated and no mod of inst has a
// release newer than its game build.
func (s *Schedules) requireModRelease(ctx context.Context, inst *store.Instance, gated bool) error {
	if !gated {
		return nil
	}
	ok, reason, err := control.ModReleasedSince(ctx, s.DB, inst)
	if err != nil || ok {
		return err
	}
	return &updateNotDueError{reason}
}

// pendingUpdates reports what an update test of inst could try: the game unless the last check
// found it current, and the mods when any update is pending.
func pendingUpdates(
	ctx context.Context, db *store.DB, tester *control.UpdateTester, inst *store.Instance,
) (game, mods bool, err error) {
	status, err := observeUpdateStatus(ctx, db, inst)
	if err != nil {
		return false, false, err
	}
	pending, err := tester.PendingMods(ctx, inst.ID)
	if err != nil {
		return false, false, err
	}
	return status.UpdateAvailable == nil || *status.UpdateAvailable, len(pending) > 0, nil
}

// submitUpdateTest queues the update test schedule sc runs on inst: the game unless the last
// check found it current, and the mods when any update is pending. With neither it refuses with
// errNothingToTest, and held back by wait_for_mod_release with an *updateNotDueError.
func (s *Schedules) submitUpdateTest(
	ctx context.Context, sc *store.Schedule, inst *store.Instance, origin control.StepOrigin,
) (*store.Job, error) {
	tester := s.Instances.ctl.UpdateTester
	game, mods, err := pendingUpdates(ctx, s.DB, tester, inst)
	if err != nil {
		return nil, err
	}
	if !game && !mods {
		return nil, errNothingToTest
	}
	opts := readUpdateSchedule(sc)
	if err := s.requireModRelease(ctx, inst, opts.WaitForModRelease); err != nil {
		return nil, err
	}
	job, err := tester.Submit(ctx, &control.UpdateTestSubmission{
		Instance: inst, Game: game, Mods: mods, Apply: opts.Apply,
		RequestedBy: origin.RequestedBy, ScheduleID: origin.ScheduleID, Audit: origin.Audit,
	})
	if err != nil {
		return nil, fmt.Errorf("submit scheduled update test: %w", err)
	}
	return job, nil
}
