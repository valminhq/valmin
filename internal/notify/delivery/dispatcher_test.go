package delivery

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/netip"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/valminhq/valmin/internal/crypto"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/notify"
	"github.com/valminhq/valmin/internal/store"
	"github.com/valminhq/valmin/internal/store/storetest"
)

// fakeDiscord answers like a Discord webhook: a post creates a message and answers with its id,
// and an edit succeeds for a message it holds and is 404 for any other.
type fakeDiscord struct {
	mu       sync.Mutex
	requests []string
	auth     []string
	agents   []string
	messages map[string]bool
	// status, when set, answers every request.
	status int
}

func (f *fakeDiscord) sender() *notify.Sender {
	return &notify.Sender{
		Lookup: func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("203.0.113.5")}, nil
		},
		Client: func(notify.Target) *http.Client { return &http.Client{Transport: f} },
	}
}

func (f *fakeDiscord) RoundTrip(r *http.Request) (*http.Response, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery)
	f.auth = append(f.auth, r.Header.Get("Authorization"))
	f.agents = append(f.agents, r.Header.Get("User-Agent"))
	status, body := http.StatusOK, ""
	switch {
	case f.status != 0:
		status = f.status
	case r.Method == http.MethodPost:
		id := strconv.Itoa(1000 + len(f.messages))
		f.messages[id] = true
		body = `{"id":"` + id + `","channel_id":"5"}`
	case !f.messages[path.Base(r.URL.Path)]:
		status = http.StatusNotFound
	}
	return &http.Response{
		StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}, Request: r,
	}, nil
}

// TestAResolutionEditsTheMessageOfTheAlertItResolves asserts a Discord delivery is posted with
// its message id recorded, a delivery that edits it patches that message, and an edit whose
// message is gone or unknown is posted as a new message instead.
func TestAResolutionEditsTheMessageOfTheAlertItResolves(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := storetest.Open(t)
	hook := &store.Webhook{ID: store.NewID(), Name: "ops", Kind: notify.KindDiscord, URL: "sealed", Enabled: true}
	if err := db.CreateWebhook(ctx, hook); err != nil {
		t.Fatal(err)
	}
	discord := &fakeDiscord{messages: map[string]bool{}}
	h := &Dispatcher{DB: db, Sender: discord.sender}
	const raw = "https://discord.com/api/webhooks/1/tok"

	record := func(edits *store.Delivery) *store.Delivery {
		t.Helper()
		d := &store.Delivery{
			ID: store.NewID(), WebhookID: hook.ID, EventID: store.NewID(), EventKind: "alert_opened",
			Payload: `{"embeds":[]}`,
		}
		if edits != nil {
			d.EditsID = &edits.ID
		}
		if err := db.CreateDelivery(ctx, d); err != nil {
			t.Fatal(err)
		}
		return d
	}
	r, err := webhookRoute(notify.KindDiscord, raw)
	if err != nil {
		t.Fatal(err)
	}
	deliver := func(d *store.Delivery) int {
		t.Helper()
		attempts, err := h.deliver(ctx, d, hook, r)
		if err != nil {
			t.Fatalf("deliver: %v", err)
		}
		return attempts
	}

	opened := record(nil)
	deliver(opened)
	stored, err := db.DeliveryByID(ctx, opened.ID)
	if err != nil || stored.RemoteID == nil || *stored.RemoteID != "1000" {
		t.Fatalf("opened delivery = %+v, %v, want message 1000 recorded", stored, err)
	}

	deliver(record(opened))
	delete(discord.messages, "1000")
	if attempts := deliver(record(opened)); attempts != 2 {
		t.Errorf("attempts = %d, want the refused edit and the post", attempts)
	}
	deliver(record(record(nil)))

	want := []string{
		"POST /api/webhooks/1/tok?wait=true",
		"PATCH /api/webhooks/1/tok/messages/1000?",
		"PATCH /api/webhooks/1/tok/messages/1000?",
		"POST /api/webhooks/1/tok?wait=true",
		"POST /api/webhooks/1/tok?wait=true",
	}
	if !slices.Equal(discord.requests, want) {
		t.Errorf("requests = %q, want %q", discord.requests, want)
	}
}

// TestAPausedDestinationReceivesNothingQueued asserts a delivery written before its destination
// was paused fails without a request.
func TestAPausedDestinationReceivesNothingQueued(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := storetest.Open(t)
	hook := &store.Webhook{ID: store.NewID(), Name: "ops", Kind: notify.KindDiscord, URL: "sealed"}
	if err := db.CreateWebhook(ctx, hook); err != nil {
		t.Fatal(err)
	}
	d := &store.Delivery{
		ID: store.NewID(), WebhookID: hook.ID, EventID: store.NewID(), EventKind: "alert_opened",
		Payload: `{"embeds":[]}`,
	}
	if err := db.CreateDelivery(ctx, d); err != nil {
		t.Fatal(err)
	}
	discord := &fakeDiscord{messages: map[string]bool{}}
	h := &Dispatcher{DB: db, Sender: discord.sender}

	if out := h.RunDelivery(d.ID, hook.ID)(ctx, nil); out.Status != jobs.StatusFailed {
		t.Errorf("outcome = %+v, want failed", out)
	}
	stored, err := db.DeliveryByID(ctx, d.ID)
	if err != nil || stored.Status != store.DeliveryFailed {
		t.Errorf("delivery = %+v, %v, want failed", stored, err)
	}
	if len(discord.requests) != 0 {
		t.Errorf("requests = %q, want none", discord.requests)
	}
}

// TestAFinishedDeliveryIsNeverSentAgain asserts a row whose send already finished starts no
// second send when it is handed to Send again, as the dispatcher pass does with a row it listed
// as pending just before that row's own job finished.
func TestAFinishedDeliveryIsNeverSentAgain(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := storetest.Open(t)
	keeper, err := crypto.NewKeeper(bytes.Repeat([]byte{7}, crypto.MasterKeyLen), []byte("salt"), "1")
	if err != nil {
		t.Fatal(err)
	}
	id := store.NewID()
	sealed, err := keeper.Encrypt(crypto.PurposeWebhookURL, crypto.WebhookURLLocation(id),
		[]byte("https://discord.com/api/webhooks/1/tok"))
	if err != nil {
		t.Fatal(err)
	}
	hook := &store.Webhook{ID: id, Name: "ops", Kind: notify.KindDiscord, URL: sealed, Enabled: true}
	if err := db.CreateWebhook(ctx, hook); err != nil {
		t.Fatal(err)
	}
	d := &store.Delivery{
		ID: store.NewID(), WebhookID: hook.ID, EventID: store.NewID(), EventKind: "test",
		Payload: `{"embeds":[]}`,
	}
	if err := db.CreateDelivery(ctx, d); err != nil {
		t.Fatal(err)
	}
	if err := db.FinishDelivery(ctx, d.ID, store.DeliveryDelivered, 1, ""); err != nil {
		t.Fatal(err)
	}
	engine := testEngine(db)
	discord := &fakeDiscord{messages: map[string]bool{}}
	h := &Dispatcher{DB: db, Engine: engine, Keeper: keeper, Sender: discord.sender}

	h.Send(ctx, []*store.Delivery{d})
	engine.Shutdown(context.Background())

	if len(discord.requests) != 0 {
		t.Errorf("requests = %q, want none for a delivery already delivered", discord.requests)
	}
	stored, err := db.DeliveryByID(ctx, d.ID)
	if err != nil || stored.Status != store.DeliveryDelivered {
		t.Errorf("delivery = %+v, %v, want it left delivered", stored, err)
	}
}

// botWorld is a database holding one bot destination posting in channel 42, a dispatcher whose
// bot token is tok unless off, and the fake Discord it sends to.
func botWorld(t *testing.T, off bool) (*store.DB, *store.Webhook, *Dispatcher, *fakeDiscord) {
	t.Helper()
	db := storetest.Open(t)
	channel := "42"
	hook := &store.Webhook{
		ID: store.NewID(), Name: "admins", Kind: notify.KindDiscord, Transport: store.TransportBot,
		ChannelID: &channel, Enabled: true,
	}
	if err := db.CreateWebhook(t.Context(), hook); err != nil {
		t.Fatal(err)
	}
	discord := &fakeDiscord{messages: map[string]bool{}}
	h := &Dispatcher{DB: db, Sender: discord.sender, BotToken: func(context.Context) (string, error) {
		if off {
			return "", notify.ErrBotOff
		}
		return "tok", nil
	}}
	return db, hook, h, discord
}

// recordDelivery writes a pending delivery to hook, editing the delivery edits when set.
func recordDelivery(t *testing.T, db *store.DB, hook *store.Webhook, edits *store.Delivery) *store.Delivery {
	t.Helper()
	d := &store.Delivery{
		ID: store.NewID(), WebhookID: hook.ID, EventID: store.NewID(), EventKind: "alert_opened",
		Payload: `{"embeds":[]}`,
	}
	if edits != nil {
		d.EditsID = &edits.ID
	}
	if err := db.CreateDelivery(t.Context(), d); err != nil {
		t.Fatal(err)
	}
	return d
}

// TestABotDestinationPostsAndEditsAsTheBot asserts a bot destination posts in its channel with
// the bot's token, and that a resolution edits that message there, posting anew once it is gone.
func TestABotDestinationPostsAndEditsAsTheBot(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, hook, h, discord := botWorld(t, false)

	opened := recordDelivery(t, db, hook, nil)
	run := func(d *store.Delivery) {
		t.Helper()
		if out := runDelivery(t, db, h, d); out.Status != jobs.StatusSucceeded {
			t.Fatalf("outcome = %+v, want succeeded", out)
		}
	}
	run(opened)
	run(recordDelivery(t, db, hook, opened))
	delete(discord.messages, "1000")
	run(recordDelivery(t, db, hook, opened))

	want := []string{
		"POST /api/v10/channels/42/messages?",
		"PATCH /api/v10/channels/42/messages/1000?",
		"PATCH /api/v10/channels/42/messages/1000?",
		"POST /api/v10/channels/42/messages?",
	}
	if !slices.Equal(discord.requests, want) {
		t.Errorf("requests = %q, want %q", discord.requests, want)
	}
	for i, auth := range discord.auth {
		if auth != "Bot tok" || discord.agents[i] != notify.DiscordBotUserAgent {
			t.Errorf("request %d Authorization = %q, User-Agent = %q, want the bot's", i, auth, discord.agents[i])
		}
	}
	stored, err := db.WebhookByID(ctx, hook.ID)
	if err != nil || deref(stored.ChannelID) != "42" {
		t.Errorf("bot destination = %+v, %v, want its chosen channel kept", stored, err)
	}
}

// TestABotDestinationFailsWithAReason asserts a bot that is off sends nothing, and that a channel
// the bot may not post in is reported with the permissions it needs.
func TestABotDestinationFailsWithAReason(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		off      bool
		status   int
		requests int
		want     string
	}{
		{"bot off", true, 0, 0, "turned off"},
		{"no permission", false, http.StatusForbidden, 1, "give it View Channel, Send Messages and Embed Links"},
		{"no such channel", false, http.StatusNotFound, 1, "check the channel ID"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			db, hook, h, discord := botWorld(t, tt.off)
			discord.status = tt.status
			d := recordDelivery(t, db, hook, nil)

			if out := runDelivery(t, db, h, d); out.Status != jobs.StatusFailed {
				t.Errorf("outcome = %+v, want failed", out)
			}
			stored, err := db.DeliveryByID(ctx, d.ID)
			if err != nil || stored.LastError == nil || !strings.Contains(*stored.LastError, tt.want) {
				t.Errorf("delivery = %+v, %v, want an error saying %q", stored, err, tt.want)
			}
			if len(discord.requests) != tt.requests {
				t.Errorf("requests = %q, want %d", discord.requests, tt.requests)
			}
		})
	}
}

// TestAWebhookLearnsTheChannelItPostsIn asserts a Discord webhook records the channel Discord's
// answer names, and that a generic receiver records nothing.
func TestAWebhookLearnsTheChannelItPostsIn(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := storetest.Open(t)
	discord := &fakeDiscord{messages: map[string]bool{}}
	h := &Dispatcher{DB: db, Sender: discord.sender}
	for _, kind := range []string{notify.KindDiscord, notify.KindGeneric} {
		hook := &store.Webhook{ID: store.NewID(), Name: kind, Kind: kind, URL: "sealed", Enabled: true}
		if err := db.CreateWebhook(ctx, hook); err != nil {
			t.Fatal(err)
		}
		r, err := webhookRoute(kind, "https://discord.com/api/webhooks/1/tok")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.deliver(ctx, recordDelivery(t, db, hook, nil), hook, r); err != nil {
			t.Fatalf("deliver to %s: %v", kind, err)
		}
		stored, err := db.WebhookByID(ctx, hook.ID)
		if err != nil {
			t.Fatal(err)
		}
		if want := map[string]string{notify.KindDiscord: "5"}[kind]; deref(stored.ChannelID) != want {
			t.Errorf("%s channel = %q, want %q", kind, deref(stored.ChannelID), want)
		}
	}
}

// testEngine is a job engine over db; the caller shuts it down.
func testEngine(db *store.DB) *jobs.Engine {
	return jobs.New(db, "test:"+store.NewID(), jobs.Config{
		LeaseTTL: time.Minute, ProgressInterval: time.Second, LogCap: 64 << 10, RetentionDays: 30,
	})
}

// runDelivery runs h's send of d as a job, waits for it, and returns its outcome.
func runDelivery(t *testing.T, db *store.DB, h *Dispatcher, d *store.Delivery) jobs.Outcome {
	t.Helper()
	engine := testEngine(db)
	run := h.RunDelivery(d.ID, d.WebhookID)
	var out jobs.Outcome
	if _, err := engine.Submit(t.Context(), Spec(d, "", nil), func(ctx context.Context, jh *jobs.Handle) jobs.Outcome {
		out = run(ctx, jh)
		return out
	}); err != nil {
		t.Fatal(err)
	}
	engine.Shutdown(context.Background())
	return out
}
