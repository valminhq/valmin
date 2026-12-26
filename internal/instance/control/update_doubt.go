package control

import (
	"context"
	"errors"
	"fmt"

	"github.com/valminhq/valmin/internal/backup"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/store"
)

// TestDoubt is why an update test that ran to the end does not prove the update works, "" when
// nothing speaks against it.
type TestDoubt string

const (
	// DoubtNotReady is a copy still running that had not logged that it was ready in time.
	DoubtNotReady TestDoubt = "not_ready"
	// DoubtNotSaved is a copy that stopped without confirming it saved its world.
	DoubtNotSaved TestDoubt = "not_saved"
	// DoubtWorldShrunk is a copy that saved a world of under half the size it was given.
	DoubtWorldShrunk TestDoubt = "world_shrunk"
	// DoubtNewWorld is a copy that started a new world instead of loading the one it was given. It
	// fails the test.
	DoubtNewWorld TestDoubt = "new_world"
)

// Reason is d as a phrase for a person, "" for no doubt.
func (d TestDoubt) Reason() string {
	switch d {
	case DoubtNotReady:
		return "the copy had not reported that it was ready when it was checked"
	case DoubtNotSaved:
		return "the copy did not confirm that it saved its world when it stopped"
	case DoubtWorldShrunk:
		return "the copy saved a world of less than half its size before the test"
	case DoubtNewWorld:
		return "the copy started a new world instead of loading the server's"
	}
	return ""
}

// TestResult is how an update test that ran to the end came out.
type TestResult string

const (
	// TestPassed is a test nothing speaks against, the only one applied unattended.
	TestPassed TestResult = "passed"
	// TestNeedsLook is a test that found nothing broken but could not confirm the update works.
	TestNeedsLook TestResult = "needs_look"
	// TestFailed is a test whose copy started a new world or did not load every mod, or where one
	// crashed while loading in a way it does not on the server.
	TestFailed TestResult = "failed"
)

// Result judges the test: passed without any problem, failed when the copy started a new world, a
// mod broke or, with no doubt to explain it, the loader's log is missing or cut short, and otherwise
// a look is needed. A verdict that could not be read, nil, needs a look.
func (v *TestVerdict) Result() TestResult {
	switch {
	case v == nil:
		return TestNeedsLook
	case len(v.Problems()) == 0:
		return TestPassed
	case v.Doubt == DoubtNewWorld, v.modsFailed(), v.Doubt == "" && (v.Load == nil || !v.Load.Complete):
		return TestFailed
	}
	return TestNeedsLook
}

// modsFailed reports whether the loader named a mod it could not load, a mod newly crashed while
// loading, or the loader finished without accounting for every one.
func (v *TestVerdict) modsFailed() bool {
	if v.Load == nil {
		return false
	}
	if len(v.Load.Failed) > 0 || len(v.CrashedNames(instance.CrashBeforeLoaded)) > 0 {
		return true
	}
	return v.Load.Complete && (len(v.NotSeen) > 0 || v.Load.Discrepancy() != "")
}

// confirmSave stops the running copy and says what its world gives cause to doubt: no confirmed
// save, whatever kept the stop from confirming one, a new world, or one of under half the size it
// got. Only a cancel, a shutdown or a world that cannot be judged is an error.
func (t *UpdateTester) confirmSave(
	ctx context.Context, jh *jobs.Handle, copyInst *store.Instance, got copied,
) (TestDoubt, error) {
	_, err := t.Chainer.runStep(ctx, jh, trialChain(copyInst, ""), &ChainStep{Type: StepStop, RequireSave: true})
	switch {
	case ctx.Err() != nil:
		return "", fmt.Errorf("confirm the copy's save: %w", ctx.Err())
	case errors.Is(err, jobs.ErrCancelRequested), errors.Is(err, jobs.ErrShuttingDown):
		return "", err
	case err != nil:
		jh.Log("warning: the copy's save was not confirmed: " + err.Error())
		return DoubtNotSaved, nil //nolint:nilerr // logged above; it is the doubt, not a failure
	}
	// The stop is the last chance for a line that came late.
	stopped, err := t.Chainer.fresh(ctx, copyInst.ID)
	if err != nil {
		return "", err
	}
	switch isNew, err := t.startedNewWorld(ctx, jh, stopped, got, 0); {
	case err != nil:
		return "", err
	case isNew:
		return DoubtNewWorld, nil
	}
	saved, err := worldBytes(copyInst)
	if err != nil {
		return "", err
	}
	if backup.Shrunk(saved, got.worldBytes) {
		jh.Log(fmt.Sprintf(
			"warning: the copy was given a world of %d bytes and saved one of %d", got.worldBytes, saved))
		return DoubtWorldShrunk, nil
	}
	jh.Log("the copy saved its world when it was stopped")
	return "", nil
}

// worldBytes is the size of inst's selected world on disk, 0 when it has none.
func worldBytes(inst *store.Instance) (int64, error) {
	scan, err := backup.ScanWorlds(instance.WorldsDir(inst.DataDir))
	if err != nil {
		return 0, fmt.Errorf("measure the world of %s: %w", inst.Name, err)
	}
	if world := scan[inst.WorldName]; world != nil {
		return world.Bytes, nil
	}
	return 0, nil
}
