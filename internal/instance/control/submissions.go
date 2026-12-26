package control

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/valminhq/valmin/internal/crypto"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/store"
)

// BackupSubmission carries the inputs recorded when a backup job is queued.
type BackupSubmission struct {
	Instance    *store.Instance
	ContainerID string
	Mode        BackupMode
	RequestedBy string
	ScheduleID  string
	Audit       *store.AuditEntry
	// Trigger is why the archive is taken. Empty means scheduled for a schedule's backup and
	// manual otherwise.
	Trigger string
	// Keep records the archive as one the operator keeps, which retention never removes.
	Keep bool
	// Within is the reservation of the job this backup is a step of, nil for none.
	Within *instance.SpaceReservation
}

// Submit queues a backup with its state claim and durable resume intent. A stopped server with
// no world on disk is refused with ErrNoWorld before any job exists, and a running one the backup
// would stop for good with a WorldTooNewError.
func (b *Backupper) Submit(ctx context.Context, input *BackupSubmission) (*store.Job, error) {
	if err := backupHasWorld(input.Instance); err != nil {
		return nil, err
	}
	id := input.Instance.ID
	wasRunning := input.Instance.State == string(instance.StateRunning)
	backupID := store.NewID()
	dest := ArchivePath(b.DataRoot, input.Instance, backupID)
	quiescing := input.Mode == BackupQuiesced && wasRunning
	if quiescing {
		if err := b.Starter.GameBuilds.CheckBackup(ctx, input.Instance); err != nil {
			return nil, err
		}
	}
	trigger := store.TriggerManual
	if input.ScheduleID != "" {
		trigger = store.TriggerScheduled
	}
	if input.Trigger != "" {
		trigger = input.Trigger
	}
	space, err := b.Plan(input.Instance)
	if err != nil {
		return nil, err
	}
	job, err := b.Engine.Submit(ctx, &jobs.Spec{
		Space: space.Within(input.Within), Admitted: input.Within != nil,
		Kind: jobs.KindBackup, LockKey: jobs.InstanceLockKey(id),
		InstanceID: &id, InstanceName: input.Instance.Name,
		RequestedBy: input.RequestedBy, ScheduleID: input.ScheduleID,
		Payload: BackupPayload{Mode: input.Mode, Dest: dest}, Audit: input.Audit,
		ResumeAfter: quiescing,
		OnClaim: func(ctx context.Context, tx *sql.Tx) error {
			if !quiescing {
				return nil
			}
			ok, err := instance.SetStateTx(ctx, tx, id, instance.StateRunning, instance.StateStopping)
			if err != nil {
				return fmt.Errorf("claim backup for instance %s: %w", id, err)
			}
			if !ok {
				return fmt.Errorf("instance %s not in running state at claim", id)
			}
			return nil
		},
	}, b.Run(&BackupRun{
		Instance: input.Instance, ContainerID: input.ContainerID, Mode: input.Mode,
		BackupID: backupID, Dest: dest, Trigger: trigger, WasRunning: wasRunning, Keep: input.Keep,
	}))
	if err != nil {
		return nil, fmt.Errorf("submit backup for instance %s: %w", id, err)
	}
	return job, nil
}

// RestartSubmission carries the inputs recorded when a restart job is queued.
type RestartSubmission struct {
	Instance    *store.Instance
	ContainerID string
	RequestedBy string
	ScheduleID  string
	// ForceStart starts the server again even when the stop had to be force-killed, for a server
	// that cannot save because its game loop has stopped.
	ForceStart bool
	Audit      *store.AuditEntry
}

// Submit queues a restart with its running-to-stopping claim. A server whose game cannot read its world
// is refused with a WorldTooNewError and keeps running: the restart could only stop it.
func (r *Restarter) Submit(ctx context.Context, input *RestartSubmission) (*store.Job, error) {
	if err := r.Starter.GameBuilds.CheckStart(ctx, input.Instance); err != nil {
		return nil, err
	}
	id := input.Instance.ID
	plan := r.Backupper.planArchive(input.Instance, true)
	job, err := r.Engine.Submit(ctx, &jobs.Spec{
		Kind: jobs.KindRestart, LockKey: jobs.InstanceLockKey(id),
		InstanceID: &id, InstanceName: input.Instance.Name,
		RequestedBy: input.RequestedBy, ScheduleID: input.ScheduleID,
		Payload: plan, Audit: input.Audit,
		OnClaim: transitionClaim(jobs.KindRestart, id, instance.StateRunning, instance.StateStopping),
	}, r.Run(input, plan))
	if err != nil {
		return nil, fmt.Errorf("submit restart for instance %s: %w", id, err)
	}
	return job, nil
}

// GameUpdateSubmission carries the inputs recorded when a game update is queued.
type GameUpdateSubmission struct {
	Instance    *store.Instance
	Confirmed   bool
	RequestedBy string
	ScheduleID  string
	Audit       *store.AuditEntry
	// BuildID, when set, is the cached build the update installs instead of the branch's
	// current one. The update fails if that build is no longer in the cache.
	BuildID string
	// AllowNewWorld installs a build that cannot read the server's world, which an administrator
	// confirmed for this one update.
	AllowNewWorld bool
	// AllowSkipped installs a build the server skips, for an update a person asked for or one whose skips
	// were just checked.
	AllowSkipped bool
	// SetupName names the automatic setup saved before the update, "" to name it after the game.
	SetupName string
	// Within is the reservation of the job this update is a step of, nil for none.
	Within *instance.SpaceReservation
}

// Submit queues a game update after checking mod confirmation and what Check refuses.
func (g *GameUpdater) Submit(ctx context.Context, input *GameUpdateSubmission) (*store.Job, error) {
	if err := ConfirmModded(input.Instance, input.Confirmed); err != nil {
		return nil, err
	}
	if err := g.Check(input.Instance); err != nil {
		return nil, err
	}
	need, err := g.space(ctx, input.Instance, input.BuildID)
	if err != nil {
		return nil, err
	}
	space := g.plan(input.Instance, need).Within(input.Within)
	id := input.Instance.ID
	payload := GameUpdatePayload{
		ConfirmModded: input.Confirmed,
		FromBuild:     instance.InstalledBuilds([]store.Instance{*input.Instance})[id],
	}
	job, err := g.Engine.Submit(ctx, &jobs.Spec{
		Space: space, Admitted: input.Within != nil,
		Kind: jobs.KindGameUpdate, LockKey: jobs.InstanceLockKey(id),
		InstanceID: &id, InstanceName: input.Instance.Name,
		RequestedBy: input.RequestedBy, ScheduleID: input.ScheduleID,
		Payload: payload, Audit: input.Audit,
		OnClaim: func(ctx context.Context, tx *sql.Tx) error {
			ok, err := instance.SetStateTx(ctx, tx, id, instance.StateStopped, instance.StateUpdating)
			if err != nil {
				return fmt.Errorf("claim game update for instance %s: %w", id, err)
			}
			if !ok {
				return fmt.Errorf("instance %s is no longer stopped", id)
			}
			return nil
		},
	}, g.runIn(input, need, space))
	if err != nil {
		return nil, fmt.Errorf("submit game update for instance %s: %w", id, err)
	}
	return job, nil
}

// StartSubmission carries the inputs recorded when a start job is queued.
type StartSubmission struct {
	Instance    *store.Instance
	ContainerID string
	RequestedBy string
	ScheduleID  string
	Audit       *store.AuditEntry
	// AllowNewWorld starts a game that cannot read the server's world, which an administrator confirmed
	// for this one start.
	AllowNewWorld bool
}

// Submit claims stopped to starting and queues the start. The endpoint, a definition chain's
// start step and a resume intent all enter starting through this one claim.
func (s *Starter) Submit(ctx context.Context, input *StartSubmission) (*store.Job, error) {
	id := input.Instance.ID
	job, err := s.Engine.Submit(ctx, &jobs.Spec{
		Kind: jobs.KindStart, LockKey: jobs.InstanceLockKey(id),
		InstanceID: &id, InstanceName: input.Instance.Name, RequestedBy: input.RequestedBy,
		ScheduleID: input.ScheduleID, Payload: struct{}{}, Audit: input.Audit,
		OnClaim: transitionClaim(jobs.KindStart, id, instance.StateStopped, instance.StateStarting),
	}, s.Run(input))
	if err != nil {
		return nil, fmt.Errorf("submit start for instance %s: %w", id, err)
	}
	return job, nil
}

// StopSubmission carries the inputs recorded when a stop job is queued.
type StopSubmission struct {
	Instance    *store.Instance
	ContainerID string
	RequestedBy string
	ScheduleID  string
	Reason      instance.StopReason
	// Archive asks for the instance's stop archive, which it takes only when it opted in and
	// the stop confirmed the world save.
	Archive bool
	Audit   *store.AuditEntry
}

// Submit claims running to stopping and queues the stop.
func (s *Stopper) Submit(ctx context.Context, input *StopSubmission) (*store.Job, error) {
	id := input.Instance.ID
	plan := s.Backupper.planArchive(input.Instance, input.Archive)
	job, err := s.Engine.Submit(ctx, &jobs.Spec{
		Kind: jobs.KindStop, LockKey: jobs.InstanceLockKey(id),
		InstanceID: &id, InstanceName: input.Instance.Name, RequestedBy: input.RequestedBy,
		ScheduleID: input.ScheduleID,
		Payload: instance.StopPayload{
			Reason: input.Reason, ArchiveID: plan.ArchiveID, ArchivePath: plan.ArchivePath,
		},
		Audit:   input.Audit,
		OnClaim: transitionClaim(jobs.KindStop, id, instance.StateRunning, instance.StateStopping),
	}, s.Run(input.Instance, input.ContainerID, plan))
	if err != nil {
		return nil, fmt.Errorf("submit stop for instance %s: %w", id, err)
	}
	return job, nil
}

// DeleteSubmission carries the inputs recorded when a delete job is queued.
type DeleteSubmission struct {
	Instance    *store.Instance
	KeepWorlds  bool
	RequestedBy string
	Audit       *store.AuditEntry
}

// Submit claims the instance's current state to deleting and queues the delete. A re-run of a
// delete whose process died starts from deleting, which the claim accepts as a hold.
func (d *Deleter) Submit(ctx context.Context, input *DeleteSubmission) (*store.Job, error) {
	inst := input.Instance
	id, from := inst.ID, instance.State(inst.State)
	job, err := d.Engine.Submit(ctx, &jobs.Spec{
		Kind: jobs.KindDelete, LockKey: jobs.InstanceLockKey(id),
		LockKeys:   []string{"remote_instance:" + id, jobs.ChainLockKey(id)},
		InstanceID: &id, InstanceName: inst.Name, RequestedBy: input.RequestedBy,
		Payload: DeletePayload{KeepWorlds: input.KeepWorlds},
		Audit:   input.Audit,
		OnClaim: func(ctx context.Context, tx *sql.Tx) error {
			if err := store.TxCheckRemoteProtection(ctx, tx, id, ""); err != nil {
				return fmt.Errorf("remote operation: %w", err)
			}
			var ok bool
			var err error
			if from == instance.StateDeleting {
				ok, err = instance.HoldStateTx(ctx, tx, id, instance.StateDeleting)
			} else {
				ok, err = instance.SetStateTx(ctx, tx, id, from, instance.StateDeleting)
			}
			if err != nil {
				return fmt.Errorf("claim delete for instance %s: %w", id, err)
			}
			if !ok {
				return fmt.Errorf("instance %s not in %s state at claim", id, from)
			}
			return nil
		},
	}, d.Run(input))
	if err != nil {
		return nil, fmt.Errorf("submit delete for instance %s: %w", id, err)
	}
	return job, nil
}

// Submit claims from to provisioning and queues the provision. from is created for a new
// instance and provisioning for a resumed run, which the claim accepts as a hold.
func (p *Provisioner) Submit(ctx context.Context, run *ProvisionRun, from instance.State) (*store.Job, error) {
	id := run.InstanceID
	if run.space == nil {
		if err := p.plan(ctx, run); err != nil {
			return nil, err
		}
	}
	job, err := p.Engine.Submit(ctx, &jobs.Spec{
		// A resumed run was let past the floor before it was interrupted.
		Space: run.space, Admitted: from == instance.StateProvisioning,
		Kind: jobs.KindProvision, LockKey: jobs.InstanceLockKey(id),
		InstanceID: &id, InstanceName: run.Name, RequestedBy: run.RequestedBy,
		Payload: ProvisionPayload{StartAfterProvision: run.StartAfterProvision},
		Audit:   run.Audit,
		OnClaim: func(ctx context.Context, tx *sql.Tx) error {
			var ok bool
			var err error
			if from == instance.StateProvisioning {
				ok, err = instance.HoldStateTx(ctx, tx, id, from)
			} else {
				ok, err = instance.SetStateTx(ctx, tx, id, from, instance.StateProvisioning)
			}
			if err != nil {
				return fmt.Errorf("claim provision for instance %s: %w", id, err)
			}
			if !ok {
				return fmt.Errorf("instance %s not in %s state at claim", id, from)
			}
			return nil
		},
	}, p.Run(run))
	if err != nil {
		return nil, fmt.Errorf("submit provision for instance %s: %w", id, err)
	}
	return job, nil
}

// resealBranchPassword re-encrypts the source's branch password for the destination, or
// returns "" when the source's branch has none.
func (c *Cloner) resealBranchPassword(ctx context.Context, tx *sql.Tx, sourceID, destinationID string) (string, error) {
	sealed, err := store.TxInstanceBranchPassword(ctx, tx, sourceID)
	if err != nil {
		return "", fmt.Errorf("read clone source branch password: %w", err)
	}
	if sealed == "" {
		return "", nil
	}
	plaintext, err := c.Keeper.Decrypt(
		crypto.PurposeBranchPassword, crypto.BranchPasswordLocation(sourceID), sealed)
	if err != nil {
		return "", fmt.Errorf("read clone source branch password: %w", err)
	}
	envelope, err := c.Keeper.Encrypt(
		crypto.PurposeBranchPassword, crypto.BranchPasswordLocation(destinationID), plaintext)
	if err != nil {
		return "", fmt.Errorf("encrypt branch password for clone destination %s: %w", destinationID, err)
	}
	return envelope, nil
}

// Submit queues a clone. The claim re-encrypts the source's password for the destination,
// creates the destination row and audits the request in one transaction.
func (c *Cloner) Submit(ctx context.Context, run *CloneRun) (*store.Job, error) {
	sourceID, destinationID := run.Source.ID, run.Destination.ID
	detail := store.AuditDetail(map[string]string{
		"source_instance_id":      sourceID,
		"destination_instance_id": destinationID,
		"destination_name":        run.Destination.Name,
	})
	need, err := c.Space.clone(run.Source)
	if err != nil {
		return nil, err
	}
	run.need, run.space = need, c.plan(need).Within(run.Within)
	job, err := c.Engine.Submit(ctx, &jobs.Spec{
		Space: run.space, Admitted: run.Within != nil,
		Kind: jobs.KindClone, LockKey: jobs.InstanceLockKey(destinationID),
		LockKeys:   []string{jobs.InstanceLockKey(sourceID)},
		InstanceID: &destinationID, InstanceName: run.Destination.Name,
		RequestedBy: run.RequestedBy,
		Payload:     ClonePayload{SourceID: sourceID, ArchiveID: run.ArchiveID, ArchivePath: run.ArchivePath},
		OnClaim: func(ctx context.Context, tx *sql.Tx) error {
			sourceEnvelope, err := store.TxInstancePassword(ctx, tx, sourceID)
			if err != nil {
				return fmt.Errorf("read clone source password: %w", err)
			}
			run.Password, err = decryptStoredPassword(c.Keeper, sourceID, sourceEnvelope)
			if err != nil {
				return fmt.Errorf("read clone source password: %w", err)
			}
			envelope, err := c.Keeper.Encrypt(
				crypto.PurposeInstancePassword,
				crypto.InstancePasswordLocation(destinationID),
				[]byte(run.Password),
			)
			if err != nil {
				return fmt.Errorf("encrypt password for clone destination %s: %w", destinationID, err)
			}
			branchEnvelope, err := c.resealBranchPassword(ctx, tx, sourceID, destinationID)
			if err != nil {
				return err
			}
			if err := store.TxCreateCloneInstance(ctx, tx, sourceID, &store.NewInstance{
				ID: destinationID, Name: run.Destination.Name, DataDir: run.Destination.DataDir,
				BasePort: run.Destination.BasePort, Password: envelope,
				CrossplayInstanceID: destinationID, GameBranchPassword: branchEnvelope,
				UpdateTest: run.UpdateTest, TestScheduled: run.UpdateTest && run.ScheduleID != "",
				CPULimit: run.Destination.CPULimit,
			}); err != nil {
				return fmt.Errorf("create clone destination: %w", err)
			}
			if err := store.TxWriteAuditLog(ctx, tx, &store.AuditEntry{
				UserID: run.RequestedBy, InstanceID: sourceID, Action: store.AuditInstanceClone,
				Detail: detail, IP: run.AuditIP,
			}); err != nil {
				return fmt.Errorf("audit clone submission: %w", err)
			}
			return nil
		},
	}, c.Run(run))
	if err != nil {
		return nil, fmt.Errorf("submit clone of instance %s: %w", sourceID, err)
	}
	return job, nil
}

// SubmitOnFreePort queues run on a base port reserved from ports. A job conflict or a taken name
// reaches the caller unchanged.
func (c *Cloner) SubmitOnFreePort(
	ctx context.Context, ports *instance.Allocator, run *CloneRun,
) (*store.Job, error) {
	var job *store.Job
	_, err := ports.Reserve(ctx, func(port int) error {
		run.Destination.BasePort = port
		var err error
		job, err = c.Submit(ctx, run)
		return err
	})
	if err != nil {
		return nil, err
	}
	return job, nil
}

// transitionClaim is an OnClaim that moves the instance from one state to another, refusing
// the job when the instance has already left from.
func transitionClaim(kind jobs.Kind, id string, from, to instance.State) func(context.Context, *sql.Tx) error {
	return func(ctx context.Context, tx *sql.Tx) error {
		ok, err := instance.SetStateTx(ctx, tx, id, from, to)
		if err != nil {
			return fmt.Errorf("claim %s for instance %s: %w", kind, id, err)
		}
		if !ok {
			return fmt.Errorf("instance %s not in %s state at claim", id, from)
		}
		return nil
	}
}
