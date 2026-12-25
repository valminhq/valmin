package control

import (
	"context"
	"fmt"

	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/store"
)

// BuildSkippedError refuses to install a game build the server skips.
type BuildSkippedError struct{ BuildID string }

func (e *BuildSkippedError) Error() string {
	return fmt.Sprintf("game build %s is skipped for this server", e.BuildID)
}

// NothingToTestError refuses an update test with nothing to try. Reason is a clause that says why.
type NothingToTestError struct{ Reason string }

func (e *NothingToTestError) Error() string { return e.Reason }

// ObserveGame compares the build inst runs with the last successful update check and what inst skips.
func ObserveGame(ctx context.Context, db *store.DB, inst *store.Instance) (instance.BuildStatus, error) {
	observed, err := lastObservedBuild(ctx, db)
	if err != nil {
		return instance.BuildStatus{}, err
	}
	skips, err := db.UpdateSkips(ctx, inst.ID)
	if err != nil {
		return instance.BuildStatus{}, err
	}
	return instance.ObserveBuild(inst, observed, skips), nil
}

// NoGameUpdate says why a server with status has no game update to install unattended, "" when it has one.
func NoGameUpdate(status *instance.BuildStatus) string {
	switch {
	case status.Skipped && status.Head == "":
		return "this server skips a game build, and the newest build of its branch is not known"
	case status.Skipped:
		return (&BuildSkippedError{BuildID: status.Head}).Error()
	case status.Available == nil:
		return "the newest build of this server's branch is not known yet"
	case !*status.Available:
		return "the game is current"
	}
	return ""
}

// Narrow leaves in sub only the updates that are pending: the game unless the last check found it current or
// the server skips it, and the mods when one has an update. With none left it returns a NothingToTestError.
func (t *UpdateTester) Narrow(ctx context.Context, sub *UpdateTestSubmission) error {
	status, err := ObserveGame(ctx, t.DB, sub.Instance)
	if err != nil {
		return err
	}
	mods, err := t.PendingMods(ctx, sub.Instance.ID)
	if err != nil {
		return err
	}
	const noMods = "no mod updates are pending"
	reason := NoGameUpdate(&status)
	switch {
	case !sub.Game:
		reason = noMods
	case sub.Mods && status.Skipped:
		reason += ", and " + noMods
	case sub.Mods:
		reason = "no game or mod updates are pending"
	}
	unknown := status.Available == nil && !status.Skipped
	sub.Game = sub.Game && (unknown || (status.Available != nil && *status.Available))
	sub.Mods = sub.Mods && len(mods) > 0
	if !sub.Game && !sub.Mods {
		return &NothingToTestError{Reason: reason}
	}
	return nil
}

// skippedChange says which of changes the server srcID skips, "" when it skips none of them. Nil changes, which
// could not be read, may hold a skipped one and are a reason too.
func skippedChange(ctx context.Context, db *store.DB, srcID string, changes *TestChanges) (string, error) {
	if changes == nil {
		return "what the copy runs could not be read", nil
	}
	skips, err := db.UpdateSkips(ctx, srcID)
	if err != nil {
		return "", err
	}
	p := newApplyPayload("", *changes)
	if skips.Build(p.BuildID) {
		return (&BuildSkippedError{BuildID: p.BuildID}).Error(), nil
	}
	for _, m := range p.Mods {
		if skips.Mod(m.FullName, m.Version) {
			return fmt.Sprintf("%s %s is skipped for this server", m.FullName, m.Version), nil
		}
	}
	return "", nil
}
