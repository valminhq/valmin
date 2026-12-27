package api

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	apierr "github.com/valminhq/valmin/internal/api/errors"
	"github.com/valminhq/valmin/internal/authz"
	"github.com/valminhq/valmin/internal/errcode"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/runtime"
	"github.com/valminhq/valmin/internal/store"
)

// The fetch half of 14 §7.2's subscribe-then-fetch, for a console, a graph and the operational
// history behind them: what happened before anyone subscribed.

// defaultLogTail is 04 §3's own number. maxLogTail is a clamp rather than a rejection
// (11 §4's rule for limits), and sits above the ring buffer's 1000 lines so this endpoint
// can always answer at least as much as the socket would replay.
const (
	defaultLogTail = 500
	maxLogTail     = 2000
	// maxLogQuery bounds the q parameter of a log search, in bytes.
	maxLogQuery = 200
)

// logLine is one line as this endpoint reports it. There is no `seq`: those are minted by the
// panel for its ring buffer (14 §4.2) and these lines come from Docker, so the two cannot be
// spliced together.
type logLine struct {
	TS     time.Time `json:"ts"`
	Stream string    `json:"stream"`
	Line   string    `json:"line"`
}

// logs is GET /instances/{id}/logs?tail=500&q=text. With q it searches the whole log and
// answers the last tail matching lines. It reads Docker rather than the panel's ring buffer,
// which a daemon restart empties: a server that died before the panel last restarted has no
// in-memory console left.
func (h *Instances) logs(w http.ResponseWriter, r *http.Request) {
	u, ok := caller(w, r)
	if !ok {
		return
	}
	// Two checks, two codes: an instance the caller cannot see is 404, since a 403 would confirm
	// it exists; one they can see without console.read is 403.
	id := strings.TrimSpace(r.PathValue("id"))
	if !h.Authz.Can(r.Context(), u, authz.InstanceView, id) {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	if !h.Authz.Can(r.Context(), u, authz.ConsoleRead, id) {
		apierr.Write(w, r, apierr.New(errcode.Forbidden))
		return
	}
	inst, ok := h.loadVisible(w, r)
	if !ok {
		return
	}

	tail := defaultLogTail
	if raw := r.URL.Query().Get("tail"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil {
			apierr.Write(w, r, apierr.New(errcode.InvalidParameter).With("parameter", "tail"))
			return
		}
		tail = min(max(n, 1), maxLogTail)
	}
	query := r.URL.Query().Get("q")
	if len(query) > maxLogQuery {
		apierr.Write(w, r, apierr.New(errcode.InvalidParameter).With("parameter", "q"))
		return
	}

	// An instance that was never provisioned has no container and therefore no log. That is
	// an empty answer, not an error: the caller asked what the server said, and it has not
	// said anything.
	if inst.ContainerID == nil {
		JSON(w, r, http.StatusOK, NewPage([]logLine{}, nil))
		return
	}

	var lines []logLine
	var err error
	if query == "" {
		lines, err = readContainerLog(r.Context(), h.Runtime, *inst.ContainerID, tail)
	} else {
		lines, err = searchContainerLog(r.Context(), h.Runtime, *inst.ContainerID, query, tail)
	}
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	JSON(w, r, http.StatusOK, NewPage(lines, nil))
}

// logRoutes registers the log downloads. They stream: a whole log over a slow link can outlast
// the request timeout.
func (h *Instances) logRoutes(rt *routeTable) {
	rt.Stream("GET /api/v1/instances/{id}/logs/download", http.HandlerFunc(h.downloadLogs))
	rt.Stream("GET /api/v1/instances/{id}/loader-log", http.HandlerFunc(h.loaderLog))
}

// downloadLogs is GET /instances/{id}/logs/download: the container's whole log as text, one
// "<RFC3339 time> <stream> <line>" per line, streamed as Docker yields it. An instance with no
// container answers an empty file, as /logs answers an empty page.
func (h *Instances) downloadLogs(w http.ResponseWriter, r *http.Request) {
	u, ok := caller(w, r)
	if !ok {
		return
	}
	// Two checks, two codes: an instance the caller cannot see is 404, since a 403 would confirm
	// it exists; one they can see without console.read is 403.
	id := strings.TrimSpace(r.PathValue("id"))
	if !h.Authz.Can(r.Context(), u, authz.InstanceView, id) {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	if !h.Authz.Can(r.Context(), u, authz.ConsoleRead, id) {
		apierr.Write(w, r, apierr.New(errcode.Forbidden))
		return
	}
	inst, ok := h.loadVisible(w, r)
	if !ok {
		return
	}
	var rc io.ReadCloser
	if inst.ContainerID != nil {
		var err error
		if rc, err = h.Runtime.Logs(r.Context(), *inst.ContainerID,
			runtime.LogOptions{Timestamps: true}); err != nil {
			apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
			return
		}
		defer func() { _ = rc.Close() }()
	}

	textAttachment(w, safeFileName(inst.Name, "server")+"-console.log")
	if rc == nil {
		return
	}
	body := &trackedWriter{w: w}
	bw := bufio.NewWriter(body)
	err := instance.DemuxLines(rc, func(l instance.Line) {
		_, _ = fmt.Fprintf(bw, "%s %s %s\n", l.TS.UTC().Format(time.RFC3339Nano), l.Stream, l.Text)
	})
	if err != nil && !body.wrote {
		// Nothing has reached the client, so the status can still say the read failed.
		w.Header().Del("Content-Disposition")
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	if flushErr := bw.Flush(); err == nil {
		err = flushErr
	}
	if err != nil {
		slog.WarnContext(r.Context(), "stream the console log download",
			slog.String("instance_id", inst.ID), slog.Any("error", err))
	}
}

// trackedWriter records whether anything was written through it.
type trackedWriter struct {
	w     io.Writer
	wrote bool
}

func (t *trackedWriter) Write(p []byte) (int, error) {
	t.wrote = true
	//nolint:wrapcheck // io.Writer: the error is the underlying writer's, passed through unchanged.
	return t.w.Write(p)
}

// loaderLog is GET /instances/{id}/loader-log: the BepInEx log as the game wrote it. A server
// with no log yet answers an empty file.
func (h *Instances) loaderLog(w http.ResponseWriter, r *http.Request) {
	u, ok := caller(w, r)
	if !ok {
		return
	}
	// Two checks, two codes: an instance the caller cannot see is 404, since a 403 would confirm
	// it exists; one they can see without console.read is 403.
	id := strings.TrimSpace(r.PathValue("id"))
	if !h.Authz.Can(r.Context(), u, authz.InstanceView, id) {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	if !h.Authz.Can(r.Context(), u, authz.ConsoleRead, id) {
		apierr.Write(w, r, apierr.New(errcode.Forbidden))
		return
	}
	inst, ok := h.loadVisible(w, r)
	if !ok {
		return
	}
	name := safeFileName(inst.Name, "server") + "-LogOutput.log"
	f, info, err := instance.OpenPluginLog(inst.DataDir)
	if errors.Is(err, os.ErrNotExist) {
		textAttachment(w, name)
		return
	}
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	defer func() { _ = f.Close() }()
	textAttachment(w, name)
	http.ServeContent(w, r, name, info.ModTime(), f)
}

// textAttachment sets the headers of a plain-text download saved as name.
func textAttachment(w http.ResponseWriter, name string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", name))
}

// diagnosisView is why the current boot failed or is degraded, most actionable finding first.
type diagnosisView struct {
	Findings  []instance.Finding `json:"findings"`
	CheckedAt time.Time          `json:"checked_at"`
	// Changes is what changed before the start the findings are about, null without findings or
	// when no change is on record.
	Changes *startChangesView `json:"changes"`
}

// diagnosis is GET /instances/{id}/diagnosis. It is authorized like logs, since its findings
// quote the console and the mod loader's log.
func (h *Instances) diagnosis(w http.ResponseWriter, r *http.Request) {
	u, ok := caller(w, r)
	if !ok {
		return
	}
	// Two checks, two codes: an instance the caller cannot see is 404, since a 403 would confirm
	// it exists; one they can see without console.read is 403.
	id := strings.TrimSpace(r.PathValue("id"))
	if !h.Authz.Can(r.Context(), u, authz.InstanceView, id) {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	if !h.Authz.Can(r.Context(), u, authz.ConsoleRead, id) {
		apierr.Write(w, r, apierr.New(errcode.Forbidden))
		return
	}
	inst, ok := h.loadVisible(w, r)
	if !ok {
		return
	}

	history, err := h.DB.ListJobsForInstance(r.Context(), id, "", "", startHistoryRows,
		&store.JobFilter{Kinds: instance.StartHistoryKinds()})
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	ev, err := h.diagnosisEvidence(r.Context(), inst, instance.StartFailed(history))
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	view := diagnosisView{Findings: instance.Diagnose(ev), CheckedAt: time.Now().UTC()}
	if len(view.Findings) == 0 {
		view.Findings = []instance.Finding{}
	} else if ev.Container != nil {
		boot := instance.BootTime(history, ev.Container.StartedAt)
		if view.Changes, err = h.startChanges(r.Context(), u, id, history, boot); err != nil {
			apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
			return
		}
	}
	JSON(w, r, http.StatusOK, view)
}

// diagnosisEvidence gathers what Diagnose reads. The boot's log is read only after a failed start,
// where the boot is bounded by the readiness deadline.
func (h *Instances) diagnosisEvidence(
	ctx context.Context, inst *store.Instance, startFailed bool,
) (*instance.Evidence, error) {
	ev := &instance.Evidence{
		State: instance.State(inst.State), StartFailed: startFailed,
		Modded: inst.Modded, MemLimitMB: inst.MemLimitMB,
	}
	if inst.ContainerID != nil {
		c, err := h.Runtime.Inspect(ctx, *inst.ContainerID)
		switch {
		case errors.Is(err, runtime.ErrNotFound):
		case err != nil:
			return nil, fmt.Errorf("inspect container of instance %s: %w", inst.ID, err)
		default:
			ev.Container = &c
		}
	}
	if ev.Container != nil && (ev.State == instance.StateError || ev.State == instance.StateStopped && startFailed) {
		boot, err := instance.NewContainerLogs(h.Runtime, h.Streams.Patterns()).ScanBoot(ctx, ev.Container)
		if err != nil {
			return nil, fmt.Errorf("scan boot of instance %s: %w", inst.ID, err)
		}
		ev.Boot = &boot
	}

	// An unreadable loader log costs the plugin evidence and nothing else.
	plugins, err := instance.ReadPluginLoad(inst.DataDir, h.Streams.Patterns())
	if err != nil {
		slog.WarnContext(ctx, "could not read the BepInEx log for the diagnosis",
			slog.String("instance_id", inst.ID), slog.Any("error", err))
	}
	ev.Plugins = plugins

	if ev.Mods, err = h.enabledMods(ctx, inst.ID); err != nil {
		return nil, err
	}
	return ev, nil
}

// enabledMods lists the enabled packages of instance id as Diagnose reads them.
func (h *Instances) enabledMods(ctx context.Context, id string) ([]instance.ModRef, error) {
	mods, err := h.DB.InstanceModsCatalogued(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("list mods of instance %s: %w", id, err)
	}
	var enabled []instance.ModRef
	for i := range mods {
		m := &mods[i]
		if !m.Enabled {
			continue
		}
		enabled = append(enabled, instance.ModRef{
			FullName:      m.FullName,
			ManifestPaths: instance.ManifestPaths(m.FileManifest),
			Deprecated:    m.Package != nil && m.Package.Source == m.Source && m.Package.IsDeprecated,
		})
	}
	return enabled, nil
}

// readContainerLog demuxes and reassembles the container's log the same way the live reader
// does — the framing is Docker's, not the panel's, and a line can straddle a frame (E5).
func readContainerLog(
	ctx context.Context, rt runtime.Runtime, containerID string, tail int,
) (lines []logLine, err error) {
	rc, err := rt.Logs(ctx, containerID, runtime.LogOptions{Tail: tail, Timestamps: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()

	lines = []logLine{}
	if err := instance.DemuxLines(rc, func(l instance.Line) {
		lines = append(lines, logLine{TS: l.TS, Stream: l.Stream, Line: l.Text})
	}); err != nil {
		return nil, err
	}
	return lines, nil
}

// searchContainerLog reads the container's whole log and returns the last limit lines that
// contain query, ignoring case. Only the matches are held, never the whole log.
func searchContainerLog(
	ctx context.Context, rt runtime.Runtime, containerID, query string, limit int,
) ([]logLine, error) {
	rc, err := rt.Logs(ctx, containerID, runtime.LogOptions{Timestamps: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()

	needle := strings.ToLower(query)
	matches := []logLine{}
	if err := instance.DemuxLines(rc, func(l instance.Line) {
		if !strings.Contains(strings.ToLower(l.Text), needle) {
			return
		}
		matches = append(matches, logLine{TS: l.TS, Stream: l.Stream, Line: l.Text})
		// Trimmed in batches, so keeping the last limit costs one copy per limit matches.
		if len(matches) >= 2*limit {
			matches = append(matches[:0], matches[len(matches)-limit:]...)
		}
	}); err != nil {
		return nil, err
	}
	if len(matches) > limit {
		matches = matches[len(matches)-limit:]
	}
	return matches, nil
}

// statsView is one resource reading. Every number is nullable, and that is deliberate: a
// stopped server has no resource usage, and reporting zeros for it is the same lie E10
// forbids on the first CPU sample.
type statsView struct {
	// Available is false when nothing is sampling — a stopped container, or one the panel
	// has not opened a sampler for yet.
	Available bool       `json:"available"`
	TS        *time.Time `json:"ts"`
	CPUPct    *float64   `json:"cpu_pct"`
	MemBytes  *uint64    `json:"mem_bytes"`
	MemLimit  *uint64    `json:"mem_limit"`
	MemPct    *float64   `json:"mem_pct"`
	// The network rates are null until a second sample, and after a restart reset the counters.
	RxBytesPerSecond *float64 `json:"rx_bytes_per_second"`
	TxBytesPerSecond *float64 `json:"tx_bytes_per_second"`
	// Players is null whenever the panel cannot say, on this route as on the socket (E7).
	Players *int `json:"players"`
	// LastSavedAt is when the server last finished saving its world since it started, null when
	// its log has shown no finished save.
	LastSavedAt *time.Time `json:"last_saved_at"`
	// WorldLoaded is whether the server loaded its saved world since it started: false when it
	// opened a new one, null when its log has shown neither.
	WorldLoaded *bool `json:"world_loaded"`
}

// stats is GET /instances/{id}/stats, the one-shot read behind subscribe-then-fetch for a graph
// (14 §7.2). It serves the sampler's most recent sample rather than taking its own reading: the
// CPU percentage is a delta between two samples, so a fresh read could only answer null (E10).
func (h *Instances) stats(w http.ResponseWriter, r *http.Request) {
	u, ok := caller(w, r)
	if !ok {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if !h.Authz.Can(r.Context(), u, authz.InstanceView, id) {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	if !h.Authz.Can(r.Context(), u, authz.StatsRead, id) {
		apierr.Write(w, r, apierr.New(errcode.Forbidden))
		return
	}
	inst, ok := h.loadVisible(w, r)
	if !ok {
		return
	}

	sampler := h.Streams.Sampler(inst.ID)
	if sampler == nil {
		JSON(w, r, http.StatusOK, statsView{})
		return
	}
	latest, ok := sampler.Latest()
	if !ok {
		JSON(w, r, http.StatusOK, statsView{})
		return
	}

	JSON(w, r, http.StatusOK, statsView{
		Available: true,
		TS:        &latest.TS,
		CPUPct:    latest.CPUPct,
		MemBytes:  &latest.MemBytes,
		MemLimit:  &latest.MemLimit,
		MemPct:    latest.MemPct,
		Players:   latest.Players,

		LastSavedAt:      latest.LastSavedAt,
		WorldLoaded:      latest.WorldLoaded,
		RxBytesPerSecond: latest.RxBytesPerSecond,
		TxBytesPerSecond: latest.TxBytesPerSecond,
	})
}

// loadVisible returns the row for an instance-scoped read. The `Can` calls are deliberately not
// in here: every handler makes them at its own call site, because a check hidden in a helper
// fails open unreported (ADR-037).
func (h *Instances) loadVisible(w http.ResponseWriter, r *http.Request) (*store.Instance, bool) {
	return h.mustLoadInstance(w, r, strings.TrimSpace(r.PathValue("id")))
}

// jobFilterOf reads which jobs a request for a history asks for.
func jobFilterOf(r *http.Request) (filter store.JobFilter, err error) {
	for _, flag := range []struct {
		name string
		into *bool
	}{{"scheduled", &filter.ScheduledOnly}, {"nested", &filter.Nested}} {
		raw := r.URL.Query().Get(flag.name)
		if raw == "" {
			continue
		}
		if *flag.into, err = strconv.ParseBool(raw); err != nil {
			return filter, apierr.New(errcode.InvalidParameter).With("parameter", flag.name).
				Wrap(fmt.Errorf("%s %q is not a boolean", flag.name, raw))
		}
	}
	if filter.Since, err = ParseTime(r, "since"); err != nil {
		return filter, err
	}
	filter.Until, err = ParseTime(r, "until")
	return filter, err
}

// jobHistory is GET /instances/{id}/jobs, the server's jobs newest first. scheduled=true keeps
// the runs a schedule started, and nested=true lists the steps of a job inside it. since (inclusive)
// and until (exclusive) bound when each job finished, or was created while it has not.
// Authorized on instance.view, the same as GET /jobs/{id}.
func (h *Instances) jobHistory(w http.ResponseWriter, r *http.Request) {
	u, ok := caller(w, r)
	if !ok {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if !h.Authz.Can(r.Context(), u, authz.InstanceView, id) {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	if _, ok := h.loadVisible(w, r); !ok {
		return
	}

	limit, err := ParseLimit(r)
	if err != nil {
		apierr.Write(w, r, err)
		return
	}
	cursor, _, err := ParseCursor(r)
	if err != nil {
		apierr.Write(w, r, err)
		return
	}
	filter, err := jobFilterOf(r)
	if err != nil {
		apierr.Write(w, r, err)
		return
	}

	// The extra row tells whether a next page exists.
	rows, err := h.DB.ListJobsForInstance(r.Context(), id, cursor.SortKey, cursor.ID, limit+1, &filter)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}

	var next *string
	if len(rows) > limit {
		rows = rows[:limit]
		last := rows[len(rows)-1]
		encoded := Cursor{SortKey: store.FormatTime(last.CreatedAt), ID: last.ID}.Encode()
		next = &encoded
	}

	if filter.Nested {
		entries, err := jobEntries(r.Context(), h.DB, id, rows)
		if err != nil {
			apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
			return
		}
		JSON(w, r, http.StatusOK, NewPage(entries, next))
		return
	}
	views, err := jobViewsNamed(r.Context(), h.DB, rows)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	JSON(w, r, http.StatusOK, NewPage(views, next))
}

// diskView is one instance's footprint. Every figure is allocated bytes — what `du` reports
// — because that is what an operator will check it against (instance.DiskUsage).
type diskView struct {
	TotalBytes   uint64 `json:"total_bytes"`
	ServerBytes  uint64 `json:"server_bytes"`
	WorldsBytes  uint64 `json:"worlds_bytes"`
	LogsBytes    uint64 `json:"logs_bytes"`
	BackupsBytes uint64 `json:"backups_bytes"`
	// FreeBytes is what is left on the filesystem this instance writes to, which footprint
	// cannot answer: the number that matters is the one that does not move when the game
	// stops saving (03 §3.4).
	FreeBytes uint64 `json:"free_bytes"`
	// AlarmBytes is the floor this panel considers low, and Low says whether FreeBytes is
	// under it. The SPA renders the warning rather than deciding it, so one answer is given
	// everywhere and the reasoning below is stated once.
	AlarmBytes uint64 `json:"alarm_bytes"`
	Low        bool   `json:"low"`
	// ServerThresholds is what the server itself last reported, or null if it has not. It is
	// informational for the operator and load-bearing for AlarmBytes.
	ServerThresholds *instance.DiskThresholds `json:"server_thresholds"`
	MeasuredAt       time.Time                `json:"measured_at"`
}

// alarmFloor is the free-space figure below which this panel calls an instance low.
//
// It starts at data.free_space_floor_bytes, the same number the startup gate refuses to boot
// under (2 GiB by default): orders of magnitude above the game's own ~6.4 MB, because an
// operator needs room for a world, its backups and a 1 GB game install, not room for one more
// save. 03 §3.4's "alarm far earlier than 12.7 MB" is that.
//
// It is raised if the server reports a higher floor of its own. The thresholds are computed at
// runtime, so a future build can move them above the panel's static number — and a panel
// alarming below the point at which the server has already stopped saving is worse than one
// with no alarm, because it says everything is fine.
func alarmFloor(configured int64, reported *instance.DiskThresholds) uint64 {
	floor := uint64(0)
	if configured > 0 {
		floor = uint64(configured)
	}
	if reported != nil && reported.BlockedBelowBytes > floor {
		return reported.BlockedBelowBytes
	}
	return floor
}

// disk is GET /instances/{id}/disk.
//
// Its own route rather than more fields on /stats, which serves an in-memory sample in
// microseconds while this walks the instance's directory tree (measured at 12 ms for a SteamCMD
// install): too slow behind a two-second graph, and still worth reading on a stopped instance,
// where /stats reports `available: false`. Uncached, so it cannot be wrong right after the
// delete an operator is watching for.
//
// Authorized identically to /stats: instance.view for existence, stats.read for the numbers.
func (h *Instances) disk(w http.ResponseWriter, r *http.Request) {
	u, ok := caller(w, r)
	if !ok {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if !h.Authz.Can(r.Context(), u, authz.InstanceView, id) {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	if !h.Authz.Can(r.Context(), u, authz.StatsRead, id) {
		apierr.Write(w, r, apierr.New(errcode.Forbidden))
		return
	}
	inst, ok := h.loadVisible(w, r)
	if !ok {
		return
	}

	// A filesystem walk, and therefore never inside a transaction (C1, C2). It is not in
	// one here; the note is for whoever later decides to cache the result in a table.
	usage, err := instance.DiskUsage(
		inst.DataDir, filepath.Join(instance.BackupsDir(h.Cfg.Data.Root), inst.ID))
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}

	free, err := instance.FreeSpace(inst.DataDir)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	var reported *instance.DiskThresholds
	if reader := h.Streams.Reader(inst.ID); reader != nil {
		reported = reader.Disk()
	}
	alarm := alarmFloor(h.Cfg.Data.FreeSpaceFloorBytes, reported)

	JSON(w, r, http.StatusOK, diskView{
		TotalBytes:       usage.Total,
		ServerBytes:      usage.Server,
		WorldsBytes:      usage.Worlds,
		LogsBytes:        usage.Logs,
		BackupsBytes:     usage.Backups,
		FreeBytes:        free,
		AlarmBytes:       alarm,
		Low:              alarm > 0 && free < alarm,
		ServerThresholds: reported,
		MeasuredAt:       time.Now().UTC(),
	})
}
