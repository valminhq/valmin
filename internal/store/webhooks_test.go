package store

import (
	"errors"
	"testing"
)

// TestAWebhookChannelIsLearnedAndForgotten asserts a Discord webhook records the channel it posts
// in, forgets it when its URL changes, and that learning never touches a bot destination.
func TestAWebhookChannelIsLearnedAndForgotten(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := open(t)
	chosen := "42"
	hook := &Webhook{ID: NewID(), Name: "hook", Kind: "discord", URL: "sealed", Enabled: true}
	bot := &Webhook{ID: NewID(), Name: "bot", Kind: "discord", Transport: TransportBot, ChannelID: &chosen}
	for _, w := range []*Webhook{hook, bot} {
		if err := db.CreateWebhook(ctx, w); err != nil {
			t.Fatal(err)
		}
	}
	channel := func(id string) string {
		t.Helper()
		w, err := db.WebhookByID(ctx, id)
		if err != nil || w == nil {
			t.Fatalf("read %s: %+v, %v", id, w, err)
		}
		if w.ChannelID == nil {
			return ""
		}
		return *w.ChannelID
	}

	for _, w := range []*Webhook{hook, bot} {
		if err := db.SetWebhookChannel(ctx, w.ID, w.URL, "5"); err != nil {
			t.Fatal(err)
		}
	}
	if got := channel(hook.ID); got != "5" {
		t.Errorf("webhook channel = %q, want the learned 5", got)
	}
	if got := channel(bot.ID); got != chosen {
		t.Errorf("bot channel = %q, want the chosen %s kept", got, chosen)
	}

	name := "renamed"
	if err := db.UpdateWebhook(ctx, hook.ID, WebhookPatch{Name: &name}); err != nil {
		t.Fatal(err)
	}
	if got := channel(hook.ID); got != "5" {
		t.Errorf("after a rename channel = %q, want 5 kept", got)
	}
	url := "resealed"
	if err := db.UpdateWebhook(ctx, hook.ID, WebhookPatch{URL: &url}); err != nil {
		t.Fatal(err)
	}
	if got := channel(hook.ID); got != "" {
		t.Errorf("after a new URL channel = %q, want it forgotten", got)
	}
	if err := db.SetWebhookChannel(ctx, hook.ID, "sealed", "5"); err != nil {
		t.Fatal(err)
	}
	if got := channel(hook.ID); got != "" {
		t.Errorf("after a post through the old URL channel = %q, want it still unknown", got)
	}

	if taken, err := db.BotWebhookInChannel(ctx, chosen, ""); err != nil || taken == nil || taken.ID != bot.ID {
		t.Errorf("bot in %s = %+v, %v, want the bot destination", chosen, taken, err)
	}
	if taken, err := db.BotWebhookInChannel(ctx, chosen, bot.ID); err != nil || taken != nil {
		t.Errorf("bot in %s except itself = %+v, %v, want none", chosen, taken, err)
	}
}

// TestTheBotPostsInAChannelThroughOneDestination asserts a second bot destination for a channel
// is refused by the database itself, while webhooks may share one.
func TestTheBotPostsInAChannelThroughOneDestination(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := open(t)
	channel := "42"
	bot := func(name string) *Webhook {
		return &Webhook{ID: NewID(), Name: name, Kind: "discord", Transport: TransportBot, ChannelID: &channel}
	}
	if err := db.CreateWebhook(ctx, bot("first")); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateWebhook(ctx, bot("second")); !errors.Is(err, ErrBotChannelTaken) {
		t.Errorf("second bot destination in %s: %v, want ErrBotChannelTaken", channel, err)
	}
	other := "43"
	renamed := bot("first")
	renamed.ChannelID = &other
	if err := db.CreateWebhook(ctx, renamed); !errors.Is(err, ErrWebhookNameTaken) {
		t.Errorf("a taken name: %v, want ErrWebhookNameTaken", err)
	}
	for _, name := range []string{"hook-a", "hook-b"} {
		hook := &Webhook{ID: NewID(), Name: name, Kind: "discord", URL: "sealed", ChannelID: &channel}
		if err := db.CreateWebhook(ctx, hook); err != nil {
			t.Errorf("webhook %s in %s: %v, want it added", name, channel, err)
		}
	}
}
