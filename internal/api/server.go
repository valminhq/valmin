package api

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"sync"
	"time"

	"github.com/valminhq/valmin/internal/alerts/scan"
	"github.com/valminhq/valmin/internal/api/middleware"
	"github.com/valminhq/valmin/internal/auth"
	"github.com/valminhq/valmin/internal/authz"
	"github.com/valminhq/valmin/internal/backup/rclonesetup"
	"github.com/valminhq/valmin/internal/backup/remotecopy"
	"github.com/valminhq/valmin/internal/command"
	"github.com/valminhq/valmin/internal/config"
	"github.com/valminhq/valmin/internal/crypto"
	"github.com/valminhq/valmin/internal/diag"
	"github.com/valminhq/valmin/internal/discord"
	"github.com/valminhq/valmin/internal/export"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/instance/control"
	"github.com/valminhq/valmin/internal/instance/history"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/mods/cache"
	"github.com/valminhq/valmin/internal/mods/manager"
	"github.com/valminhq/valmin/internal/mods/profile"
	"github.com/valminhq/valmin/internal/mods/source"
	"github.com/valminhq/valmin/internal/mods/thunderstore"
	"github.com/valminhq/valmin/internal/notify"
	"github.com/valminhq/valmin/internal/notify/delivery"
	"github.com/valminhq/valmin/internal/reachability"
	"github.com/valminhq/valmin/internal/release"
	"github.com/valminhq/valmin/internal/runtime"
	"github.com/valminhq/valmin/internal/scheduler"
	"github.com/valminhq/valmin/internal/store"
	"github.com/valminhq/valmin/internal/templaterepo"
	"github.com/valminhq/valmin/internal/version"
	"github.com/valminhq/valmin/internal/ws"
	"github.com/valminhq/valmin/web"
)

// Dependencies supplies the process-owned components used by the HTTP surface.
type Dependencies struct {
	Config           *config.Config
	DB               *store.DB
	Keeper           *crypto.Keeper
	BootstrapPending bool
	Engine           *jobs.Engine
	Runtime          runtime.Runtime
	// Patterns is the set every log is matched with. It is required.
	Patterns instance.PatternSet
	Options  Options
}

// Options substitutes transport components during server construction. The zero value uses
// the production ones.
type Options struct {
	SPA           http.Handler
	WebhookSender *notify.Sender
}

// Server owns the HTTP surface and its process-lifetime services.
type Server struct {
	router        *Router
	routes        []routeSpec
	health        *Health
	supervisor    *control.Supervisor
	instances     *Instances
	mods          *Mods
	scheduler     *scheduler.Scheduler
	shutdowns     *scheduler.Shutdowns
	players       *history.Recorder
	webhooks      *Webhooks
	notifier      *delivery.Notifier
	remoteBackups *RemoteBackups
	diagnostics   *Diagnostics
	discord       *discord.Bot
	retention     *Retention
	hub           *ws.Hub
}

// Handler returns the constructed HTTP surface.
func (s *Server) Handler() http.Handler { return s.router }

// Recover reconciles interrupted instance work before requests are accepted.
func (s *Server) Recover(ctx context.Context) error {
	if err := s.supervisor.Recover(ctx); err != nil {
		return fmt.Errorf("recover instances: %w", err)
	}
	if err := control.BackfillSetupFingerprints(ctx, s.instances.DB); err != nil {
		slog.WarnContext(ctx, "saved setups without a mods fingerprint match no world backups",
			slog.Any("error", err))
	}
	if err := control.BackfillWorldMods(ctx, s.instances.DB); err != nil {
		slog.WarnContext(ctx, "archives of worlds whose mods are unknown record no mods",
			slog.Any("error", err))
	}
	return nil
}

// Run blocks until all process-lifetime loops exit after ctx is cancelled.
func (s *Server) Run(ctx context.Context) {
	var wg sync.WaitGroup
	for _, run := range []func(context.Context){
		s.supervisor.Run, s.mods.Run, s.scheduler.Run, s.shutdowns.Run, s.notifier.Run, s.notifier.Dispatcher.Run,
		s.remoteBackups.worker.Run, s.players.Run, s.discord.Run, s.retention.Run,
		s.instances.ctl.GameBuilds.Run, s.instances.ctl.WorldVersions.Run,
	} {
		wg.Go(func() { run(ctx) })
	}
	wg.Wait()
}

// Drain makes readiness fail before the listener shuts down.
func (s *Server) Drain() { s.health.Drain() }

// CloseSockets closes active WebSockets before HTTP shutdown.
func (s *Server) CloseSockets() { s.hub.Close() }

// NewServer assembles the HTTP surface and process-lifetime services without starting work.
func NewServer(d *Dependencies) (*Server, error) { return newServer(d, nil) }

// wiring holds what every part of the server is built from.
type wiring struct {
	cfg      *config.Config
	db       *store.DB
	keeper   *crypto.Keeper
	engine   *jobs.Engine
	runtime  runtime.Runtime
	patterns instance.PatternSet
	az       *authz.Authz
	commands *command.Manager
	sessions *auth.Sessions
	routes   *routeTable
}

// newServer builds every component once, in dependency order. extraRoutes registers test-only
// handlers behind the same chain as the API.
func newServer(d *Dependencies, extraRoutes []routeSpec) (*Server, error) {
	external, trusted, err := parseServerNetwork(d.Config)
	if err != nil {
		return nil, err
	}
	if len(d.Patterns) == 0 {
		return nil, errors.New("no log patterns: every save and readiness check would go unseen")
	}
	w := &wiring{
		cfg: d.Config, db: d.DB, keeper: d.Keeper, engine: d.Engine, runtime: d.Runtime, patterns: d.Patterns,
		az:       authz.New(d.DB),
		commands: command.NewManager(d.DB, d.Runtime),
		sessions: auth.NewSessions(d.DB, d.Config.Auth.SessionIdleTTL.Std(), d.Config.Auth.SessionAbsoluteTTL.Std()),
		routes:   &routeTable{},
	}
	health := &Health{DB: w.db, Runtime: w.runtime}
	rt := &Router{mux: http.NewServeMux(), api: http.NewServeMux(), within: w.cfg.Server.RequestTimeout.Std()}
	healthRoutes(rt.mux, health)
	gate := middleware.NewBootstrapGate(d.BootstrapPending)
	grants, signIn := w.accountRoutes(gate)

	webhooks, notifier := w.notifications(d.Options.WebhookSender)
	signIn.Alerts = notifier
	remoteBackups := w.remoteBackups()
	alertRuleRoutes(w.routes, &AlertRules{
		DB: w.db, Authz: w.az, Dispatcher: webhooks.dispatcher, TestSends: webhooks.testSends,
	})

	// The hub reads the streams, so it is built after them and the join-code hook forwards to it.
	var hub *ws.Hub
	players := history.New(w.db)
	streams := instance.NewStreams(w.runtime, d.Patterns, instance.StreamHooks{
		OnPlayers: players.Observe, OnIdentity: players.Identified, OnEye: notifier.NotifyGameEvent,
		OnWorld: players.World,
		OnJoinCode: func(instanceID string, s instance.JoinSession) {
			hub.PublishJoinCode(instanceID, s.Code, s.AddressMissing)
		},
	})
	logs := instance.NewContainerLogs(w.runtime, d.Patterns)
	notifier.JoinSession = func(id string) instance.JoinSession {
		if r := streams.Reader(id); r != nil {
			return r.JoinSession()
		}
		return instance.JoinSession{}
	}
	notifier.Ready = func(ctx context.Context, inst *store.Instance) bool {
		if inst.ContainerID == nil {
			return false
		}
		ready, err := logs.ReadyLogged(ctx, *inst.ContainerID)
		return err == nil && ready
	}
	hub = w.hub(external, streams, grants)

	worlds := &control.Worlds{DataRoot: w.cfg.Data.Root, Runtime: w.runtime, DB: w.db}
	mods := w.mods()
	// Outside the API chain and outside the API subtree, on a thin chain of its own: it is the
	// only route a stranger can reach, and it authorizes on a column rather than a session. Its
	// limiter is its own, so a flood of status reads cannot spend the login route's budget.
	publicStatusRoutes(rt.mux, middleware.PublicChain(
		trusted, perMinute(publicStatusPerMinute, publicStatusBurst)),
		&PublicStatus{DB: w.db, Streams: streams, Modpacks: mods})
	ctl, err := control.New(w.cfg, &control.Deps{
		DB: w.db, Engine: w.engine, Runtime: w.runtime, Keeper: w.keeper, Streams: streams,
		Worlds: worlds, Installer: mods.install, Notifier: notifier, Commands: w.commands,
		PublishState: hub.PublishState, PublishMods: hub.PublishMods,
		ReadMods: func(ctx context.Context, inst *store.Instance) ([]store.InstanceMod, error) {
			return w.db.InstanceMods(ctx, inst.ID)
		},
	})
	if err != nil {
		return nil, fmt.Errorf("build instance control: %w", err)
	}
	// The installer exists before the setup jobs, which fetch light setups' packages through it.
	mods.install.Checkpoint = ctl.SetupJobs.Checkpoint
	mods.install.Version = ctl.SetupJobs.SaveVersion
	instances := &Instances{
		ctl:    ctl,
		alerts: w.alertScanner(ctl.Starter, players, streams, mods, notifier),
		DB:     w.db, Authz: w.az, Runtime: w.runtime, Keeper: w.keeper, Engine: w.engine, Cfg: w.cfg,
		Streams: streams, Commands: w.commands, Mods: mods.install, Notify: notifier,
		Profiles:          mods.Profiles,
		PatchNotes:        instance.NewPatchNotesFeed(&http.Client{Timeout: patchNotesHTTPTimeout}),
		Reachability:      reachability.New(&http.Client{Timeout: reachabilityHTTPTimeout}, w.cfg.Game.PublicIPURL),
		reachabilityLimit: perMinute(reachabilityPerMinute, reachabilityBurst),
	}
	instanceRoutes(w.routes, instances)
	templateRoutes(w.routes, &Templates{
		Authz: w.az, Sources: []string{templaterepo.Official}, Client: &http.Client{Timeout: templatesTimeout},
	})
	diagnostics := w.diagnostics(instances, mods)
	sched := w.schedules(instances, hub)
	shutdowns := w.shutdowns(instances, notifier)
	bot := w.discord(ctl, streams, mods)
	bot.StopLead = shutdowns.StopLead()

	srv := &Server{
		router: rt, health: health, supervisor: ctl.Supervisor, instances: instances, mods: mods,
		scheduler: sched, shutdowns: shutdowns, players: players, webhooks: webhooks, notifier: notifier,
		remoteBackups: remoteBackups, diagnostics: diagnostics, discord: bot, hub: hub,
		retention: &Retention{DB: w.db, Engine: w.engine},
	}
	w.engine.OnFinish(srv.onJobFinished)
	registerCancellationPolicies(w.engine)
	srv.routes = w.finishRouter(rt, extraRoutes, trusted, external, gate, d.Options.SPA)
	return srv, nil
}

// alertScanner builds the alert scan and has every successful start run one, and every world that was not
// loaded, so mods that failed to load and a lost world are reported before players find them. Such a world is
// also announced to the open pages.
func (w *wiring) alertScanner(
	starter *control.Starter, recorder *history.Recorder, streams *instance.Streams, mods *Mods,
	notifier *delivery.Notifier,
) *scan.Scanner {
	scanner := &scan.Scanner{
		DB: w.db, Engine: w.engine, DataRoot: w.cfg.Data.Root, Dispatcher: notifier,
		AlarmFloor: reportedAlarmFloor(streams, w.cfg.Data.FreeSpaceFloorBytes),
		Patterns:   streams.Patterns(), ModUpdates: mods.plan.PendingUpdates, Pulse: pulseOf(streams),
	}
	starter.AfterStart = func(ctx context.Context) {
		if _, err := scanner.Submit(ctx, ""); err != nil {
			slog.DebugContext(ctx, "alert scan after a start not submitted", slog.Any("error", err))
		}
	}
	recorder.WorldNotLoaded = func(ctx context.Context, instanceID string) {
		w.engine.AnnounceInstance(ctx, instanceID)
		go scanner.SubmitSoon(ctx)
	}
	return scanner
}

// onJobFinished is the engine's finish hook, with two owners: the definition chain records its
// step and the notifier records what it owes, both inside the finish transaction. A
// notification never changes a job's outcome, so it is ordered last.
func (s *Server) onJobFinished(ctx context.Context, tx *sql.Tx, fin *jobs.FinishedJob) error {
	if err := s.instances.ctl.Operations.OnJobFinished(ctx, tx, fin); err != nil {
		return err
	}
	return s.notifier.OnJobFinished(ctx, tx, fin)
}

// accountRoutes registers the user, session, permission, audit, job and key endpoints and
// returns the grants handler, whose changes the hub announces, and the sign-in handler, which is
// given the notifier once it exists.
func (w *wiring) accountRoutes(gate *middleware.BootstrapGate) (*Grants, *Auth) {
	permissionRoutes(w.routes, &Permissions{Authz: w.az, DB: w.db, Commands: w.commands})
	a := NewAuth(auth.NewBootstrap(w.db), w.sessions, gate, w.keeper,
		auth.NewDeviceTrust(w.db, func(msg []byte) ([]byte, error) {
			return w.keeper.MAC(crypto.PurposeCookieMAC, msg)
		}))
	a.LogoutURL = w.cfg.Server.ProxyLogoutURL
	authRoutes(w.routes, a)
	userRoutes(w.routes, &Users{DB: w.db, Sessions: w.sessions, Authz: w.az})
	grants := &Grants{DB: w.db, Authz: w.az}
	grantRoutes(w.routes, grants)
	auditRoutes(w.routes, &Audit{DB: w.db, Authz: w.az})
	inviteRoutes(w.routes, NewInvites(
		w.db, auth.NewInvites(w.db, w.cfg.Auth.InviteTTL.Std()), w.sessions, w.az, w.keeper,
		w.cfg.Server.ExternalURL,
	))
	jobRoutes(w.routes, &Jobs{Engine: w.engine, Authz: w.az, DB: w.db})
	keyRoutes(w.routes, &Keys{DB: w.db, Authz: w.az, Engine: w.engine, Keeper: w.keeper})
	return grants, a
}

// notifications builds the webhook endpoints and the notifier every domain event goes through.
// A nil sender is the production sender.
func (w *wiring) notifications(sender *notify.Sender) (*Webhooks, *delivery.Notifier) {
	if sender == nil {
		sender = &notify.Sender{}
	}
	webhooks := &Webhooks{
		DB: w.db, Authz: w.az, Engine: w.engine, Keeper: w.keeper, Sender: sender,
		testSends: perMinute(testSendPerMinute, testSendBurst),
	}
	webhooks.dispatcher = &delivery.Dispatcher{
		DB: w.db, Engine: w.engine, Keeper: w.keeper,
		Sender:   func() *notify.Sender { return webhooks.Sender },
		BotToken: func(ctx context.Context) (string, error) { return discord.Token(ctx, w.db, w.keeper) },
	}
	webhookRoutes(w.routes, webhooks)
	return webhooks, &delivery.Notifier{
		DB: w.db, Dispatcher: webhooks.dispatcher, ExternalURL: w.cfg.Server.ExternalURL,
	}
}

// discord builds the Discord bot and its admin endpoints.
func (w *wiring) discord(ctl *control.Components, streams *instance.Streams, mods *Mods) *discord.Bot {
	bot := discord.New(w.db, w.keeper, ctl.Starter, func(id string) *int {
		if r := streams.Reader(id); r != nil {
			return r.Players()
		}
		return nil
	})
	bot.JoinCode = func(id string) string {
		if r := streams.Reader(id); r != nil {
			return r.JoinCode()
		}
		return ""
	}
	bot.Join = func(ctx context.Context, inst *store.Instance) discord.JoinInfo {
		return discordJoin(ctx, inst, bot.JoinCode, mods)
	}
	bot.Chainer, bot.Updates, bot.Deleter = ctl.Chainer, ctl.UpdateTester, ctl.Deleter
	discordRoutes(w.routes, &Discord{DB: w.db, Authz: w.az, Keeper: w.keeper, Bot: bot})
	return bot
}

// discordJoin is how players join inst, as the bot's /join shows it: the crossplay join code, or
// the join address and its Steam link, and the profile code while it matches the server's mods.
func discordJoin(
	ctx context.Context, inst *store.Instance, joinCode func(string) string, mods modpackReader,
) discord.JoinInfo {
	var info discord.JoinInfo
	if inst.Crossplay {
		info.Code = joinCode(inst.ID)
	} else if addr := joinAddress(inst.JoinHost, inst.BasePort); addr != nil {
		info.Address = *addr
		if link := steamJoinURL(addr, false); link != nil {
			info.SteamURL = *link
		}
	}
	code, err := mods.currentModpackCode(ctx, inst.ID)
	if err != nil {
		slog.WarnContext(ctx, "could not read the profile code for discord",
			slog.String("instance_id", inst.ID), slog.Any("error", err))
	}
	if code != nil {
		info.ProfileCode, info.ProfileRegistry = code.Code, code.Registry
	}
	return info
}

// remoteBackups builds the off-host copy endpoints and their copy worker.
func (w *wiring) remoteBackups() *RemoteBackups {
	h := &RemoteBackups{DB: w.db, Authz: w.az, Engine: w.engine, Keeper: w.keeper, Cfg: w.cfg}
	h.worker = &remotecopy.Worker{DB: w.db, Engine: w.engine, BackendFor: h.backend}
	// config.Load rejects an invalid CIDR; without the list, private endpoints stay refused.
	allowed, _ := h.allowedPrivate()
	h.Setups = rclonesetup.New(h.rclone(), &http.Client{Timeout: 30 * time.Second}, allowed)
	remoteBackupRoutes(w.routes, h)
	return h
}

// releaseHTTPTimeout bounds one request for the latest release.
const releaseHTTPTimeout = 15 * time.Second

// releaseChecker asks through client whether a release newer than running is out, and never asks
// when the check is turned off. running is the link-time version, empty for any other build.
func releaseChecker(cfg *config.Config, client *http.Client, running string) *release.Checker {
	if !cfg.Server.ReleaseCheck {
		running = ""
	}
	return release.New(client, running)
}

// patchNotesHTTPTimeout bounds one request to Steam's news feed.
const patchNotesHTTPTimeout = 15 * time.Second

// templatesTimeout bounds one request to a shared-templates repository, well inside the API's
// own request timeout.
const templatesTimeout = 20 * time.Second

// profileTimeout bounds one request to a registry's profile code host, and hexiumProfileURL is
// where Hexium serves them.
const (
	profileTimeout   = 20 * time.Second
	hexiumProfileURL = "https://hexium.gg"
)

// hub builds the WebSocket hub and connects everything that publishes to it.
func (w *wiring) hub(external *url.URL, streams *instance.Streams, grants *Grants) *ws.Hub {
	socks := &sockets{engine: w.engine, streams: streams}
	hub := ws.New(&ws.Config{
		Origin: external.Scheme + "://" + external.Host,
		CSRF: func(sessionID, token string) bool {
			want, err := middleware.CSRFToken(w.keeper, sessionID)
			return err == nil && subtle.ConstantTimeCompare([]byte(token), []byte(want)) == 1
		},
		Authz: w.az,
		Res:   resolver{db: w.db},
		Src:   ws.Sources{Console: socks.console, Stats: socks.stats, Job: socks.job},
		SessionExpiry: func(ctx context.Context, sessionID string) (time.Time, error) {
			return w.db.SessionExpiry(ctx, sessionID)
		},
	})
	grants.Changes = hub
	// A stream route, so no server-wide write deadline severs the console.
	w.routes.Stream("GET /api/v1/ws", hub)
	// A revoked session has to reach the socket it left open, not only its next request.
	w.sessions.OnRevoke(func(sessionID, userID string) {
		if sessionID != "" {
			hub.SessionRevoked(sessionID)
		}
		if userID != "" {
			hub.UserRevoked(userID)
		}
	})
	// The engine publishes a transition in the same moment it writes one.
	w.engine.Announce(announceState(w.db, hub))
	return hub
}

// mods builds the mod engine: one client and one zip cache per enabled registry, the planner,
// the installer and the registry sync. A disabled registry is absent from both maps.
func (w *wiring) mods() *Mods {
	clients := map[source.Source]*thunderstore.Client{
		source.Thunderstore: thunderstore.New(w.cfg.Thunderstore.BaseURL),
	}
	if w.cfg.Hexium.Enabled {
		clients[source.Hexium] = thunderstore.NewBare(w.cfg.Hexium.BaseURL)
	}
	caches := make(map[source.Source]*cache.Cache, len(clients))
	for src := range clients {
		caches[src] = cache.New(cache.RootFor(w.cfg.Data.Root, src))
	}
	m := &Mods{
		DB: w.db, Authz: w.az, Engine: w.engine, Clients: clients, Patterns: w.patterns,
		Profiles: w.profileHosts(), profileCodeLimit: perMinute(profileCodePerMinute, profileCodeBurst),
	}
	m.plan = &manager.Planner{DB: w.db, Enabled: m.enabledSources()}
	m.install = &manager.Installer{
		DB: w.db, Engine: w.engine, Commands: w.commands, Clients: clients, Caches: caches,
		DataRoot: w.cfg.Data.Root,
	}
	m.syncer = &manager.Syncer{
		DB: w.db, Engine: w.engine, Clients: clients, Interval: w.cfg.Thunderstore.SyncInterval.Std(),
	}
	modRoutes(w.routes, m)
	return m
}

// profileHosts builds the profile code host of each enabled registry. Hexium serves them from its
// main site rather than from the community address its listing uses.
func (w *wiring) profileHosts() profileHosts {
	client := &http.Client{Timeout: profileTimeout}
	hosts := profileHosts{source.Thunderstore: {BaseURL: w.cfg.Thunderstore.BaseURL, Client: client}}
	if w.cfg.Hexium.Enabled {
		hosts[source.Hexium] = &profile.Host{BaseURL: hexiumProfileURL, Client: client}
	}
	return hosts
}

// diagnostics builds the diagnostics endpoints, reusing the enabled registry clients for their
// live checks, and the cache and leftover endpoints beside them.
func (w *wiring) diagnostics(instances *Instances, mods *Mods) *Diagnostics {
	clients := make(map[source.Source]diag.PackageIndex, len(mods.Clients))
	for src, client := range mods.Clients {
		clients[src] = client
	}
	d := &Diagnostics{Instances: instances, Clients: clients, StartedAt: time.Now().UTC()}
	diagnosticRoutes(w.routes, d)
	releaseRoutes(w.routes, &Releases{
		Authz:   w.az,
		Checker: releaseChecker(w.cfg, &http.Client{Timeout: releaseHTTPTimeout}, version.Version),
	})
	cacheRoutes(w.routes, &Caches{Authz: w.az, Pruner: instances.ctl.CachePruner})
	exportRoutes(w.routes, &Exports{DB: w.db, Authz: w.az, Engine: w.engine, Exporter: &export.Exporter{
		DB: w.db, Root: w.cfg.Data.Root, KeyFile: w.cfg.Secrets.MasterKeyFile, Keeper: w.keeper,
		RcloneConfig:   w.cfg.RemoteBackups.RcloneConfig,
		FreeSpace:      func() (uint64, error) { return instances.ctl.Space.Disk.Unreserved(w.cfg.Data.Root) },
		FreeSpaceFloor: uint64(max(w.cfg.Data.FreeSpaceFloorBytes, 0)),
	}})
	leftoverRoutes(w.routes, instances)
	return d
}

// schedules builds the schedule endpoints and the clock that runs them.
func (w *wiring) schedules(instances *Instances, hub *ws.Hub) *scheduler.Scheduler {
	schedules := &Schedules{DB: w.db, Authz: w.az, Instances: instances, Hub: hub}
	scheduleRoutes(w.routes, schedules)
	return &scheduler.Scheduler{
		DB: w.db, Interval: scheduleTickInterval, Enqueue: schedules.Enqueue,
		Occupied: schedules.Occupied, Held: schedules.announce, Warn: schedules.Warn,
	}
}

// shutdowns builds the planned power cut endpoints and the clock that acts on them.
func (w *wiring) shutdowns(instances *Instances, notifier *delivery.Notifier) *scheduler.Shutdowns {
	h := &Shutdowns{DB: w.db, Authz: w.az, Instances: instances}
	shutdownRoutes(w.routes, h)
	clock := &scheduler.Shutdowns{
		DB: w.db, Interval: shutdownTickInterval, StopTimeout: w.cfg.Game.StopTimeout.Std(),
		Stop: h.Stop, Warn: h.Warn, Announce: notifier.NotifyPowerCutSoon,
	}
	h.Leads = clock
	return clock
}

func registerCancellationPolicies(engine *jobs.Engine) {
	engine.RegisterCancelPolicy(jobs.KindProvision, control.ProvisionCancelPolicy)
	engine.RegisterCancelPolicy(jobs.KindGameUpdate, control.GameUpdateCancelPolicy)
	engine.RegisterCancelPolicy(jobs.KindUpdateCheck, control.UpdateCheckCancelPolicy)
	engine.RegisterCancelPolicy(jobs.KindClone, control.CloneCancelPolicy)
	engine.RegisterCancelPolicy(jobs.KindChain, control.ChainCancelPolicy)
	engine.RegisterCancelPolicy(jobs.KindUpdateTest, control.ChainCancelPolicy)
	engine.RegisterCancelPolicy(jobs.KindUpdateApply, control.UpdateApplyCancelPolicy)
	engine.RegisterCancelPolicy(jobs.KindModInstall, manager.InstallCancelPolicy)
	engine.RegisterCancelPolicy(jobs.KindModUninstall, manager.UninstallCancelPolicy)
	engine.RegisterCancelPolicy(jobs.KindModToggle, manager.ToggleCancelPolicy)
	engine.RegisterCancelPolicy(jobs.KindSetupRollback, control.RollbackCancelPolicy)
	engine.RegisterCancelPolicy(jobs.KindExport, export.CancelPolicy)
}

func parseServerNetwork(cfg *config.Config) (*url.URL, []netip.Prefix, error) {
	external, err := url.Parse(cfg.Server.ExternalURL)
	if err != nil {
		return nil, nil, fmt.Errorf("server.external_url: %w", err)
	}
	trusted := make([]netip.Prefix, 0, len(cfg.Server.TrustedProxies))
	for _, cidr := range cfg.Server.TrustedProxies {
		p, err := netip.ParsePrefix(cidr)
		if err != nil {
			return nil, nil, fmt.Errorf("server.trusted_proxies %q: %w", cidr, err)
		}
		trusted = append(trusted, p)
	}
	return external, trusted, nil
}

// proxyAuth is sign-in through the configured reverse proxy header, or nil when it is off.
func (w *wiring) proxyAuth(trusted []netip.Prefix) *middleware.ProxyAuth {
	if w.cfg.Server.ProxyAuthHeader == "" {
		return nil
	}
	return &middleware.ProxyAuth{Header: w.cfg.Server.ProxyAuthHeader, Trusted: trusted, Login: w.sessions}
}

// finishRouter installs every registered route behind the API chain, then the SPA fallback,
// and returns the routes it installed. A nil spa serves the embedded build.
func (w *wiring) finishRouter(
	rt *Router, extraRoutes []routeSpec, trusted []netip.Prefix, external *url.URL,
	gate *middleware.BootstrapGate, spa http.Handler,
) []routeSpec {
	w.routes.routes = append(w.routes.routes, extraRoutes...)
	large := w.routes.install(rt)
	rt.chain = middleware.Chain(&middleware.Config{
		TrustedProxies: trusted,
		ExternalURL:    external,
		BodyLimit:      w.cfg.Server.BodyLimitBytes,
		LargeBody: func(r *http.Request) bool {
			_, pattern := rt.api.Handler(r)
			return large[pattern]
		},
		Keeper:    w.keeper,
		PerIP:     perMinute(floodPerMinute, floodBurst),
		PerUser:   perMinute(floodPerMinute, floodBurst),
		Bootstrap: gate,
		Auth:      w.sessions,
		Proxy:     w.proxyAuth(trusted),
	})
	// Registering /api/ here keeps the API structural: http.ServeMux takes the most specific
	// pattern, so the SPA's "/" cannot answer a mistyped endpoint with 200 and a page of HTML.
	rt.mux.Handle("/api/", middleware.Apply(http.HandlerFunc(rt.dispatch), rt.chain))
	rt.spa = spa
	if rt.spa == nil {
		rt.spa = SPA(web.Assets)
	}
	rt.mux.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rt.spa.ServeHTTP(w, r)
	}))
	return append([]routeSpec(nil), w.routes.routes...)
}
