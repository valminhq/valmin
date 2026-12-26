package api

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"

	apierr "github.com/valminhq/valmin/internal/api/errors"
	"github.com/valminhq/valmin/internal/authz"
	"github.com/valminhq/valmin/internal/crypto"
	"github.com/valminhq/valmin/internal/errcode"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/instance/control"
	modresolver "github.com/valminhq/valmin/internal/mods/resolver"
	"github.com/valminhq/valmin/internal/mods/source"
	"github.com/valminhq/valmin/internal/store"
)

// createInstanceRequest is POST /instances' body. Every field it accepts
// is admin-only by construction — the whole endpoint is gated on instance.create (09 §3.3),
// so unlike PATCH there is no separate per-field action to check (ADR-061).
type createInstanceRequest struct {
	Name                string            `json:"name"`
	ServerName          string            `json:"server_name"`
	WorldName           string            `json:"world_name"`
	Password            string            `json:"password"`
	Public              bool              `json:"public"`
	Crossplay           bool              `json:"crossplay"`
	Preset              string            `json:"preset,omitempty"`
	Modifiers           map[string]string `json:"modifiers,omitempty"`
	MemLimitMB          int               `json:"mem_limit_mb,omitempty"`
	CPULimit            *float64          `json:"cpu_limit,omitempty"`
	ExtraArgs           string            `json:"extra_args,omitempty"`
	StartAfterProvision bool              `json:"start_after_provision,omitempty"`
	// Mods are installed once provisioning succeeds and before start_after_provision
	// starts anything (Q42). Empty is the vanilla create this endpoint has always been.
	Mods []resolveRequest `json:"mods,omitempty"`
	// Seed is written to the custom seed plugin's config before the first start. It needs that
	// package among Mods, picked directly or as a direct dependency of a pick.
	Seed string `json:"seed,omitempty"`
	// GameBranch is the Steam branch to install, public when empty. GameBranchPassword is
	// required by a password branch and accepted for no other.
	GameBranch         string `json:"game_branch,omitempty"`
	GameBranchPassword string `json:"game_branch_password,omitempty"`
	backupPolicyRequest
}

// backupPolicyRequest is the backup policy a create or an import may set, named as PATCH names
// it. A field left out keeps the panel's default, or the imported definition's value.
type backupPolicyRequest struct {
	BackupKeepCold  *int  `json:"backup_keep_cold,omitempty"`
	BackupKeepHot   *int  `json:"backup_keep_hot,omitempty"`
	BackupOnRestart *bool `json:"backup_on_restart,omitempty"`
}

// validate rejects a negative retention count.
func (b *backupPolicyRequest) validate(val *apierr.Validation) {
	addKeepCountViolation(val, "backup_keep_cold", b.BackupKeepCold)
	addKeepCountViolation(val, "backup_keep_hot", b.BackupKeepHot)
}

// orManifest fills each field b leaves out from the definition's launch settings. A field
// neither sets keeps the panel's default.
func (b backupPolicyRequest) orManifest(launch *control.ManifestLaunch) backupPolicyRequest {
	b.BackupKeepCold = cmp.Or(b.BackupKeepCold, launch.BackupKeepCold)
	b.BackupKeepHot = cmp.Or(b.BackupKeepHot, launch.BackupKeepHot)
	b.BackupOnRestart = cmp.Or(b.BackupOnRestart, launch.BackupOnRestart)
	return b
}

// create is POST /instances (04 §3): admin-only, returns 202 and a provision job, never the
// instance itself (11 §3) — the row exists in `created` the moment this returns, but
// nothing about it is real on disk or in Docker until the job's Finish phase says so.
func (h *Instances) create(w http.ResponseWriter, r *http.Request) {
	u, ok := caller(w, r)
	if !ok {
		return
	}
	if !h.Authz.Can(r.Context(), u, authz.InstanceCreate, "") {
		apierr.Write(w, r, apierr.New(errcode.Forbidden))
		return
	}

	var body createInstanceRequest
	if err := Decode(r, &body); err != nil {
		apierr.Write(w, r, err)
		return
	}
	h.createInstance(w, r, u, &body, control.OperationCreate, nil)
}

// createInstance is everything POST /instances does once it holds a request: validation, the
// row, the definition operation and the provision job. A manifest import arrives here too
// (ADR-151) with imported, the config bytes and side tags the chain applies once its mods are
// in, which is the only difference between the two. A create passes nil.
func (h *Instances) createInstance(
	w http.ResponseWriter, r *http.Request, u *store.User,
	body *createInstanceRequest, opKind string, imported *control.OperationPlan,
) {
	var val apierr.Validation
	if body.Name == "" {
		val.Add("name", apierr.FieldRequired, "Name is required.")
	}
	memLimitMB := body.MemLimitMB
	if memLimitMB == 0 {
		memLimitMB = h.Cfg.Game.DefaultMemMB
	}
	for _, v := range instance.ValidateLaunch(body.ServerName, body.WorldName, body.Password) {
		addLaunchViolation(&val, v)
	}
	checkWorldName(&val, body.WorldName)
	for _, v := range instance.ValidateResources(memLimitMB, body.CPULimit) {
		addResourceViolation(&val, v)
	}
	modifiers, modErr := encodeModifiers(body.Modifiers)
	if modErr != nil {
		val.Add("modifiers", apierr.FieldInvalid, "Modifiers must be a flat object of strings.")
	}
	checkModifiers(&val, body.Modifiers)
	validateModRequests(&val, body.Mods)
	validateSeed(&val, body.Seed)
	body.validate(&val)
	branchErr := h.validateBranch(r.Context(), &val, body.GameBranch, body.GameBranchPassword)
	if err := cmp.Or(branchErr, val.Err()); err != nil {
		apierr.Write(w, r, err)
		return
	}

	if !h.modsAreInstallable(w, r, body.Mods) || !h.seedHasItsMod(w, r, body) {
		return
	}

	id := store.NewID()
	dataDir := instance.DataDir(h.Cfg.Data.Root, id)
	envelope, err := h.Keeper.Encrypt(
		crypto.PurposeInstancePassword,
		crypto.InstancePasswordLocation(id),
		[]byte(body.Password),
	)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}

	run := newProvisionRun(id, dataDir, modifiers, memLimitMB, u.ID, body)
	run.Audit = jobAudit(r.Context(), u.ID, id, store.AuditInstancesCreate,
		map[string]string{"name": body.Name, "source": createSource(opKind)})
	job, err := h.createAndInstall(r.Context(), run, envelope, body, opKind, createPlan(body, imported))
	if err != nil {
		writeCreateInstanceError(w, r, err)
		return
	}
	Accepted(w, r, job.ID, toJobView(job))
}

// createAndInstall reserves the disk space run needs, creates its server with the sealed password envelope and the
// definition operation opKind of plan, and submits the installation. Without room no server is created.
func (h *Instances) createAndInstall(
	ctx context.Context, run *control.ProvisionRun, envelope string, body *createInstanceRequest,
	opKind string, plan *control.OperationPlan,
) (job *store.Job, err error) {
	if err := h.ctl.Provisioner.Reserve(ctx, run); err != nil {
		return nil, err
	}
	defer func() {
		// A panic leaves no job either.
		if job == nil {
			run.GiveUp()
		}
	}()
	run.BasePort, err = h.createInstanceRow(
		ctx, run.InstanceID, run.DataDir, envelope, run.Modifiers, run.MemLimitMB, body)
	if err != nil {
		return nil, err
	}
	if err := h.ctl.Operations.Create(ctx, run.InstanceID, opKind, run.RequestedBy, plan); err != nil {
		return nil, err
	}
	return h.submitProvision(ctx, run, instance.StateCreated)
}

// createSource names in the audit log what a new server of the operation opKind was made from.
func createSource(opKind string) string {
	if opKind == control.OperationImport {
		return "manifest"
	}
	return "new"
}

// newProvisionRun is the installation of the new server id that body asks for on behalf of requestedBy, without
// its port, which is reserved with the server's row.
func newProvisionRun(
	id, dataDir, modifiers string, memLimitMB int, requestedBy string, body *createInstanceRequest,
) *control.ProvisionRun {
	return &control.ProvisionRun{
		InstanceID: id, Name: body.Name, DataDir: dataDir,
		ServerName: body.ServerName, WorldName: body.WorldName, Password: body.Password,
		Public: body.Public, Crossplay: body.Crossplay, CrossplayInstanceID: id,
		Preset: body.Preset, Modifiers: modifiers, ExtraArgs: body.ExtraArgs,
		MemLimitMB: memLimitMB, CPULimit: body.CPULimit,
		GameBranch: body.GameBranch, GameBranchPassword: body.GameBranchPassword,
		StartAfterProvision: body.StartAfterProvision, RequestedBy: requestedBy,
	}
}

// validateModRequests keeps a malformed mod entry with the rest of the body's validation,
// so it answers 422 naming the field rather than reaching the resolver as a request for a
// package called "".
func validateModRequests(val *apierr.Validation, mods []resolveRequest) {
	for i, m := range mods {
		if strings.TrimSpace(m.FullName) == "" || strings.TrimSpace(m.Version) == "" {
			val.Add(fmt.Sprintf("mods[%d]", i), apierr.FieldRequired,
				"Each mod needs a full_name and a version.")
			continue
		}
		// An unrecognised registry is rejected rather than ignored, for decodePackageRequest's
		// reason: falling through to the other one installs different bytes (B14).
		if name := strings.TrimSpace(m.Source); name != "" {
			if _, ok := source.ByName(name); !ok {
				val.Add(fmt.Sprintf("mods[%d].source", i), apierr.FieldInvalid,
					"source must name a configured mod registry.")
			}
		}
	}
}

// modsAreInstallable is the create request's mod check. It runs before the instance row and the
// port allocation, so an unresolvable package is a 409 naming it rather than a job that fails
// after the game download (Q42). It resolves against an instance that does not exist yet, which
// has nothing installed, as the one about to be created does not either.
//
// Writes the response and reports false when the request cannot go ahead.
func (h *Instances) modsAreInstallable(w http.ResponseWriter, r *http.Request, mods []resolveRequest) bool {
	if len(mods) == 0 {
		return true
	}
	if h.Mods == nil {
		apierr.Write(w, r, apierr.New(errcode.Unavailable).
			Wrap(errors.New("this panel has no mod engine, so mods cannot be installed at create")))
		return false
	}
	fresh := &store.Instance{}
	for _, req := range mods {
		if err := h.Mods.CheckResolvable(r.Context(), fresh, domainPackage(req)); err != nil {
			writeResolveError(w, r, err)
			return false
		}
	}
	return true
}

// createPlan is the definition operation's plan: the chosen mods and start, an import's configs,
// and the custom seed config when a seed was asked for.
func createPlan(body *createInstanceRequest, imported *control.OperationPlan) *control.OperationPlan {
	plan := &control.OperationPlan{Mods: domainPackages(body.Mods), Start: body.StartAfterProvision}
	if imported != nil {
		plan.Configs, plan.MergeConfigs, plan.Sides = imported.Configs, imported.MergeConfigs, imported.Sides
	}
	if body.Seed != "" {
		plan.Configs = []control.ManifestConfig{
			{File: instance.CustomSeedConfig, Content: instance.SeedConfig(body.Seed)},
		}
		plan.MergeConfigs = true
	}
	return plan
}

// validateSeed rejects a seed the custom seed plugin would not accept.
func validateSeed(val *apierr.Validation, seed string) {
	if seed != "" && !instance.ValidSeed(seed) {
		val.Add("seed", apierr.FieldInvalid,
			fmt.Sprintf("Use 1 to %d letters or digits.", instance.CustomSeed.MaxLength))
	}
}

// seedHasItsMod rejects a seed with no custom seed package among the chosen mods to read it.
//
// Writes the response and reports false when the request cannot go ahead.
func (h *Instances) seedHasItsMod(w http.ResponseWriter, r *http.Request, body *createInstanceRequest) bool {
	if body.Seed == "" {
		return true
	}
	chosen, err := h.seedModChosen(r.Context(), body.Mods)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return false
	}
	if !chosen {
		var val apierr.Validation
		val.Add("seed", apierr.FieldInvalid, fmt.Sprintf(
			"A custom seed needs the %s mod, or a modpack that includes it.", instance.CustomSeed.FullName()))
		apierr.Write(w, r, val.Err())
	}
	return chosen
}

// seedModChosen reports whether the custom seed package is among mods, picked directly or as a
// direct dependency of a pick.
// ponytail: direct dependencies only; a pack nested inside a pack is not seen. The full closure
// is what CheckResolvable discards.
func (h *Instances) seedModChosen(ctx context.Context, mods []resolveRequest) (bool, error) {
	want := instance.CustomSeed.FullName()
	for _, m := range mods {
		if m.FullName == want {
			return true, nil
		}
		prefer, _ := source.ByName(m.Source)
		deps, _, _, err := h.DB.ModVersionDependencies(ctx, m.FullName, m.Version, prefer)
		if err != nil {
			return false, fmt.Errorf("read dependencies of %s-%s: %w", m.FullName, m.Version, err)
		}
		for _, dep := range deps {
			if name, _, ok := modresolver.ParseDependency(dep); ok && name == want {
				return true, nil
			}
		}
	}
	return false, nil
}

// submitProvision claims `from → provisioning` and dispatches the provision job. from is
// `created` for POST /instances and `provisioning` for a resume of a run whose process died
// (12 §9.2), which the compare-and-swap accepts as a self-transition.
func (h *Instances) submitProvision(
	ctx context.Context, run *control.ProvisionRun, from instance.State,
) (*store.Job, error) {
	return h.ctl.Provisioner.Submit(ctx, run, from)
}

// createInstanceRow reserves a base port and inserts the row on it, with the watchdog set to alert. The port is the panel's own
// choice, so a collision is retried by the allocator rather than reported.
func (h *Instances) createInstanceRow(
	ctx context.Context, id, dataDir, envelope, modifiers string, memLimitMB int, body *createInstanceRequest,
) (int, error) {
	branchEnvelope, err := h.sealBranchPassword(id, body.GameBranchPassword)
	if err != nil {
		return 0, err
	}
	basePort, err := h.ctl.Ports.Reserve(ctx, func(port int) error {
		return h.DB.CreateInstance(ctx, &store.NewInstance{
			ID: id, Name: body.Name, DataDir: dataDir, BasePort: port,
			ServerName: body.ServerName, WorldName: body.WorldName, Password: envelope,
			Public: body.Public, Crossplay: body.Crossplay, CrossplayInstanceID: id,
			Preset: body.Preset, Modifiers: modifiers, ExtraArgs: body.ExtraArgs,
			MemLimitMB: memLimitMB, CPULimit: body.CPULimit,
			GameBranch: body.GameBranch, GameBranchPassword: branchEnvelope,
			BackupKeepCold: body.BackupKeepCold, BackupKeepHot: body.BackupKeepHot,
			BackupOnRestart: body.BackupOnRestart, Watchdog: string(instance.WatchdogAlert),
		})
	})
	if err != nil {
		return 0, fmt.Errorf("reserve port: %w", err)
	}
	return basePort, nil
}

func writeCreateInstanceError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, store.ErrInstanceNameTaken):
		apierr.Write(w, r, apierr.New(errcode.NameTaken).With("field", "name"))
	case errors.Is(err, instance.ErrPortsExhausted), errors.Is(err, store.ErrBasePortTaken):
		apierr.Write(w, r, apierr.New(errcode.PortExhausted).Wrap(err))
	default:
		writeJobSubmitError(w, r, err)
	}
}

// checkWorldName adds a violation for a missing world name, and for one that could not be a file of its own
// among the server's worlds.
func checkWorldName(val *apierr.Validation, name string) {
	switch {
	case strings.TrimSpace(name) == "":
		val.Add("world_name", apierr.FieldRequired, "World name is required.")
	case strings.Contains(name, `\`) || instance.CheckWorldName(name) != nil:
		val.Add("world_name", apierr.FieldInvalid, `World name must be a plain file name, without / or \.`)
	}
}

func addLaunchViolation(val *apierr.Validation, v instance.LaunchViolation) {
	switch v.Rule {
	case instance.RulePasswordTooShort:
		val.Add("password", apierr.FieldTooShort,
			fmt.Sprintf("Password must be at least %d characters.", instance.MinPasswordLength))
	case instance.RulePasswordInName:
		val.Add("password", apierr.FieldPasswordInName,
			"Password must not be a substring of the server or world name.")
	case instance.RuleWorldSameAsServer:
		val.Add("world_name", apierr.FieldSameAsServerName,
			"World name must not equal the server name.")
	}
}

func addResourceViolation(val *apierr.Validation, v instance.ResourceViolation) {
	switch v.Rule {
	case instance.RuleMemoryBelowMinimum:
		val.Add(v.Field, apierr.FieldOutOfRange,
			fmt.Sprintf("Memory must be at least %d MB.", instance.MinMemoryLimitMB))
	case instance.RuleCPUNonPositive:
		val.Add(v.Field, apierr.FieldOutOfRange, "CPU limit must be greater than 0.")
	}
}

// checkModifiers rejects a world key whose value is not on.
func checkModifiers(val *apierr.Validation, m map[string]string) {
	for _, k := range slices.Sorted(maps.Keys(m)) {
		if instance.IsWorldKey(k) && m[k] != instance.WorldKeyOn {
			val.Add("modifiers."+k, apierr.FieldInvalid,
				fmt.Sprintf("Set %s to %q or leave it out.", k, instance.WorldKeyOn))
		}
	}
}

func encodeModifiers(m map[string]string) (string, error) {
	if len(m) == 0 {
		return "", nil
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return "", fmt.Errorf("encode modifiers: %w", err)
	}
	return string(raw), nil
}
