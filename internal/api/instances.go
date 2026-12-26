package api

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/valminhq/valmin/internal/alerts/scan"
	apierr "github.com/valminhq/valmin/internal/api/errors"
	"github.com/valminhq/valmin/internal/authz"
	"github.com/valminhq/valmin/internal/command"
	"github.com/valminhq/valmin/internal/config"
	"github.com/valminhq/valmin/internal/crypto"
	"github.com/valminhq/valmin/internal/errcode"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/instance/control"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/mods/manager"
	"github.com/valminhq/valmin/internal/ratelimit"
	"github.com/valminhq/valmin/internal/reachability"
	"github.com/valminhq/valmin/internal/runtime"
	"github.com/valminhq/valmin/internal/store"
)

// optionalFloat64 distinguishes an absent request field from an explicit null.
type optionalFloat64 struct {
	set   bool
	value *float64
}

func (o *optionalFloat64) UnmarshalJSON(data []byte) error {
	o.set = true
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		o.value = nil
		return nil
	}
	var value float64
	if err := json.Unmarshal(data, &value); err != nil {
		return fmt.Errorf("decode optional float: %w", err)
	}
	o.value = &value
	return nil
}

// Instances serves the instance surface: creation, the read-side CRUD, the launch-config
// PATCH, the audited password endpoint, acknowledge, and the lifecycle jobs in lifecycle.go.
type Instances struct {
	ctl     *control.Components
	alerts  *scan.Scanner
	DB      *store.DB
	Authz   *authz.Authz
	Runtime runtime.Runtime
	Keeper  *crypto.Keeper
	Engine  *jobs.Engine
	Cfg     *config.Config
	// Streams holds one log reader and one stats sampler per running instance, plus the ring
	// buffer each reader fills (14 §1). It is the source for the console and stats topics and
	// for jobs waiting on a matched line.
	Streams  *instance.Streams
	Commands *command.Manager

	// Profiles reads r2modman and Gale profile codes from each enabled registry.
	Profiles profileHosts

	// PatchNotes reads the game's recent patch notes from Steam.
	PatchNotes *instance.PatchNotesFeed

	// Reachability measures whether players outside the host can find a server, and
	// reachabilityLimit bounds how often each user may ask.
	Reachability      *reachability.Checker
	reachabilityLimit *ratelimit.Limiter

	// Mods is the create wizard's hook into the mod engine (Q42). Nil in a panel with no mod
	// engine, where create refuses a request that names mods rather than provisioning a
	// vanilla server.
	Mods ModEngine

	// Notify is the notification fan-out.
	Notify NotificationSink

	// uploadMu guards uploads, the bytes each instance's world upload in progress may still
	// write to the data root.
	uploadMu sync.Mutex
	uploads  map[string]uint64
}

// NotificationSink records the domain events emitted by instance work.
type NotificationSink interface {
	NotifyUnexpectedStop(context.Context, *store.Instance, string, string)
	NotifyPublicBuild(context.Context, string, string) func(context.Context, *sql.Tx) error
	DispatchAlerts(context.Context)
}

// ModEngine is the slice of the mod engine the create path needs. *manager.Installer
// satisfies it.
type ModEngine interface {
	// CheckResolvable reports whether one requested package's whole closure can be computed
	// from the cached index, writing and downloading nothing. inst may describe an instance
	// that does not exist yet, in which case the answer is a fresh server's closure.
	CheckResolvable(ctx context.Context, inst *store.Instance, req manager.PackageRequest) error
}

func instanceRoutes(rt *routeTable, h *Instances) {
	rt.Handle("GET /api/v1/instances", http.HandlerFunc(h.list))
	rt.Handle("POST /api/v1/instances", http.HandlerFunc(h.create))
	rt.Large("POST /api/v1/instances/import", http.HandlerFunc(h.importManifest))
	rt.Large("POST /api/v1/instances/manifest/preview", http.HandlerFunc(h.previewManifest))
	rt.Handle("GET /api/v1/instances/{id}/manifest", http.HandlerFunc(h.exportManifest))
	rt.Handle("GET /api/v1/instances/{id}/manifest/code", http.HandlerFunc(h.exportManifestCode))
	rt.Handle("GET /api/v1/instances/{id}/manifest/files", http.HandlerFunc(h.listTemplateFiles))
	// Registered ahead of /instances/{id}, which ServeMux would resolve the same way.
	rt.Handle("GET /api/v1/instances/orphans", http.HandlerFunc(h.orphans))
	rt.Handle("GET /api/v1/instances/inbox", http.HandlerFunc(h.inbox))
	rt.Handle("GET /api/v1/orphans/{container_id}", http.HandlerFunc(h.previewAdoption))
	rt.Handle("POST /api/v1/orphans/{container_id}", http.HandlerFunc(h.adopt))
	rt.Handle("DELETE /api/v1/orphans/{container_id}", http.HandlerFunc(h.removeOrphan))
	rt.Handle("GET /api/v1/game/options", http.HandlerFunc(h.options))
	rt.Handle("GET /api/v1/game/patch-notes", http.HandlerFunc(h.patchNotes))
	rt.Handle("GET /api/v1/instances/{id}", http.HandlerFunc(h.get))
	rt.Handle("PATCH /api/v1/instances/{id}", http.HandlerFunc(h.patch))
	rt.Handle("GET /api/v1/instances/{id}/password", http.HandlerFunc(h.password))
	rt.Handle("GET /api/v1/instances/{id}/reachability", http.HandlerFunc(h.reachability))
	rt.Handle("GET /api/v1/instances/{id}/logs", http.HandlerFunc(h.logs))
	rt.Handle("GET /api/v1/instances/{id}/diagnosis", http.HandlerFunc(h.diagnosis))
	rt.Handle("GET /api/v1/instances/{id}/stats", http.HandlerFunc(h.stats))
	rt.Handle("POST /api/v1/instances/{id}/commands", http.HandlerFunc(h.command))
	rt.Handle("POST /api/v1/instances/{id}/world-tools", http.HandlerFunc(h.runWorldTool))
	rt.Handle("GET /api/v1/instances/{id}/jobs", http.HandlerFunc(h.jobHistory))
	rt.Handle("GET /api/v1/instances/{id}/disk", http.HandlerFunc(h.disk))
	rt.Handle("GET /api/v1/instances/{id}/backups", http.HandlerFunc(h.listBackups))
	rt.Handle("POST /api/v1/instances/{id}/backups", http.HandlerFunc(h.createBackup))
	rt.Handle("DELETE /api/v1/instances/{id}/backups/{bid}", http.HandlerFunc(h.deleteBackup))
	rt.Handle("PATCH /api/v1/instances/{id}/backups/{bid}", http.HandlerFunc(h.patchBackup))
	rt.Handle("POST /api/v1/instances/{id}/backups/{bid}/restore", http.HandlerFunc(h.restoreBackup))
	rt.Handle("POST /api/v1/instances/{id}/backups/{bid}/acknowledge", http.HandlerFunc(h.acknowledgeWorld))
	rt.Handle("POST /api/v1/instances/{id}/acknowledge", http.HandlerFunc(h.acknowledge))
	rt.Handle("POST /api/v1/instances/{id}/worlds/keep", http.HandlerFunc(h.keepWorld))
	rt.Handle("GET /api/v1/instances/{id}/operation", http.HandlerFunc(h.operation))
	rt.Handle("POST /api/v1/instances/{id}/operation/resume", http.HandlerFunc(h.resumeOperation))
	rt.Handle("POST /api/v1/instances/{id}/operation/abandon", http.HandlerFunc(h.abandonOperation))
	rt.Handle("POST /api/v1/instances/{id}/start", http.HandlerFunc(h.start))
	rt.Handle("POST /api/v1/instances/{id}/stop", http.HandlerFunc(h.stop))
	rt.Handle("POST /api/v1/instances/{id}/restart", http.HandlerFunc(h.restart))
	rt.Handle("POST /api/v1/instances/{id}/clone", http.HandlerFunc(h.clone))
	rt.Handle("DELETE /api/v1/instances/{id}", http.HandlerFunc(h.delete))
	h.gameUpdateRoutes(rt)
	h.listRoutes(rt)
	h.configRoutes(rt)
	h.setupRoutes(rt)
	h.worldRoutes(rt)
	h.logRoutes(rt)
	// Stream for the same reason in the other direction: a world archive over a slow link
	// outlasts the request timeout, and a severed download is a corrupt file the operator
	// only discovers when they try to restore from it.
	rt.Stream("GET /api/v1/instances/{id}/backups/{bid}/download", http.HandlerFunc(h.downloadBackup))
}

// instanceView is the row plus what only a running container knows.
type instanceView struct {
	*store.Instance
	// CrossplayJoinCode is this boot's code, null until the session logs one (Q25). Read from
	// the log rather than stored, since a previous boot's code names a session that is gone.
	CrossplayJoinCode *string `json:"crossplay_join_code"`
	// CrossplayAddressMissing is true when the server logged that code without an address, which
	// other server owners report as a session players cannot join.
	CrossplayAddressMissing bool `json:"crossplay_address_missing"`
	// JoinAddress is the join host with the game port, null when no join host is set.
	// SteamJoinURL starts the game through Steam and connects to it, null without a join
	// address, for an IPv6 address, or with crossplay on.
	JoinAddress  *string `json:"join_address"`
	SteamJoinURL *string `json:"steam_join_url"`
}

func (h *Instances) view(inst *store.Instance) instanceView {
	addr := joinAddress(inst.JoinHost, inst.BasePort)
	v := instanceView{Instance: inst, JoinAddress: addr, SteamJoinURL: steamJoinURL(addr, inst.Crossplay)}
	if reader := h.Streams.Reader(inst.ID); reader != nil {
		if join := reader.JoinSession(); join.Code != "" {
			v.CrossplayJoinCode, v.CrossplayAddressMissing = &join.Code, join.AddressMissing
		}
	}
	return v
}

// list is GET /instances: every instance for admin, grant-scoped for a member (09 §1).
func (h *Instances) list(w http.ResponseWriter, r *http.Request) {
	u, ok := caller(w, r)
	if !ok {
		return
	}
	ids, all, err := h.Authz.VisibleInstances(r.Context(), u)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	if all {
		ids = nil // ListInstances(nil) is "every row"; VisibleInstances(all=true) carries none
	}
	instances, err := h.DB.ListInstances(r.Context(), ids)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	views := make([]instanceView, len(instances))
	for i := range instances {
		views[i] = h.view(&instances[i])
	}
	JSON(w, r, http.StatusOK, NewPage(views, nil))
}

// get is GET /instances/{id}. An instance the caller cannot see returns the same 404 as one
// that does not exist (D2, ADR-038).
func (h *Instances) get(w http.ResponseWriter, r *http.Request) {
	u, ok := caller(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if !h.Authz.Can(r.Context(), u, authz.InstanceView, id) {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	inst, err := h.DB.InstanceByID(r.Context(), id)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	if inst == nil {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	JSON(w, r, http.StatusOK, h.view(inst))
}

type patchInstanceRequest struct {
	// Name is the panel name. It shapes no container, so changing it sets no restart_required.
	Name       *string            `json:"name"`
	ServerName *string            `json:"server_name"`
	Password   *string            `json:"password"`
	Public     *bool              `json:"public"`
	Crossplay  *bool              `json:"crossplay"`
	Preset     *string            `json:"preset"`
	Modifiers  *map[string]string `json:"modifiers"`
	MemLimitMB *int               `json:"mem_limit_mb"`
	CPULimit   optionalFloat64    `json:"cpu_limit"`
	ExtraArgs  *string            `json:"extra_args"`
	// GameBackups is how many rolling backups the game keeps, minGameBackups to maxGameBackups.
	GameBackups *int `json:"game_backups"`
	// Backup retention and the archive after restarts and automatic stops. Not launch fields:
	// they shape no container, so changing one sets no restart_required.
	BackupKeepCold      *int  `json:"backup_keep_cold"`
	BackupKeepHot       *int  `json:"backup_keep_hot"`
	BackupKeepDaily     *int  `json:"backup_keep_daily"`
	BackupKeepWeekly    *int  `json:"backup_keep_weekly"`
	BackupOnRestart     *bool `json:"backup_on_restart"`
	RemoteBackupEnabled *bool `json:"remote_backup_enabled"`
	RemoteKeepCold      *int  `json:"remote_keep_cold"`
	RemoteKeepHot       *int  `json:"remote_keep_hot"`
	RemoteKeepSnapshots *int  `json:"remote_keep_snapshots"`
	// StatusPublished opts this instance into the unauthenticated status route. Not a launch
	// field either: it shapes no container.
	StatusPublished *bool `json:"status_published"`
	// StatusNotice and StatusConnectInfo are the status page's plain text, trimmed and at most
	// maxStatusText characters each.
	StatusNotice      *string `json:"status_notice"`
	StatusConnectInfo *string `json:"status_connect_info"`
	// StatusShowJoin and StatusShowModpack add how to join and the current profile code to the
	// status page.
	StatusShowJoin    *bool `json:"status_show_join"`
	StatusShowModpack *bool `json:"status_show_modpack"`
	// JoinHost is the host name or IP address players connect to, without a port; empty clears
	// it. It takes effect immediately.
	JoinHost *string `json:"join_host"`
	// AutoStopMinutes is 0 for off, or minAutoStop to maxAutoStop idle minutes. It takes effect
	// immediately.
	AutoStopMinutes *int `json:"auto_stop_minutes"`
	// Watchdog is "off", "alert" or "restart": what the panel does about a running server whose
	// log has gone quiet. It takes effect immediately.
	Watchdog *string `json:"watchdog"`
	// SetupBeforeUpdate is "full", "light" or "off": what a mod update saves of the setup before
	// it changes anything. It takes effect immediately.
	SetupBeforeUpdate *string `json:"setup_before_update"`
	// SetupVersionsKept is 1 to maxSetupKept: how many automatic setups the server keeps.
	// SetupWorldsKept is 0 to maxSetupKept: how many of those, newest first, keep their world
	// backup. Lowering either applies at once.
	SetupVersionsKept *int `json:"setup_versions_kept"`
	SetupWorldsKept   *int `json:"setup_worlds_kept"`
	// GameBuildsKept is 0 to maxGameBuildsKept: how many game builds the server ran before this one stay
	// in the cache, with the setups saved on them last. Lowering it applies at once to the setups.
	GameBuildsKept *int `json:"game_builds_kept"`
	// GameBranch and GameBranchPassword choose the Steam branch the next game update installs.
	// They are applied together: a password branch needs its password each time it is chosen,
	// and a branch set without one clears the stored password.
	GameBranch         *string `json:"game_branch"`
	GameBranchPassword *string `json:"game_branch_password"`
}

// branch reports whether the body touches the Steam branch.
func (b *patchInstanceRequest) branch() bool {
	return b.GameBranch != nil || b.GameBranchPassword != nil
}

// minAutoStop and maxAutoStop bound auto_stop_minutes when it is on.
const (
	minAutoStop = 5
	maxAutoStop = 1440
)

// minGameBackups and maxGameBackups bound game_backups.
const (
	minGameBackups = 1
	maxGameBackups = 50
)

// maxStatusText bounds each of the status page's text fields, in characters.
const maxStatusText = 500

// launch reports whether the body touches anything that shapes a container. Nothing else may
// set restart_required: telling an operator to restart for a change no restart applies is
// telling them something false.
func (b *patchInstanceRequest) launch() bool {
	return b.ServerName != nil || b.Password != nil || b.Public != nil || b.Crossplay != nil ||
		b.Preset != nil || b.Modifiers != nil || b.MemLimitMB != nil || b.CPULimit.set ||
		b.ExtraArgs != nil || b.GameBackups != nil
}

// setupRetention reports whether the body touches how many automatic setups or older game builds are kept.
func (b *patchInstanceRequest) setupRetention() bool {
	return b.SetupVersionsKept != nil || b.SetupWorldsKept != nil || b.GameBuildsKept != nil
}

// backupPolicy reports whether the body touches retention at all.
func (b *patchInstanceRequest) backupPolicy() bool {
	return b.BackupKeepCold != nil || b.BackupKeepHot != nil || b.BackupOnRestart != nil
}

// actions lists the capabilities this body's fields require. Data, so a field cannot be added
// without choosing one; the Can() calls stay at the handler's call site (ADR-037).
//
// world_name is absent from the struct on purpose: -world names the save file basename, so
// renaming it moves the .db and .fwl pair and needs 03 §4.1's handling rather than a column
// write. Unknown-field decoding turns it into a 422 naming the field (ADR-050, Q48).
func (b *patchInstanceRequest) actions() []authz.Action {
	var need []authz.Action
	if b.MemLimitMB != nil || b.CPULimit.set {
		need = append(need, authz.InstanceLimits)
	}
	if b.ExtraArgs != nil {
		need = append(need, authz.InstanceExtraArgs)
	}
	if b.settings() {
		need = append(need, authz.InstanceSettings)
	}
	// Lowering a retention count deletes archives, local and off-host, and turning off uploads
	// stops new off-host copies: both belong to whoever may delete backups.
	if b.retention() {
		need = append(need, authz.BackupsRestore)
	}
	// It decides which saved setups the panel makes and keeps, so it belongs to whoever manages
	// them.
	if b.SetupBeforeUpdate != nil || b.setupRetention() {
		need = append(need, authz.SetupsManage)
	}
	// Auto-stop stops the server, so it also needs the right to stop it.
	if b.AutoStopMinutes != nil {
		need = append(need, authz.InstanceStop)
	}
	// A watchdog that restarts a hung server restarts it, so it also needs the right to.
	if b.Watchdog != nil && *b.Watchdog == string(instance.WatchdogRestart) {
		need = append(need, authz.InstanceRestart)
	}
	// The branch decides what the game update installs, so it needs the right to run one.
	if b.branch() {
		need = append(need, authz.InstanceUpdate)
	}
	return need
}

// settings reports whether the body touches any field instance.settings governs.
func (b *patchInstanceRequest) settings() bool {
	return b.Name != nil || b.ServerName != nil || b.Password != nil || b.Public != nil ||
		b.Crossplay != nil || b.Preset != nil || b.Modifiers != nil || b.GameBackups != nil ||
		b.BackupOnRestart != nil ||
		b.statusPage() || b.JoinHost != nil || b.AutoStopMinutes != nil || b.Watchdog != nil
}

// statusPage reports whether the body touches the public status page.
func (b *patchInstanceRequest) statusPage() bool {
	return b.StatusPublished != nil || b.StatusNotice != nil || b.StatusConnectInfo != nil ||
		b.StatusShowJoin != nil || b.StatusShowModpack != nil
}

// retention reports whether the body touches how many archives are kept, here or off-host.
func (b *patchInstanceRequest) retention() bool {
	return b.BackupKeepCold != nil || b.BackupKeepHot != nil || b.BackupKeepDaily != nil ||
		b.BackupKeepWeekly != nil || b.remotePolicy()
}

// mergeInstanceLaunch is PATCH semantics (11 §1.1): every field starts from current and only
// what body set overrides it. password carries an already-encrypted envelope, as current does.
func mergeInstanceLaunch(current *store.Instance, body *patchInstanceRequest, password string) store.InstanceLaunch {
	patch := store.InstanceLaunch{
		ServerName:  current.ServerName,
		Password:    password,
		Public:      current.Public,
		Crossplay:   current.Crossplay,
		Preset:      current.Preset,
		Modifiers:   current.Modifiers,
		MemLimitMB:  current.MemLimitMB,
		CPULimit:    current.CPULimit,
		ExtraArgs:   current.ExtraArgs,
		GameBackups: current.GameBackups,
	}
	if body.ServerName != nil {
		patch.ServerName = *body.ServerName
	}
	if body.Public != nil {
		patch.Public = *body.Public
	}
	if body.Crossplay != nil {
		patch.Crossplay = *body.Crossplay
	}
	if body.Preset != nil {
		patch.Preset = body.Preset
	}
	if body.MemLimitMB != nil {
		patch.MemLimitMB = *body.MemLimitMB
	}
	if body.CPULimit.set {
		patch.CPULimit = body.CPULimit.value
	}
	if body.ExtraArgs != nil {
		patch.ExtraArgs = body.ExtraArgs
	}
	if body.GameBackups != nil {
		patch.GameBackups = *body.GameBackups
	}
	return patch
}

// mergeBackupPolicy is PATCH semantics for the retention fields: each starts from the row and
// only what body set overrides it.
func mergeBackupPolicy(current *store.Instance, body *patchInstanceRequest) store.BackupPolicy {
	policy := store.BackupPolicy{
		KeepCold:  current.BackupKeepCold,
		KeepHot:   current.BackupKeepHot,
		OnRestart: current.BackupOnRestart,
	}
	if body.BackupKeepCold != nil {
		policy.KeepCold = *body.BackupKeepCold
	}
	if body.BackupKeepHot != nil {
		policy.KeepHot = *body.BackupKeepHot
	}
	if body.BackupOnRestart != nil {
		policy.OnRestart = *body.BackupOnRestart
	}
	return policy
}

// addBackupPolicyViolations rejects a negative retention count.
func addBackupPolicyViolations(val *apierr.Validation, body *patchInstanceRequest) {
	addKeepCountViolation(val, "backup_keep_cold", body.BackupKeepCold)
	addKeepCountViolation(val, "backup_keep_hot", body.BackupKeepHot)
	addTierViolation(val, "backup_keep_daily", "days", body.BackupKeepDaily)
	addTierViolation(val, "backup_keep_weekly", "weeks", body.BackupKeepWeekly)
	addKeepCountViolation(val, "remote_keep_cold", body.RemoteKeepCold)
	addKeepCountViolation(val, "remote_keep_hot", body.RemoteKeepHot)
	addKeepCountViolation(val, "remote_keep_snapshots", body.RemoteKeepSnapshots)
}

// addTierViolation rejects a number of days or weeks below 0. An unset one is not checked.
func addTierViolation(val *apierr.Validation, field, unit string, count *int) {
	if count != nil && *count < 0 {
		val.Add(field, apierr.FieldOutOfRange, "Enter a whole number of "+unit+", or 0 to turn this off.")
	}
}

// backupTiersUpdate is the retention tiers after body, and what it changes, or nil when it touches
// neither.
func backupTiersUpdate(current *store.Instance, body *patchInstanceRequest) (*store.BackupTiers, []change) {
	if body.BackupKeepDaily == nil && body.BackupKeepWeekly == nil {
		return nil, nil
	}
	tiers := store.BackupTiers{Daily: current.BackupKeepDaily, Weekly: current.BackupKeepWeekly}
	if body.BackupKeepDaily != nil {
		tiers.Daily = *body.BackupKeepDaily
	}
	if body.BackupKeepWeekly != nil {
		tiers.Weekly = *body.BackupKeepWeekly
	}
	changes := fieldChange(nil, "backup_keep_daily", current.BackupKeepDaily, tiers.Daily)
	return &tiers, fieldChange(changes, "backup_keep_weekly", current.BackupKeepWeekly, tiers.Weekly)
}

// addKeepCountViolation rejects a retention count below 0. An unset count is not checked.
func addKeepCountViolation(val *apierr.Validation, field string, count *int) {
	if count != nil && *count < 0 {
		val.Add(field, apierr.FieldOutOfRange, "Keep a whole number of backups, or 0 to keep every one.")
	}
}

// addAutoStopViolations rejects an auto-stop delay outside 0 or minAutoStop..maxAutoStop.
func addAutoStopViolations(val *apierr.Validation, body *patchInstanceRequest) {
	if v := body.AutoStopMinutes; v != nil && *v != 0 && (*v < minAutoStop || *v > maxAutoStop) {
		val.Add("auto_stop_minutes", apierr.FieldOutOfRange,
			fmt.Sprintf("Use 0 to turn it off, or %d to %d minutes.", minAutoStop, maxAutoStop))
	}
}

// addWatchdogViolations rejects a watchdog value other than off, alert or restart.
func addWatchdogViolations(val *apierr.Validation, body *patchInstanceRequest) {
	if v := body.Watchdog; v != nil {
		if _, ok := instance.ParseWatchdog(*v); !ok {
			val.Add("watchdog", apierr.FieldInvalid, "Use off, alert or restart.")
		}
	}
}

// addSetupBeforeUpdateViolations rejects a setup_before_update value other than full, light or
// off.
func addSetupBeforeUpdateViolations(val *apierr.Validation, body *patchInstanceRequest) {
	if v := body.SetupBeforeUpdate; v != nil {
		if _, ok := control.ParseSetupBeforeUpdate(*v); !ok {
			val.Add("setup_before_update", apierr.FieldInvalid, "Use full, light or off.")
		}
	}
}

// setupRetentionUpdate merges the body's automatic setup and game build counts over current's,
// returning nil when they change nothing.
func setupRetentionUpdate(current *store.Instance, body *patchInstanceRequest) (*store.SetupRetention, []change) {
	now := store.SetupRetention{
		Versions: current.SetupVersionsKept, Worlds: current.SetupWorldsKept, Builds: current.GameBuildsKept,
	}
	keep := now
	if v := body.SetupVersionsKept; v != nil {
		keep.Versions = *v
	}
	if v := body.SetupWorldsKept; v != nil {
		keep.Worlds = *v
	}
	if v := body.GameBuildsKept; v != nil {
		keep.Builds = *v
	}
	if keep == now {
		return nil, nil
	}
	changes := fieldChange(nil, "setup_versions_kept", now.Versions, keep.Versions)
	changes = fieldChange(changes, "setup_worlds_kept", now.Worlds, keep.Worlds)
	return &keep, fieldChange(changes, "game_builds_kept", now.Builds, keep.Builds)
}

const (
	// maxSetupKept bounds both automatic setup counts.
	maxSetupKept = 100
	// maxGameBuildsKept bounds the older game builds a server keeps, at about 2 GiB each.
	maxGameBuildsKept = 10
)

// addSetupRetentionViolations rejects a setup_versions_kept outside 1..maxSetupKept, a
// setup_worlds_kept outside 0..maxSetupKept and a game_builds_kept outside 0..maxGameBuildsKept.
func addSetupRetentionViolations(val *apierr.Validation, body *patchInstanceRequest) {
	if v := body.SetupVersionsKept; v != nil && (*v < 1 || *v > maxSetupKept) {
		val.Add("setup_versions_kept", apierr.FieldOutOfRange, fmt.Sprintf("Use 1 to %d.", maxSetupKept))
	}
	if v := body.SetupWorldsKept; v != nil && (*v < 0 || *v > maxSetupKept) {
		val.Add("setup_worlds_kept", apierr.FieldOutOfRange, fmt.Sprintf("Use 0 to %d.", maxSetupKept))
	}
	if v := body.GameBuildsKept; v != nil && (*v < 0 || *v > maxGameBuildsKept) {
		val.Add("game_builds_kept", apierr.FieldOutOfRange, fmt.Sprintf("Use 0 to %d.", maxGameBuildsKept))
	}
}

// addGameBackupsViolations rejects a rolling backup count outside minGameBackups..maxGameBackups.
func addGameBackupsViolations(val *apierr.Validation, body *patchInstanceRequest) {
	if v := body.GameBackups; v != nil && (*v < minGameBackups || *v > maxGameBackups) {
		val.Add("game_backups", apierr.FieldOutOfRange,
			fmt.Sprintf("Keep %d to %d backups.", minGameBackups, maxGameBackups))
	}
}

// addStatusTextViolations rejects status page text longer than maxStatusText characters.
func addStatusTextViolations(val *apierr.Validation, body *patchInstanceRequest) {
	for _, f := range []struct {
		field string
		value *string
	}{{"status_notice", body.StatusNotice}, {"status_connect_info", body.StatusConnectInfo}} {
		if f.value != nil && utf8.RuneCountInString(strings.TrimSpace(*f.value)) > maxStatusText {
			val.Add(f.field, apierr.FieldInvalid,
				fmt.Sprintf("Use at most %d characters.", maxStatusText))
		}
	}
}

// mergeStatusText is PATCH semantics for the status page text: each starts from the row, and
// what body set replaces it, trimmed.
func mergeStatusText(current *store.Instance, body *patchInstanceRequest) (notice, connectInfo string) {
	notice, connectInfo = current.StatusNotice, current.StatusConnectInfo
	if body.StatusNotice != nil {
		notice = strings.TrimSpace(*body.StatusNotice)
	}
	if body.StatusConnectInfo != nil {
		connectInfo = strings.TrimSpace(*body.StatusConnectInfo)
	}
	return notice, connectInfo
}

// mergePatch validates the body against the row it applies to and produces the update and the
// launch fields it changes. The password rules are checked on the merged result, not the body:
// a password valid on its own can still be a substring of an unmentioned server name.
func (h *Instances) mergePatch(
	w http.ResponseWriter, r *http.Request, current *store.Instance, body *patchInstanceRequest,
) (store.InstanceLaunch, []change, bool) {
	var val apierr.Validation

	serverName := current.ServerName
	if body.ServerName != nil {
		serverName = *body.ServerName
	}
	password, passwordChanged, ok := h.patchPassword(w, r, current, body, serverName, &val)
	if !ok {
		return store.InstanceLaunch{}, nil, false
	}

	addBackupPolicyViolations(&val, body)
	addStatusTextViolations(&val, body)
	addAutoStopViolations(&val, body)
	addWatchdogViolations(&val, body)
	addSetupBeforeUpdateViolations(&val, body)
	addSetupRetentionViolations(&val, body)
	addJoinHostViolations(&val, body)
	addGameBackupsViolations(&val, body)

	patch := mergeInstanceLaunch(current, body, password)
	for _, v := range instance.ValidateResources(patch.MemLimitMB, patch.CPULimit) {
		addResourceViolation(&val, v)
	}
	if body.Modifiers != nil {
		encoded, err := encodeModifiers(*body.Modifiers)
		if err != nil {
			val.Add("modifiers", apierr.FieldInvalid, "Modifiers must be a flat object of strings.")
		}
		checkModifiers(&val, *body.Modifiers)
		patch.Modifiers = &encoded
	}
	if err := val.Err(); err != nil {
		apierr.Write(w, r, err)
		return store.InstanceLaunch{}, nil, false
	}
	changes := launchChanges(current, body, &patch, passwordChanged)
	return patch, changes, true
}

// changesDetail is the audit detail of a settings change: the fields that changed.
func changesDetail(changes []change) string {
	return store.AuditDetail(map[string]any{"changes": changes})
}

// fieldChange appends a change for field when the value differs.
func fieldChange[T comparable](out []change, field string, from, to T) []change {
	if from == to {
		return out
	}
	return append(out, change{Field: field, From: from, To: to})
}

// pointerChange is fieldChange for a nullable field. A nil side is left out of the change.
func pointerChange[T comparable](out []change, field string, from, to *T) []change {
	if (from == nil && to == nil) || (from != nil && to != nil && *from == *to) {
		return out
	}
	c := change{Field: field}
	if from != nil {
		c.From = *from
	}
	if to != nil {
		c.To = *to
	}
	return append(out, c)
}

// launchChanges lists the launch fields patch changes, named as the PATCH body names them. The
// password is recorded as changed and never by value.
func launchChanges(
	current *store.Instance, body *patchInstanceRequest, patch *store.InstanceLaunch, passwordChanged bool,
) []change {
	var out []change
	out = fieldChange(out, "server_name", current.ServerName, patch.ServerName)
	if passwordChanged {
		out = append(out, change{Field: "password", Secret: true})
	}
	out = fieldChange(out, "public", current.Public, patch.Public)
	out = fieldChange(out, "crossplay", current.Crossplay, patch.Crossplay)
	out = pointerChange(out, "preset", current.Preset, patch.Preset)
	if body.Modifiers != nil {
		was, is := decodeModifiers(current.Modifiers), *body.Modifiers
		if !maps.Equal(was, is) {
			out = append(out, change{Field: "modifiers", From: was, To: is})
		}
	}
	out = fieldChange(out, "mem_limit_mb", current.MemLimitMB, patch.MemLimitMB)
	out = pointerChange(out, "cpu_limit", current.CPULimit, patch.CPULimit)
	out = fieldChange(out, "game_backups", current.GameBackups, patch.GameBackups)
	return pointerChange(out, "extra_args", current.ExtraArgs, patch.ExtraArgs)
}

// decodeModifiers reads the stored modifiers, which are empty for an unset or unreadable value.
func decodeModifiers(raw *string) map[string]string {
	m := map[string]string{}
	if raw != nil && *raw != "" {
		_ = json.Unmarshal([]byte(*raw), &m)
	}
	return m
}

// backupPolicyChanges lists the retention fields policy changes, named as the PATCH body names
// them.
func backupPolicyChanges(current *store.Instance, policy store.BackupPolicy) []change {
	var out []change
	out = fieldChange(out, "backup_keep_cold", current.BackupKeepCold, policy.KeepCold)
	out = fieldChange(out, "backup_keep_hot", current.BackupKeepHot, policy.KeepHot)
	return fieldChange(out, "backup_on_restart", current.BackupOnRestart, policy.OnRestart)
}

// patchPassword resolves the password the merged row should carry. An unchanged one is
// decrypted only to check 03 §1.3 rule 2 against a possibly renamed server, then its stored
// envelope is written back untouched. changed reports whether the body set a different one.
func (h *Instances) patchPassword(
	w http.ResponseWriter, r *http.Request, current *store.Instance,
	body *patchInstanceRequest, serverName string, val *apierr.Validation,
) (envelope string, changed, ok bool) {
	stored, err := h.DB.InstancePassword(r.Context(), current.ID)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return "", false, false
	}
	location := crypto.InstancePasswordLocation(current.ID)
	plaintext, err := h.Keeper.Decrypt(crypto.PurposeInstancePassword, location, stored)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return "", false, false
	}
	envelope = stored
	unchanged := body.Password == nil || *body.Password == string(plaintext)
	if body.Password != nil {
		plaintext = []byte(*body.Password)
	}

	for _, v := range instance.ValidateLaunch(serverName, current.WorldName, string(plaintext)) {
		addLaunchViolation(val, v)
	}
	if val.Err() != nil || unchanged {
		return envelope, false, true
	}
	if envelope, err = h.Keeper.Encrypt(crypto.PurposeInstancePassword, location, plaintext); err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return "", false, false
	}
	return envelope, true, true
}

// branchPatch is a validated branch change: the branch, its encrypted password or "", and
// whether the row held a password before.
type branchPatch struct {
	name, envelope string
	hadPassword    bool
}

// mergeBranch validates the body's branch fields and seals the password, or returns nil when
// the body sets neither. It reports false after writing the error.
func (h *Instances) mergeBranch(
	w http.ResponseWriter, r *http.Request, current *store.Instance, body *patchInstanceRequest,
) (*branchPatch, bool) {
	if !body.branch() {
		return nil, true
	}
	name, password := current.GameBranch, ""
	if body.GameBranch != nil {
		name = *body.GameBranch
	}
	if body.GameBranchPassword != nil {
		password = *body.GameBranchPassword
	}
	if name == "" {
		name = instance.PublicBranch
	}
	var val apierr.Validation
	branchErr := h.validateBranch(r.Context(), &val, name, password)
	if err := cmp.Or(branchErr, val.Err()); err != nil {
		apierr.Write(w, r, err)
		return nil, false
	}
	envelope, err := h.sealBranchPassword(current.ID, password)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return nil, false
	}
	had, err := h.DB.InstanceBranchPassword(r.Context(), current.ID)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return nil, false
	}
	return &branchPatch{name: name, envelope: envelope, hadPassword: had != ""}, true
}

// branchUpdate is the store's form of a validated branch change and what it changes.
func branchUpdate(current *store.Instance, branch *branchPatch) (*store.InstanceBranch, []change) {
	if branch == nil {
		return nil, nil
	}
	changes := fieldChange(nil, "game_branch", current.GameBranch, branch.name)
	changes = fieldChange(changes, "game_branch_password_set", branch.hadPassword, branch.envelope != "")
	return &store.InstanceBranch{Name: branch.name, Password: branch.envelope}, changes
}

// settingsUpdate validates the launch, retention, auto-stop, watchdog, setup-before-update, join
// host, branch and remote-policy fields the body sets, adds them to update, and returns what changes. It writes
// nothing; it reports false after writing the error.
func (h *Instances) settingsUpdate(
	w http.ResponseWriter, r *http.Request, current *store.Instance, body *patchInstanceRequest,
	update *store.InstanceUpdate,
) ([]change, bool) {
	branch, ok := h.mergeBranch(w, r, current, body)
	if !ok {
		return nil, false
	}
	var changes []change
	if body.launch() {
		patch, launch, ok := h.mergePatch(w, r, current, body)
		if !ok {
			return nil, false
		}
		update.Launch = &patch
		changes = launch
	} else {
		// mergePatch checks retention and status text along with the launch fields; without
		// launch fields they are checked here.
		var val apierr.Validation
		addBackupPolicyViolations(&val, body)
		addStatusTextViolations(&val, body)
		addAutoStopViolations(&val, body)
		addWatchdogViolations(&val, body)
		addSetupBeforeUpdateViolations(&val, body)
		addSetupRetentionViolations(&val, body)
		addJoinHostViolations(&val, body)
		if err := val.Err(); err != nil {
			apierr.Write(w, r, err)
			return nil, false
		}
	}
	// Written apart from the launch fields, because these take effect immediately and must not
	// set restart_required.
	if body.backupPolicy() {
		policy := mergeBackupPolicy(current, body)
		update.Backup = &policy
		changes = append(changes, backupPolicyChanges(current, policy)...)
	}
	var tierChanges []change
	update.BackupTiers, tierChanges = backupTiersUpdate(current, body)
	changes = append(changes, tierChanges...)
	if v := body.AutoStopMinutes; v != nil && *v != current.AutoStopMinutes {
		update.AutoStopMinutes = v
		changes = fieldChange(changes, "auto_stop_minutes", current.AutoStopMinutes, *v)
	}
	if v := body.Watchdog; v != nil && *v != current.Watchdog {
		update.Watchdog = v
		changes = fieldChange(changes, "watchdog", current.Watchdog, *v)
	}
	if v := body.SetupBeforeUpdate; v != nil && *v != current.SetupBeforeUpdate {
		update.SetupBeforeUpdate = v
		changes = fieldChange(changes, "setup_before_update", current.SetupBeforeUpdate, *v)
	}
	var retentionChanges []change
	update.SetupRetention, retentionChanges = setupRetentionUpdate(current, body)
	changes = append(changes, retentionChanges...)
	if v := body.JoinHost; v != nil {
		if host := strings.TrimSpace(*v); host != current.JoinHost {
			update.JoinHost = &host
			changes = fieldChange(changes, "join_host", current.JoinHost, host)
		}
	}
	var branchChanges []change
	update.Branch, branchChanges = branchUpdate(current, branch)
	changes = append(changes, branchChanges...)
	var remoteChanges []change
	update.Remote, remoteChanges = remotePolicyUpdate(current, body)
	changes = append(changes, remoteChanges...)
	return changes, true
}

// patch handles PATCH /instances/{id}, the launch config, gated per field: instance.limits for
// the resource limits, instance.extra_args for the argv tail, instance.settings for the rest. A
// change takes effect on the next start, which rebuilds the container if the row no longer
// describes it (ADR-118).
func (h *Instances) patch(w http.ResponseWriter, r *http.Request) {
	u, ok := caller(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if !h.Authz.Can(r.Context(), u, authz.InstanceView, id) {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}

	var body patchInstanceRequest
	if err := Decode(r, &body); err != nil {
		apierr.Write(w, r, err)
		return
	}
	for _, action := range body.actions() {
		if !h.Authz.Can(r.Context(), u, action, id) {
			apierr.Write(w, r, apierr.New(errcode.Forbidden))
			return
		}
	}

	current, ok := h.mustLoadInstance(w, r, id)
	if !ok {
		return
	}
	if !operationSettled(w, r, h.DB, id) {
		return
	}
	name, ok := h.patchName(w, r, current, &body)
	if !ok {
		return
	}

	// Everything is validated first and written once, so a failure leaves the instance as it was.
	var update store.InstanceUpdate
	settings, ok := h.settingsUpdate(w, r, current, &body, &update)
	if !ok {
		return
	}
	audit := auditor(u.ID, id, clientIP(r.Context()))
	var audits []*store.AuditEntry
	if name != "" {
		update.Name = &name
		settings = fieldChange(settings, "name", current.Name, name)
	}
	if len(settings) > 0 {
		audits = append(audits, audit(store.AuditInstancesSettingsUpdate, settings))
	}
	audits = append(audits, statusUpdate(current, &body, &update, audit)...)
	if err := h.DB.UpdateInstance(r.Context(), id, &update, audits); err != nil {
		if errors.Is(err, store.ErrInstanceNameTaken) {
			apierr.Write(w, r, apierr.New(errcode.NameTaken).With("field", "name"))
			return
		}
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	updated, err := h.DB.InstanceByID(r.Context(), id)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	JSON(w, r, http.StatusOK, h.view(updated))
}

// auditor builds the audit entries of one caller's change to one instance.
func auditor(userID, instanceID, ip string) func(action store.AuditAction, changes []change) *store.AuditEntry {
	return func(action store.AuditAction, changes []change) *store.AuditEntry {
		e := &store.AuditEntry{UserID: userID, InstanceID: instanceID, Action: action, IP: ip}
		if changes != nil {
			e.Detail = changesDetail(changes)
		}
		return e
	}
}

// statusUpdate adds the public status fields the body changes to update and returns their
// audit entries.
func statusUpdate(
	current *store.Instance, body *patchInstanceRequest, update *store.InstanceUpdate,
	audit func(store.AuditAction, []change) *store.AuditEntry,
) []*store.AuditEntry {
	var audits []*store.AuditEntry
	notice, connectInfo := mergeStatusText(current, body)
	text := fieldChange(nil, "status_notice", current.StatusNotice, notice)
	text = fieldChange(text, "status_connect_info", current.StatusConnectInfo, connectInfo)
	if len(text) > 0 {
		update.StatusText = &store.StatusText{Notice: notice, ConnectInfo: connectInfo}
	}
	show := store.StatusShow{Join: current.StatusShowJoin, Modpack: current.StatusShowModpack}
	if v := body.StatusShowJoin; v != nil {
		show.Join = *v
	}
	if v := body.StatusShowModpack; v != nil {
		show.Modpack = *v
	}
	shown := fieldChange(nil, "status_show_join", current.StatusShowJoin, show.Join)
	shown = fieldChange(shown, "status_show_modpack", current.StatusShowModpack, show.Modpack)
	if len(shown) > 0 {
		update.StatusShow = &show
	}
	if text = append(text, shown...); len(text) > 0 {
		audits = append(audits, audit(store.AuditInstancesStatusUpdate, text))
	}
	if want := body.StatusPublished; want != nil && *want != current.StatusPublished {
		update.StatusPublished = want
		action := store.AuditInstancesStatusUnpublished
		if *want {
			action = store.AuditInstancesStatusPublished
		}
		audits = append(audits, audit(action, nil))
	}
	return audits
}

// patchName resolves the panel name the body asks for, or "" when it keeps the current one. A
// blank name is a 422 and one another server carries a 409, both before anything is written.
func (h *Instances) patchName(
	w http.ResponseWriter, r *http.Request, current *store.Instance, body *patchInstanceRequest,
) (string, bool) {
	if body.Name == nil {
		return "", true
	}
	name := strings.TrimSpace(*body.Name)
	if name == "" {
		var val apierr.Validation
		val.Add("name", apierr.FieldRequired, "Name is required.")
		apierr.Write(w, r, val.Err())
		return "", false
	}
	if name == current.Name {
		return "", true
	}
	taken, err := h.DB.InstanceNameInUse(r.Context(), name, current.ID)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return "", false
	}
	if taken {
		apierr.Write(w, r, apierr.New(errcode.NameTaken).With("field", "name"))
		return "", false
	}
	return name, true
}

type instancePassword struct {
	Password string `json:"password"`
}

// password is GET /instances/{id}/password (11 §9): a live game secret readable by any caller
// with instance.view, kept out of every other payload, and audited on every read.
func (h *Instances) password(w http.ResponseWriter, r *http.Request) {
	u, ok := caller(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if !h.Authz.Can(r.Context(), u, authz.InstanceView, id) {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	exists, err := h.DB.InstanceExists(r.Context(), id)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	if !exists {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	plaintext, err := control.DecryptPassword(r.Context(), h.DB, h.Keeper, id)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	if err := h.DB.WriteAuditLog(r.Context(), &store.AuditEntry{
		UserID: u.ID, InstanceID: id, Action: store.AuditInstancesPasswordRead,
		IP: clientIP(r.Context()),
	}); err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	JSON(w, r, http.StatusOK, instancePassword{Password: plaintext})
}

// acknowledge is POST /instances/{id}/acknowledge, the only way out of `error`. It settles a
// rollback that was cut short, re-runs reconciliation for this one instance and lands on the state
// Docker supports, rather than clearing the flag. Releasing a parked instance makes it startable
// again, so it needs instance.start, and the move is audited with its from and to states.
func (h *Instances) acknowledge(w http.ResponseWriter, r *http.Request) {
	u, ok := caller(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if !h.Authz.Can(r.Context(), u, authz.InstanceView, id) {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	if !h.Authz.Can(r.Context(), u, authz.InstanceStart, id) {
		apierr.Write(w, r, apierr.New(errcode.Forbidden))
		return
	}
	inst, err := h.DB.InstanceByID(r.Context(), id)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	if inst == nil {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	if instance.State(inst.State) != instance.StateError {
		apierr.Write(w, r, apierr.New(errcode.InvalidState).
			With("state", inst.State).
			With("allowed_states", []instance.State{instance.StateError}))
		return
	}
	if !installLanded(w, r, h.DB, id) {
		return
	}
	err = h.ctl.Recovery.SettleOnCheck(r.Context(), inst)
	if errors.Is(err, control.ErrStillWorking) {
		apierr.Write(w, r, apierr.New(errcode.InvalidState).
			Msg("A job of this server is still running. Check the server again once it has ended.").
			With("state", inst.State))
		return
	}
	if err != nil {
		slog.ErrorContext(r.Context(), "a rollback could not be settled",
			slog.String("instance_id", id), slog.Any("error", err))
		apierr.Write(w, r, apierr.New(errcode.InvalidState).
			Msg("The server's files are still between two versions: "+err.Error()+".").
			With("state", inst.State))
		return
	}

	containerID := ""
	if inst.ContainerID != nil {
		containerID = *inst.ContainerID
	}
	next, err := instance.Reconcile(r.Context(), h.Runtime, containerID)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}

	if err := instance.ValidateTransition(instance.StateError, next); err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	detail := store.AuditDetail(map[string]instance.State{"from": instance.StateError, "to": next})
	if _, err := instance.SetStateAudited(r.Context(), h.DB, id,
		instance.StateError, next, &store.AuditEntry{
			UserID: u.ID, InstanceID: id, Action: store.AuditInstancesAcknowledge, Detail: detail,
			IP: clientIP(r.Context()),
		}); err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	updated, err := h.DB.InstanceByID(r.Context(), id)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	JSON(w, r, http.StatusOK, h.view(updated))
}
