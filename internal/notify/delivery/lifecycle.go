package delivery

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/valminhq/valmin/internal/alerts"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/instance/control"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/notify"
	"github.com/valminhq/valmin/internal/store"
)

// lifecycleWait bounds how long a start or stop announcement waits for the finish transaction to
// commit.
const lifecycleWait = 2 * time.Minute

// joinCodeWait bounds how long a started crossplay server is waited on for its join code.
//
// ponytail: a fixed ceiling in case a build never logs the code; measure how late it can come
// before lowering it.
const joinCodeWait = 15 * time.Minute

// announceLifecycle is OnJobFinished's share of a start, restart, stop or update that succeeded.
// It runs apart from the finish transaction, which holds the writer the deliveries need.
//
// An update apply installs its game build through a game_update job of its own, which announces
// the build, so the apply announces only the mods it updated.
func (n *Notifier) announceLifecycle(ctx context.Context, fin *jobs.FinishedJob) {
	if fin.Status != jobs.StatusSucceeded || fin.InstanceID == nil {
		return
	}
	instanceID := *fin.InstanceID
	switch fin.Kind {
	case jobs.KindStart, jobs.KindRestart:
		n.background(ctx, func(ctx context.Context) { n.NotifyServerStarted(ctx, instanceID, joinCodeWait) })
	case jobs.KindStop:
		payload, _ := fin.Payload.(instance.StopPayload)
		n.background(ctx, func(ctx context.Context) {
			n.NotifyServerStopped(ctx, instanceID, payload.Reason, fin.RequestedBy, lifecycleWait)
		})
	case jobs.KindGameUpdate:
		payload, _ := fin.Payload.(control.GameUpdatePayload)
		n.background(ctx, func(ctx context.Context) { n.notifyNewBuild(ctx, instanceID, payload.FromBuild) })
	case jobs.KindUpdateApply:
		payload, _ := fin.Payload.(control.UpdateApplyPayload)
		if len(payload.Mods) == 0 {
			return
		}
		mods := make([]string, 0, len(payload.Mods))
		for _, m := range payload.Mods {
			mods = append(mods, m.FullName+" "+m.Version)
		}
		n.background(ctx, func(ctx context.Context) { n.NotifyGameUpdated(ctx, instanceID, "", mods) })
	}
}

// notifyNewBuild reports the build a game update installed, unless the server still runs from,
// the build it ran before.
func (n *Notifier) notifyNewBuild(ctx context.Context, instanceID, from string) {
	inst, err := n.DB.InstanceByID(ctx, instanceID)
	if err != nil || inst == nil {
		slog.WarnContext(ctx, "read instance for an update notification",
			slog.String("instance_id", instanceID), slog.Any("error", err))
		return
	}
	build := instance.InstalledBuilds([]store.Instance{*inst})[inst.ID]
	if build == "" || build == from {
		return
	}
	n.NotifyGameUpdated(ctx, instanceID, build, nil)
}

// NotifyGameUpdated reports an update installed on a server to the game_updated rules covering
// it: build is the game build it moved to, empty when the game did not change, and mods the mods
// updated. A copy made to test updates is never reported.
func (n *Notifier) NotifyGameUpdated(ctx context.Context, instanceID, build string, mods []string) {
	if len(n.rulesFor(ctx, alerts.KindGameUpdated, instanceID)) == 0 {
		return
	}
	inst, err := n.DB.InstanceByID(ctx, instanceID)
	if err != nil || inst == nil {
		slog.WarnContext(ctx, "read instance for an update notification",
			slog.String("instance_id", instanceID), slog.Any("error", err))
		return
	}
	if inst.TestOf != nil {
		return
	}
	at := time.Now().UTC()
	n.emitByRules(ctx, alerts.KindGameUpdated, instanceID, func(p *alerts.ParamsWire) *notify.Event {
		return &notify.Event{
			InstanceID: inst.ID, InstanceName: inst.Name,
			Detail: shown(p, []shownField{
				{alerts.FieldBuild, "Game build", build},
				{alerts.FieldMods, "Mods updated", strings.Join(mods, ", ")},
				{alerts.FieldTime, "Updated", formatInstant(at, p.Location())},
			}),
		}
	})
}

// NotifyUpdateTest reports an update test that ended to the update_test_finished rules covering
// its server: whether it failed, how the copy's mods loaded and whether the updates are being
// applied, with what the copy runs that the server does not.
func (n *Notifier) NotifyUpdateTest(ctx context.Context, res *control.UpdateTestResult) {
	inst := res.Instance
	if len(n.rulesFor(ctx, alerts.KindUpdateTestFinished, inst.ID)) == 0 {
		return
	}
	var build string
	var mods, failed []string
	if c := res.Changes; c != nil {
		if c.GameNewer() {
			build = c.SourceBuildID + " to " + c.CopyBuildID
		}
		for _, m := range c.Mods {
			mods = append(mods, m.FullName+" "+m.Version)
		}
	}
	if v := res.Verdict; v != nil {
		for _, f := range v.Failed {
			failed = append(failed, f.FullName)
		}
		for _, name := range v.CrashedNames(instance.CrashBeforeLoaded) {
			failed = append(failed, name+" (crashed)")
		}
	}
	at := time.Now().UTC()
	n.emitByRules(ctx, alerts.KindUpdateTestFinished, inst.ID, func(p *alerts.ParamsWire) *notify.Event {
		return &notify.Event{
			InstanceID: inst.ID, InstanceName: inst.Name,
			Detail: shown(p, []shownField{
				{alerts.FieldStatus, "Result", updateTestStatus(res)},
				{alerts.FieldBuild, "Game build", build},
				{alerts.FieldMods, "Mods updated", strings.Join(mods, ", ")},
				{alerts.FieldFailedMods, "Failed to load", strings.Join(failed, ", ")},
				{alerts.FieldTime, "Finished", formatInstant(at, p.Location())},
			}),
		}
	})
}

// updateTestStatus is an update test's result as one sentence. Why an apply did not happen is
// given only when the test passed, since otherwise the verdict already says it.
func updateTestStatus(res *control.UpdateTestResult) string {
	if res.Error != "" {
		return "The test failed: " + res.Error
	}
	verdict, passed := "Every mod loaded.", true
	switch result := res.Verdict.Result(); {
	case res.Verdict == nil:
		verdict, passed = "The copy started, but its mods could not be checked.", false
	case result == control.TestNeedsLook:
		verdict, passed = "The test needs a look: "+strings.Join(res.Verdict.Problems(), "; ")+".", false
	case res.Verdict.Doubt == control.DoubtNewWorld:
		verdict, passed = "The test failed: "+strings.Join(res.Verdict.Problems(), "; ")+".", false
	case result == control.TestFailed:
		verdict, passed = "Not every mod loaded: "+strings.Join(res.Verdict.Problems(), "; ")+".", false
	case res.Verdict.NoMods:
		verdict = "The copy started and reported ready; the server has no mods to check."
	}
	switch {
	case res.Applying && res.Unchanged():
		return verdict + " The copy runs nothing newer than the server, so it is being removed."
	case res.Applying:
		return verdict + " The updates are being applied."
	case res.NotApplied != "" && passed:
		return verdict + " Not applied: " + res.NotApplied + "."
	case res.NotApplied != "":
		return verdict + " Not applied."
	}
	return verdict
}

// NotifyServerStarted reports a server that reached running to the server_started rules
// covering it. Nobody can join before the server logs that its world loaded, nor a crossplay
// server before it logs its join code, so the message waits up to wait for both and is sent
// without them only after that. A server that stops while waited on is not reported.
func (n *Notifier) NotifyServerStarted(ctx context.Context, instanceID string, wait time.Duration) {
	rules := n.rulesFor(ctx, alerts.KindServerStarted, instanceID)
	if len(rules) == 0 {
		return
	}
	var code string
	inst := n.awaitState(ctx, instanceID, instance.StateRunning, wait, func(inst *store.Instance) bool {
		if n.Ready != nil && !n.Ready(ctx, inst) {
			return false
		}
		if !inst.Crossplay {
			return true
		}
		join := n.joinSession(instanceID)
		code = joinCodeText(join)
		return join.Code != ""
	})
	if inst == nil {
		return
	}
	at := time.Now().UTC()
	n.emitByRules(ctx, alerts.KindServerStarted, instanceID, func(p *alerts.ParamsWire) *notify.Event {
		return &notify.Event{
			InstanceID: inst.ID, InstanceName: inst.Name,
			Detail: shown(p, []shownField{
				{alerts.FieldServerName, "Server name", inst.ServerName},
				{alerts.FieldWorld, "World", inst.WorldName},
				{alerts.FieldJoinCode, "Join code", code},
				{alerts.FieldPort, "Port", strconv.Itoa(inst.BasePort)},
				{alerts.FieldTime, "Started", formatInstant(at, p.Location())},
			}),
		}
	})
}

// NotifyServerStopped reports a server the panel stopped to the server_stopped rules covering it,
// with why: the reason the panel stopped it for, or else the user who asked.
func (n *Notifier) NotifyServerStopped(
	ctx context.Context, instanceID string, reason instance.StopReason, requestedBy string, wait time.Duration,
) {
	if len(n.rulesFor(ctx, alerts.KindServerStopped, instanceID)) == 0 {
		return
	}
	inst := n.awaitState(ctx, instanceID, instance.StateStopped, wait, nil)
	if inst == nil {
		return
	}
	why := n.stopReason(ctx, inst, reason, requestedBy)
	at := time.Now().UTC()
	n.emitByRules(ctx, alerts.KindServerStopped, instanceID, func(p *alerts.ParamsWire) *notify.Event {
		return &notify.Event{
			InstanceID: inst.ID, InstanceName: inst.Name,
			Detail: shown(p, []shownField{
				{alerts.FieldReason, "Reason", why},
				{alerts.FieldServerName, "Server name", inst.ServerName},
				{alerts.FieldWorld, "World", inst.WorldName},
				{alerts.FieldTime, "Stopped", formatInstant(at, p.Location())},
			}),
		}
	})
}

// stopReason says why a server was stopped, in words.
func (n *Notifier) stopReason(
	ctx context.Context, inst *store.Instance, reason instance.StopReason, requestedBy string,
) string {
	switch reason {
	case instance.StopNoPlayers:
		return fmt.Sprintf("No players for %d minutes", inst.AutoStopMinutes)
	case instance.StopPowerCut:
		return "Planned power cut"
	}
	if requestedBy != "" {
		u, err := n.DB.UserByID(ctx, requestedBy)
		if err != nil {
			slog.WarnContext(ctx, "read the user who stopped a server", slog.Any("error", err))
		}
		if u != nil {
			return "Stopped by " + u.Username
		}
	}
	return "Stopped from the panel"
}

// awaitState polls the instance until it is in state and ready accepts it, or wait passes. The
// instance is returned once it reached state even if ready never did, and nil if it never did or
// left state again before ready accepted it.
//
// ponytail: one-second polling per announcement; subscribe to state and join-code changes if
// starts ever come in bursts large enough to matter.
func (n *Notifier) awaitState(
	ctx context.Context, instanceID string, state instance.State, wait time.Duration,
	ready func(*store.Instance) bool,
) *store.Instance {
	deadline := time.Now().Add(wait)
	var reached *store.Instance
	for {
		inst, err := n.DB.InstanceByID(ctx, instanceID)
		if err != nil {
			slog.WarnContext(ctx, "read instance for a lifecycle notification",
				slog.String("instance_id", instanceID), slog.Any("error", err))
		}
		switch {
		case inst != nil && inst.State == string(state):
			reached = inst
			if ready == nil || ready(inst) {
				return inst
			}
		case inst != nil && reached != nil:
			return nil
		}
		if !time.Now().Before(deadline) {
			return reached
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(time.Second):
		}
	}
}

func (n *Notifier) joinSession(instanceID string) instance.JoinSession {
	if n.JoinSession == nil {
		return instance.JoinSession{}
	}
	return n.JoinSession(instanceID)
}

// joinCodeText is a session's join code as a message shows it, with a note when the server
// registered without an address.
func joinCodeText(s instance.JoinSession) string {
	if s.Code == "" || !s.AddressMissing {
		return s.Code
	}
	return s.Code + " (may not work: if friends cannot join, restart the server)"
}
