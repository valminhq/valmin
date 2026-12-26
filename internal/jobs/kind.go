package jobs

import "strconv"

// Kind is a job kind — a typed constant, exactly as authz.Action is (09 §4, 12 §3.1): an
// unknown kind is a compile error, not a row that sits queued forever because no worker
// recognises it. The unexported field closes the registry to this file.
type Kind struct{ name string }

// String is the wire form: job_runs.kind and the API's "kind" field.
func (k Kind) String() string { return k.name }

// MarshalJSON renders the kind as its wire name.
func (k Kind) MarshalJSON() ([]byte, error) { return []byte(strconv.Quote(k.name)), nil }

// The kind register. New kinds are added to this file by
// the work package that implements them, not declared speculatively here.
var (
	KindProvision   = Kind{"provision"}
	KindStart       = Kind{"start"}
	KindStop        = Kind{"stop"}
	KindRestart     = Kind{"restart"}
	KindDelete      = Kind{"delete"}
	KindWorldImport = Kind{"world_import"}
	// KindThunderstoreSync refreshes every configured mod registry's index (03 §6.1). It is
	// the first global-scoped kind: it takes no instance lock, is idempotent, and is one of
	// the three kinds 12 §9.4 allows automatic retry with backoff — a bare download-and-upsert
	// touches no world and no container. The wire name predates the second registry and is
	// frozen: kinds are persisted, and renaming one orphans every historical row.
	KindThunderstoreSync = Kind{"thunderstore_sync"}
	// KindModInstall is instance-scoped and 12 §9.4's one "not resumed" kind: a crash is
	// rolled back from the file manifest rather than continued, because the manifest is
	// written before files move and is therefore exact where a half-applied tree is not.
	KindModInstall = Kind{"mod_install"}
	// KindModUninstall is instance-scoped and not cancellable at all (12 §3.1): it is seconds
	// of file removal driven by a manifest, and a crash rolls it back from what it saved before
	// removing anything.
	KindModUninstall = Kind{"mod_uninstall"}
	// KindModToggle disables or enables one installed package by moving its files between the
	// server root and the instance's parking tree (Q37). Instance-scoped, requires `stopped`,
	// never cancellable and never resumed: a crash is settled back to what the row records,
	// the row being written only in the job's Finish transaction.
	KindModToggle = Kind{"mod_toggle"}
	// KindBackup is instance-scoped and the one kind that may stop a running server as a step
	// (12 §3.2). Its quiesced path is the sequence in 12 §2.3, not a compound state; its hot
	// path enters no transient state at all (B12).
	KindBackup      = Kind{"backup"}
	KindRemoteCopy  = Kind{"remote_copy"}
	KindRemoteTest  = Kind{"remote_test"}
	KindRemotePrune = Kind{"remote_prune"}
	// KindRemoteCreate appends a remote created through the guided setup to rclone.conf.
	// It holds the remote-backup lock so no rclone process rewrites the file meanwhile.
	KindRemoteCreate = Kind{"remote_create"}
	// KindRestore is instance-scoped, never cancellable (12 §8) and never resumed: it replaces
	// a world, so an interrupted run leaves on-disk state unproven and a human decides
	// (12 §9.3, ADR-032).
	KindRestore = Kind{"restore"}
	// KindPrune is global and idempotent: it applies each instance's retention to the archives
	// that already exist and holds no policy of its own (02 §4.4 step 7, 12 §9.4).
	KindPrune = Kind{"prune"}
	// KindDiagnose is global and idempotent: it re-runs the startup gate's container-based
	// self-checks and records what they answered, touching no instance.
	KindDiagnose = Kind{"diagnose"}
	// KindUpdateCheck is global and idempotent: it asks Steam what the public branch is and
	// writes what it saw, touching no instance (12 §2.5, ADR-136).
	KindUpdateCheck = Kind{"update_check"}
	// KindGameUpdate is instance-scoped, requires `stopped`, and is cancellable only until the
	// swap begins (12 §3.1, ADR-138). Never resumed: it replaces server/, so an interrupted run
	// leaves that tree unproven and a human decides (B7, ADR-137).
	KindGameUpdate = Kind{"game_update"}
	// KindClone snapshots one stopped instance into a fresh stopped instance. It owns both
	// instance locks and leaves an interrupted destination inspectable rather than resuming it.
	KindClone = Kind{"clone"}
	// KindConfigApply writes an imported definition's config bytes into a provisioned
	// instance. It is instance-scoped and never resumed automatically: an interrupted run
	// leaves the config directory half-written, which the operation's explicit resume
	// redoes from the stored plan rather than the panel guessing on boot.
	KindConfigApply = Kind{"config_apply"}
	// KindKeyRotate is global and never cancellable: it publishes a new derived-key
	// generation and rewrites every encrypted column under it, including rows an interrupted
	// run left on an older generation.
	KindKeyRotate = Kind{"key_rotate"}
	// KindWebhookDeliver posts one rendered event to one destination. Its lock key is the
	// delivery row, not a global one, so two destinations receiving the same event do not
	// queue behind each other. Never resumed after a crash: the remote may already have
	// accepted it, and a duplicate notification is the cost of at-least-once delivery.
	KindWebhookDeliver = Kind{"webhook_deliver"}
	// KindWorldDelete removes one world from an instance's savedir, archiving it first. It is
	// instance-scoped, requires `stopped`, and is never resumed: an interrupted run leaves a
	// partly-removed world, which its archive answers and a guess would not.
	KindWorldDelete = Kind{"world_delete"}
	// KindAdopt publishes a verified row for an existing managed container. It never changes
	// the container or its bind-mounted files and has no transient instance state.
	KindAdopt        = Kind{"adopt"}
	KindSetupSave    = Kind{"setup_save"}
	KindSetupRestore = Kind{"setup_restore"}
	KindSetupDelete  = Kind{"setup_delete"}
	// KindWorldTool runs a world-maintenance mod's command as a chain: it stops a running
	// server, backs up the world, starts the server, waits for the world to load and sends the
	// command over RCON. It holds a chain lock, is never cancellable and never resumed.
	KindWorldTool = Kind{"world_tool"}
	// KindAlertScan is global and idempotent: it evaluates the operational conditions and
	// reconciles what is stored against them, touching no instance and no container.
	KindAlertScan = Kind{"alert_scan"}
	// KindChain runs a schedule's ordered steps against one instance, submitting each lifecycle
	// step as its own job. It holds a chain lock rather than the instance's and is never resumed
	// after a crash.
	KindChain = Kind{"chain"}
	// KindUpdateTest copies a server, puts the pending game build and mod updates on the copy
	// and boots it. It holds a chain lock, is cancellable between its steps and never resumed.
	KindUpdateTest = Kind{"update_test"}
	// KindUpdateApply puts the updates tested on a copy onto the server it was copied from,
	// restarts the server if it was running and deletes the copy. It holds a chain lock and is
	// never resumed.
	KindUpdateApply = Kind{"update_apply"}
	// KindSetupRollback puts a server back on a saved setup: it stops the server if it runs,
	// restores the setup and, if asked, its game and a world backup, and starts the server again if
	// asked, each as its own job. It holds a chain lock, is cancellable while it prepares and never resumed.
	KindSetupRollback = Kind{"setup_rollback"}
	// KindStopAndRestore stops a running server, replaces its world with a backup or a world
	// from its save folder and starts it again if asked, each as its own job. It holds a chain
	// lock, is never cancellable and never resumed.
	KindStopAndRestore = Kind{"stop_and_restore"}
	// KindStopAndUpdate stops a running server, updates the game and starts it again if asked,
	// each as its own job. It holds a chain lock, is never cancellable and never resumed.
	KindStopAndUpdate = Kind{"stop_and_update"}
	// KindStopAndClone stops a running server, clones it at rest and starts it again if asked,
	// each as its own job. It holds a chain lock, is never cancellable and never resumed.
	KindStopAndClone = Kind{"stop_and_clone"}
	// KindExport writes an installation export. It is global, holds every instance's lock so
	// no instance job changes the data it copies, and is never resumed.
	KindExport = Kind{"export"}
	// KindCachePrune removes the cached mod archives, game builds and setup files no server or
	// saved setup uses, or only the game builds a request names. It is global, holds every instance's lock, and is never resumed.
	KindCachePrune = Kind{"cache_prune"}
)

// resumeIntentHonoured is ADR-032 / 12 §9.3: a resume intent is honoured only for kinds whose
// failure cannot leave world data half-written. backup qualifies, its archive being
// discardable and the world never touched; restore and game_update never will, since
// auto-starting a server whose world may be half-swapped turns a recoverable situation into
// an unrecoverable one.
var resumeIntentHonoured = map[Kind]bool{KindBackup: true}

// ResumeIntentHonoured reports whether a job of this kind may have its resume_after intent
// acted on after a crash (12 §9.1 step 4).
func ResumeIntentHonoured(k Kind) bool { return resumeIntentHonoured[k] }

// needsDiskRoom is whether a kind writes enough to the data root that it must not start below
// the free-space floor. Every kind is listed, so a new one has to choose.
var needsDiskRoom = map[Kind]bool{
	KindProvision: true, KindWorldImport: true, KindModInstall: true, KindBackup: true,
	KindRestore: true, KindGameUpdate: true, KindClone: true, KindSetupSave: true,
	KindSetupRestore: true, KindWorldTool: true, KindUpdateTest: true, KindUpdateApply: true,
	KindExport: true, KindSetupRollback: true, KindStopAndRestore: true, KindStopAndUpdate: true,
	KindStopAndClone: true,

	KindStart: false, KindStop: false, KindRestart: false, KindDelete: false,
	KindThunderstoreSync: false, KindModUninstall: false, KindModToggle: false,
	KindPrune: false, KindUpdateCheck: false, KindConfigApply: false, KindAdopt: false,
	KindWorldDelete: false, KindSetupDelete: false, KindKeyRotate: false,
	KindWebhookDeliver: false, KindAlertScan: false, KindDiagnose: false, KindChain: false,
	KindRemoteCopy: false, KindRemoteTest: false, KindRemotePrune: false, KindRemoteCreate: false,
	KindCachePrune: false,
}

// NeedsDiskRoom reports whether a job of this kind is refused below the free-space floor.
func NeedsDiskRoom(k Kind) bool { return needsDiskRoom[k] }

// allKinds is every kind this build knows.
var allKinds = []Kind{
	KindProvision, KindStart, KindStop, KindRestart, KindDelete, KindWorldImport,
	KindThunderstoreSync, KindModInstall, KindModUninstall, KindModToggle, KindBackup,
	KindRestore,
	KindPrune, KindUpdateCheck, KindGameUpdate, KindClone, KindConfigApply, KindAdopt,
	KindWorldDelete, KindSetupSave, KindSetupRestore, KindSetupDelete,
	KindKeyRotate, KindWebhookDeliver, KindAlertScan, KindDiagnose,
	KindRemoteCopy, KindRemoteTest, KindRemotePrune, KindRemoteCreate, KindWorldTool, KindChain,
	KindUpdateTest, KindUpdateApply, KindExport, KindSetupRollback, KindCachePrune,
	KindStopAndRestore, KindStopAndUpdate, KindStopAndClone,
}

// Kinds returns every kind this build knows, for tables that need a row per kind.
func Kinds() []Kind { return append([]Kind(nil), allKinds...) }

// ByName resolves job_runs.kind back to the typed constant. A row whose kind no build
// recognises is reported as unknown rather than silently treated as one of the known kinds —
// the same closed-registry discipline the constants themselves enforce.
func ByName(name string) (Kind, bool) {
	for _, k := range allKinds {
		if k.name == name {
			return k, true
		}
	}
	return Kind{}, false
}

// InstanceLockKey is 12 §4.3's lock_key for an instance-scoped job.
func InstanceLockKey(instanceID string) string { return "instance:" + instanceID }

// ChainLockKey is the lock_key of an instance's chain job.
func ChainLockKey(instanceID string) string { return "chain:" + instanceID }

// GlobalLockKey is 12 §4.3's lock_key for a global job (thunderstore_sync, key_rotate).
func GlobalLockKey(k Kind) string { return "global:" + k.name }
