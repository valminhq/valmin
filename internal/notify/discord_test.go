package notify

import "testing"

func TestDiscordURLsKeepTheThreadAndAddTheirOwnParts(t *testing.T) {
	tests := []struct {
		name string
		got  func() (string, error)
		want string
	}{
		{
			"post", func() (string, error) { return DiscordPostURL("https://discord.com/api/webhooks/1/tok") },
			"https://discord.com/api/webhooks/1/tok?wait=true",
		},
		{
			"post into a thread",
			func() (string, error) { return DiscordPostURL("https://discord.com/api/webhooks/1/tok?thread_id=9") },
			"https://discord.com/api/webhooks/1/tok?thread_id=9&wait=true",
		},
		{
			"edit in a thread",
			func() (string, error) {
				return DiscordEditURL("https://discord.com/api/webhooks/1/tok/?thread_id=9", "123")
			},
			"https://discord.com/api/webhooks/1/tok/messages/123?thread_id=9",
		},
	}
	for _, tt := range tests {
		got, err := tt.got()
		if err != nil || got != tt.want {
			t.Errorf("%s = %q, %v, want %q", tt.name, got, err, tt.want)
		}
	}
}

func TestDiscordMessageTakesOnlySnowflakes(t *testing.T) {
	tests := []struct{ reply, id, channel string }{
		{`{"id":"1291234567890123456","channel_id":"5"}`, "1291234567890123456", "5"},
		{`{"id":"../../x","channel_id":"5/../6"}`, "", ""},
		{`{"channel_id":"5"}`, "", "5"},
		{`not json`, "", ""},
		{``, "", ""},
	}
	for _, tt := range tests {
		if id, channel := DiscordMessage([]byte(tt.reply)); id != tt.id || channel != tt.channel {
			t.Errorf("DiscordMessage(%s) = %q, %q, want %q, %q", tt.reply, id, channel, tt.id, tt.channel)
		}
	}
}
