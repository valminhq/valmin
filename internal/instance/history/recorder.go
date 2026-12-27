// Package history persists what each instance's log reader reports of its players and its world, without
// blocking the reader.
package history

import (
	"context"
	"log/slog"
	"time"

	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/store"
)

// Retention is the maximum age of player observations.
const Retention = 30 * 24 * time.Hour

const (
	pruneInterval    = time.Hour
	observationQueue = 256
	// worldQueue holds the few world events a boot has, of every server the panel reads again at its start.
	worldQueue = 256
)

type recorded struct {
	instanceID string
	obs        instance.PlayerObservation
	identity   *instance.PlayerIdentity
}

type recordedWorld struct {
	instanceID string
	event      instance.WorldEvent
}

// Recorder persists log observations without blocking the log reader.
type Recorder struct {
	// WorldNotLoaded is called when a server turns out to play a new world although it had a saved one. It must
	// not block, may be nil, and is set before Run.
	WorldNotLoaded func(ctx context.Context, instanceID string)

	db        *store.DB
	queue     chan recorded
	worlds    chan recordedWorld
	now       func() time.Time
	retention time.Duration
	lastPrune time.Time
}

// New constructs a recorder with the default retention period.
func New(db *store.DB) *Recorder {
	return &Recorder{
		db: db, queue: make(chan recorded, observationQueue), worlds: make(chan recordedWorld, worldQueue),
		now: time.Now, retention: Retention,
	}
}

// Observe accepts an observation without blocking the caller.
func (p *Recorder) Observe(instanceID string, obs instance.PlayerObservation) {
	select {
	case p.queue <- recorded{instanceID: instanceID, obs: obs}:
	default:
		slog.Warn("dropped a player observation; the history will be coarse", slog.String("instance_id", instanceID))
	}
}

// Identified accepts a player identity without blocking the caller.
func (p *Recorder) Identified(instanceID string, id instance.PlayerIdentity) {
	select {
	case p.queue <- recorded{instanceID: instanceID, identity: &id}:
	default:
		slog.Warn("dropped a player sighting", slog.String("instance_id", instanceID))
	}
}

// World accepts a world event without blocking the caller.
func (p *Recorder) World(instanceID string, ev instance.WorldEvent) {
	select {
	case p.worlds <- recordedWorld{instanceID: instanceID, event: ev}:
	default:
		slog.Warn("dropped a world event; a world that was not loaded may go unreported",
			slog.String("instance_id", instanceID), slog.String("event", string(ev.Kind)))
	}
}

// Run drains observations until ctx is cancelled.
func (p *Recorder) Run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case rec := <-p.queue:
			p.write(ctx, rec)
		case rec := <-p.worlds:
			p.writeWorld(ctx, rec)
		}
	}
}

// writeWorld records rec. A missing world counts only when the world was saved before that line, so a new
// server's first start is no loss, however often its log is read.
func (p *Recorder) writeWorld(ctx context.Context, rec recordedWorld) {
	var lost bool
	var err error
	if rec.event.Kind == instance.EventWorldMissing {
		lost, err = p.db.NoteWorldMissing(ctx, rec.instanceID, rec.event.At)
	} else {
		err = p.db.NoteWorldSaved(ctx, rec.instanceID, rec.event.At)
	}
	if err != nil && ctx.Err() == nil {
		slog.WarnContext(ctx, "could not record a world event",
			slog.String("instance_id", rec.instanceID), slog.Any("error", err))
	}
	if !lost {
		return
	}
	slog.WarnContext(ctx, "the server started a new world instead of its saved one",
		slog.String("instance_id", rec.instanceID), slog.Time("at", rec.event.At))
	if p.WorldNotLoaded != nil {
		p.WorldNotLoaded(ctx, rec.instanceID)
	}
}

func (p *Recorder) write(ctx context.Context, rec recorded) {
	if rec.identity != nil {
		p.writeIdentity(ctx, rec.instanceID, *rec.identity)
		return
	}
	at := rec.obs.TS
	if at.IsZero() {
		at = p.now()
	}
	if err := p.db.RecordPlayerObservation(ctx, rec.instanceID, at, rec.obs.Players); err != nil {
		if ctx.Err() == nil {
			slog.WarnContext(
				ctx,
				"could not record a player observation",
				slog.String("instance_id", rec.instanceID),
				slog.Any("error", err),
			)
		}
		return
	}
	p.maybePrune(ctx)
}

func (p *Recorder) writeIdentity(ctx context.Context, instanceID string, id instance.PlayerIdentity) {
	at := id.TS
	if at.IsZero() {
		at = p.now()
	}
	if id.WrongPassword {
		if err := p.db.RecordWrongPassword(ctx, instanceID, id.PlatformID, at); err != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "could not record a refused connection",
				slog.String("instance_id", instanceID), slog.Any("error", err))
		}
		return
	}
	if !id.Guessed {
		row := store.PlayerIdentity{
			PlatformID: id.PlatformID, Name: id.Name, FirstSeenAt: at, LastSeenAt: at, Remembered: id.Remembered,
		}
		if err := p.db.RecordPlayerIdentity(ctx, instanceID, &row); err != nil {
			if ctx.Err() == nil {
				slog.WarnContext(ctx, "could not record a player sighting",
					slog.String("instance_id", instanceID), slog.Any("error", err))
			}
			return
		}
	}
	if id.Name == "" {
		return
	}
	name := store.PlayerName{
		PlatformID: id.PlatformID, Name: id.Name, FirstSeenAt: at, LastSeenAt: at,
		Exact: !id.Guessed,
	}
	if id.Guessed {
		name.Hits = 1
	}
	if err := p.db.RecordPlayerName(ctx, instanceID, &name); err != nil && ctx.Err() == nil {
		slog.WarnContext(ctx, "could not record a player name",
			slog.String("instance_id", instanceID), slog.Any("error", err))
	}
}

func (p *Recorder) maybePrune(ctx context.Context) {
	now := p.now()
	if now.Sub(p.lastPrune) < pruneInterval {
		return
	}
	p.lastPrune = now
	if _, err := p.db.PrunePlayerObservations(ctx, now.Add(-p.retention)); err != nil && ctx.Err() == nil {
		slog.WarnContext(ctx, "could not prune player history", slog.Any("error", err))
	}
}
