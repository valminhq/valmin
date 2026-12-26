package delivery

import (
	"cmp"
	"regexp"
	"strings"

	"github.com/valminhq/valmin/internal/alerts"
	"github.com/valminhq/valmin/internal/notify"
)

// defaultTemplates is the message a rule without a template sends, by rule kind. Every kind a
// rule can route has one.
var defaultTemplates = map[alerts.Kind]string{
	alerts.KindJobFailed:       "**Reason:** {reason}\n**What to do:** {what_to_do}",
	alerts.KindLowDisk:         "**Free space:** {free}\n**Alert below:** {alarm}\n**What to do:** {what_to_do}",
	alerts.KindStaleBackup:     "**Schedule:** {schedule}\n**Last backup:** {last_backup}\n**What to do:** {what_to_do}",
	alerts.KindUncleanStop:     "**Job:** {job}\n**What to do:** {what_to_do}",
	alerts.KindRestartRequired: "**What to do:** {what_to_do}",
	alerts.KindUpdateAvailable: "**Installed build:** {installed}\n**Available build:** {available}\n" +
		"**What to do:** {what_to_do}",
	alerts.KindInstanceError: "**Cause:** {reason}\n**What to do:** {what_to_do}",
	alerts.KindCrashLoop:     "**Unexpected stops:** {stops}\n**What to do:** {what_to_do}",
	alerts.KindJobStuck:      "**Running for:** {running}\n**What to do:** {what_to_do}",
	alerts.KindBackupAttention: "**Backup:** {backup}\n**Found:** {findings}\n" +
		"**What to do:** {what_to_do}",
	alerts.KindModsFailed:     "**Mods:** {mods}\n**Reason:** {reason}\n**What to do:** {what_to_do}",
	alerts.KindModUpdates:     "**Updates:** {count}\n**Mods:** {mods}\n**What to do:** {what_to_do}",
	alerts.KindSaveOverdue:    "**Last finished save:** {last_save}\n**What to do:** {what_to_do}",
	alerts.KindWorldNotLoaded: "**New world since:** {since}\n**What to do:** {what_to_do}",
	alerts.KindPowerCut:       "**Power goes off:** {power_off}\n**Servers stop:** {stop_at}\n**Running servers:** {servers}",
	alerts.KindSignInsBlocked: "**Account:** {username}\n**Blocked attempt from:** {address}\n" +
		"Sign-ins to this account are refused for a short while.",
	alerts.KindServerStarted: "**Server name:** {server_name}\n**World:** {world}\n**Join code:** {join_code}\n" +
		"**Port:** {port}\n**Started:** {time}",
	alerts.KindServerStopped: "**Reason:** {reason}\n**Server name:** {server_name}\n**World:** {world}\n" +
		"**Stopped:** {time}",
	alerts.KindInstanceDown: "**Status:** {status}\n**Cause:** {reason}\n**What to do:** {what_to_do}",
	alerts.KindGameUpdated:  "**Game build:** {build}\n**Mods updated:** {mods}\n**Updated:** {time}",
	alerts.KindUpdateTestFinished: "**Result:** {status}\n**Game build:** {build}\n**Mods updated:** {mods}\n" +
		"**Failed to load:** {failed_mods}\n**Finished:** {time}",
	alerts.KindBackupFailed:     "**Reason:** {reason}\n**What to do:** {what_to_do}\n**Job ID:** {job_id}",
	alerts.KindNewGameBuild:     "**Available build:** {build}\n**What to do:** {what_to_do}",
	alerts.KindPlayerJoined:     "{player} joined",
	alerts.KindPlayerLeft:       "{player} left",
	alerts.KindBossDefeated:     "{boss} was defeated for the first time on day {day}. Fighters: {players}",
	alerts.KindBossFightStarted: "{players} started a fight with {boss}",
	alerts.KindBossFightEnded:   "The fight with {boss} is over ({outcome}) after {duration} s. Fighters: {players}",
	alerts.KindRaidStarted:      "{name}. Players in the raid: {players}",
	alerts.KindRaidEnded:        "The raid is over: {name}",
}

// Compose writes a rule's message into an event: the rule's template, or else the kind's default,
// over the event's keyed fields, and the rule's message style. Besides the fields, a template can
// name {server} and {event}, the headline. Text escapes the values for Discord; PlainText keeps
// them as they are and drops the template's bold markers.
func Compose(e *notify.Event, kind alerts.Kind, p *alerts.ParamsWire) {
	plain := map[string]string{"server": e.InstanceName, "event": e.Headline()}
	for _, f := range e.Detail {
		if f.Key != "" {
			plain[f.Key] = f.Value
		}
	}
	escaped := make(map[string]string, len(plain))
	for name, value := range plain {
		escaped[name] = escapeMarkdown(value)
	}
	tmpl := cmp.Or(p.Template, defaultTemplates[kind])
	e.Text = expand(tmpl, escaped)
	e.PlainText = expand(strings.ReplaceAll(tmpl, "**", ""), plain)
	e.Style = notify.Style{Layout: p.Layout, HideLink: p.HideLink, HideTime: p.HideTime, Color: p.Color}
}

// markdown is what Discord would read as formatting, a link or a mention in a field value.
var markdown = strings.NewReplacer(
	`\`, `\\`, "*", `\*`, "_", `\_`, "~", `\~`, "`", "\\`", "|", `\|`, ">", `\>`, "<", `\<`,
	"[", `\[`, "]", `\]`, "(", `\(`, ")", `\)`, "#", `\#`, "-", `\-`, "\n", " ", "\r", " ",
)

// escapeMarkdown makes a field value, which a player or a recorded error chose, read as plain
// text in the message.
func escapeMarkdown(s string) string { return markdown.Replace(s) }

var placeholder = regexp.MustCompile(`\{([a-z_]+)\}`)

// expand replaces each {name} in tmpl with its value in vars. A name vars lacks becomes empty,
// since a rule can hide a field and the plugin's config can turn one off, and a line whose every
// placeholder came out empty is left out.
func expand(tmpl string, vars map[string]string) string {
	lines := strings.Split(tmpl, "\n")
	kept := lines[:0]
	for _, line := range lines {
		named, filled := false, false
		line = placeholder.ReplaceAllStringFunc(line, func(m string) string {
			value := vars[m[1:len(m)-1]]
			named = true
			filled = filled || value != ""
			return value
		})
		if named && !filled {
			continue
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n")
}
