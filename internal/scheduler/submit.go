package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/valminhq/valmin/internal/errcode"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/store"
)

// Submitter turns due schedules into jobs or recorded skips.
type Submitter struct {
	DB             *store.DB
	SubmitGlobal   func(context.Context, *store.Schedule, jobs.Kind) error
	SubmitInstance func(context.Context, *store.Schedule, *store.Instance) error
}

// Enqueue submits the job sc asks for, or records why the run was skipped.
func (s *Submitter) Enqueue(ctx context.Context, sc *store.Schedule, kind jobs.Kind, global bool) error {
	if global {
		err := s.SubmitGlobal(ctx, sc, kind)
		if err == nil {
			return nil
		}
		return s.recordSkip(ctx, sc, kind, nil, err)
	}
	if sc.InstanceID == nil {
		return fmt.Errorf("schedule %s of kind %s names no instance", sc.ID, sc.Kind)
	}
	inst, err := s.DB.InstanceByID(ctx, *sc.InstanceID)
	if err != nil {
		return fmt.Errorf("read instance %s: %w", *sc.InstanceID, err)
	}
	if inst == nil {
		return nil
	}
	soon, err := s.DB.PowerCutWithin(ctx, time.Now().UTC(), ShutdownQuietLead)
	if err != nil {
		return fmt.Errorf("read planned power cuts: %w", err)
	}
	if soon {
		return s.recordSkip(ctx, sc, kind, inst, errors.New("a power cut is planned within minutes"))
	}
	if !claimableFrom(kind, instance.State(inst.State)) {
		return s.recordSkip(
			ctx,
			sc,
			kind,
			inst,
			fmt.Errorf("the instance was %s, which %s cannot run from", inst.State, kind),
		)
	}
	if err := s.SubmitInstance(ctx, sc, inst); err != nil {
		return s.recordSkip(ctx, sc, kind, inst, err)
	}
	return nil
}

func claimableFrom(kind jobs.Kind, state instance.State) bool {
	for _, allowed := range instance.AllowedFrom(kind) {
		if state == allowed {
			return true
		}
	}
	return false
}

// recordSkip records a skipped run, under the error code its cause names. A cause with a code and a lock conflict
// are stored as themselves, without the submission wrappers above them.
func (s *Submitter) recordSkip(
	ctx context.Context,
	sc *store.Schedule,
	kind jobs.Kind,
	inst *store.Instance,
	cause error,
) error {
	code, reason := errcode.Internal.String(), cause.Error()
	var coded interface {
		error
		Code() errcode.Code
	}
	if errors.As(cause, &coded) {
		code, reason = coded.Code().String(), coded.Error()
	}
	var conflict *store.JobConflict
	if errors.As(cause, &conflict) {
		code, reason = errcode.JobInProgress.String(), conflict.Error()
	}
	row := &store.Job{ID: store.NewID(), Kind: kind.String(), ScheduleID: &sc.ID, LockKey: jobs.GlobalLockKey(kind)}
	if inst != nil {
		row.InstanceID = &inst.ID
		row.InstanceName = inst.Name
		row.LockKey = jobs.InstanceLockKey(inst.ID)
	}
	if err := s.DB.RecordSkippedRun(ctx, row, code, "This scheduled run was skipped: "+reason); err != nil {
		return fmt.Errorf("record skipped run of schedule %s: %w", sc.ID, err)
	}
	slog.InfoContext(
		ctx,
		"scheduled run skipped",
		slog.String("schedule_id", sc.ID),
		slog.String("kind", kind.String()),
		slog.String("reason", reason),
	)
	return nil
}
