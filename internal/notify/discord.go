package notify

import (
	"encoding/json"
	"errors"
	"net/url"
	"strings"
)

// errDestinationURL reports a stored destination URL that no longer parses. It never quotes the
// URL, which is a credential.
var errDestinationURL = errors.New("the destination URL cannot be read")

// DiscordPostURL is a Discord webhook URL that answers with the message it creates, so the
// message can be edited later.
func DiscordPostURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", errDestinationURL
	}
	q := u.Query()
	q.Set("wait", "true")
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// DiscordEditURL is the address that edits one message a Discord webhook created. A thread the
// webhook posts to stays in the query, where Discord expects it for an edit too.
func DiscordEditURL(raw, messageID string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", errDestinationURL
	}
	u.Path = strings.TrimSuffix(u.Path, "/") + "/messages/" + url.PathEscape(messageID)
	return u.String(), nil
}

// DiscordAPI is the Discord REST API the bot calls.
const DiscordAPI = "https://discord.com/api/v10"

// DiscordBotUserAgent is the User-Agent Discord asks a bot's requests to carry.
const DiscordBotUserAgent = "DiscordBot (https://github.com/valminhq/valmin, 1)"

// ErrBotOff reports a Discord bot that is turned off or has no token stored, so nothing can be
// posted as it.
var ErrBotOff = errors.New("the Discord bot is turned off or has no token")

// DiscordChannelURL is the address the bot posts a message to in channelID. A message it posted
// is edited at this address followed by "/" and the message's id.
func DiscordChannelURL(channelID string) string {
	return DiscordAPI + "/channels/" + url.PathEscape(channelID) + "/messages"
}

// DiscordMessage is the message id and channel id Discord's answer describes, each "" when the
// answer carries none. Both are snowflakes, so anything but digits is refused rather than put in
// a path.
func DiscordMessage(reply []byte) (id, channelID string) {
	var message struct {
		ID        string `json:"id"`
		ChannelID string `json:"channel_id"`
	}
	if json.Unmarshal(reply, &message) != nil {
		return "", ""
	}
	return snowflake(message.ID), snowflake(message.ChannelID)
}

// snowflake is s when it is a Discord id, all digits, and "" otherwise.
func snowflake(s string) string {
	if s == "" || strings.Trim(s, "0123456789") != "" {
		return ""
	}
	return s
}
