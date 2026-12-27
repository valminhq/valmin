package instance

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
)

// EventKind names a matched log line. Consumers ask for a kind rather than carrying a regex
// of their own, so the whole panel matches one set (14 §4.5).
type EventKind string

const (
	// EventReady is 12 §3.3's readiness anchor, measured in both vanilla and crossplay.
	EventReady EventKind = "ready"
	// EventSaveComplete is the line 02 §4.4's quiesce and 07 §4's probe block on.
	EventSaveComplete EventKind = "save_complete"
	// EventSaved carries the object count the save just wrote.
	EventSaved EventKind = "saved_zdos"
	// EventQuit marks the start of the graceful shutdown path.
	EventQuit EventKind = "quit"
	// EventPluginCount is BepInEx's chainloader count line.
	EventPluginCount EventKind = "plugin_count"
	// EventPluginLoading is one plugin being loaded. 03 §5.3 prefers counting these over
	// trusting EventPluginCount.
	EventPluginLoading EventKind = "plugin_loading"
	// EventPluginFailed is a plugin the chainloader refused or could not load, named in group 1
	// in the same `Name Version` form EventPluginLoading uses (Q38).
	EventPluginFailed EventKind = "plugin_failed"
	// EventPluginSkipped is a plugin the chainloader skipped because a plugin it depends on was
	// not loaded, named in group 1. It is a consequence of an EventPluginFailed, never a cause.
	EventPluginSkipped EventKind = "plugin_skipped"
	// EventChainloaderDone is BepInEx's line after the last plugin loaded. Plugin lines after it
	// are a mod's own output, not the chainloader's.
	EventChainloaderDone EventKind = "chainloader_done"
	// EventLoaderError is any line BepInEx tagged Error or Fatal that no more specific kind
	// claimed, such as an exception a plugin threw while patching the game.
	EventLoaderError EventKind = "loader_error"
	// EventCrossplayRegistered reports a successful PlayFab registration, which only
	// appears with -crossplay.
	EventCrossplayRegistered EventKind = "crossplay_registered"
	// EventCrossplaySession carries the join code of an active crossplay session in
	// group 1. Q25.
	EventCrossplaySession EventKind = "crossplay_session"
	// EventCrossplayReady is a crossplay server's readiness anchor: its PlayFab lobby exists,
	// which happens after the Steam backend connection that EventReady matches.
	EventCrossplayReady EventKind = "crossplay_ready"
	// EventPlayerCount carries the server's own count of connected sockets in group 1. It is
	// a socket count, not a player count: it rises before the password is checked (Q7).
	EventPlayerCount EventKind = "player_count"
	// EventConnections carries the periodic authoritative connection count in group 1,
	// emitted every 600 s.
	EventConnections EventKind = "connections"
	// EventPeerJoined is the authenticated join. A rejected password never reaches it.
	EventPeerJoined EventKind = "peer_joined"
	// EventPeerLeft is a disconnect the client asked for or the server accepted.
	EventPeerLeft EventKind = "peer_left"
	// EventDiskThresholds carries the server's own disk floors: the space it saw in group 1,
	// the floor below which it silently stops saving in group 2, and the floor below which it
	// warns in group 3. 03 §3.4 requires these be read rather than hardcoded, because the
	// server computes them at runtime.
	EventDiskThresholds EventKind = "disk_thresholds"
	// EventPlayerIdentity is one entry of the server's own account history: a display name in
	// group 2 and a platform id in group 3, in the Steam_<id> form the player lists take
	// (03 §4). Group 4 is a second identifier nothing has identified, captured to anchor the
	// shape and not stored.
	EventPlayerIdentity EventKind = "player_identity"
	// EventPlatformID carries the platform id a connecting socket presented in group 2, and
	// the remote id it presented it over in group 1. It is a connection attempt and not a
	// session: the one measured at 08:29:22 was rejected two seconds later for a wrong
	// password.
	EventPlatformID EventKind = "platform_id"
	// EventPeerTimeout is a peer dropping without saying goodbye. It is the one ending that
	// emits no count line afterwards, so the count drops by one on it (Q7).
	EventPeerTimeout EventKind = "peer_timeout"
	// EventWrongPassword is the server refusing a connection for a wrong password, naming in
	// group 1 the same remote id EventPlatformID carries in its group 1.
	EventWrongPassword EventKind = "wrong_password"
	// EventEye is one ValminEye event line, its JSON object in group 1.
	EventEye EventKind = "valmin_eye"
	// EventCharacter is a character spawning: its name in group 1 and the connection's number
	// in group 2. The number is 0 when the character was destroyed, and stays the same across a
	// player's respawns. The line names no account.
	EventCharacter EventKind = "character"
	// EventWorldLoaded is the server having opened the saved world.
	EventWorldLoaded EventKind = "world_loaded"
	// EventWorldMissing is the server having found no saved data for its world, at the path in group 1.
	// It plays a new, empty world then and otherwise looks healthy. A server's first start logs it too.
	EventWorldMissing EventKind = "world_missing"
)

// LogEvent is one matched line.
type LogEvent struct {
	Kind EventKind
	// Line is the line with the game's timestamp prefix already stripped.
	Line string
	// Groups are the pattern's submatches, index 0 being the whole match.
	Groups []string
}

// Pattern is one entry in the set.
type Pattern struct {
	Kind EventKind
	Re   *regexp.Regexp
}

// gameTimestamp is 03 §3.5's optional prefix, carried by the networking subsystem's lines and
// not by the Unity Debug.Log ones. Stripping it before matching lets both grammars share one
// pattern set (E4). It is discarded, never parsed: it is locale-ambiguous and carries no
// timezone, and Docker's own timestamps are already correct (14 §4.1).
var gameTimestamp = regexp.MustCompile(`^\d{2}/\d{2}/\d{4} \d{2}:\d{2}:\d{2}: `)

// DefaultPatterns is the measured set from 04 §4, captured on pre-1.0 build 21981559. 03 §10
// expects the literals to move at 1.0; the response to a mismatch is to measure again, never
// to guess a replacement (CLAUDE.md §9).
//
// The five player patterns are a second capture, on l-0.221.12: one real client on a modded
// crossplay server, recorded in M5-PLAYER-EVIDENCE.md. They are stamped to that build like
// the rest, and no member of the set covers a vanilla Steam-socket session, which was not
// captured (ADR-154, Q7).
var DefaultPatterns = PatternSet{
	// First, so a character name inside the JSON can never satisfy a later kind such as
	// save_complete.
	{EventEye, regexp.MustCompile(`^\[Info\s*:\s*ValminEye\]\s*(\{.*\})\s*$`)},
	// The lines that embed text a player or another account controls come next, so a name
	// spelling a control literal is never read as that control line. The character line leads
	// them: a character name may spell any of the lines below it, and none of their measured
	// shapes ends the way the character line must.
	//
	// The name is greedy, so one containing ` : ` keeps it and the numbers are read from the end.
	{EventCharacter, regexp.MustCompile(`Got character ZDOID from (.+) : (-?\d+):-?\d+\s*$`)},
	// Two measured shapes that name an account. The display name is matched greedily, so a
	// name containing brackets keeps them and the identifiers are read from the last pair;
	// an entry with no name still matches, which matters because the id is the part an
	// operator needs (docs/evidence/player-identity-2026-09-14.md).
	{EventPlayerIdentity, regexp.MustCompile(
		`Player history entry with index (\d+): +(.*) \((\S+), (\S+)\)`)},
	{EventPlatformID, regexp.MustCompile(
		`socket with remote ID (\S+) received local Platform ID (\S+)`)},
	{EventWrongPassword, regexp.MustCompile(`Peer (\S+) has wrong password`)},
	// The path ends in the world's name, which may spell a line below. Every measured boot logged
	// either this line or a world_loaded one, before its first save (testdata/worlds).
	{EventWorldMissing, regexp.MustCompile(`\s{2}missing (/.*/worlds_local/.+\.db2?)\s*$`)},
	// The full literal, not a prefix: four save phases share `World save writing` and two
	// share the stem `finish`, so a loose pattern archives a half-written world (B2).
	{EventSaveComplete, regexp.MustCompile(`World save writing finished`)},
	// The numbered save grammar's completion line, anchored on the phase counter. Every phase
	// reports `done`, and phase 1 reports it before any world byte is written, so the counter
	// is the only thing separating completion from that announcement (B2, 03 §3.2.1).
	{EventSaveComplete, regexp.MustCompile(`World save \(5/5\) done`)},
	{EventReady, regexp.MustCompile(`Game server connected`)},
	// Logged once every object is read: the first for a world in the numbered format, the second for one
	// in the pair format, by old and new games alike (testdata/worlds).
	{EventWorldLoaded, regexp.MustCompile(`ZDOMan\.LoadChunks done \[`)},
	{EventWorldLoaded, regexp.MustCompile(`Connecting Portals, Spawners & ZSyncTransforms`)},
	{EventSaved, regexp.MustCompile(`Saved (\d+) ZDOs`)},
	{EventQuit, regexp.MustCompile(`Game - OnApplicationQuit`)},
	// One measured line, three numbers, anchored between its own literals. The server refuses
	// to save below the second and warns below the third, and below that floor it runs
	// normally and stops persisting the world silently (03 §3.4).
	{EventDiskThresholds, regexp.MustCompile(
		`Available space to current user: (\d+)\. ` +
			`Saving is blocked if below: (\d+) bytes\. ` +
			`Warnings are given if below: (\d+)`)},
	// The `?` is mandatory: one plugin logs "plugin", singular (E9).
	{EventPluginCount, regexp.MustCompile(`(\d+) plugins? to load`)},
	// The failure lines: a plugin whose load threw, one refused over a missing or incompatible
	// dependency, and one skipped because a plugin it depends on was refused. The last two are
	// measured (testdata/bepinex-load-crash.log); `Error loading` is BepInEx 5.4's message as its
	// library holds it. Newer releases print the plugin's ID in parentheses after the bracket.
	// `Skipping [...] because of process filters` is not among them: a client-only plugin skipped
	// on the dedicated server is working as intended. If a capture disagrees, game.log_patterns
	// overrides the kind until a release corrects it.
	//
	// Ahead of plugin_loading for safety, though neither literal matches the other: Match takes
	// the first hit, and a failure must never be counted as a load.
	//
	// All three are anchored on BepInEx's own source tag, so a mod that logs a line of the
	// same shape under its own name is not counted.
	{EventPluginFailed, regexp.MustCompile(`:\s*BepInEx\] (?:Error loading|Could not load) \[([^\]]+)\]`)},
	{EventPluginSkipped, regexp.MustCompile(
		`:\s*BepInEx\] Skipping \[([^\]]+)\](?: \([^)]*\))? because it has a dependency that was not loaded`)},
	{EventPluginLoading, regexp.MustCompile(`:\s*BepInEx\] Loading \[([^\]]+)\]`)},
	{EventChainloaderDone, regexp.MustCompile(`:\s*BepInEx\] Chainloader startup complete`)},
	{EventCrossplayRegistered, regexp.MustCompile(`Register PlayFab server`)},
	{EventCrossplayReady, regexp.MustCompile(`Created PlayFab lobby with ID`)},
	// The registration line's code is blank (03 §1.4); this one carries it. Anchored between
	// literals rather than on the session name, which may contain a quote (Q25).
	{EventCrossplaySession, regexp.MustCompile(`with join code (\S+) and IP `)},
	// After the crossplay session pattern, which claims the one line carrying both a join
	// code and a count. Match returns the first hit, so the order is the choice between them.
	{EventPlayerCount, regexp.MustCompile(`now (\d+) player\(s\)`)},
	{EventConnections, regexp.MustCompile(`Connections (\d+) ZDOS:`)},
	// No space after the comma. It is the literal the server prints.
	{EventPeerJoined, regexp.MustCompile(`Server: New peer connected,sending global keys`)},
	{EventPeerLeft, regexp.MustCompile(`RPC_Disconnect`)},
	// `ZRpc timeout set to 90s` shares the stem and is not an ending.
	{EventPeerTimeout, regexp.MustCompile(`ZRpc timeout detected`)},
	// Last, so every kind above claims its own line first: a plugin failure carries the same
	// Error tag. Anchored on BepInEx's level tag, whose padding varies.
	{EventLoaderError, regexp.MustCompile(`^\[(?:Error|Fatal)\s*:`)},
}

// PatternSet is the ordered set the reader matches every line against.
type PatternSet []Pattern

// Match reports the first pattern raw matches, with the game's timestamp prefix stripped.
// The patterns are substring searches: BepInEx lines carry a `[Info   :   BepInEx]` prefix of
// variable padding, so a start-anchored pattern would miss them (03 §5.3).
func (ps PatternSet) Match(raw string) (LogEvent, bool) {
	line := gameTimestamp.ReplaceAllLiteralString(raw, "")
	for _, p := range ps {
		if m := p.Re.FindStringSubmatch(line); m != nil {
			return LogEvent{Kind: p.Kind, Line: line, Groups: m}, true
		}
	}
	return LogEvent{}, false
}

// forbidden is the measured lines an override of a kind may not match, keyed by kind. Matching one is
// not a missed event but a wrong action: a save phase precedes the world bytes, so a save_complete
// firing on it archives a half-written world, and a line every boot logs would report every world as
// loaded, or as missing.
var forbidden = map[EventKind][]string{
	EventSaveComplete: {
		"World save writing starting",
		"World save writing started",
		"World save writing finishing",
		"World save (1/5) Cloud & Backup checks done [0ms] => Save number 1",
		"World save (2/5) Chunks writing done [77ms]",
		"World save (3/5) DB2 writing done [23ms]",
		"World save (4/5) FWL writing done [4ms]",
	},
	EventWorldLoaded: {
		"Get create world World",
		"Load world: World (World)",
		"ZNet.LoadWorld: World (World), save number 406",
		"ZDOMan.LoadChunks - Starting to load 440,718 zdos from 42 Chunks.",
		"ZDOMan.LoadChunks => Loading ZDOs done [2,373ms]",
		"ZDOMan.Load :: Loading ZDOs done [5ms]",
		"  missing /opt/valheim/worlds/worlds_local/World.db",
	},
	EventWorldMissing: {
		"Missing audio clip in music respawn",
		"The referenced script on this Behaviour (Game Object '<null>') is missing!",
		"Get create world World",
		"Load world: World (World)",
		"ZNet.LoadWorld: World (World), save number 406",
		"Loading 81 zdos, my sessionID: 3588431671, data version: 37",
		"ZDOMan.Load is done [30ms]",
		"ZDOMan.LoadChunks done [2,476ms]",
	},
}

// firstMatch reports the first of lines that re matches.
func firstMatch(re *regexp.Regexp, lines []string) (string, bool) {
	for _, l := range lines {
		if re.MatchString(l) {
			return l, true
		}
	}
	return "", false
}

// WithOverrides returns a copy of the set with each named kind's patterns replaced by the
// operator's own (Q32). A game patch that rewords a line would otherwise leave the panel blind to
// it until a release measured the new literal; this is how an operator bridges that gap.
//
// An override replaces every pattern of its kind, in the position the first one held, because
// Match returns the first hit and the order encodes decisions (the crossplay session line before
// the player count). A kind with two measured grammars takes one regex covering whichever the
// operator's servers print, alternation included.
//
// Refused, with every problem reported at once: an unknown kind, a regex that does not compile,
// one that matches an empty line (it would match every line, and a save_complete that fires on
// anything archives a half-written world, B2), one with fewer capture groups than the kind's
// consumers read, and one matching a line in forbidden, which is the same hazard in the shape an
// operator is most likely to write.
func (ps PatternSet) WithOverrides(overrides map[string]string) (PatternSet, error) {
	if len(overrides) == 0 {
		return ps, nil
	}
	groups := map[EventKind]int{}
	for _, p := range ps {
		groups[p.Kind] = max(groups[p.Kind], p.Re.NumSubexp())
	}

	var errs []error
	compiled := make(map[EventKind]*regexp.Regexp, len(overrides))
	for _, name := range slices.Sorted(maps.Keys(overrides)) {
		kind := EventKind(name)
		want, known := groups[kind]
		if !known {
			errs = append(errs, fmt.Errorf("%s is not a log event the panel reads; known: %v",
				name, slices.Sorted(maps.Keys(groups))))
			continue
		}
		re, err := regexp.Compile(overrides[name])
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
			continue
		}
		if re.MatchString("") {
			errs = append(errs, fmt.Errorf("%s: %q matches an empty line, so it would match every line",
				name, overrides[name]))
			continue
		}
		if re.NumSubexp() < want {
			errs = append(errs, fmt.Errorf("%s: %q has %d capture groups; the panel reads %d",
				name, overrides[name], re.NumSubexp(), want))
			continue
		}
		if line, bad := firstMatch(re, forbidden[kind]); bad {
			errs = append(errs, fmt.Errorf("%s: %q also matches %q, which is not that event",
				name, overrides[name], line))
			continue
		}
		compiled[kind] = re
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}

	out := make(PatternSet, 0, len(ps))
	placed := map[EventKind]bool{}
	for _, p := range ps {
		re, ok := compiled[p.Kind]
		if !ok {
			out = append(out, p)
			continue
		}
		if !placed[p.Kind] {
			out = append(out, Pattern{Kind: p.Kind, Re: re})
			placed[p.Kind] = true
		}
	}
	return out, nil
}
