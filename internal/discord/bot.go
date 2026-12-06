// Package discord is the panel's Discord bot: one Gateway connection that answers /status, /join
// and /start in the Discord channels an administrator linked to chosen servers, and the bot
// admins' /restart, /stop, /backup, /update and /shutdown.
package discord

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"sync"
	"time"

	"github.com/valminhq/valmin/internal/crypto"
	"github.com/valminhq/valmin/internal/instance/control"
	"github.com/valminhq/valmin/internal/notify"
	"github.com/valminhq/valmin/internal/store"
)

// The bot's connection states, as the admin page shows them.
const (
	StateDisabled   = "disabled"
	StateConnecting = "connecting"
	StateConnected  = "connected"
	StateFailed     = "failed"
)

const (
	defaultGatewayURL = "wss://gateway.discord.gg/?v=10&encoding=json"
	minBackoff        = time.Second
	// followLimit is how long a reply keeps following its job: inside the 15 minutes an
	// interaction token can edit its reply.
	followLimit = 14 * time.Minute
	maxBackoff  = 2 * time.Minute
)

// Status is what the bot is doing now.
type Status struct {
	State         string `json:"state"`
	BotName       string `json:"bot_name,omitempty"`
	ApplicationID string `json:"application_id,omitempty"`
	Error         string `json:"error,omitempty"`
}

// starter submits a start job.
type starter interface {
	Submit(ctx context.Context, input *control.StartSubmission) (*store.Job, error)
}

// chainer submits one lifecycle step as its own job, or after warning players and waiting for
// them to leave.
type chainer interface {
	SubmitStep(
		ctx context.Context, inst *store.Instance, step *control.ChainStep, origin control.StepOrigin,
	) (*store.Job, error)
	SubmitAfterPlayers(
		ctx context.Context, inst *store.Instance, step *control.ChainStep, minutes int, origin control.StepOrigin,
	) (*store.Job, error)
}

// updateTester tests updates on a copy of a server, applies them, and reads what the copy runs
// and how its mods loaded.
type updateTester interface {
	Submit(ctx context.Context, sub *control.UpdateTestSubmission) (*store.Job, error)
	SubmitApply(ctx context.Context, sub *control.UpdateApplySubmission) (*store.Job, error)
	Changes(ctx context.Context, src, testCopy *store.Instance) (control.TestChanges, error)
	Verify(ctx context.Context, testCopy *store.Instance) (*control.TestVerdict, error)
}

// deleter submits the delete of a server.
type deleter interface {
	Submit(ctx context.Context, input *control.DeleteSubmission) (*store.Job, error)
}

// JoinInfo is how players join a server, as /join shows it. An empty field is unknown or unset.
type JoinInfo struct {
	// Address and SteamURL are set for a server joined by address, Code for a crossplay server
	// that has logged its join code.
	Address, SteamURL, Code string
	// ProfileCode and ProfileRegistry are the stored profile code while it matches the mods.
	ProfileCode, ProfileRegistry string
}

// Bot runs the Discord bot for the life of the process.
type Bot struct {
	DB      *store.DB
	Keeper  *crypto.Keeper
	Starter starter
	// Players is an instance's live player count, nil when the panel cannot say.
	Players func(instanceID string) *int
	// JoinCode is a crossplay instance's join code for this boot, "" until it is logged.
	JoinCode func(instanceID string) string
	// Join reads how players join inst.
	Join func(ctx context.Context, inst *store.Instance) JoinInfo
	// Chainer, Updates and Deleter carry out the admin commands.
	Chainer chainer
	Updates updateTester
	Deleter deleter
	// StopLead is how long before a planned power cut the servers stop.
	StopLead time.Duration

	gatewayURL string
	apiBase    string
	client     *http.Client
	followFor  time.Duration
	followTick time.Duration

	// tasks are the handlers, follow-ups and registrations Run waits for before it returns.
	tasks sync.WaitGroup

	mu     sync.Mutex
	status Status
	cancel context.CancelFunc
	wake   chan struct{}
}

// New builds a bot against the real Discord endpoints.
func New(db *store.DB, keeper *crypto.Keeper, s starter, players func(string) *int) *Bot {
	return &Bot{
		DB: db, Keeper: keeper, Starter: s, Players: players,
		gatewayURL: defaultGatewayURL, apiBase: notify.DiscordAPI,
		client:    &http.Client{Timeout: 15 * time.Second},
		followFor: followLimit, followTick: 5 * time.Second,
		status: Status{State: StateDisabled},
		wake:   make(chan struct{}, 1),
	}
}

// Status reports the bot's current state.
func (b *Bot) Status() Status {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.status
}

func (b *Bot) setStatus(s Status) {
	b.mu.Lock()
	b.status = s
	b.mu.Unlock()
}

// Reload drops the current connection, if any, and starts again from the stored settings.
func (b *Bot) Reload() {
	b.mu.Lock()
	if b.cancel != nil {
		b.cancel()
	}
	b.mu.Unlock()
	select {
	case b.wake <- struct{}{}:
	default:
	}
}

// Run connects while the bot is configured and enabled, reconnecting with backoff, until ctx
// is cancelled. It returns once every task it started has.
func (b *Bot) Run(ctx context.Context) {
	defer b.tasks.Wait()
	backoff := minBackoff
	for ctx.Err() == nil {
		sessCtx, cancel := context.WithCancel(ctx)
		b.mu.Lock()
		b.cancel = cancel
		b.mu.Unlock()
		select {
		case <-b.wake:
		default:
		}

		token, status := b.token(ctx)
		if token == "" {
			cancel()
			b.setStatus(status)
			b.sleep(ctx, 0)
			continue
		}
		b.setStatus(Status{State: StateConnecting})
		ready, err := b.session(ctx, sessCtx, token)
		reloaded := sessCtx.Err() != nil
		cancel()
		switch {
		case ctx.Err() != nil:
			return
		case reloaded, errors.Is(err, errReconnect):
			backoff = minBackoff
			continue
		}
		var fatal *fatalError
		if errors.As(err, &fatal) {
			b.setStatus(Status{State: StateFailed, Error: fatal.Error()})
			b.sleep(ctx, 0)
			continue
		}
		if ready {
			backoff = minBackoff
		}
		slog.InfoContext(ctx, "discord connection lost, will reconnect", slog.Any("error", err))
		b.setStatus(Status{State: StateConnecting, Error: errorText(err)})
		b.sleep(ctx, backoff/2+time.Duration(rand.Int64N(int64(backoff/2)+1))) //nolint:gosec // jitter
		backoff = min(backoff*2, maxBackoff)
	}
}

// sleep waits d, or until Reload or ctx ends it. A zero d waits only for those two.
func (b *Bot) sleep(ctx context.Context, d time.Duration) {
	var timeout <-chan time.Time
	if d > 0 {
		t := time.NewTimer(d)
		defer t.Stop()
		timeout = t.C
	}
	select {
	case <-ctx.Done():
	case <-b.wake:
	case <-timeout:
	}
}

// errTokenUnreadable reports a stored token the keeper cannot open.
var errTokenUnreadable = errors.New("the stored bot token cannot be read")

// Token reads and opens the stored bot token, notify.ErrBotOff while the bot is off or has none.
func Token(ctx context.Context, db *store.DB, keeper *crypto.Keeper) (string, error) {
	bot, err := db.DiscordBot(ctx)
	if err != nil {
		return "", fmt.Errorf("read discord bot settings: %w", err)
	}
	if bot == nil || bot.Token == "" || !bot.Enabled {
		return "", notify.ErrBotOff
	}
	plain, err := keeper.Decrypt(crypto.PurposeDiscordToken, crypto.DiscordTokenLocation(bot.ID), bot.Token)
	if err != nil {
		return "", fmt.Errorf("%w: %w", errTokenUnreadable, err)
	}
	return string(plain), nil
}

// token is Token for the connection loop. An empty token comes with the status explaining why.
func (b *Bot) token(ctx context.Context) (string, Status) {
	token, err := Token(ctx, b.DB, b.Keeper)
	switch {
	case err == nil:
		return token, Status{}
	case errors.Is(err, notify.ErrBotOff):
		return "", Status{State: StateDisabled}
	case errors.Is(err, errTokenUnreadable):
		slog.WarnContext(ctx, "open discord bot token", slog.Any("error", err))
		return "", Status{State: StateFailed, Error: "The stored bot token cannot be read. Paste it again."}
	default:
		slog.WarnContext(ctx, "read discord bot settings", slog.Any("error", err))
		return "", Status{State: StateFailed, Error: "The bot settings could not be read."}
	}
}

func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
