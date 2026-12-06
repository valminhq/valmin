package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/valminhq/valmin/internal/notify"
	"github.com/valminhq/valmin/internal/store"
)

const botChannel = "123456789012345678"

// botWorld is discordWorld with a bot token stored and the bot turned on.
func botWorld(t *testing.T) (rt *Server, db *store.DB, admin *store.User) {
	t.Helper()
	rt, db, admin, _ = discordWorld(t)
	if rec := putDiscord(t, rt, admin, `{"token":"MTIz.tok","enabled":true,"links":[]}`); rec.Code != http.StatusOK {
		t.Fatalf("set up the bot: %d %s", rec.Code, rec.Body)
	}
	return rt, db, admin
}

// postWebhook sends body to the webhook collection at path.
func postWebhook(rt *Server, u *store.User, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	return as(rt, u, req)
}

// patchWebhook sends body as a change to the webhook id.
func patchWebhook(rt *Server, u *store.User, id, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPatch, webhooksPath+"/"+id, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	return as(rt, u, req)
}

// TestABotChannelIsAddedByChannelID asserts an administrator adds a shared bot channel by its
// channel ID alone, and that the view says how it is reached.
func TestABotChannelIsAddedByChannelID(t *testing.T) {
	t.Parallel()
	rt, db, admin := botWorld(t)
	recordingReceiver(t, rt, http.StatusNoContent)

	created := createWebhook(t, rt, admin,
		`{"name":"Admins","kind":"discord","transport":"bot","channel_id":"`+botChannel+`"}`)
	if created.Transport != store.TransportBot || deref(created.ChannelID) != botChannel || created.InstanceID != nil {
		t.Errorf("created = %+v, want a shared bot channel in %s", created, botChannel)
	}
	stored, err := db.WebhookByID(t.Context(), created.ID)
	if err != nil || stored.URL != "" {
		t.Errorf("stored = %+v, %v, want no URL", stored, err)
	}
	hook := createWebhook(t, rt, admin, `{"name":"Hook","kind":"generic","url":"https://example.com/h"}`)
	if hook.Transport != store.TransportWebhook || hook.ChannelID != nil {
		t.Errorf("webhook = %+v, want transport webhook and no channel", hook)
	}
}

// TestABotChannelIsRefusedWhereItWouldMisfire asserts every bot channel the panel could not post
// to, or would post to twice, is a field error.
func TestABotChannelIsRefusedWhereItWouldMisfire(t *testing.T) {
	t.Parallel()
	rt, _, admin := botWorld(t)
	createWebhook(t, rt, admin, `{"name":"Admins","kind":"discord","transport":"bot","channel_id":"`+botChannel+`"}`)

	tests := []struct {
		name, path, body, field string
	}{
		{
			"on a server", "/api/v1/instances/inst-a/webhooks",
			`{"name":"a","kind":"discord","transport":"bot","channel_id":"223456789012345678"}`, "transport",
		},
		{
			"not a channel ID", webhooksPath,
			`{"name":"b","kind":"discord","transport":"bot","channel_id":"#admins"}`, "channel_id",
		},
		{
			"with a URL", webhooksPath,
			`{"name":"c","kind":"discord","transport":"bot","channel_id":"323456789012345678",` +
				`"url":"https://example.com/h"}`, "url",
		},
		{
			"generic", webhooksPath,
			`{"name":"d","kind":"generic","transport":"bot","channel_id":"423456789012345678"}`, "kind",
		},
		{
			"a channel it posts in already", webhooksPath,
			`{"name":"e","kind":"discord","transport":"bot","channel_id":"` + botChannel + `"}`, "channel_id",
		},
		{
			"a channel ID for a webhook", webhooksPath,
			`{"name":"f","kind":"discord","url":"https://example.com/h","channel_id":"523456789012345678"}`,
			"channel_id",
		},
		{
			"an unknown transport", webhooksPath,
			`{"name":"g","kind":"discord","transport":"carrier pigeon","url":"https://example.com/h"}`,
			"transport",
		},
	}
	for _, tt := range tests {
		rec := postWebhook(rt, admin, tt.path, tt.body)
		if rec.Code != http.StatusUnprocessableEntity ||
			!strings.Contains(rec.Body.String(), `"field":"`+tt.field+`"`) {
			t.Errorf("%s: %d %s, want 422 on %s", tt.name, rec.Code, rec.Body, tt.field)
		}
	}
}

// TestABotChannelNeedsTheBot asserts a bot channel cannot be added before the bot has a token.
func TestABotChannelNeedsTheBot(t *testing.T) {
	t.Parallel()
	rt, _, admin, _ := provisionWorld(t)
	rec := postWebhook(rt, admin, webhooksPath,
		`{"name":"Admins","kind":"discord","transport":"bot","channel_id":"`+botChannel+`"}`)
	if rec.Code != http.StatusUnprocessableEntity ||
		!strings.Contains(rec.Body.String(), "Set up the Discord bot first") {
		t.Errorf("create = %d %s, want 422 asking for the bot", rec.Code, rec.Body)
	}
}

// TestABotChannelChangesOnlyItsChannel asserts a bot channel's channel ID can change, to one no
// other bot channel posts in, and that neither transport takes the other's address.
func TestABotChannelChangesOnlyItsChannel(t *testing.T) {
	t.Parallel()
	rt, _, admin := botWorld(t)
	recordingReceiver(t, rt, http.StatusNoContent)
	bot := createWebhook(t, rt, admin,
		`{"name":"Admins","kind":"discord","transport":"bot","channel_id":"`+botChannel+`"}`)
	other := createWebhook(t, rt, admin,
		`{"name":"Others","kind":"discord","transport":"bot","channel_id":"223456789012345678"}`)
	hook := createWebhook(t, rt, admin, `{"name":"Hook","kind":"discord","url":"https://example.com/h"}`)

	rec := patchWebhook(rt, admin, bot.ID, `{"channel_id":"323456789012345678"}`)
	var changed webhookView
	if rec.Code != http.StatusOK {
		t.Fatalf("change channel: %d %s", rec.Code, rec.Body)
	}
	decodeInto(t, rec, &changed)
	if deref(changed.ChannelID) != "323456789012345678" {
		t.Errorf("changed = %+v, want the new channel", changed)
	}
	for _, tt := range []struct{ name, id, body, field string }{
		{"a URL for a bot channel", bot.ID, `{"url":"https://example.com/h"}`, "url"},
		{"a channel another posts in", other.ID, `{"channel_id":"323456789012345678"}`, "channel_id"},
		{"a channel ID for a webhook", hook.ID, `{"channel_id":"423456789012345678"}`, "channel_id"},
		{"another transport", hook.ID, `{"transport":"bot"}`, "transport"},
	} {
		rec := patchWebhook(rt, admin, tt.id, tt.body)
		if rec.Code != http.StatusUnprocessableEntity ||
			!strings.Contains(rec.Body.String(), `"field":"`+tt.field+`"`) {
			t.Errorf("%s: %d %s, want 422 on %s", tt.name, rec.Code, rec.Body, tt.field)
		}
	}
}

// TestABotChannelOfABotTurnedOffReceivesNothing asserts a test to a bot channel while the bot is
// turned off fails with that reason, without a request.
func TestABotChannelOfABotTurnedOffReceivesNothing(t *testing.T) {
	t.Parallel()
	rt, _, admin := botWorld(t)
	hits, _ := recordingReceiver(t, rt, http.StatusOK)
	bot := createWebhook(t, rt, admin,
		`{"name":"Admins","kind":"discord","transport":"bot","channel_id":"`+botChannel+`"}`)
	if rec := putDiscord(t, rt, admin, `{"enabled":false,"links":[]}`); rec.Code != http.StatusOK {
		t.Fatalf("turn the bot off: %d %s", rec.Code, rec.Body)
	}

	rec := as(rt, admin, httptest.NewRequest(http.MethodPost, webhooksPath+"/"+bot.ID+"/test", http.NoBody))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("test send: %d %s", rec.Code, rec.Body)
	}
	var submitted jobView
	decodeInto(t, rec, &submitted)
	if done := waitJob(t, rt, admin, submitted.JobID); done.Status != "failed" {
		t.Fatalf("delivery %s, want failed: %+v", done.Status, done)
	}
	deliveries := listDeliveries(t, rt, admin)
	if len(deliveries) != 1 || !strings.Contains(deref(deliveries[0].LastError), "turned off") {
		t.Errorf("deliveries = %+v, want one failed because the bot is off", deliveries)
	}
	if hits.Load() != 0 {
		t.Errorf("requests = %d, want none", hits.Load())
	}
}

// TestABotChannelTestSendPostsAsTheBot asserts the test button posts in the bot channel with the
// stored token, through the same delivery as every notification.
func TestABotChannelTestSendPostsAsTheBot(t *testing.T) {
	t.Parallel()
	rt, _, admin := botWorld(t)
	var mu sync.Mutex
	var got []string
	recordingReceiver(t, rt, http.StatusOK)
	inner := rt.webhooks.Sender.Client
	rt.webhooks.Sender.Client = func(target notify.Target) *http.Client {
		c := inner(target)
		next := c.Transport
		c.Transport = roundTripperFunc(func(r *http.Request) (*http.Response, error) {
			mu.Lock()
			got = append(got, r.Method+" "+r.URL.String()+" "+r.Header.Get("Authorization"))
			mu.Unlock()
			resp, err := next.RoundTrip(r)
			if err == nil {
				resp.Body = io.NopCloser(strings.NewReader(`{"id":"1","channel_id":"` + botChannel + `"}`))
			}
			return resp, err
		})
		return c
	}
	bot := createWebhook(t, rt, admin,
		`{"name":"Admins","kind":"discord","transport":"bot","channel_id":"`+botChannel+`"}`)

	rec := as(rt, admin, httptest.NewRequest(http.MethodPost, webhooksPath+"/"+bot.ID+"/test", http.NoBody))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("test send: %d %s", rec.Code, rec.Body)
	}
	var submitted jobView
	decodeInto(t, rec, &submitted)
	if done := waitJob(t, rt, admin, submitted.JobID); done.Status != "succeeded" {
		t.Fatalf("delivery %s: %+v", done.Status, done)
	}
	want := "POST " + notify.DiscordChannelURL(botChannel) + " Bot MTIz.tok"
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 || got[0] != want {
		t.Errorf("requests = %q, want [%q]", got, want)
	}
}
