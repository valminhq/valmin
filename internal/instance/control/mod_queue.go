package control

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/valminhq/valmin/internal/authz"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/mods/manager"
	"github.com/valminhq/valmin/internal/scheduler"
	"github.com/valminhq/valmin/internal/store"
)

// ModQueue applies the mod changes queued while a server ran once it is stopped, then gives a
// server a restart stopped for them the start it is owed. Queued updates from one requester run
// as one job, so the world is archived once and the updates resolve together; every other change
// runs as its own job, oldest first.
type ModQueue struct {
	DB        *store.DB
	Authz     *authz.Authz
	Installer *manager.Installer
	Starter   *Starter
	// PublishMods tells clients an instance's mods or queue changed. It may be nil.
	PublishMods func(instanceID string)
	// inFlight holds the instances with a queued job submitted and not yet seen finished. Only
	// Drain touches it, and Drain runs on the supervisor's goroutine alone.
	inFlight map[string]bool
}

// Drain submits the next step for every instance with a queue. An instance that is busy or
// not stopped is left for a later pass.
func (q *ModQueue) Drain(ctx context.Context) {
	ids, err := q.DB.InstancesWithModQueue(ctx)
	if err != nil {
		slog.WarnContext(ctx, "could not read the mod install queue", slog.Any("error", err))
		return
	}
	for _, id := range ids {
		if err := q.step(ctx, id); err != nil {
			slog.WarnContext(ctx, "mod install queue step failed, will retry",
				slog.String("instance_id", id), slog.Any("error", err))
		}
	}
	q.announceFinished(ctx)
}

// announceFinished publishes once for each instance whose queued job has released its lock with
// nothing submitted after it.
func (q *ModQueue) announceFinished(ctx context.Context) {
	if len(q.inFlight) == 0 {
		return
	}
	held, err := q.DB.HeldLockKeys(ctx)
	if err != nil {
		slog.WarnContext(ctx, "could not read held locks for the mod queue", slog.Any("error", err))
		return
	}
	for id := range q.inFlight {
		if !held[jobs.InstanceLockKey(id)] {
			delete(q.inFlight, id)
			q.publish(id)
		}
	}
}

// submitted records a queued job submitted for instanceID and announces the queue change.
func (q *ModQueue) submitted(instanceID string) {
	if q.inFlight == nil {
		q.inFlight = map[string]bool{}
	}
	q.inFlight[instanceID] = true
	q.publish(instanceID)
}

func (q *ModQueue) publish(instanceID string) {
	if q.PublishMods != nil {
		q.PublishMods(instanceID)
	}
}

func (q *ModQueue) step(ctx context.Context, id string) error {
	inst, err := q.DB.InstanceByID(ctx, id)
	if err != nil || inst == nil {
		return err
	}
	if st := instance.State(inst.State); st != instance.StateStopped {
		if st == instance.StateRunning || st == instance.StateStarting {
			// Started by someone else: the owed start is spent, the installs wait for the next stop.
			return q.DB.ClearQueuedModStart(ctx, id)
		}
		return nil
	}
	if held, err := q.held(ctx, id); err != nil || held {
		return err
	}

	queued, err := q.DB.QueuedModInstalls(ctx, id)
	if err != nil {
		return err
	}
	if len(queued) == 0 {
		return q.startOwed(ctx, inst)
	}
	targets, err := q.updateBatch(ctx, id, queued)
	if err != nil {
		return err
	}
	if len(targets) < 2 {
		return q.applyNext(ctx, inst, &queued[0])
	}
	return q.installUpdates(ctx, inst, &queued[0], targets)
}

// held reports whether the stopped server id has to be left as it is for now: by an unfinished operation, by a
// rollback, or ahead of a power cut, after which its queue goes on.
func (q *ModQueue) held(ctx context.Context, id string) (bool, error) {
	if op, err := q.DB.OpenOperation(ctx, id); err != nil || op != nil {
		return true, err
	}
	if rolling, err := q.inRollback(ctx, id); err != nil || rolling {
		return true, err
	}
	return q.DB.PowerCutWithin(ctx, time.Now().UTC(), scheduler.ShutdownQuietLead)
}

// inRollback reports whether a rollback has gone on from its preparation to the server id, which it then has for
// itself until it ends.
func (q *ModQueue) inRollback(ctx context.Context, id string) (bool, error) {
	holder, held, err := q.DB.LockHolder(ctx, jobs.ChainLockKey(id))
	if err != nil || !held {
		return false, err
	}
	job, err := q.DB.JobByID(ctx, holder)
	if err != nil || job == nil {
		return false, err
	}
	return job.Kind == jobs.KindSetupRollback.String() && job.Checkpoint != nil, nil
}

// applyNext submits the job for one queued change and takes it off the queue. The change runs on
// the authority of whoever queued it, so that is checked again now: a change queued by a user
// since deleted, disabled or stripped of the actions it needs is dropped instead.
func (q *ModQueue) applyNext(ctx context.Context, inst *store.Instance, next *store.QueuedModInstall) error {
	needs := []authz.Action{authz.ModsManage}
	if next.Action == store.ModQueueUninstall && next.RemoveConfigs {
		needs = append(needs, authz.ConfigEdit)
	}
	allowed, err := q.mayApply(ctx, inst.ID, next.RequestedBy, needs...)
	if err != nil {
		return err
	}
	if !allowed {
		return q.drop(ctx, inst.ID, next, "its requester may no longer make it")
	}
	var submitted bool
	switch next.Action {
	case store.ModQueueUninstall:
		submitted, err = q.uninstall(ctx, inst, next)
	case store.ModQueueEnable, store.ModQueueDisable:
		submitted, err = q.toggle(ctx, inst, next)
	case store.ModQueueInstall:
		submitted, err = q.install(ctx, inst, next)
	default:
		return q.drop(ctx, inst.ID, next, "the panel does not know this change")
	}
	if busy(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("apply queued %s of %s: %w", next.Action, next.FullName, err)
	}
	if !submitted {
		return nil
	}
	if _, err := q.DB.UnqueueModInstall(ctx, inst.ID, next.FullName); err != nil {
		return err
	}
	q.submitted(inst.ID)
	return nil
}

// updateBatch returns the queued updates that can run as one job with the head of the queue.
// An entry qualifies when the head's requester queued it, Update all would offer that mod, the
// version is still a valid update, and no removal or switch is queued ahead of it. The result is
// empty when the head itself doesn't qualify, so a new install, a downgrade, a modpack or a
// change other than an install runs alone, and when the updates together would raise a mod to a
// skipped version, so that each is checked for that alone.
func (q *ModQueue) updateBatch(
	ctx context.Context, instanceID string, queued []store.QueuedModInstall,
) ([]manager.UpdateTarget, error) {
	planner := q.Installer.Planner()
	pending, err := planner.PendingUpdates(ctx, instanceID)
	if err != nil {
		return nil, fmt.Errorf("read pending updates: %w", err)
	}
	offered := make(map[string]bool, len(pending))
	for _, p := range pending {
		offered[p.FullName] = true
	}
	head := queued[0]
	if head.Action != store.ModQueueInstall || !offered[head.FullName] {
		return nil, nil
	}
	var candidates []manager.UpdateTarget
	for i := range queued {
		e := &queued[i]
		if e.Action != store.ModQueueInstall {
			// A removal or switch queued earlier runs before any update behind it.
			break
		}
		if e.RequestedBy != head.RequestedBy || !offered[e.FullName] {
			continue
		}
		src := e.Source
		if src == "" {
			_, installedFrom, _, err := q.DB.InstanceModVersion(ctx, instanceID, e.FullName)
			if err != nil {
				return nil, fmt.Errorf("read the installed source of %s: %w", e.FullName, err)
			}
			src = installedFrom.String()
		}
		candidates = append(candidates, manager.UpdateTarget{FullName: e.FullName, Source: src, Version: e.Version})
	}
	checked, _, err := planner.CheckUpdateTargets(ctx, instanceID, candidates)
	if err != nil {
		return nil, fmt.Errorf("check queued updates: %w", err)
	}
	if !slices.ContainsFunc(checked, func(t manager.UpdateTarget) bool { return t.FullName == head.FullName }) {
		return nil, nil
	}
	needSkipped, err := planner.UpdatesNeedSkipped(ctx, instanceID, checked)
	if err != nil {
		return nil, fmt.Errorf("check queued updates against the skipped versions: %w", err)
	}
	if needSkipped {
		return nil, nil
	}
	return checked, nil
}

// installUpdates submits targets as one update job credited to head's requester and takes them
// off the queue. The requester's authority is checked again first, as applyNext does.
func (q *ModQueue) installUpdates(
	ctx context.Context, inst *store.Instance, head *store.QueuedModInstall, targets []manager.UpdateTarget,
) error {
	allowed, err := q.mayApply(ctx, inst.ID, head.RequestedBy, authz.ModsManage)
	if err != nil {
		return err
	}
	if !allowed {
		return q.drop(ctx, inst.ID, head, "its requester may no longer make it")
	}
	_, err = q.Installer.Submit(ctx, &manager.InstallSubmission{
		Instance: inst, RequestedBy: head.RequestedBy, Audit: updateAudit(inst.ID, head.RequestedBy, targets),
		Payload: &manager.InstallPayload{Updates: targets, Backup: true},
	})
	if busy(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("submit %d queued updates: %w", len(targets), err)
	}
	names := make([]string, len(targets))
	for i, t := range targets {
		names[i] = t.FullName
	}
	if err := q.DB.UnqueueModInstalls(ctx, inst.ID, names); err != nil {
		return err
	}
	q.submitted(inst.ID)
	return nil
}

// updateAudit is the trail entry of a batched update, the shape POST /mods/updates records.
func updateAudit(instanceID, requestedBy string, targets []manager.UpdateTarget) *store.AuditEntry {
	type change struct {
		FullName string `json:"full_name"`
		From     string `json:"from"`
		To       string `json:"to"`
	}
	packages := make([]change, len(targets))
	for i, t := range targets {
		packages[i] = change{FullName: t.FullName, From: t.FromVersion, To: t.Version}
	}
	return &store.AuditEntry{
		UserID: requestedBy, InstanceID: instanceID,
		Action: store.AuditInstancesModsUpdate, Detail: store.AuditDetail(map[string]any{"packages": packages}),
	}
}

// install submits one queued install. One that would raise a mod to a version the server skipped after it was
// queued drops the entry instead, and nothing is submitted.
func (q *ModQueue) install(ctx context.Context, inst *store.Instance, next *store.QueuedModInstall) (bool, error) {
	needs, skipped, err := q.Installer.Planner().QueuedInstallNeeds(ctx, inst, next)
	if err != nil {
		return false, fmt.Errorf("check the queued install against the skipped versions: %w", err)
	}
	if skipped {
		return false, q.drop(
			ctx,
			inst.ID,
			next,
			"it needs "+needs.FullName+" "+needs.Version+", which the server skips",
		)
	}
	audit, err := q.audit(ctx, next)
	if err != nil {
		return false, err
	}
	_, err = q.Installer.Submit(ctx, &manager.InstallSubmission{
		Instance: inst, RequestedBy: next.RequestedBy, Audit: audit,
		Payload: &manager.InstallPayload{FullName: next.FullName, Version: next.Version, Source: next.Source},
	})
	return err == nil, err
}

// uninstall plans one queued uninstall against the mods installed now and submits it. A plan the
// installed mods no longer allow drops the entry instead, and nothing is submitted.
func (q *ModQueue) uninstall(ctx context.Context, inst *store.Instance, next *store.QueuedModInstall) (bool, error) {
	names, configs, err := q.Installer.Planner().
		PlanUninstall(ctx, inst, next.FullName, next.RemoveOrphans, next.RemoveConfigs)
	if refused(err) {
		return false, q.drop(ctx, inst.ID, next, err.Error())
	}
	if err != nil {
		return false, err
	}
	detail := map[string]any{"full_names": names}
	if len(configs) > 0 {
		detail["configs"] = configs
	}
	audit := queuedAudit(next, store.AuditInstancesModsUninstall, detail)
	_, err = q.Installer.SubmitUninstall(ctx, inst, names, configs, next.RequestedBy, audit)
	return err == nil, err
}

// toggle checks one queued enable or disable against the mods installed now and submits it. A mod
// already in that state, or one the installed mods no longer let move, drops the entry instead,
// and nothing is submitted.
func (q *ModQueue) toggle(ctx context.Context, inst *store.Instance, next *store.QueuedModInstall) (bool, error) {
	enable := next.Action == store.ModQueueEnable
	row, err := q.Installer.Planner().PlanToggle(ctx, inst.ID, next.FullName, enable)
	if refused(err) {
		return false, q.drop(ctx, inst.ID, next, err.Error())
	}
	if err != nil {
		return false, err
	}
	if row.Enabled == enable {
		return false, q.drop(ctx, inst.ID, next, "the mod is already in that state")
	}
	action := store.AuditInstancesModsDisable
	if enable {
		action = store.AuditInstancesModsEnable
	}
	audit := queuedAudit(next, action, map[string]string{"full_name": next.FullName})
	_, err = q.Installer.SubmitToggle(ctx, inst, next.FullName, enable, next.RequestedBy, audit)
	return err == nil, err
}

// refused reports a plan the installed mods no longer allow, as opposed to a failure to read them.
func refused(err error) bool {
	var notInstalled *manager.NotInstalledError
	var required *manager.RequiredByError
	var toggle *manager.ToggleRefusal
	return errors.As(err, &notInstalled) || errors.As(err, &required) || errors.As(err, &toggle)
}

// queuedAudit is a queued change's trail entry, credited to whoever queued it.
func queuedAudit(next *store.QueuedModInstall, action store.AuditAction, detail any) *store.AuditEntry {
	return &store.AuditEntry{
		UserID: next.RequestedBy, InstanceID: next.InstanceID, Action: action, Detail: store.AuditDetail(detail),
	}
}

// drop takes a queued change off the queue without running it, logging why.
func (q *ModQueue) drop(ctx context.Context, instanceID string, entry *store.QueuedModInstall, reason string) error {
	slog.WarnContext(ctx, "dropped a queued mod change",
		slog.String("instance_id", instanceID), slog.String("user_id", entry.RequestedBy),
		slog.String("full_name", entry.FullName), slog.String("action", string(entry.Action)),
		slog.String("reason", reason))
	if _, err := q.DB.UnqueueModInstall(ctx, instanceID, entry.FullName); err != nil {
		return err
	}
	q.publish(instanceID)
	return nil
}

// startOwed starts a server a restart stopped for the queue, once nothing is left in it.
func (q *ModQueue) startOwed(ctx context.Context, inst *store.Instance) error {
	owed, by, err := q.DB.QueuedModStart(ctx, inst.ID)
	if err != nil || !owed {
		return err
	}
	if inst.ContainerID != nil {
		start := &StartSubmission{Instance: inst, ContainerID: *inst.ContainerID, RequestedBy: by}
		_, err = q.Starter.Submit(ctx, start)
		if busy(err) {
			return nil
		}
		if err != nil {
			return err
		}
	}
	return q.DB.ClearQueuedModStart(ctx, inst.ID)
}

// mayApply reports whether userID still holds every one of actions on the instance.
func (q *ModQueue) mayApply(ctx context.Context, instanceID, userID string, actions ...authz.Action) (bool, error) {
	if userID == "" {
		return false, nil
	}
	u, err := q.DB.UserByID(ctx, userID)
	if err != nil {
		return false, fmt.Errorf("load user %s: %w", userID, err)
	}
	for _, a := range actions {
		if !q.Authz.Can(ctx, u, a, instanceID) {
			return false, nil
		}
	}
	return true, nil
}

// audit is the install's trail entry, credited to whoever queued it.
func (q *ModQueue) audit(ctx context.Context, next *store.QueuedModInstall) (*store.AuditEntry, error) {
	from, installedFrom, installed, err := q.DB.InstanceModVersion(ctx, next.InstanceID, next.FullName)
	if err != nil {
		return nil, fmt.Errorf("read the installed version of %s: %w", next.FullName, err)
	}
	src := next.Source
	if src == "" && installed {
		src = installedFrom.String()
	}
	return queuedAudit(next, store.AuditInstancesModsInstall, struct {
		FullName string `json:"full_name"`
		From     string `json:"from,omitempty"`
		To       string `json:"to"`
		Source   string `json:"source"`
	}{next.FullName, from, next.Version, src}), nil
}

// busy reports a submission refused because another job holds the instance.
func busy(err error) bool {
	var conflict *store.JobConflict
	return errors.As(err, &conflict)
}
