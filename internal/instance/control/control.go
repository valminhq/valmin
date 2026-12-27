// Package control owns the jobs that change an instance: their submission and claims, their
// runners, crash recovery of interrupted work, and the supervisor that reconciles what Docker
// reports with what the database records.
package control

import (
	"context"
	"database/sql"
	"errors"
	goruntime "runtime"
	"time"

	"github.com/valminhq/valmin/internal/authz"
	"github.com/valminhq/valmin/internal/config"
	"github.com/valminhq/valmin/internal/crypto"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/mods/manager"
	"github.com/valminhq/valmin/internal/runtime"
	"github.com/valminhq/valmin/internal/store"
)

// defaultPluginLoadWindow bounds the optional plugin-count evidence after readiness.
const defaultPluginLoadWindow = 5 * time.Second

// Notifier records the notifications instance jobs owe.
type Notifier interface {
	NotifyUnexpectedStop(ctx context.Context, inst *store.Instance, to, reason string)
	NotifyPublicBuild(ctx context.Context, previous, observed string) func(context.Context, *sql.Tx) error
	NotifyUpdateTest(ctx context.Context, res *UpdateTestResult)
}

// Deps are the collaborators control's components share.
type Deps struct {
	DB      *store.DB
	Engine  *jobs.Engine
	Runtime runtime.Runtime
	Keeper  *crypto.Keeper
	Streams *instance.Streams
	Worlds  *Worlds
	// Installer is the mod engine. Nil leaves definition chains unable to install mods and
	// game updates unable to put installed mods back.
	Installer *manager.Installer
	// Notifier may be nil, in which case nothing is notified.
	Notifier Notifier
	// PublishState announces a state change the supervisor observed. It may be nil.
	PublishState func(instanceID, state string, restartRequired, pendingRestart bool)
	// PublishMods announces that the mod queue ran a step for an instance. It may be nil.
	PublishMods func(instanceID string)
	// ReadMods reads the installed mods a clone copies to its destination.
	ReadMods func(ctx context.Context, inst *store.Instance) ([]store.InstanceMod, error)
	// Commands sends world tools' console commands. Nil leaves world tools unable to send.
	Commands commandSender
}

// Components is every instance job component, built once and wired to each other.
type Components struct {
	Starter     *Starter
	Stopper     *Stopper
	Restarter   *Restarter
	Backupper   *Backupper
	Pruner      *Pruner
	CachePruner *CachePruner
	Provisioner *Provisioner
	Deleter     *Deleter
	Cloner      *Cloner
	// Ports reserves the base port of every server this panel creates, so concurrent creates
	// never choose the same one.
	Ports         *instance.Allocator
	Restorer      *Restorer
	WorldTooler   *WorldTooler
	GameUpdater   *GameUpdater
	UpdateTester  *UpdateTester
	Chainer       *Chainer
	UpdateChecker *UpdateChecker
	SetupJobs     *SetupJobs
	SetupRollback *SetupRollback
	Recovery      *Recovery
	SetupState    *SetupState
	GameBuilds    *GameBuilds
	WorldVersions *WorldVersions
	Worlds        *Worlds
	Operations    *Operations
	Supervisor    *Supervisor
	// Space is the account of the disk space every job reserves from.
	Space *JobSpace
}

// New builds the components from cfg and d. It refuses missing dependencies and a stop
// timeout that would make every stop an immediate kill.
func New(cfg *config.Config, d *Deps) (*Components, error) {
	switch {
	case d.DB == nil, d.Engine == nil, d.Runtime == nil, d.Keeper == nil, d.Streams == nil,
		d.Worlds == nil, d.ReadMods == nil:
		return nil, errors.New("control: a required dependency is missing")
	case cfg.Game.StopTimeout.Std() <= 0:
		return nil, errors.New("control: game.stop_timeout must be positive")
	}
	dataRoot, hostRoot := cfg.Data.Root, cfg.Data.HostRoot
	stopTimeout, readyTimeout := cfg.Game.StopTimeout.Std(), cfg.Jobs.ReadyTimeout.Std()

	logs := instance.NewContainerLogs(d.Runtime, d.Streams.Patterns())
	states := &stateWatch{}
	d.Engine.Announce(func(_ context.Context, instanceID string) { states.notify(instanceID) })
	builds, sandbox := instance.NewBuildCache(), instance.SandboxOf(cfg)
	space := newJobSpace(dataRoot)
	c := &Components{Worlds: d.Worlds, CachePruner: newCachePruner(d, dataRoot, builds), Space: space}
	c.GameBuilds, c.WorldVersions = NewGameBuilds(d.DB, dataRoot), &WorldVersions{DB: d.DB}
	c.Starter = &Starter{
		DB: d.DB, Engine: d.Engine, Runtime: d.Runtime, Streams: d.Streams, Keeper: d.Keeper,
		HostRoot: hostRoot, Image: cfg.Game.Image, Network: cfg.Game.Network, Sandbox: sandbox,
		StopTimeout: stopTimeout, ReadySettle: cfg.Jobs.ReadySettle.Std(), ReadyTimeout: readyTimeout,
		PluginLoadWindow: defaultPluginLoadWindow, GameBuilds: c.GameBuilds,
	}
	c.Stopper = &Stopper{
		DB: d.DB, Engine: d.Engine, Runtime: d.Runtime, Streams: d.Streams, Logs: logs,
		StopTimeout: stopTimeout, ReadyTimeout: readyTimeout,
	}
	c.Pruner = &Pruner{DB: d.DB, Engine: d.Engine}
	c.Backupper = &Backupper{
		DB: d.DB, Engine: d.Engine, Runtime: d.Runtime, DataRoot: dataRoot,
		Stopper: c.Stopper, Starter: c.Starter,
		FreeSpace:      func() (uint64, error) { return space.Disk.Unreserved(dataRoot) },
		FreeSpaceFloor: uint64(max(cfg.Data.FreeSpaceFloorBytes, 0)), Space: space,
	}
	c.Stopper.Backupper = c.Backupper
	c.Restarter = &Restarter{Engine: d.Engine, Starter: c.Starter, Stopper: c.Stopper, Backupper: c.Backupper}
	c.Operations = newOperations(d, c.Starter)
	c.Ports = instance.NewAllocator(d.DB, d.Runtime, cfg.Ports.Base, cfg.Ports.Stride)
	c.Provisioner = &Provisioner{
		DB: d.DB, Engine: d.Engine, Runtime: d.Runtime, Builds: builds,
		DataRoot: dataRoot, HostRoot: hostRoot, SteamCMDImage: cfg.Game.SteamCMDImage,
		Image: cfg.Game.Image, Network: cfg.Game.Network, Sandbox: sandbox, StopTimeout: stopTimeout,
		AdvanceChain: c.Operations.Advance, GameBuilds: c.GameBuilds, Space: space,
	}
	c.Operations.Provisioner = c.Provisioner
	c.Recovery, c.Deleter = newDeleter(d, dataRoot, stopTimeout)
	c.Cloner = &Cloner{
		DB: d.DB, Engine: d.Engine, Keeper: d.Keeper, Runtime: d.Runtime, Worlds: d.Worlds,
		HostRoot: hostRoot, Image: cfg.Game.Image, Network: cfg.Game.Network, Sandbox: sandbox,
		StopTimeout: stopTimeout, ReadMods: d.ReadMods, Space: space,
	}
	c.Restorer = &Restorer{Worlds: d.Worlds, Engine: d.Engine, GameBuilds: c.GameBuilds, Space: space}
	c.SetupJobs = newSetupJobs(d, dataRoot, c.Backupper)
	c.GameUpdater = &GameUpdater{
		DB: d.DB, Keeper: d.Keeper, Engine: d.Engine, Runtime: d.Runtime, Builds: builds, Config: cfg,
		Setups: c.SetupJobs, Installer: d.Installer, GameBuilds: c.GameBuilds, Space: space,
	}
	c.Chainer = &Chainer{
		DB: d.DB, Engine: d.Engine, Commands: d.Commands, Backupper: c.Backupper, Stopper: c.Stopper,
		Starter: c.Starter, Restarter: c.Restarter, GameUpdater: c.GameUpdater, Settle: 2 * readyTimeout,
		states: states, Streams: d.Streams,
	}
	c.WorldTooler = &WorldTooler{Chainer: c.Chainer, ReadyTimeout: readyTimeout}
	c.UpdateTester = &UpdateTester{
		DB: d.DB, Engine: d.Engine, Chainer: c.Chainer, Cloner: c.Cloner, GameUpdater: c.GameUpdater,
		Deleter: c.Deleter, Installer: d.Installer,
		Ports:   c.Ports,
		Streams: d.Streams, ReadMods: d.ReadMods, DataRoot: dataRoot,
		CPUs: goruntime.NumCPU(), AvailableMemoryMB: instance.AvailableMemoryMB,
		ReadyTimeout: readyTimeout, WorldWait: worldWait,
	}
	if d.Notifier != nil {
		c.UpdateTester.Notify = d.Notifier.NotifyUpdateTest
	}
	c.Chainer.Tester = c.UpdateTester
	c.UpdateChecker = &UpdateChecker{
		DB: d.DB, Engine: d.Engine, Runtime: d.Runtime, Config: cfg, Notifier: d.Notifier,
	}
	c.SetupRollback = &SetupRollback{Engine: d.Engine, Chainer: c.Chainer, Setups: c.SetupJobs, Restorer: c.Restorer}
	c.SetupState = &SetupState{DB: d.DB}
	c.Supervisor = &Supervisor{
		DB: d.DB, Engine: d.Engine, Runtime: d.Runtime, Keeper: d.Keeper, Streams: d.Streams, Logs: logs,
		DataRoot: dataRoot, HostRoot: hostRoot, StopTimeout: stopTimeout,
		PublishState: d.PublishState, states: states, Notifier: d.Notifier,
		Starter: c.Starter, Stopper: c.Stopper, Restarter: c.Restarter, Provisioner: c.Provisioner,
		Deleter: c.Deleter, UpdateChecker: c.UpdateChecker, GameUpdater: c.GameUpdater,
		crash: instance.NewCrashLoop(), owedStops: make(map[string]string), idle: idleClock{},
		recovery:    c.Recovery,
		modRecovery: &manager.Recovery{DB: d.DB, DataRoot: dataRoot},
	}
	if d.Installer != nil {
		queue := &ModQueue{
			DB: d.DB, Authz: authz.New(d.DB), Installer: d.Installer, Starter: c.Starter,
			PublishMods: d.PublishMods,
		}
		c.Supervisor.ModQueue, c.Restarter.ModQueue = queue, queue
	}
	return c, nil
}

// newOperations builds the server definitions over d, with d's installer when it has one.
func newOperations(d *Deps, starter *Starter) *Operations {
	o := &Operations{DB: d.DB, Engine: d.Engine, Starter: starter, Keeper: d.Keeper}
	if d.Installer != nil {
		o.Mods = d.Installer
	}
	return o
}

// newDeleter builds the deleter over d, with the recovery it settles a server's files through.
func newDeleter(d *Deps, dataRoot string, stopTimeout time.Duration) (*Recovery, *Deleter) {
	recovery := &Recovery{DB: d.DB, Runtime: d.Runtime, DataRoot: dataRoot}
	return recovery, &Deleter{
		Engine: d.Engine, Runtime: d.Runtime, DataRoot: dataRoot, StopTimeout: stopTimeout, Recovery: recovery,
	}
}

// newSetupJobs builds the setup jobs over d, taking world backups through backups and fetching
// light setups' packages through d's installer when it has one.
func newSetupJobs(d *Deps, dataRoot string, backups *Backupper) *SetupJobs {
	s := &SetupJobs{
		DB: d.DB, Runtime: d.Runtime, DataRoot: dataRoot, Keeper: d.Keeper, Worlds: d.Worlds, Backups: backups,
		Engine: d.Engine, Space: backups.Space, GameBuilds: NewGameBuilds(d.DB, dataRoot),
		GameOwner: instance.WantCloneUID,
	}
	if d.Installer != nil {
		s.Archives = d.Installer
	}
	return s
}
