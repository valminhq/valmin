# Use the panel

[Documentation](README.md) / Use the panel

This guide walks through the panel screen by screen. Backups, schedules, auto-stop
and power cuts are covered in [backups, restore, and upgrades](operations.md).

- [Find your way around](#find-your-way-around)
- [Create a server](#create-a-server)
- [Run a server](#run-a-server)
- [Change server settings](#change-server-settings)
- [Update the game](#update-the-game)
- [Manage worlds](#manage-worlds)
- [Manage mods](#manage-mods)
- [Edit mod configuration](#edit-mod-configuration)
- [Manage players](#manage-players)
- [Compare two servers](#compare-two-servers)
- [Save and restore a setup](#save-and-restore-a-setup)
- [Share a server as a template](#share-a-server-as-a-template)
- [Share access](#share-access)
- [Your account](#your-account)
- [Read the audit log](#read-the-audit-log)
- [Get notified](#get-notified)
- [Use the Discord bot](#use-the-discord-bot)

## Find your way around

### The server list

The start page shows every server you can access as a card of its own. The first line has
the server's name, which opens it, with its state and any conditions. Under it are the
server name players see, the world and the UDP port pair, and the join code of a crossplay
server. **Start**, **Stop** and **Restart** work from the card, so you do not have to open
the server for a quick action.

Conditions appear as chips beside the state: amber for a problem, red for a critical one,
and neutral for a routine notice such as an available game update. Select the
chips to read what they mean inside the card. A backup problem links to **Backups** and failed
mods link to **Mods**, for users who have that tab. Host-wide problems such as low disk space
appear above the list. The line above the list says when these
conditions were last checked; **Refresh** checks again.

With more than six servers, a search box and a **State** filter appear. Filter by
**Running**, **Stopped** or **Needs attention**. The counter shows how many servers
match.

If the panel finds containers it created but has no record of, for example after
restoring an older database, it lists them above the servers. See
[recover an unclaimed server](#recover-an-unclaimed-server).

### Server pages

Opening a server shows its tabs. A tab appears only when your access reaches it.

| Tab               | What it holds                                                                  |
| ----------------- | ------------------------------------------------------------------------------ |
| **Overview**      | Connection details, alerts, resources, recent operations, console.             |
| **Mods**          | Installed mods, the catalogue, and the list of mods players need.              |
| **Mod config**    | BepInEx and plugin configuration files.                                        |
| **Mod history**   | Versions of the mods, configuration and settings, to roll back to.             |
| **Backups**       | World backups, the worlds on disk, remote copies, and world import.            |
| **Players**       | Player activity, accounts seen on the server, and the player lists.            |
| **Maintenance**   | Schedules, upcoming or skipped runs, and world tools.                          |
| **Notifications** | The server's own channels and the rules that post about it.                    |
| **Panel access**  | Who can use this server and what they can do.                                  |
| **Settings**      | Every setting of the server, in sections, and copying, sharing or deleting it. |

**More**, at the right of the server header, gathers actions on the whole server:
**Compare with another server**, **Clone this server** and **Share as a template**. Each
appears only for someone who may take it.

### Server settings

**Settings** holds everything the server is set to, in sections, top to bottom: **General**
(names and password), **Connections**, **Backups** (how many are kept, backing up on restarts,
game backups kept, and remote uploads), **Mod history** (what a mod change saves first),
**Power** (auto-stop and the watchdog), **Game version**, **Gameplay**, **Status page** and
**Limits**, then **Copy or share this server** and **Delete this server**. On a wide screen a
list of the sections stays at the left; on a phone, **Go to a section…** stays at the top. Each section says when its changes take effect: some at
once, some on the next start. One save bar at the bottom saves every section together. A field
is disabled for someone who may not change it. The backup counts show to those who may list
backups, the remote upload policy to those who may also delete them, and **Mod history** to those
who manage it.

### Switch between servers

When the panel has more than one server, the server header has a **Switch server**
menu listing every server. Choose one to open the same section of that server, for
example **Backups**, when your access there reaches it. Otherwise its overview opens.
The rest of the address, such as a file name or a search, is dropped. With a single
server the menu is hidden.

### Header menus

The **Administration** menu groups its pages under four headings:

| Heading          | Pages                                                                                                                                                                                                        |
| ---------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| **People**       | [Users](#create-a-user), [Invites](#invite-someone), [Players](#players-across-servers)                                                                                                                      |
| **Integrations** | [Remote backups](remote-backups.md), [Notifications](#get-notified), [Discord bot](#use-the-discord-bot)                                                                                                     |
| **System**       | [Audit log](#read-the-audit-log), [Power cuts](operations.md#stop-every-server-before-a-power-cut), [Diagnostics](troubleshooting.md#check-the-diagnostics-page), [Cache](operations.md#reclaim-cache-space) |
| **Advanced**     | [Export installation](operations.md#move-to-a-new-host), [Encryption keys](operations.md#rotate-encryption-keys)                                                                                             |

Each page is shown only to accounts that may use it, and a heading appears only when
the account can see something under it. Opening one of these pages by its address without
access shows **Page not found**.

The account menu, named after your username, shows who you are signed in as, then
**Change password**, **Signed-in devices**, **Date and time**, **Report an issue** and **Sign out**.
**Report an issue** opens a new issue on the project's GitHub page in a new tab.
**Sign out** opens the sign-in page. When the panel
[signs in through a reverse proxy](#sign-in-with-single-sign-on), it opens the SSO gateway's
logout page if the operator set one, and otherwise the gateway signs you straight back in.

### After a panel upgrade

A tab that was already open shows **Valmin was updated** at the top of the page. Choose
**Reload** to use the new version. Until you do, the next link you follow loads the new
version in full. A form with unsaved changes still asks before you leave.

### How saving works

Full-page editors, such as server settings, mod configuration and the Discord bot, show a
bar at the bottom of the page while something differs, with **Discard changes** and a save
button. A card that holds its own settings, such as a player list, keeps its save button at
the card's foot. Once something
differs, **Unsaved changes** and **Discard changes** appear beside it. Switches that act
at once, such as pausing a schedule, have no save button.

## Create a server

1. Select **New server** from the server list.
2. Enter a panel name, the server name players see, the world name, and the server
   password. The password must have at least five characters and must not appear
   inside the server or world name. The world name cannot contain `/` or `\`.
3. Choose public listing and crossplay.
4. Optionally change the gameplay settings and the memory limit, add mods, or
   import an existing world. Each of these is described below.
5. Check **Backups**. It is on by default; see [back up the new server](#back-up-the-new-server).
6. Submit the form and follow the progress. The first server downloads the dedicated
   server through SteamCMD; later servers reuse that download and copy it, which on
   most filesystems is still a copy of about 2 GB.
   When setup finishes, the panel opens the new server.
7. Start the server if you did not turn on **Start server after setup**. Wait for
   the panel to report it ready before connecting.

Connect using the host's address and the assigned base port, or the join code shown
for a crossplay server. The server password is separate from your panel account
password. To look it up later, see [look up or change the password](#look-up-or-change-the-password).

### Gameplay and resources

**Game version** picks the Steam branch the server installs: `public`, the current release,
or one of the older builds Steam keeps, listed with Steam's own description, such as
`default_old` (the previous release) or `default_preml` (the last build before Mistlands).
The list comes from the panel's last update check, so it holds only `public` until one has
run. **Password branch…** installs a branch Steam does not list, such as `public-test`: enter
its name and the password the game's developers publish with it. Players must choose the same
branch in Steam, under Valheim's **Properties**, **Betas**.

**World preset** picks one of the game's presets, or **Server default**. The list
holds the presets the game is known to accept; the game may accept others.

**World modifiers** works like the game's own world settings. Each rule (combat, death
penalty, resources, raids and portals) has a slider. Each switch turns on one world
option: no build cost, player-based raids, fire hazard, passive enemies or no map.
A slider at **Normal** uses the server default, or the preset's value if a preset is
chosen. Turn on **Manual** to type values instead of using the sliders. The panel does
not check typed values, so enter only values the game accepts. A saved value that no
slider position matches opens in Manual mode.

**Custom seed** generates the new world from a seed you choose. Turning it on adds the
`DeeJay-CustomSeed` mod to **Mods** and shows a **Seed** field that takes 1 to 10 letters
or digits. The panel writes the seed to the mod's config file,
`ZeroBandwidth.CustomSeed.cfg`, after the mods install and before the first start. If a
chosen modpack already includes the mod, the switch shows as on and the seed is optional;
left empty, the mod keeps its own default. The seed applies only to a world the server
generates, so the switch is unavailable when you start from an existing world. To change
the value later, edit `ZeroBandwidth.CustomSeed.cfg` in the config editor. It affects
only worlds generated after the change.

**Memory limit (MB)** caps the server's container. The form shows the minimum. Leave
generous headroom: a server that runs out of memory can be killed in the middle of a
save. The form also shows how often the game saves and how many of its own rolling
backups it keeps. Those are separate from the panel's backups and are not included in
them. Change the count later in the server's [Gameplay](#gameplay) settings.

### Add mods before the first start

Open **Mods** on the form to pick mods from the catalogue. They are installed before
the server first starts, which matters for mods that shape world generation.

### Start from an existing world

Open **Start from an existing world** and choose the world folder under
`worlds_local`, a ZIP of that folder, a world backup `.tar.gz` downloaded from a Valmin
server, or both the `.db` and `.fwl` files of an older save. Keep the page open until provisioning and import finish. The imported files
are renamed to the world name you entered. The server stays stopped during the import
and starts after it when **Start server after setup** is on. See
[import a world](#import-a-world) for the rules.

### Back up the new server

**Backups** on the form sets the server up to be backed up from the start. With **Back up
automatically** on, which it is by default, the panel adds a
[backup schedule](operations.md#schedule-maintenance) as soon as the server exists: every day
at **Time**, in your time zone, waiting until no players are connected. **Consistent backups
to keep** sets retention, 7 by default; 0 keeps every backup. One backup a day for a week and one a
week for four weeks are kept [besides it](operations.md#backup-settings). **Back up on restarts and
automatic stops** is on by default too and is described under
[backup settings](operations.md#backup-settings). Change any of these later: the schedule under
**Maintenance**, the rest under **Settings**, **Backups**. Turn **Back up automatically** off to create the server with
no schedule, keeping 2 consistent backups and no backup on restart.

If the schedule cannot be added, the server is still created and the progress says so; add the
schedule under **Maintenance**. A schedule on a server that has not started yet skips its runs
until the server has a world.

A server with no enabled schedule that backs it up shows **No automatic backups** on its overview
to people who may back it up. A backup schedule counts, as does a sequence with a backup step,
and, when **Back up on restarts and automatic stops** is on, a restart schedule or a sequence that
stops or restarts the server. **Back up every day at 04:00** adds a daily backup at 04:00 in your
time zone that waits until no players are connected, and the notice goes away. An update test's
copy never shows it.

### Create a server from a template

Choose **New from template** on the server list to build a server from a shared
template, a template file or a template code that someone shared. See
[use a template](#use-a-template).

### Clone a server

Administrators can copy an existing server. Choose **More**, **Clone this server** in the
server header, or **Clone** under **Copy or share this server** on **Settings**. Enter a panel
name for
the copy and choose **Clone server**.

The copy gets the world, the installed game build, mods, configuration files with their
history, launch settings and the server password. It gets its own ports, identity and data
directories, and stays stopped when it is ready. Users, access grants and the source
server's backups are not copied. After cloning, the two servers are independent.

A server is copied while it is stopped, so the copy is exact. On a running server the page
offers **Stop and clone**: one **Stop and clone** job disconnects players, stops the server
(which saves its world), clones it and, with **Start the server again when done** left on,
starts the source again. Nothing is copied if the stop does not confirm the world was saved,
and the source is not started again after a failed clone. Copying the files takes a few
minutes, during which the source stays down.

### Recover an unclaimed server

A container that Valmin created but no longer has a record of, for example after
restoring an older `panel.db`, shows on the server list as **not claimed by any
server**. Administrators can choose **Review and recover** to bring it back under
management.

The page shows what the panel found: the container name, whether it is running, its
UDP ports, its game build, and whether it has mod loader files. Enter the panel name,
server name, world name, password and other launch settings exactly as the container
was created. Valmin checks them against the container and refuses values that do not
match. Recovery never stops, recreates, copies or changes the container or its files.

A container can't be recovered when the image it was created from has been removed, or when
its server's files are gone from the data directory. The page then says which, and offers
**Remove container**. Removing it deletes the container and frees its ports; any files left
in the data directory stay where they are. A running container is refused, since removing it
would skip the world save: stop it on the host first with `docker stop --time 120 <name>`.

## Run a server

### Start, stop and restart

Use **Start**, **Stop** and **Restart** beside the server's name, which stays at the top of
every one of its pages, or on the server list. Only the buttons that apply are shown: **Start**
on a stopped server, **Stop** and **Restart** on a running one. Stop and Restart ask you to
confirm, because both disconnect whoever is playing. A stop asks the game to shut down and
waits up to two minutes for it to save the world, so a stop can take a while on a large
world. Each action runs as an operation that you can follow on the overview.

The Stop and Restart confirmations can wait for the players instead: turn on **Wait until no
players are connected** and choose how long to wait at most, from 5 minutes to an hour. It is
on by default when the panel counts players on the server. Players are warned in chat first
if the server has an RCON mod. The server then stops or restarts as soon as the last player
leaves, or when the wait runs out. While it waits, **Waiting for players to leave…** and
**Cancel** replace Stop and Restart; cancelling during the wait leaves the server running. If
the stop or restart fails once the wait is over, the reason shows beside the buttons. When the player
count is unknown, which it can be for up to 10 minutes after a start, the wait runs its whole
length. The Discord bot's `/restart` and `/stop` wait the same way.

While a job runs on the server, such as a backup, a mod install or an update, its name shows
beside the server's name on every page and links to the overview. The panel checks every few
seconds, so a job can take a moment to appear. **Start** waits while a new server's setup is
unfinished; the overview shows how to resume it.

If **Back up on restarts and automatic stops** is on under [backup settings](operations.md#backup-settings),
every restart, including a scheduled one, makes a consistent backup between the stop
and the start. Auto-stops and stops a schedule runs back up too; a stop you make by hand does not.
A backup that finds the world unchanged since an earlier one keeps that one instead
([one backup per world](operations.md#back-up-or-restore-a-world)).

### Restart notices

A changed setting does not reach a running server until it restarts. The panel shows
two different badges:

- **restart required**: launch settings or a new password changed something the
  container is built from. The server keeps running with the old values until it
  restarts.
- **pending restart**: saved mod configuration, mod changes or a restored setup are
  waiting for the next start. This one is informational and never raises an alert.

**pending restart** shows only on a running server, since a stopped one starts with the saved
changes. The matching notice on the overview, Mods, Mod config and Settings pages shows only on a
running server, and only to someone who may restart it. It has its own **Restart** button, which
asks first and can wait for the players as the one beside the server's name does.

### The overview

The **Join this server** card at the top, beside **Resources**, lists what a player does to
join, in order:

1. **Install the mods**, on a server with mods labelled for players (see
   [tell players which mods they need](#tell-players-which-mods-they-need)). Players install
   Gale or r2modman, create a Valheim profile, and import a profile code. The card shows the
   last code created for the server, with its date, for as long as the server's player mods
   still match it. **Open in Gale** beside the code opens the import in Gale on the player's
   computer. It needs Gale installed with Valheim selected in it; without Gale nothing happens, and
   the code can be copied instead. Without a code, **Create profile code** uploads the list and shows the new code
   with a copy button; nothing is uploaded until someone selects it. **Create a new code**
   replaces a code a player cannot import. If the modpack has a conflict, the step links to
   the **Player modpack** tab instead. Each person can create five codes a minute.
2. **Connect**, with the [join address](#connections) and a copy button. **Join with Steam**
   starts the game through Steam and connects it to that address; players still type the
   password. It works only while the game is closed; with the game already running, it does
   nothing. There is no Steam link for an IPv6 address. A crossplay server shows its join code instead. Without a join address, the card
   shows the port pair and says that no address is set. If the server logged its code without an
   address, members who can restart the server read here, and on the server list, that the code
   may not work.
3. **Enter the password**, behind **Show password**.

Under the steps are the world name and, for a listed server, the name it has in the
community browser. On a running server, **Check reachability** tests whether players outside
your network can find the server (see
[check that friends can connect](#check-that-friends-can-connect)).

Everyone who can see a server sees its card, and nobody sees the card of a server they
have no access to.

### Check that friends can connect

**Check reachability** on the connection card answers "my friends can't connect". It looks up
the host's public IP address, asks Steam whether a server is registered there, and sends the
server a query on its public address from the panel host. A server answers these queries only
while public listing is on and crossplay is off, and Steam lists it only while public listing is
on, so the last two steps run only then. It
usually takes a few seconds and at most about twelve, and each person can run it five times a
minute. The card then shows one
of these:

- **The server answers at the address.** Players connect to the join address shown.
- **The server answers, but Steam does not list it.** The server registers with Steam some time
  after it starts; check again shortly.
- **The server did not answer.** The remedy lists the usual causes, and the check cannot tell
  them apart: the router does not forward UDP ports base and base+1 to this host, the host's
  firewall blocks them, the router lacks NAT loopback (it hides a working server from the panel
  host; ask a friend outside your network to join at the address shown), or the connection is
  behind carrier-grade NAT. The last applies when the router's own internet address differs
  from the public IP shown or is in 100.64.0.0/10 (100.64.0.0 to 100.127.255.255): no
  forwarding can work then, so turn on crossplay in the server's settings and share the join
  code instead.
- **Public listing is off.** The check shows the join address but cannot test it. Turn on public
  listing and restart the server to test it, or ask a friend outside your network to join at
  the address shown.
- **Crossplay.** With a join code, players join with the code, and the check does not test the
  direct address. Without one, the server has not logged its code yet; check again in a few
  seconds. A warning that the server registered **without a public address** means its log shows
  a code but no address for it. Owners of other servers report that friends cannot join then.
  Try the code first, and restart the server if it does not work.
- **A restart is pending.** A setting changed since the server started, and the running server
  may not match it, so the check measures nothing. Restart the server, then check again.
- **Unknown.** The public IP lookup is turned off or failed; see
  [configuration](configuration.md#check-that-players-can-reach-a-server).

The check runs from inside the host, so it cannot see the router. A router without NAT loopback
can make a working server look unreachable. The opposite cannot be ruled out either: an answer
from the panel host does not prove the router forwards the ports or that a firewall in front of
the host allows them, and a Steam listing only shows that the server registered, not that
players can connect. Joining from a connection outside your network is the final test.

**Resources** shows CPU and memory, sampled every two seconds, and the current player
count while the server runs. **Network** shows the traffic the server received and sent
per second, summed over its network interfaces; it reads **unknown** on the first sample
and after a restart. Steady upload while nobody plays can mean a mod is sending data
somewhere; [see where a game server sends traffic](advanced-network-setup.md#see-where-a-game-server-sends-traffic).
**Last saved** is how long ago the server finished saving its world, read from its log; an alert
can [tell you when saves stop](operations.md#notice-a-world-that-is-not-saved). Before the first save it
reads **World loaded, not saved yet** once the log shows that the saved world loaded, about a minute
after the start.
Disk use is always shown, split into world, server files
and backups, with the free space left on the host. When free space drops below the
alarm level, the card says so in red: the game stops saving the world when the disk
fills and does not report it, so free space before playing further.

### Operations

The **Operations** card on a server's overview holds what can run now and what has run.
At the top are the game update and
[the test on a copy](#test-an-update-on-a-copy). Under them it lists the server's recent
operations, newest first: the five latest, with **Show older operations** showing the next five and then
loading ten more each time. Each row
names the operation, how it ended when it did not succeed, and how long ago it ran. Expand a row for when it
ran, who started it (a person, **Schedule** for a scheduled run, or **Panel** for system
work or a user since deleted), how long it took, its outcome and message, and, for mod
operations, the packages it was asked to change with their versions where known. An operation that
runs others, such as a rollback, which stops, restores and starts the server, or a sequence, is one row and
lists those as **Steps**, each with how long it took, which open in the same way. **A step failed** marks one that went on after a step
of it failed. A failed
operation also shows its error and error code. **No error details recorded.** appears
only for a failed operation that has neither an error nor a message.

Under a failed operation, a link points to where to look next, when you hold the
permission that screen needs:

| Failed operation                 | Link to                     | Permission needed |
| -------------------------------- | --------------------------- | ----------------- |
| Start or restart                 | The console on the overview | `console.read`    |
| Mod install, uninstall or toggle | **Mods**                    | `mods.list`       |
| Backup or restore                | **Backups**                 | `backups.list`    |
| Game update                      | The game update above       | `instance.update` |

Accounts that may read the audit log also get **View in the audit log**, which opens the
audit log filtered to this server.

### Alerts on the overview

**This server needs a check** appears when an operation failed in a way that left the
server's state uncertain. Valmin holds the server's controls and names the operation
that failed, for example `game update`, followed by its error. **Check this server**
compares the server with Docker and sets it back to stopped or running, whichever is
true.

**The last stop was not confirmed** means the server exited without the panel seeing
the world save finish. The world is probably intact, but the stop cannot be confirmed
as clean. This alert looks only at the newest operation that reported whether the save
finished, so an older unconfirmed stop further down the list does not raise it.

Of these two, the overview shows one at a time: while a server needs a check, or its setup
did not finish, the unconfirmed-stop alert waits.

When a start fails, or a running server's mods did not load or crashed while loading, the
explanation stands at the top of the overview, for users who can read the console. The first cause
is open; the others fold under a line such as **2 more start problems**. See
[A game server does not start or mods do not load](troubleshooting.md#a-game-server-does-not-start-or-mods-do-not-load).

When the explanation names a mod you may change, **Disable this mod** turns it off. A stopped
server changes at once; a running one when it next stops or restarts.

### Find out what changed before a failed start

Under the explanation, **Changed before this start** lists what changed since the server last
started successfully, newest first, with who did it and when:

- Mods installed, updated, removed, enabled or disabled.
- Game updates and setup restores.
- Config files saved in the panel's editor, for users who can read them.

It does not list server settings, worlds restored or imported, files changed on the host, or
settings a mod wrote itself.
Config files count for 30 days, and other changes for as long as the panel keeps its job history.

**Undo these changes** rolls the server back to the version saved before these changes, as
[Undo a mod update](#undo-a-mod-update) does. It checks the version before you confirm;
**Compare first** opens it in **Mod history**. Launch and backup settings stay as they are unless you
tick **Settings**, which needs the right to manage setups.

- The game stays unless you tick **Game**, which needs the right to update it. When only the
  game changed, the button is called **Go back to game** with its version, and only that is ticked. The overview says
  so when Valmin has no copy of that game, when only an administrator can bring it back, or when the update put the same
  game back.
- When the last change was a rollback, the overview shows the same box as **Mod history**, with **Undo this** and
  **Also go back to game**, instead of this undo. It adds **The world loaded** once the server's log shows that.
- Enabling or disabling a mod and saving a config file do not save a version. When such a change
  came first, undo goes back to the oldest version saved after it: changes made before that
  version stay, and the overview says so. When no version undoes the changes, the overview links
  to **Mod history** instead.
- While the server needs a check, **Undo these changes** offers **Check this server** first. The
  explanation of a failed start stays. A server that started and stopped working later loses it once checked.

If the server already started once with the newest changes, the list is called **Last changes** and
says that none of them came right before this start: the cause may lie elsewhere. After you undo or
change something, the overview asks you to start the server to see whether it helped.

### Search and copy the console log

Each console line starts with its time. The first line, and the first line of each new day,
also shows the date, so a log that spans several days says where each day begins.

The console has a search box above the log. It matches case-insensitively, as plain
text, among the lines the browser holds: at most 5,000 rows, which include the startup
segment of up to 500 rows that the browser never trims. The counter counts matching
lines, not occurrences within a line. **Enter** moves to the next match and
**Shift+Enter** to the previous one, wrapping at both ends, and **Escape** clears the
search. Stepping to a match pauses auto-scroll; choose **Follow latest** to resume it.
Search matches log lines only, never the panel's own notices about dropped lines, a
rotated buffer, or a recorded log.

To look further back, choose **Search whole log** beside the counter. The panel searches
the server's whole recorded log for the same text and shows the matching lines in place
of the live console, at most the last 2,000. A strip above the log says how many matched;
**Back to live** returns to the live console, which kept running meanwhile. The search
runs only when you choose the button, never while you type.

**Copy selected text** copies the text you selected in the log, with the timestamps as
shown. It is disabled while nothing in the log is selected. Over plain HTTP the browser
refuses clipboard writes, and the button says so. The log draws only the rows in view,
so scrolling far enough that the selected rows leave the screen drops the selection.

**Download log**, at the right of the toolbar above the log, saves the server's whole
recorded log as a text file, one line per log line with its time and stream. Docker
keeps up to 20 MB of log per server, far more than the browser holds, so it covers the
recent starts; older ones rotate out as the log fills.

### Send server commands

The **Console** on a server's overview shows its live log. To send commands, install
the `Tristan-ValheimRcon` mod from **Mods**. Valmin configures it in
`BepInEx/config/org.tristan.rcon.cfg` with port `2455` and a random password, unless
the file already sets them. Only members who can edit the server's mod configuration can
read that password in the file; to others the whole file shows as **Hidden**. A cloned
server gets a password of its own. The RCON port is not published on the host.

Start the server, type a command under the console, and choose **Send**. The reply
appears only in your console. Limits:

- The server must be running.
- Viewers cannot send commands. Operators can send `save`, `kick`, `ban`, `unban`,
  `banned`, and `ping`. Administrators can send any command.
- A command is one line of at most 1,024 bytes.
- Each server accepts 30 commands a minute from people, in bursts of five. The panel's
  own commands, such as restart warnings and world tools, have a separate allowance.
- Every command is recorded in the audit log.

With the same mod, Valmin also warns players in chat before a
[scheduled run](operations.md#schedule-maintenance) or a
[power cut](operations.md#stop-every-server-before-a-power-cut).

## Change server settings

Open **Settings**. Once you change something, a bar appears at the bottom of the page and
counts the changes; **Save changes** stores them and **Discard changes** drops them. Saved settings
reach the server on its next start. Accounts without permission to change settings
see them read-only. A longer explanation shows its first sentence; **More** opens the rest.

### Names

**Panel name** is what the server is called in the panel. **Server name** is what
players see in the server browser. Both can be changed at any time, which is how you
rename a server. **World name** is the save file on disk and cannot be changed here.

### Look up or change the password

To look up the server password, open the server's overview and select **Show** in
the connection card, then copy it from there. Anyone who can view the server can
read it, and each read is recorded in the audit log.

To change it, enter a new one under **Server password** in **Settings** and confirm.
The panel cannot tell players the new password. Players already connected stay
connected, and the running server keeps the old password until it restarts.

### Connections

**Join address** is the host name or IP address players type to join, without the port,
for example `play.example.com`. The overview shows it with the server's port, as
`play.example.com:2456`, and builds the Steam link from it. Each server has its own, and
leaving it empty hides the address. Valmin does not check that the address reaches the
server; [check that friends can connect](#check-that-friends-can-connect) does.

**List publicly** shows the server in the in-game community browser. **Crossplay**
lets players on other platforms find and join it; they join with the join code that
appears on the overview and the server list once the server has registered. Some
combinations of crossplay with other settings have not been tested, and the form
lists them when they apply. Crossplay does not make a mod compatible with console
clients.

### Public status page

Turn on **Publish the status page** to share a page that anyone with the link can
open without signing in. The link appears under the switch and has the form
`https://YOUR_PANEL/status/<server id>`.

The page shows the server's name, whether it is up or under maintenance, and how many
players are on it, with the time the count was observed. Two optional texts appear on
it: **Status page notice**, for example `Down for the update until 20:00`, and **How
to join**, for example where to get the password. Both are plain text.

Two switches add details that stay correct by themselves, each off until you turn it on:

- **Show how to join** adds the [join address](#connections) with its **Join with Steam**
  link, or the join code of a crossplay server once the server has logged it.
- **Show the profile code** adds the last profile code created for the server, from the
  overview or the **Player modpack** tab, while the server's player mods still match it, with
  **Open in Gale** beside it.
  After a mod change the page shows no code until someone creates a new one; the page itself
  never uploads anything.

Anyone with the link sees what these switches add. The password never appears on the page.

Visitors can refresh the page or turn on automatic refresh, which checks again every
30 seconds while the tab is open. Public listing in the game and the status page are
separate settings.

### Gameplay

**World preset** and **World modifiers** work as on the
[creation form](#gameplay-and-resources). What a changed preset or modifier does to
an existing world has not been verified, so back up the world before changing them.

**Game backups kept** is how many rolling saves the game keeps beside the world, 1 to 50.
The game's default is 4. It applies on the next start. Restore one from
[Worlds on disk](#worlds-on-disk).

### Resource limits

Administrators set **Memory limit (MB)** and **CPU limit (cores)**. Leave the CPU
limit empty for no quota; a tight quota can slow a game that depends heavily on one
core. The new limits apply when the container is rebuilt on the next start.

### Delete a server

Administrators find **Delete this server** at the bottom of **Settings**. The server must be stopped. Type the server's name to confirm.

Deleting removes the container, the game installation with its mods and
configuration, the logs, and the server's settings in the panel. The world files under
`instances/<id>/worlds/` and the backup archives under `backups/<id>/` stay in the data
root, unless you turn on **Also delete its worlds and backup archives** in the dialog.
Kept data is listed on the **Cache** page under **Deleted servers**, where you can
[delete it later](operations.md#delete-what-a-deleted-server-left). Until then,
administrators can bring a world back from those backups through
[Import from a backup](#import-a-world) on any server, under **Deleted servers**.

## Update the game

When Steam publishes a newer dedicated server build, the **Operations** card on the
overview shows **A newer game build is available** with the installed and the public build. Otherwise it
shows the installed build and says it is current. A build is named by the game version players see
and Steam's build number, such as **Valheim 1.0.32 (build 27032955)**. Valmin reads the version from
the game's own files, so a build it has not downloaded yet shows only the number.

Administrators choose **Update the game** and confirm. Valmin backs up the world, downloads the
new build, saves the server's mods, configuration and settings as an automatic version in **Mod
history**, replaces the server files, and leaves the server stopped so you can check it before
starting. The world itself is not touched by the update, and its backup is in the list as soon
as it is taken, so it stays there if the update fails or the panel stops.

The version is named after the new game, such as **Before updating to game 1.0.32**, and linked
to the world backup. It is saved whatever **Save a version before mod changes** says, light only
when **Keep package files** is off, and only once everything else is ready, so an update that
fails or is cancelled before it replaces the files adds none. If the version cannot be saved,
the server is updated all the same. The job's last line says what changed and which version was
saved, or why none was.

The old game stays on disk too, as one of the server's [older game
versions](operations.md#older-game-versions), when Valmin has a copy of it. It has none of the
game an adopted server came with, and then the confirmation and the job say that you cannot get
that game back. To go back to a game that is there, choose **Go back to game** under the game on the
overview. It opens the version saved before the update on **Mod history** with only **Game** ticked. The link stays
until another version is saved or the update leaves the job history; after that, open that version yourself and tick **Game** (see [Save and restore a setup](#save-and-restore-a-setup)).

If the replaced server files cannot all be deleted, the update still succeeds and the **Game update**
job in the server's job history names the folder to delete. While `server.old` is beside `server` in
the server's data folder, an update is refused before the server is stopped, because it would delete
that folder: rename a copy you keep there. A schedule is refused only when there is an update to
install. If the panel is stopped while it replaces the files, it finishes or undoes that when it starts
again and leaves the server in the error state for you to check.

On a running server the button reads **Stop and update**: the server disconnects its players,
saves and stops, is updated and, with **Start the server again when done** on (off by default
on a modded server), starts again, all as one **Stop and update** job. Nothing starts it after
a failed update. On a modded server,
[testing the update on a copy](operations.md#test-updates-on-a-schedule) first is the safer
path.

On a modded server, the update puts every installed mod and your configs back onto the new
build. It also keeps the other files under `BepInEx`, such as a mod you copied in by hand or
data a mod wrote while it ran, and a mod loader you copied in by hand. The
confirmation sums up what is kept and what is removed, grouped into mods by the names of the
files and folders, and **Show files** lists the paths. The grouping is a guess for reading only:
it never decides whether a file is kept. The update's log names the files too. Four things are
not kept:

- The mod loader's own log and cache, which the next start writes again.
- Files you added anywhere else in the server's folder. The panel finds them by comparing with
  the cached copy of the game build the server runs; when that build is no longer in the cache,
  the confirmation says it cannot list them.
- Links. Only a relative link in `BepInEx/config` to another file there is kept, as a copy of
  that file.
- Your edits to a file that belongs to an installed mod, apart from its configs. The mod's own
  version is put back, and the log names the file.

A new game build can still break a mod, and this update does not check that in advance. A
[scheduled game update](operations.md#update-the-game-on-a-schedule) does: it tests the update
on a copy first and applies it only when every mod loads.

Rebuilding the game runtime image does not download a new game build; only this action
does.

When a newer build is available, **Recent game patch notes** under the update lists the
game's latest patch posts from Steam, newest first, each with a link to its post on Steam.
Steam does not say which patch a build number belongs to, so the list shows the latest
patches, not only the ones this update adds. If Steam's news cannot be reached, the list
links to the game's news page instead. The panel asks for the notes only when you open the
list, and keeps the answer for an hour.

### Skip a game version

Choose **Skip this version** beside **Update the game** when a new build is not for this server yet,
for example because a mod breaks on it. Only administrators can, and the server may be running. The
server then leaves that one build alone:

- The overview says that the build is skipped, and the update alert ends.
- [Scheduled updates and tests](operations.md#update-the-game-on-a-schedule) pass over it and say so.
  A scheduled run that has already tested the build does not install it either.
- **Test on a copy** and the bot's `/update test` leave the game out. Pending mod updates are still
  tested.

When the branch gets another build, that one is offered as usual. The skipped build stays skipped in case
the branch goes back to it. **Allow again** ends the skip. **Update anyway** installs the build and ends its
skip too, and so does a sequence you run by hand, unless it tests the update first: a test leaves a skipped
build out. A copy of the server skips the same builds.

Steam updates the players' games on its own. While the server stays on an older build, players whose
game has already updated may not be able to join.

Valmin does not know the newest build of a password branch. While a server on one skips a build newer
than the one it runs, schedules leave its game alone until you choose **Allow again** or update by hand
past that build.

### Test an update on a copy

**Test on a copy** in the **Operations** card, under the game build, shows what an update
would do before anything on the server changes. On a server without mods only the new game
build can be tried. It needs permission to clone, update and manage
mods, which administrators have. Choose **Test on a copy**, tick the new game build, the pending mod
updates, or both, and choose **Start the test**. A game build that cannot read the server's world
cannot be chosen, nor can one the server [skips](#skip-a-game-version). When the chosen parts have nothing to try,
the test is refused instead of copying the server for nothing.

Valmin then:

1. Copies the server, with its latest world, mods, configs, launch settings and password.
   The server may be running and keeps running. A running server's world is copied as of
   the game's last save, so it can lag behind by up to the save interval, 30 minutes by
   default.
2. Installs the new game build and the pending mod updates on the copy.
3. Starts the copy, waits up to 6 minutes for it to report that it is ready (twice
   `jobs.ready_timeout`, since the copy runs on half the CPU), and reads what the mod loader said.

A test then **passes**, **fails** or **needs a look**:

| Result | When |
|---|---|
| Passed | The copy reported ready and every mod loaded |
| Failed | The copy stopped, lost its mod framework, started a new world instead of loading the server's, did not load every mod, or a mod [crashed while loading](#when-a-mod-does-not-load) in a way it did not on the server |
| Needs a look | Nothing failed, but the copy was still loading after the wait, so the update may be fine and the host slow. Or a mod crashed while loading, and the server's last start does not say whether it did there too |

To tell a new crash from an old one, Valmin compares the copy with the mod loader log of the server's
last start, by the mod and the kind of error. A mod that crashes the same way on the server does not
count against the update; the section names it as such.

A copy that starts a new world shows what the update may do to the server, so do not apply it. The game can do
that to [a world from before Valheim 1.0](troubleshooting.md#a-world-from-before-valheim-10); that section says
how to prevent it. Then discard the copy and test again. When the copy's log does not say whether its world
loaded, for example because a mod filters it, the test does not fail for that; the job's log says so.

A test that may apply its updates with nobody looking, as a scheduled game update does, checks
one more thing. When nothing speaks against the test so far, Valmin stops the copy, which must
confirm that it saved its world, and compares the size of that world with the one the copy was
given. No confirmed save, or a world of less than half the size, also needs a look. Such an
update is never applied on its own. A copy you test by hand keeps running and is not checked this
way, so join it and look at the world.

The copy is an ordinary server in the server list, named after the original with
**update test** added, and a number after that when another server already has the name.
It is not listed publicly and has crossplay off. It gets its own
port, which the test section shows, so you can join it with a game client to try the update
yourself. It runs with the original's memory limit and half of its CPU limit, or half of the
host's cores when the original has no limit. The test is refused when the host has less
free memory than the copy may use. The copy stops itself after 10 minutes with nobody on
it; its **Settings** can change that. A server has one copy at a time.

A copy a schedule made (see
[Update the game on a schedule](operations.md#update-the-game-on-a-schedule)) says so: the
schedule's next run replaces it, or, when its test failed, waits for a newer game build or mod
release, or for you to [skip an update](#skip-a-mod-version), first. The section then shows the copy's state, the game build before and after, and each mod
that moved to another version, with a **Changelog** under it (see
[Read what changed in a mod](#read-what-changed-in-a-mod)). Mods the loader said it could
not load are listed in red with the loader's own line. A copy whose loader wrote no log is
reported as not checked rather than as a success, and one whose loader had not finished
when it was read is reported with the count so far. A copy of a server without mods has no
loader to read: its test passes when the copy reports ready, is still running and started no new world. A test that
needs a look lists why in the section. After a test that did not pass, **Apply to the server**
stays available, and its confirmation first says what the test found. The test
job's last line says the same, and also names enabled mods the loader said nothing about.

- **Apply to the server** stops the original with its world saved if it is running,
  backs up the world, saves the current setup (see
  [Undo a mod update](#undo-a-mod-update)), installs the game build and mod versions the copy runs, starts the
  server again if it was running, and deletes the copy. It is available once the copy has
  started and its test ran to the end; a test that failed or was cancelled can leave the
  copy with only part of the update. While the button is unavailable, the card says why.
  Mods are installed at the versions the copy runs, not
  at whatever is newest then, and only where those are newer than what the server runs: if
  you updated the server by other means since the test, nothing older is put back. The game
  build comes from the download the test already made, so nothing is downloaded again; if
  that build has left the cache the apply fails instead of installing a different build.
  The apply can be cancelled only before it starts changing the server; after that the
  cancel is refused. If a step of the apply fails after the server was stopped, the server
  is left stopped, possibly on the new game build with some mods not yet updated, and the
  copy stays. Check the job's log, then start the server, or restore the backup the apply
  took.
- **Discard the copy** deletes it with its world and backups. The original is not touched.
  A running copy has to be stopped first.

A copy cannot itself be tested. To run the test on a schedule, and optionally apply it when
every mod loads and nobody is on, see
[Test updates on a schedule](operations.md#test-updates-on-a-schedule). An alert rule for
**Update test finished** reports each test's result.

### Change the game version

Administrators choose the server's Steam branch under **Game version** on the
**Settings** page, in the same way as when creating a server. Saving changes no files;
the overview then shows the branch's build, and **Update the game** installs it, backing
up the world first. Switching works in both directions, to an older build or back to
`public`, and installed mods and their configuration are put back as in any update. When the
branch's build is older than the installed one, the overview and the update's confirmation say
so, and **Update available** is not raised for it.

An older game does not refuse a world that a newer one saved: it starts a new, empty world, and the
server looks healthy. Valmin reads from the game's own files which worlds a build opens, and refuses
such an update before it changes the server, unless an administrator confirms it: the dialog names the
build that cannot read the world, and the server stays stopped afterwards, because
[its start asks again](troubleshooting.md#start-a-server-on-a-world-its-game-cannot-read). A build it has not downloaded yet is checked once it has
been: the job then fails, the server keeps the build it has, and one that was stopped for the update
stays stopped. The same check runs
[before every start, restart, restore and import](troubleshooting.md#the-world-was-saved-by-a-newer-game).

A game that does not state which worlds it opens is not checked. The confirmation then warns that an
older build may not load the world. After such a switch, join and look at the world before you let
others play. If it is not yours, stop the server, switch back to the newer build and
[restore the backup](operations.md#back-up-or-restore-a-world) the update took.

Steam does not publish the builds of a password branch, so the overview cannot say whether
a newer one exists, or whether its build is older than the installed one; the confirmation says
so. **Update the game** downloads the branch's latest build every time, and no update alert fires
for it.

## Manage worlds

The **Backups** page holds everything about the world: backups, the worlds in the save
directory, remote copies, and import under **Import a world**. How many backups are kept is
set under **Settings**, **Backups**. Backups and restore are described in
[back up or restore a world](operations.md#back-up-or-restore-a-world).

### Import a world

Bring a save from a single-player game or another server, either on the
[creation form](#start-from-an-existing-world) or, for an existing stopped server,
under **Import a world**, **Import from a file** on **Backups**.

Choose the world folder under `worlds_local`, a ZIP of that folder, a world backup
`.tar.gz` downloaded from a Valmin server, or both the `.db` and `.fwl` files of an
older save. A backup that holds several worlds is refused; import one world at a time.
Keep the complete folder for saves that include
chunk files. The files are checked before anything is written and renamed to the
server's world name. On an existing server, the current world is backed up first, so
the import's result offers **Undo** to those who may restore backups, which restores that backup.
The import then replaces the current world, also when one is a folder and the other a `.db` and
`.fwl` pair. If the replaced folder cannot be deleted, the import still succeeds and its result
names the folder to delete. An import of a world folder is refused while `worlds_local` holds a folder
named like the server's world with `.old` or `.new` added: rename a copy you keep there. A world [saved by a newer game](troubleshooting.md#the-world-was-saved-by-a-newer-game)
than the server runs is refused, and the current world stays.

The game keeps its own older saves, such as `.old` files. The importer refuses those
unless you turn on **Import an older game backup**, which restores the world to that
earlier save.

**Import from a backup**, below the upload, takes the world from a backup that is
already on this host, with no download. Choose a server and one of its backups; servers
appear when you can download their backups. Administrators also see **Deleted
servers**: the backups a deleted server left behind. If the backup holds more than one
world, choose which one to import. The backup itself is not changed, and the rest works
as an upload does: the world is checked, renamed to this server's world name, and the
current world is backed up first.

### Worlds on disk

In its own card under the backup history, **Worlds on disk** lists every world in the
server's save directory with its size. The world the server loads is marked, and a world
missing its header or data file is marked incomplete. An empty save directory, as on a server
that has never started, is simply described as empty. If other worlds are there but not the
one the server is set to load, the page warns: backups refuse until the server creates it or
you import one under that name.

**Load this one instead** replaces the loaded world with another world from the list.
The game's own rolling saves are listed separately under **Game backups**, newest first,
each with **Restore**. Either way the current world is backed up first. On a
running server, someone who may stop it gets **Stop and load this one** and **Stop and restore
this backup**: the server is stopped, the world replaced and, with **Start the server again when
done** left on, the server started again, as one **Stop and restore** job. Without the right to
stop it, stop the server first. How many rolling saves the game keeps is set under
[Gameplay](#gameplay).

### Delete a world or start one over

Stop the server, then use **Delete** beside a world to remove it. Deleting the world
the server loads resets it: the server generates a new world the next time it starts.

The whole save directory is backed up before anything is removed, so the deletion's
result offers **Undo** to those who may restore backups, which restores that backup. A restore brings back the worlds only. The archive
also holds the player lists, but a restore leaves the current ones as they are.

If the server was started outside the panel, for example with `docker start`,
imports, deletions and restores fail without changing the world. Stop it and retry.

## Manage mods

Open **Mods**. The **Installed** tab lists what the server loads, **Browse mods**
searches the catalogue, and **Player modpack** lists the mods players need on their
own computers. The address names the open tab, so a reload or a shared link opens the
same one.

**Installed** is a table: each mod's name, with its author, files and install date under it,
its version (with **Update** when a newer one exists), its status and its client requirement.
The status names only what needs a look (disabled, failed to load, crashed while loading,
deprecated and so on); a mod that loaded shows none. When mods come from more than one registry, a **Source** column marks
those not from the registry most of them use. **All**, **Updates**, **Skipped**, **Disabled**,
**Problems** and **Log errors** above it show only those mods, with their counts (problems in red, log errors
in amber), and **Filter by name** narrows it further. Icon buttons at the end of each row open the mod's config files and
**Lock version**, **Change version**, **Disable** or **Enable**, and **Remove** it; a line above
the table says what each icon on the rows does, and a screen reader reads each one's name. The dependencies other mods brought in
are listed under their own row, opened when one of them is not loading.

Search the catalogue, choose **Install**, review the dependency plan, and apply it.
Mods change only on a stopped server, but you can install, remove, disable or enable
one while the server runs. The change then waits in **Waiting for the server to stop**
on the **Mods** page, and you can remove it from there until it runs. A mod has one
queued change at a time: a newer one replaces the last, and choosing **Enable** on a
mod whose disable is queued cancels it. Queued changes run once the server stops, and
the section then reads **Applying queued mod changes** until they finish. Updates you
queued together run as one update; other changes run one at a time. **Restart** does
this for you: it stops the server, applies the queued changes, and starts the server
again, even when one of them fails. With **Wait until no players are connected** on,
the restart waits for the players first, and changes you queue while it waits are
applied too. **Update all mods** queues the same way. Each change is checked again when
it runs; one that no longer applies, such as removing a mod another mod now needs, is
dropped from the queue.

If a mod would overwrite files on the server that no installed mod owns, such as a plugin
you copied in by hand, nothing is installed and Valmin lists those files. Choose **Keep
existing files** to install the mod without them; they stay as they are, also through a game
update, and are never removed with the mod. Choose **Replace them** to let the mod overwrite them; they then
belong to the mod and are deleted when you remove it. A queued install that meets such
files stops; install that mod by hand to choose.

Saved mod changes mark the server **pending restart** until its next start. Check the
operation result after each change.

A mod the author has marked deprecated says so on its row. It may not work on the
current game build.

### What a mod can reach

A mod runs its own code inside the game server, with full access to that server. It can
read and change the server's files, world and mod configuration, including the console
password the panel uses for that server, and it writes to the server log the panel reads. It runs as the server's unprivileged user,
without Linux capabilities, and cannot see the host's files, other servers' files,
world backups, Docker or the panel's database.

Its network is not restricted: a mod can open connections to the internet, to other
devices on your LAN, to the host, to other game servers on this panel, and on a cloud VPS
to the provider's metadata service. To block all but the internet, see
[keep game servers off your LAN](advanced-network-setup.md#keep-game-servers-off-your-lan).
A mod shares the host's kernel with every other process; to put a second kernel boundary in
its way, see [sandboxed game servers](sandboxed-game-servers.md).
Install mods only from authors you trust.

### Choosing a registry

The catalogue is fed by two registries, **Thunderstore** and **Hexium**, and the
buttons above the search box pick which one you are browsing. **All** shows both.

Each listing is labelled with its registry and its version is shown in that
registry's colour. A mod both registries publish appears twice, once per registry,
usually at different versions. That is not a duplicate; it is the choice of which copy
to install. The registries are run by different people, so the same name and version
number on each is not a guarantee of the same files.

A server installs any given mod from one registry at a time. Where a mod is already
installed from the other one, its row says so and offers no install; uninstall it
first if you want to switch. An update is only ever offered from the registry the
installed files came from.

Updating a single mod, or installing one that raises an installed package to a new
version (a newer BepInEx, for example), shows each changed package's current and new
version. On a server with a world, the job backs up the world first and keeps the
backup even if the update fails. It also saves the current setup first, so the update can
be undone (see [Undo a mod update](#undo-a-mod-update)).

The catalogue refreshes when the panel starts and then on a timer. An admin can refresh
it sooner with the refresh button beside **Catalogue updated** on the **Browse mods**
tab.

If a registry is switched off in the [configuration](configuration.md#mod-registries),
it disappears from search and nothing new can be installed from it, but mods already
installed from it keep working and keep their details on this screen.

### Choose a mod version

Choose **Change version** (the tag icon) on an installed mod's row to move it to another
version, older ones included. The version list comes from the registry the mod was
installed from. Before anything changes, Valmin shows every package that would be installed, updated,
downgraded, or removed. If the change would break another installed mod, for example a
downgrade below what that mod needs, Valmin names the mod and will not apply the change.

A downgrade puts back the older version's files, including the config files it ships (see
[Config files a mod ships](#config-files-a-mod-ships)). It does not restore the world or the
settings a mod writes itself, and a world or setting that a newer version changed may not
work with the older one. The version you leave is [skipped](#skip-a-mod-version), so **Update all mods** and
schedules do not install it again, but they do install a newer one; [lock](#lock-a-mod-version) the mod to keep
the older version. Valmin backs up the world and saves the current setup first, so
you can go back completely (see [Undo a mod update](#undo-a-mod-update)).

### Lock a mod version

Choose **Lock** (the padlock) on a mod's row to keep it at its current version. **Update
all mods** skips a locked mod, and an install never moves it: if another mod needs a different version of
it, Valmin explains the conflict and does not apply the change. Choose **Unlock** to
allow changes again. Locking works while the server is running, and every lock and unlock
is recorded in the audit log. Installing a mod raises BepInEx to its newest version, so lock
BepInEx if you need to keep an older one, or [skip its update](#skip-a-mod-version) to pass over one release.

### Skip a mod version

Choose **Skip this update** (the forward arrow) beside a mod's new version to pass over that release,
for example because it breaks your server. The server may be running. A skip covers that version and
any older one; when the registry has a newer one, it is offered as usual. A lock instead keeps the mod
where it is until you unlock it.

While a version is skipped:

- **Update all mods**, [scheduled updates and tests](operations.md#update-the-game-on-a-schedule), and
  **Test on a copy** leave it out. An update of another mod that needs the skipped version is left out
  too, and the mod's row says which version it waits for.
- Installing another mod does not raise BepInEx to a skipped version, unless that mod needs it.
- An install of that version waiting for the server to stop is taken off the queue. An install of another
  mod queued before the skip is dropped when the server stops if it needs the skipped version.
- [Update from code](#update-mods-from-a-code) lists the version unticked.

You can still install it: **Update** stays on the row. An install that raises a dependency to a skipped
version goes ahead as well, and its preview marks it **skipped version**. Installing the skipped version or a
newer one ends the skip, and so does **Allow again**. **Allow all again**, shown when more than one update is
skipped, ends them all. A copy of the server skips the same versions. Every skip you make is recorded in the audit log. [Undoing an update](#undo-a-mod-update) and
[moving a mod to an older version](#choose-a-mod-version) skip the version they leave by themselves. A skip stays while its mod is not installed and counts again when
the mod is back.

### Modpacks

A modpack is a package that bundles other mods, each at a fixed version. The installed
list marks it as a **modpack**, and each mod it includes says which modpack it belongs to.
To update a modpack, choose **Update** or **Change version** on the modpack's own row. The
preview shows how each of its mods changes:

- A mod that still matches the modpack's version moves to the new modpack's version,
  even when that is older.
- A mod you locked, or installed or changed yourself, keeps its version. The preview
  lists it under the changes of yours that stay.
- A mod the new modpack version no longer includes is removed, unless you installed it
  yourself, locked it, or another mod still needs it.

Other mods change only when a mod in the modpack needs a newer version of one, as with
any install. **Update all mods** leaves modpacks and the mods they manage alone.

### Update every mod at once

When any installed mod has a newer version, the **Installed** tab shows
**Update all mods**. It lists every package that will change in one view: each
mod's current and new version, plus any new dependencies the updates need. Locked mods,
[skipped versions](#skip-a-mod-version), modpacks, and the mods a modpack manages are left out. After
you confirm, one job backs up the world and saves the current setup, then updates the
whole set. If any package fails, the job rolls back every package and keeps the backup. The
backup appears on the **Backups** page as a pre-update backup, and the setup on **Saved
setups** as an automatic one (see [Undo a mod update](#undo-a-mod-update)). When an earlier
backup already holds the same world, as after a backup with no play since or a second update
in a row, that backup is kept and linked to the setup instead.

On a running server, **Update when stopped** queues the updates instead. Once the server
stops, or when you restart it, they run as one update the same way: one backup of the
world and one saved setup, then the whole set. An install queued ahead of them runs first, on its own.

A mod marked **not in the index** is one its registry no longer lists, usually because
the author or the registry removed it. Valmin cannot offer updates for it and leaves it
out of **Update all mods**. It keeps working as installed.

### Config files a mod ships

Some mods ship config files in `BepInEx/config`, such as a modpack's `.cfg` files or a mod's
YAML and JSON data. Installing a mod writes such a file only where none exists yet, and two
mods may ship the same file. When an update or a downgrade ships a different version of a
file than the installed version did, Valmin replaces the file on the server with the mod's
version, even if you edited it, so the mod gets the settings it expects. Your version stays
in the file's history (see [Compare with an earlier version](#compare-with-an-earlier-version)). A file the change
ships unchanged is left as you have it. The job log counts the config files it updated. A
`.cfg` file a mod creates on the server when it starts is not shipped, so updates never touch
it.

A mod installed by an earlier Valmin release over a config file that was already on the
server has no record of shipping it. Its next update keeps that file, and updates after that
follow the mod.

### Read what changed in a mod

For those who can manage mods, an update lists each package with a **Changelog** under it,
in the install dialog and in **Update all mods**. Opening it shows the `CHANGELOG.md` the new version ships, read from
the package the update would install, so the install does not download it again. The first
read of a large package waits for its download. A version without that file says it ships
no changelog. Thunderstore packages also link to their
page; Hexium's page address is not known, so its packages carry no link. The text is cut at
256 KiB. To try updates safely first, see
[Test an update on a copy](#test-an-update-on-a-copy).

### Update mods from a code

**Update from code** on the **Installed** tab makes this server's mods match a profile
code from r2modman or Gale. Paste the code and choose **Check code**. The list shows what
would change: **new** mods, **update**s and **downgrade**s, each with its registry. New mods
and updates are ticked; a downgrade is not, so tick it if you want that older version.
Ticking or unticking a row recalculates the list, including the dependencies the change
needs.

A mod stays in the registry it is installed from. If the code names another registry for an
installed mod, or asks for a version its registry does not have, the mod is listed under
**Left alone** with the reason, and nothing is taken from the other registry. A new mod comes
from the registry the code names, otherwise the one that served the code, otherwise any
enabled registry that has that version.

Mods on the server that are not in the code are never removed or changed. Locked mods,
disabled mods, the mods a modpack manages and the mod framework are left alone and listed.
The code's config files are not applied; use **New from template** to create a server with
them. A code from a player's computer may list mods that only run on players' computers, so
untick those.

The server needs its mod framework, which arrives with the first mod you install from
**Browse mods**; the framework is never installed from a code. The server must be stopped.
**Back up and apply** backs up the world and saves the current setup, then makes all the
changes in one job. If any package fails, the job rolls back every package and keeps the
backup.

### Undo a mod update

Before any mod file moves, Valmin saves the server's setup as an **Automatic** setup named
after the change and after who made it:

- Installing a mod saves one named **Before installing Author-Mod**.
- Removing one saves **Before removing Author-Mod**.
- Moving installed mods to other versions saves **Before updating Author-Mod and 2 more**, and
  first backs up the world, linking the setup to that backup. This covers updating or
  downgrading a mod, **Update all mods**, updates queued with **Update when stopped**,
  **Update from code**, a modpack update and **Apply to the server**.
- **Apply to the server** with both a new game build and mod updates saves one setup, **Before
  updating the game and 3 mods**, with the mods as they were on the old build.

An update keeps both even if it fails. Disabling or enabling a mod saves nothing, and neither do
the installs that create a server from a template or code. A game update saves one too, also
when saving before mod changes is off; see [Update the game](#update-the-game). Nothing is saved
either when the newest setup, such as one you saved just before the change, already holds the
server's setup: an install or a removal then needs nothing more, and an update links its world
backup to that setup when it was saved to wait for one. The dialog before the change says what
is saved.

To undo a change, use **Mods changed since** above the installed mods. It names the newest
version that holds other mods than the installed ones, with when and by whom it was saved, with
**Undo** and **Compare first** beside it, and under it what changed in the mods since. The mods
can have changed later than that and by someone else, since disabling or enabling a mod saves no
version. Choose **Undo** to roll back right there: the same choices as on **Mod history** open
under it, then **Roll back**. **Compare first** opens that version on **Mod
history** instead. When a newer version with the same mods was saved since, such as the one of
an update that failed, the line also says whether config files changed, and **Undo** leaves the
launch and backup settings unless you tick **Settings**. The line is shown to those who may manage
mods, and only while the mods differ from that version. You can also open **Mod history** and
choose any version. The mods, their configuration files and settings go back as they were (see
[Save and restore a setup](#save-and-restore-a-setup)). If the update also changed the world,
tick **World** to put the world back in the same step.

A rollback also [skips](#skip-a-mod-version) every mod version it lowers, so that **Update all mods** and
schedules do not bring back what you undid; the rollback names them before you confirm. A newer version is
offered as usual. You can still update the mods one at a time, for example to find the one that broke the
server, and undoing the rollback ends the skips. An install of a mod that the rollback lowers or removes, still
waiting for the server to stop, is taken off the queue; other queued changes stay.

Undo leaves the game as it is unless you tick **Game**. After an update of both the game and the mods, old mods
may not work on the new game.

Each server keeps its newest ten automatic setups, counting those a setup restore saves. The
newest three that link a world backup keep it. The last ones saved on each [older game
version](operations.md#older-game-versions) the server keeps stay on top of both. A kept backup
stays outside the backup retention counts until its setup is removed or lets it go, and
**Backups** marks it **Kept with a version**, which opens the setup in Mod history. Saving the
setup adds the time it takes to read every installed mod file to each change. Mods unchanged
since the newest setup reuse the copy that setup kept.

Under **Mod history** on the **Settings** page, an administrator can:

- turn off **Save a version before mod changes**, so that mod updates only back up the world;
- turn off **Keep package files** to save light setups instead, which keep only mods that
  cannot be downloaded again (package files the download cache holds take no extra space
  either way);
- set **Automatic versions to keep** (1 to 100) and **Of those, with their world backup** (0 to
  100). Lowering a number removes the oldest automatic setups, or lets their backups go, when
  you save, except those of the older game versions below. Setups saved by hand and
  [kept versions](#keep-a-version) are never removed;
- set **Older game versions to keep** (0 to 10): how many of the game versions the server ran before
  stay on disk (see [Older game versions](operations.md#older-game-versions)).

A copy made by **Test an update on a copy** never saves one.

### Disable a mod without removing it

To find out which mod is causing a problem, choose **Disable** (the power icon) on a mod's
row. On a running server the disable is queued; **Restart** applies it and starts the server again
without that mod. Valmin moves the mod's files out of the server into a `mods-disabled` folder
beside it, so the mod loader cannot load it. The mod's settings stay in place. Start
the server to test without that mod, then choose **Enable** to put the same files back.
A disabled mod is left out of **Update all mods** and the player modpack.

A mod that another enabled mod needs cannot be disabled until that other mod is
disabled. A mod cannot be enabled while one of its dependencies is disabled.
BepInEx itself cannot be disabled; disable the mods instead.

### Remove a mod

Choose **Remove** (the bin) on the mod's row. On a running server the dialog's button
reads **Remove when stopped** and queues the removal, with the options you chose, for the next stop or
restart. Valmin deletes exactly the files the mod installed; the world is not touched. Two options in the dialog control what else goes:

- **Remove unused dependencies too** also removes the dependencies that no other mod
  still needs.
- **Remove its config files too** deletes the mod's configuration files, and those of
  the dependencies removed with it. The dialog names the files. Leave it off to keep
  your settings, so they return if you reinstall the mod.

### When a mod does not load

After the server starts, the **Mods** page shows what the mod loader reported.
If the loader says it could not load a mod, that mod's row turns red and shows the
loader's message, such as a missing dependency or an error from the mod's own
code. The alert at the top of the page names every mod that failed. **Not loading**
means the loader did not mention the mod at all. Search the loader log for that
mod's name: **Loader log**, on the alert's last line or on the card that says
**Everything loaded**, downloads it (`BepInEx/LogOutput.log`, as the game wrote it). The link shows to
users who can read the console. A mod installed after the server's last start is not judged by that start's
report; its row says **loads on next start** until the server starts again.

A mod can also crash while it loads: an error stops it partway through its own startup. The
loader does not notice and counts it as loaded, but Valmin finds the error in the loader log. The
mod's row says **crashed while loading** and shows the error, the card at the top names the mod, and
it counts as one of the **Problems**. Such a mod may work only in part or not at all. This often
happens after a game update, until the mod's author releases a new version. Valmin
recognises a crash by its stack trace in the loader log, so an unusual one can be missed, and it sees
none while `WriteUnityLog` in `BepInEx.cfg` is `false`. The BepInEx pack for Valheim sets it to `true`.

A mod can load and still fail later. When errors in the loader log name some of the mods, the
card at the top says how many, such as **2 mods reported errors**, instead of **Everything
loaded**, and the **Log errors** filter lists them. Such a mod often still works, so it does not
count as one of the **Problems**. When errors in the loader log name a mod, its row
shows an amber count of distinct errors, and below the row a fold-out lists the first five
with their stack traces. An error the server logged many times is listed once, with how
often it repeated (×40). An error is matched to a mod by name: the plugin that logged it,
the first line of its stack trace that belongs to a mod, a plugin folder or assembly it
mentions, or a name in its message. The match is a strong hint, not proof; a mod that calls into
another, such as a library, can be named by the other's errors. Errors that name no mod are
in the loader log only.

### Tell players which mods they need

Mods that also run on players' computers have to match the server's versions. On the
**Installed** tab, label each mod **Server only**, **Client required** or **Client
optional** with the drop-down on its row.

Many authors tag their mod in the registry as one for the client, the server or both. For an
unlabelled mod with such tags Valmin suggests a label: **Client required** for a mod tagged for both,
**Client optional** for the client alone, **Server only** for the server alone. The **Installed** tab
says how many mods have a suggested label, and so does the notice about unlabelled mods on **Player
modpack**. Choose **Review**, untick any that look wrong, and choose **Accept**. Nothing is
labelled before that. Modpacks get no suggestion, only the mods in them.

A label also reaches every mod the labelled one needs, unless that mod has a stronger label:
**Client required** is stronger than **Client optional**, which is stronger than **Server only**.
After **Accept**, the dialog lists each other mod whose label changed this way.

The **Player modpack** tab then lists every mod labelled for clients, with the
dependencies they need, pinned to the versions the server runs. Unlabelled mods are
left out and named, so nothing is guessed. If a client mod needs one labelled
**Server only**, or one that is no longer in the catalogue, the tab names the conflict
and the list cannot be exported until it is fixed. A list with no mods labelled for clients
cannot be exported or uploaded either.

**Download client list** saves a profile file that r2modman, Gale and Thunderstore
Mod Manager can import. It carries package names and versions only. Those managers
resolve names against Thunderstore, so a mod installed from Hexium and published
nowhere else may not be found on import. Players can still install it by hand from
the registry's own page.

**Create profile code** uploads the same list to Thunderstore, or to Hexium when a mod
exists only there, and shows a code with a **Copy code** button. The newest code is kept as
the server's current one for the overview and the status page. Players paste it into
r2modman or Gale instead of importing a file. Hexium codes work in Gale only. Uploading
publishes the package names and versions to the registry, and a registry may stop serving
a code after a while, so create a new one when a player cannot import it. The same button is
on the [overview](#the-overview), where players who can see the server can create a code
themselves.

## Edit mod configuration

Open **Mod config**. The list shows the server's BepInEx and plugin configuration
files, including those in subfolders of `BepInEx/config`, such as Expand World Data's
`expand_world/*.yaml` or WackysDatabase's `wackysDatabase/**/*.yml`. It lists `.cfg`, `.yaml`,
`.yml`, `.json` and `.txt` files at most 8 folders deep, YAML, JSON and text files only up to
1 MiB, and leaves out hidden folders; a note under the list says when one of these limits left a file out. Files
other than `.cfg` are marked **Edited as text**. Its search box keeps the files whose name or plugin name contains what you
type, ignoring case, and shows how many files match, for example `3 of 12 files`.
Adding `?q=` and some text to the page address opens the list already filtered.
A folder holding four or more of the listed files, such as a mod's folder of text snippets,
folds into one line with its file count; open it to see the files. While a search matches four
or more files in one folder, that folder opens on its own.
**Delete** (the bin) on a file's row removes the file after you confirm, and warns first when an
installed mod uses it; the file's history is kept.

Some mods keep a `.cfg` at the root of the server installation instead, usually to hold a
secret such as a bot token. The list shows such a file, marked **Server root**, when its
name starts with an installed mod's name, for example `FiresDiscordIntegration_BotToken.cfg`.
Saved setups, template files and template codes never include these files.

If a new mod has no configuration file yet, start the server once so it can generate
one.

### The settings form

Opening a file shows its settings grouped by section, with the mod's own description
of each. Values get a matching control: a switch, a number, a slider for a range, or a
list for a fixed set of choices. On a wide screen, the section list on the left jumps
to a section, and **Filter settings** narrows the form to matching settings. A setting
changed from its default offers **Reset to default**.

A member without `config.edit` sees the form read-only, with credentials shown as
**Hidden**: settings named like a password, token, secret, API key or webhook, values that
look like a URL, a bot token or a long key, and every setting of the RCON plugin's file and
of a **Server root** file. Hidden settings are left out of comparisons.

When you are done, choose **Review changes**. The dialog lists every changed setting
with its old and new value, and nothing is written until you confirm. The rest of the
file is left as it was, comments included, and the version before the save is kept in the
file's history.
If a value is invalid, nothing is written and the form marks the setting.

### Compare with an earlier version

Valmin keeps a history of each config file: the file as the panel first found it, every save
from the panel with who made it, each version a mod install or update wrote, each version a
setup restore or a definition import wrote, and changes made outside the panel, by the game,
a mod or by hand, noticed the next time the panel writes the file. The newest 20 versions are
kept, plus the one template codes measure your changes against. A version the same as the one
before it is not kept twice, and a save that changes nothing writes nothing. The RCON plugin's
config file has no history, since it holds the console password the panel sets.

Above the form, **Compare with** picks one of these versions, or **the mod's defaults**, the
default each setting's description declares. The panel then lists the settings that differ,
marks each changed field, and offers to load one value or all of them back into the form,
where the usual review applies. Loading skips settings the file no longer has, so loading an
old version after a mod update keeps the settings the update added. A version from before the
newest mod update says so. **Compare as text** opens the same comparison line by line; for a
YAML, JSON or text file, loading a version from before a mod update replaces the whole file,
which the mod may no longer read.

A file a mod update replaced while it held your edits is marked **Replaced by** the mod and
version in the list, until it is saved again. Its history holds your version.

### Edit as raw text

YAML, JSON and text files have no settings form and open straight in the raw editor, with
the same conflict check, history and line-by-line comparison. Saving a `.json` or
`.yaml` file that would no longer parse is refused with the parser's message and line, and
nothing is written. This holds even for a file that did not parse before: JSON with comments,
which some mods accept, has to lose its comments to be saved from the panel. Many such mods reload these files as soon as they change, so a save to a
running server often takes effect at once.

The **Raw text** tab edits the whole file as text, for changes the form cannot show,
such as comments or settings the mod does not describe. Saving refuses a line that is not
a `Key = value` setting, a `[Section]` header or a `#` comment, and names the line. A file
that already held such lines is a mod's own format and is saved unchecked. A file with
Windows line endings keeps them. It compares line by line against the chosen version. Save or discard form changes before
switching to it. Raw editing needs its own permission, `config.raw`.

If the file changed after you opened it, for example because the mod rewrote it,
nothing is saved. The panel shows the saved version so you can discard your edits or
overwrite the file with them.

### Edit while the server runs

You can edit configuration on a stopped or a running server. Edits to a running
server take effect when it restarts, so restart it once you have saved everything;
some mods pick changes up sooner. If a mod writes its old settings back when the
server stops, Valmin puts your saved values back before the next start. This applies to
`.cfg` files only: a YAML, JSON or text file stays as written, including any change the mod
makes to it later.

Leaving a page with unsaved edits asks you to confirm first, so a mistyped link
does not discard them. Saving clears the prompt.

## Manage players

Open **Players**.

### Player activity

The chart shows the server's observed player count over the last 24 hours,
7 days, or 30 days. **Previous** and **Next** move between periods; **Back to live** returns
to the current period. The dates use your time zone. Hover or tap the chart to
inspect an interval, or focus it and use the arrow keys. **View observations** lists the
exact intervals and their durations.

The summaries show the peak count, average concurrent count, time with at least one
player, and observed player-hours. Average and player-hours weight each count by how
long it lasted. **Observation coverage** shows how much of the selected period the
panel could measure. Gaps marked **not observed** are excluded from the summaries;
they do not mean that the server was empty. A period in which every observed count was zero
shows one line, **Nobody was online in this period**, with its coverage and update time,
instead of the summaries, chart and observation list. The panel retains 30 days of observations,
so a period without a retained starting count begins with unknown coverage.

While the page is visible, the live period refreshes when the player count changes
and every five minutes. **Now** shows the count from the live stats feed, and is left
out while that reading is missing or stale, such as on a stopped server. The count history does not identify individual
players or prove how long any one person played.

### Seen on this server

Operators and administrators also see the accounts the server named in its log, with
each account's name, platform ID and when it was last seen. Seen means the account
reached the server, not that it played or was let in. The server prints the same names
and IDs in its log, so anyone who can read the console can see them there.

Each account has these actions, as icon buttons named on hover and to a screen reader:

| Action         | Does                                            |
| -------------- | ----------------------------------------------- |
| **Make admin** | Adds the ID to **Admins**.                      |
| **Allow**      | Adds the ID to **Allowlist**.                   |
| **Ban**        | Adds the ID to **Banned**.                      |
| **Kick**       | Sends `kick` with the ID to the running server. |
| **Copy ID**    | Copies the ID.                                  |

Every action except **Copy ID** asks first. Ban, Make admin and Allow save the list
the same way the editor below does. If someone changed the list in the meantime, the
panel reads it once more and adds the ID to that version; a second change in that
moment shows as an error. An account already on a saved list, bare or with its prefix,
shows **Banned**, **Admin** or **Allowed** beside its ID, and that action's button is left
out. An ID someone else
added since the page loaded is left as it is.
An editor with no unsaved edits shows the change at once. If you have unsaved edits,
saving them shows the conflict described under [Player lists](#player-lists).
Allowing someone on an empty allowlist turns it on, so only players on it may join.

**Kick** appears while the server runs, when it has the RCON mod and you may send
`kick` (see [Send server commands](#send-server-commands)). It asks the server to
disconnect the account if it is connected; it can join again unless it is banned. On a
crossplay server the panel sends the ID as shown, and on a server without crossplay the
SteamID without its `Steam_` prefix, which is how each names a connection. That is
worked out from the game's and the mod's code and has not yet been confirmed on a live
server. The answer, shown under the account, says `Kicked` whether or not the account
was connected, so check the player count afterwards.

When the server refused an account's latest attempt because of a wrong password, the
account shows **Refused: wrong password** with the time. The mark clears on the
account's next attempt. It has been confirmed on crossplay servers only.

#### Names

An account can have several names, and the ID is the only thing that identifies it.
A name shown plainly was printed beside the ID: by the server's own history when it
loads, or by a ValminEye join. A name shown as **maybe Troll · 2×** was matched by
timing. On a crossplay server the line that names a character does not name its account,
so each account that was waiting to spawn when a character appeared gets one count for
that name. The real owner collects a count every session; someone who only joined at the
same time collects them as long as the two keep joining together. A guessed name becomes
plain once it has at least three counts and no other account has half as many for the
same name. Two friends who always join together stay uncertain until one joins alone.
An account that connects and never spawns, such as one the server turns away, stays a
candidate for two minutes and can collect a few counts; they stay below the threshold
unless it keeps doing so.

A server without crossplay prints no line linking a joining player to their ID, so on
those servers only names from the server's history and ValminEye are shown.

### Players across servers

Administrators open **Players** in the header's **Administration** menu for every
account any server has seen, newest first, with its names and the servers it was seen
on. Search matches an ID, any name, or a server's name. Names and counts are the ones
above, summed over the servers.

**Ban on every server** and **Ban on chosen servers** open a list of every server,
with all of them ticked or only the ones the account was seen on. **Ban on** _N_
**servers** adds the ID to each ticked server's **Banned** list, one server after
another. Each server then shows **Banned**, **Already banned**, or why its list could
not be saved; one failure does not stop the rest. The dialog stays open until the last
server is done. Every server keeps its own list, and each save is recorded in the audit
log.

### Player lists

Three lists control who may do what:

| List          | Effect                                                 |
| ------------- | ------------------------------------------------------ |
| **Admins**    | These players may use in-game administrator commands.  |
| **Banned**    | These players are refused when they try to join.       |
| **Allowlist** | When it has anyone on it, only these players may join. |

Enter one ID per line, bare or with a platform prefix, and choose **Save list**.
Under the field, each ID shows the names it was [seen](#seen-on-this-server) with on
this server, or **not seen on this server**. A bare ID matches its prefixed form.
Comments already in a file are kept but not shown. Saving does not restart the server.
The game usually picks up the change while running; if it does not, use **Restart**
on this page, which asks and can wait for the players as the
[one beside the server's name](#start-stop-and-restart) does. If someone else changed the list while you edited it, the
panel shows the saved version and lets you discard your edits or overwrite it.

The lists are files in the server's save directory. A world restore leaves them as
they are.

## Compare two servers

Choose **More**, **Compare with another server** in the server header, then pick the
other server under **Compare with**. The page lists only what differs: the game build,
launch and backup settings, installed mods with their versions, registries, locks,
enabled states, and client labels, and configuration files. Each section also counts
what matches. Expand a configuration file to see its changed lines. Lines marked − come
from the server you opened the page on, and lines marked + come from the other server.

Comparing changes nothing on either server. It needs `instance.settings`,
`mods.list`, and `config.edit` on both servers, since it shows changed config lines. The
header link appears only on servers where you hold all three, and the list offers only
servers where you hold all three.
The page address names the other server, so you can share a comparison as a link.

## Save and restore a setup

A saved setup is a named snapshot of a server's mods, configuration and settings, kept on the
same panel so you can go back after a change goes wrong. Mod installs, removals and updates save
one on their own unless turned off, and game updates always do; see [Undo a mod
update](#undo-a-mod-update).

Open **Mod history**, on a running or stopped server, and open **Save a version now** below the
list. The name field starts as **Working before update**; change it if needed, then choose
**Save version**. Under **World backup to save with this version**, choose one of:

- **The backup the next mod or game update takes**, the default. The world backup the next mod
  update, game update or setup restore takes is linked to the setup, as long as the mods are still
  the ones the setup holds: it is the world just before that change, with those mods installed. Installing
  a new mod, removing one, or disabling and enabling one before then leaves the setup without
  a backup, since none of them backs up the world. The setup says it is waiting until then.
- **Back up the world now**, on a stopped server, to take a backup during the save and link it.
- **None**, or one consistent world backup from this server taken with the mods installed now.

A rollback can restore any world backup of the server, not only the one kept with it.

Turn on **Keep the game too (about 2 GB)**, off by default, to keep the version together with
Valmin's copy of the game the server runs. The setup is then marked **Kept**, as described under
[Keep a version](#keep-a-version). It cannot be turned on while Valmin has no copy of that game.

The kept backup is the one that is sure to be there: it stays outside retention and cannot be
deleted while a setup links to it; **Backups** marks it **Kept with a version**. Saving a
running server reads its config files as they are at that moment. If a mod rewrites one while
the setup is saved, the save fails and asks you to save again. The server is busy while the
setup is saved, so a scheduled restart or backup that falls in that time is skipped.

A setup keeps launch and backup settings, Valmin-managed mods with their exact
registries, versions, locks, enabled states, and client labels, plus every configuration
file the config editor lists in `BepInEx/config` and its subfolders, YAML, JSON and text
files included, except the RCON plugin's file. Server-root files are not saved. A file the
editor leaves out for its limits is not saved either, and the setup says **Some config files
are not included**. With **Keep package files (restore works offline)** on, the default,
Valmin keeps the required package files, so a restore does not need the registry or its
download cache. Turned off, the setup is marked **Light**: it keeps only mods that cannot be
downloaded again and fetches the rest on restore, which fails for a version the registry has
removed. Saving fails if a required package cannot be captured. The server
password and world files are excluded.

The list shows each setup's name, when it was saved and by whom; an automatic setup names who
made the change it comes before. When every listed version is **Automatic**, that mark is left
off the rows, and when every one left config files out, one note above the list says so instead
of **Some configs left out** on each. A row also shows **Game 1.0.21** when Valmin has a copy of
the game the version was saved on and the server runs another, and **World** when a world backup
was saved with it. Select a version to open it under its row. **Keeps** names what is saved with
it: the game while Valmin holds a copy that **Prune cache** leaves alone, the mods, and the
world with its date. Under it stands what is not sure to be there: a game that is still on the
host but that **Prune cache** can delete, one that is no longer there, a world that is added at
the next update, or the mods a **Light** version has to download. **Then** says what changed
after it: the game and the mods up to the next newer setup, and whether config files changed
too. The newest version does not have that line, since its rollback says the same.

**Roll back** lists the parts of the server. A ticked part goes back to the version, any other
stays as it is, and any mix of them is one job:

| Part | What goes back |
|---|---|
| **Mods** | The saved mod set, with versions, locks and tags. Ticked at first. |
| **Configs** | The saved configuration files. Ticked at first. |
| **Game** | The game build the version was saved on, from Valmin's own copy. It stays unless you tick it. |
| **World** | One of the server's world backups, which you choose. The world stays unless you tick it. |
| **Settings** | Launch and backup settings. The world's name never changes. |

Each row says what changes, for example `Sailing 2.0.0 → 1.0.0` or how many files, and under it
what that means: which versions updates then skip, that mods may not work with the game they
meet, or what is in the way. The arrow opens the details. For **Configs** these are the files that
are removed, added and changed, and a changed file opens to a line-by-line comparison. If only a
mod update broke something, leave **Game** and **World** as they are and try that first.

**Game** and **Settings** have no tick box while they are the same as now. **Mods** and **Configs** always have one:
rolling them back writes the same files again, which brings back files that are missing or damaged. When nothing
you ticked differs from the server, a line above the button says so.

- **Game** needs the right to update the game, and a copy of that build on the host. Its row
  names the files you added that are removed, the Steam branch the server then follows, and where
  players get that game. Files under `BepInEx`, those of a mod loader and `.cfg` files in the server's
  folder are kept.
- **World**: ticking it picks the backup saved with the version. The menu beside it holds all others, grouped by
  how well they suit the version: played with the same mods, with other mods, or with mods that are not known. Each
  has its date, age, reason and size, and says **best-effort** when it was copied while the server ran. Backups
  that are gone or that the game cannot read are listed last and cannot be chosen. Everything played since the
  chosen backup is lost.
- **When the game cannot read the world**, or Valmin does not know whether it can, you have to
  choose: **Keep it**, and the game may start a new, empty world, or **Restore a backup** that
  fits. Your world is backed up first, and that backup is kept. Only someone who may update the
  game can choose **Keep it**.
- **Start the server again when done** is ticked for a running server. For a stopped one,
  **Start the server when done** is there too, not ticked.

Choose **Roll back**. The confirmation lists what changes and what is lost, and asks for the server's
name when a backup replaces the world or a new one may start.

Everything is checked and unpacked first, so the server stops only when the rollback is ready.
Before anything changes, Valmin saves the server as an **Automatic** version named **Before rolling
back**, linked to the world backup it takes when mods or the game change. Roll back to that version to undo the
rollback. A line above the button says when that is not possible, because files of a mod are
missing, or not for all files. All parts change together or not at all: a rollback that fails
changes nothing and says so first, and a server it had already stopped stays stopped.

Afterwards **Mod history** says what the server was rolled back to, and whether it started. **Undo
this** opens the form with just the parts that rollback changed, and with the world backed up before it when the
world changed too. If the version ran on another game that is still on the host, **Also go back to
game** opens it with only **Game** ticked. Both stay, also after you reload the page, until the mods, the game, a
config file or the world change in some other way, or the rollback is no longer in the server's job history. When
the game or the world from before cannot come back, the box says that undoing leaves it as it is.

While a rollback prepares, **Cancel** stops it, and nothing has changed then. The button goes away right before the
server is stopped, because from there the rollback has to finish. A running rollback is shown at the top of **Mod
history** again after you reload the page, also when someone else started it.

A server that needs a check shows **Check this server** in the form, for someone who may start it. The
parts can go back once it is checked.

A member with `mods.manage` sees **Mod history** and rolls back mods and configuration files;
the rows for the other parts say who can change them. Rolling back a running server also needs
the right to stop it, starting it the right to start it, and restoring the world
`backups.restore`. Without `config.raw` the details name the changed config files but do
not show their text.

**Compare**, beside the name of an opened version, shows what it and another saved version differ in.

A setup marked **Top-level .cfg only** was saved before setups held every config file, and
restoring it changes only the `.cfg` files directly in `BepInEx/config`.

Restoring a world from **Backups** stays available on its own. **Delete**, beside the
name of an opened version, releases its package references and its link to the backup. More detail is in
[recover a saved setup](operations.md#recover-a-saved-setup).

### Keep a version

Choose **Keep** beside the name of an opened version to hold on to it. A kept version is
marked **Kept**: the counts for automatic setups neither count nor remove it, and it keeps its
world backup. **Prune cache** also leaves the downloaded copy of the game version it was saved
on alone, about 2 GB for each game version no server needs otherwise. That copy has to be on the
host: a game version already pruned does not come back, and Valmin has no copy of the game an
adopted server came with. The version names the game that stays with it only when there is a copy.

An administrator can still delete that copy on the **Cache** page (see [Older game
versions](operations.md#older-game-versions)); the version stays without its game.

A kept version cannot be deleted; choose **Stop keeping** first. An automatic one
then counts again, and the next mod or game change can remove it. Deleting the server removes
its kept versions too. Keeping needs the right to manage setups.

Rolling back to a kept version can bring its game back too; tick **Game** for that. An [installation
export](operations.md#move-to-a-new-host) does not carry the games of kept versions.

## Share a server as a template

A template recreates a server's setup on any Valmin panel. Both forms are under
**Share as a template** on the server's **Settings** page, for a member holding
`instance.settings`, `mods.list` and `config.edit`.

**Download template file** saves the launch settings, the mods at their installed
versions and, whole, every config file changed in the panel's config editor or by a setup
restore, in `BepInEx/config` and its subfolders. A file still as the panel first found it, or as
the newest mod install wrote it, is left out, since the mods create it again. The file carries
no password and no world. A mod's config can hold a key or a webhook, so read the file before
you share it. Neither the file nor the code carries the RCON plugin's file or server-root files.
A changed file they leave out, such as one changed only outside the panel or one over 1 MiB, is
listed under _changed config files are not included_ with the reason. A template file holding a
YAML, JSON or text file, or a file in a subfolder, needs a panel that reads such files. If the
changed files are more than a panel imports, over 200 files or about 8 MiB, the download says so
instead.

A template code is a short text that recreates the server's mod setup. Choose **Create
template code**, then **Copy code**. Codes start with `valmin1:`.

The code carries launch and backup settings, enabled mods pinned to their versions and
registries, and the settings changed in the panel's config editor, measured against the file as
the panel first found it or as the newest mod install wrote it. Dependencies, including a
modpack's members, are left out and added again on import. The code excludes the password, the
world, disabled mods, mods installed outside Valmin, and changes made to config files outside
the panel. The summary under the code lists what was left out.

Under the code, each config file with changed settings is listed with those settings. A code
carries only the `.cfg` files directly in `BepInEx/config`; share a template file for changes to
other config files. A
setting whose name looks like a password, a token, a key or a webhook is marked **left out**:
the code skips it unless you turn on **Include secret settings** for its file. A setting
the code carries is marked **looks secret** when its name or value looks like one, such as a
URL or a bot token, and a warning names its file. Anyone with the code can read these values.
Turn off **Include** for a file to leave the whole file out of the code; keep secrets in only
when the code goes to your own panels or people you trust.

### Use a template

Choose **New from template** on the server list. **Shared templates** lists the
templates in the [Valmin presets](https://github.com/valminhq/valmin-presets)
repository. Filter them by name or description, then choose **Use** to check one.

The panel downloads the repository as an archive from GitHub and keeps it for an hour,
or until you choose **Refresh**. An unchanged repository is not downloaded again. If
the download fails, the page shows the error and keeps the last templates it read. A
template file that the panel cannot read is listed under the templates with the reason.

You can also choose the file under **Template file**, or paste a code under **Or paste
a code** and choose **Check code**. The code can be a template code from another panel or a
profile code from r2modman or Gale; the panel downloads a profile from Thunderstore, then
Hexium. A profile creates a server named after it, with its enabled mods and the settings
in its config files, apart from `BepInEx.cfg`; disabled mods are left out. Mods that only run on a player's computer
are installed on the server too, so check the list in the preview.
The preview lists the server settings, the pinned mods and the config files. For a code,
each config file is shown with the settings it changes, and a setting that looks like a
token or a webhook is marked **looks secret**. A mod no longer in the catalogue is marked,
and problems that block the template are listed at the top. Choose a panel name and password, check **Backups**, then choose **Create server**.
**Backups** works as on the [new server form](#back-up-the-new-server), but starts from the
template's own retention and **Back up on restarts and automatic stops**; a profile code, which
carries neither, starts from 7 and on. Turned off, the server keeps the template's settings and
gets no schedule. The name starts as the template's, with a number added when a server already has it. When setup finishes, the panel opens the new server.

Valmin downloads the game, installs each pinned mod in turn, then writes the
configuration. A code's settings are applied over the config files the mods create; a
file's config files are written as they are.

### Publish a template

A template repository holds one directory per template under `templates/`. Each
directory has a `template.yaml` and, optionally, a `README.md` for readers. The
panel reads only `template.yaml`:

```yaml
name: Vanilla QoL
description: |
  Vanilla progression with less inventory juggling.
code: valmin1:...
```

`name` and `code` are required, and `description` is optional. The directory name is
the template's id: lowercase letters, digits and dashes. To add a template to Valmin
presets, create its code under **Share as a template**, add the directory, and open
a pull request.

## Share access

Administrators manage accounts under **Users** and **Invites**, both in the header's
**Administration** menu. A member needs a grant on a server before they can access it.

### Roles and permissions

A panel account is a **Member** or an **Administrator**. An administrator reaches every
server and manages servers, users, access, settings, schedules and the audit log. A
member uses only the servers they are given access to.

On each server, a member's grant has a base access and optional extra capabilities:

| Base access  | Allows                                                                                                                         |
| ------------ | ------------------------------------------------------------------------------------------------------------------------------ |
| **Viewer**   | See the server, its console, resource use, backups, mods and configuration, with passwords, tokens and webhooks hidden.        |
| **Operator** | Everything a viewer can, plus start, stop, restart, make and download backups, manage player lists, and send console commands. |

| Extra capability       | Allows                                                                                            |
| ---------------------- | ------------------------------------------------------------------------------------------------- |
| `mods.manage`          | Install, update and remove mods (third-party code), and roll mods and configs back to a setup.    |
| `config.edit`          | Change mod settings, see the credentials they hold, and share or compare the server's setup.      |
| `config.raw`           | Write mod configuration files as raw text, and everything `config.edit` allows.                   |
| `backups.restore`      | Replace the live world from a backup, delete or keep backups, and set how many are kept.          |
| `world.import`         | Upload a world, replace the live one, and keep a new world the server started by itself.          |
| `instance.settings`    | Change the server name, password, discovery, crossplay and world rules.                           |
| `notifications.manage` | Add this server's own channels and choose what the panel posts about it, also to shared channels. |

Some actions are for administrators only and cannot be granted: creating, cloning,
recovering and deleting servers, resource limits, game updates, saving, deleting and fully
restoring setups, world tools, schedules that cover the whole panel, users, invites, access,
panel settings and the audit log.

### Create a user

On **Users**, enter a username and choose a panel role. Two lines beside the role
choice say what each role can do. Existing users are listed in a table below: name, last
sign-in, panel role, server access, and icon buttons to give server access, reset the
password, disable or enable sign-in, and delete the account. The owner's role shows as
text and cannot be changed, and their row has no disable or delete button.

Valmin generates the password and shows it once. After you create a member, that panel
also lists every server as a link to its **Panel access** page with the new person
already chosen, or says that no servers exist yet. After you create an administrator, it
says administrators reach every server and need no server access. Resetting a password
shows only the new password. Only the owner, the account created at first-run setup, can
reset the owner's password.

A password you generate or reset is chosen by you, not by the account's owner, so that
person is sent to **Change password** after signing in with it and has to choose their own
before the panel opens anything else. Once they have, the panel opens the server list. The
panel's pages enforce this; the API does not refuse other requests for it. An account created
from an invite, one recovered from the command line, and a member signed in by a
[trusted proxy](#sign-in-with-single-sign-on) are not asked.

**Give server access** (the server icon) on a member opens one list of the servers, where
you choose **No access**, **Viewer** or **Operator** on each and save them together. Extra
capabilities a server already gives that member stay as they are; set those on the
server's **Panel access** page. A server whose grant has expired shows **No access**, and
giving access there replaces the expired grant with a new one without extra capabilities.

Making someone an administrator, disabling their sign-in and resetting their password each
ask you to confirm first, and each ends that account's sessions. Changing an administrator
back to a member, and enabling sign-in again, apply at once.

Usernames are case-sensitive, so `Alex` and `alex` are different accounts. The audit log
records the account itself, not only its name.

### Invite someone

Instead of creating the account yourself, open **Invites** to create a single-use link
with which someone chooses their own username and password. Tick each server under
**Server access**, or none for a member with an empty dashboard, then the base access and any
extra capabilities, which apply on every server ticked, and choose **Create invite**. The
form is the same as on a server's **Panel access** page, with the effective access beneath.

The link and its code are shown once. Copy one and send it to the person. An invite
expires after seven days by default; the expiry is shown when it is created. The
person opens the link, chooses a username and a password of at least eight characters,
and is signed in.

**Invite history** lists every invite with who issued it, the access it gives, and
whether it is pending, redeemed, revoked or expired, with a filter for each. **Revoke invite** cancels a
pending one after you confirm.

### Sign in with single sign-on

When the operator has set up [reverse proxy sign-in](configuration.md#sign-in-through-a-reverse-proxy),
a member who is signed in to the group's SSO gateway opens the panel already signed in,
with no password prompt. Every account's panel username, administrators included, must
match its SSO username exactly. Create the account on **Users** with that name; someone
redeeming an invite has to type their exact SSO username themselves. Administrators always
sign in with their password, under that same name.

### See which servers a user reaches

The **Server access** column lists a member's servers with the base role of each grant,
for example `Alpha (Operator), Beta (Viewer)`. An administrator reads **Every server
(administrator)**, and a member with no access reads **None yet**. Each server name links to
that server's **Panel access** page with the person already chosen. An expired grant does
not count as access.

The page reads every server's grants, in parallel, when it opens and again after each
change, and only administrators can read them. If one server's grants cannot be read,
the other servers still show, with a note naming the one that failed. If the server list
cannot be loaded, the note reads **Server access could not be loaded.** and members' server
access is left empty.

### Give access on a server

Use the server's **Panel access** page to assign a role and extra permissions.
**People with access** is a table of explicit grants, one row per person:

- **Base access**, **Viewer** or **Operator**.
- One column per extra capability, ticked when the person holds it. A capability another
  one includes, such as form editing under raw editing, shows ticked and can't be unticked
  on its own.
- **Save**, and **Revoke access** (the bin).

Under the table, each base access is described in one sentence and each extra capability
with what it risks. While a row differs from what is saved, the line under the person's
name reads **Unsaved changes** and **Save** is enabled. If someone else changed or removed a
grant after you opened the page, saving it shows a conflict notice under the row with
**Overwrite saved access**. A refused revoke offers **Revoke anyway** instead, and a grant
someone else already revoked just leaves the table. Saving, overwriting, revoking, or
adding one person leaves everyone else's unsaved edits alone. Only opening the page,
switching to another server, and **Discard all access edits** in a conflict notice reset
every grant.

**Give access** offers the members who have no grant on this server, with a base access,
the extra capabilities with their risks, and the effective access of both together. A link from **Users**, which adds
`?user=` and the person's id to the page address, opens the page with that person
already chosen, provided they are a member with no grant here. Otherwise the parameter
is ignored and the first available person is chosen.

Administrators are not in the picker. They appear under **Administrators**, a read-only
list of enabled administrators, which says they can use every server without a grant.
Disabled administrators are not listed. A grant that still exists for someone who is now
an administrator stays under **People with access**, with a note under the name that it
changes nothing.

## Your account

### Change your password

Open the account menu, named after your username in the header, and choose **Change
password**. Enter your current password, the new one, and the new one again. The
browser checks that the last two match before it sends anything, and the new password
needs at least eight characters. The page is `/account/password`.

The account you are using stays signed in. Every other place the account is signed in,
in other browsers or on other devices, is signed out. Attempts are limited to five a
minute, whether or not the current password was right. An administrator resetting your
password from **Users** signs you out everywhere, including this browser. If you cannot
sign in at all, see [reset an account password](troubleshooting.md#reset-an-account-password).

### See where you are signed in

Open the account menu and choose **Signed-in devices**. The page lists each browser or
device signed in to your account, with its address, its browser as it reported itself, when
it was last active and when it signed in. This browser is marked. Choose **Sign out** on
another and confirm: it stops being signed in at once and has to sign in again. By default a session
lasts up to 30 days, and ends after a day without use. The page is `/account/sessions`.

### Set your time zone and time format

Open the account menu and choose **Date and time**. Pick a zone from the list, such as
`Europe/Berlin`, and save. The panel then shows times in that zone, and new schedules run
in it. Existing schedules keep their zone until you move them on
[Maintenance](operations.md#schedule-maintenance). The page is
`/account/date-time`.

Under the zone, **Clock** chooses a 24-hour or 12-hour clock and **Date** chooses day, month,
year (`31/12/2026`), month, day, year (`12/31/2026`) or year, month, day (`2026-12-31`).
Save them with **Save format**. Each one left on **Follow my browser** uses your browser's
language settings.

The zone and format are saved on your account, so they apply in every browser. Until you
choose one, the panel uses the zone your browser reports. Browsers with fingerprinting
protection, such as Firefox with resist fingerprinting, LibreWolf or Tor Browser, report
`Atlantic/Reykjavik` or `UTC` instead of your real zone; set it here to get local times.
**Follow my browser** clears the choice.

Schedules follow daylight saving: one set to 04:00 in `Europe/Berlin` runs at 04:00 Berlin
time all year. On the days the clocks change it still runs once: a time in the skipped hour runs
when the clocks jump, and a time in the repeated hour runs the first time the clock reaches it.
The schedule editor says so when the chosen time falls in such an hour, which is 02:00 to 03:00
in most of Europe.

### Choose light or dark

The theme button in the header, beside the **Administration** menu, steps through
**System**, which follows your device, **Light** and **Dark**. The choice is kept in the
browser, so each browser has its own.

## Read the audit log

Administrators open **Audit log** in the header's **Administration** menu. Each entry says who
did what to which server. One still in progress, failed or cancelled is marked so; a completed
one is not. Expand
an entry to see the exact changes (old and new value of each setting or config key), the job
behind it, and the IP address. Secret values, such as the game password, are recorded as
changed but never shown.

Filter by action, actor, server and date range. The filters are kept in the page address, so a
filtered view can be bookmarked or shared, and **Export CSV** downloads every entry that
matches. If the panel cannot read the whole log, the download fails rather than stopping
short. Names shown are those from when the action happened, and users and servers you have
since deleted stay in the filters. Scheduled runs are not entered, since nobody requested them;
they appear in the server's [operations](#operations). **View in the audit log** on that list
opens this page filtered to the server.

## Get notified

Valmin posts to **channels**: Discord or generic JSON webhooks, or a Discord channel the
panel's [Discord bot](#use-the-discord-bot) posts in. A **rule** says which event to post, to
which channels, and how the message reads.

A channel is either **shared** or belongs to one server. Shared channels are managed by
administrators under **Notifications** in the header's **Administration** menu, and every
server's rules can post to them. A server's own channels are managed on its
**Notifications** tab, and only that server's rules can post to them.

Rules follow the same split. **Rules for every server**, on the Administration page, post
about any server, including servers added later, and about the host. A server's own rules,
on its tab, post only about that server. The Administration page also lists each server with
its number of rules and own channels; select one to open its tab.

The tab appears for administrators and for members granted `notifications.manage` on that
server. Such a member can add the server's own channels and rules and post to the shared
channels, but cannot change the shared channels or the rules for every server: those are
listed on the tab read-only, the shared channels marked **shared** and the rules under **Rules
for every server, which also post about this one**, with no switch; a paused one is marked
**paused**.

### Add a channel

Under **Channels**, enter a name, choose the receiver and paste the webhook URL, then select
**Add channel** and **Send test notification**. Once the page has a channel, the form is
folded under **Add a channel**; open it to add another. **Add rule** stays unavailable until
the page has a channel to post to. A Discord webhook URL is a password: the
panel stores it encrypted and never shows it again. It must be an `https://` address on the
public internet. Names are unique among the shared channels and among each server's own.

**Post the usual alerts here**, on while the page has no channel of its own yet, adds a rule for
each of **Stopped unexpectedly**, **World not loaded**, **Backup failed**, **Mods failed to load**, **Backup needs a
look** and **Save overdue**, plus **Low disk** and **New game build** on the Administration page, posting to the new
channel. Turn it off to add a channel with no rules.

To post through the Discord bot instead of a webhook, choose **Discord bot** as the receiver
and paste the channel's ID: in Discord, turn on **Developer Mode**, then right-click the
channel and choose **Copy Channel ID**. The bot needs **View Channel**, **Send Messages** and
**Embed Links** in that channel; a send it is refused says so in the delivery history. The
receiver is offered on the Administration page once the bot has a token, because a bot
channel is always shared: the bot posts wherever it is told, so only administrators choose
where. A bot channel uses the same rules, message styles, quiet hours, test and pause switch
as a webhook, and **Resolved** edits the alert's message the same way. While the bot is turned
off or removed, its channels receive nothing and each delivery fails with that reason.

A channel that posts in the same Discord channel as another is marked **Posts in the same
Discord channel as …**, and the rule editor warns when a rule names both, because each
message would arrive there twice. Bot channels name their Discord channel; a Discord webhook's
is known from its first message, so send a test after adding one. Keep one of the two, or
pause the other.

A channel posts only what rules send it; a channel no enabled rule names says **No rule posts
here yet**. While a page has no rules, **Add starter rules** under **Rules** adds the same
rules, each posting to all of the page's own channels: the shared channels on
the Administration page, the server's own channels on its tab. A channel that had **Also post
built-in alerts** on in an older release was given a **Stopped unexpectedly** and a
**Backup failed** rule, and a shared one also **New game build**, when the panel was upgraded.
Each rule sends its own message, so a channel that a **Job failed**, **Update available**,
**Crash loop** or **Server error** rule also posts to can get two messages about one
incident: pause whichever you don't want.

The switch on the right pauses a channel. A paused channel receives nothing, including
messages that were still waiting to be sent when you paused it. Deleting a channel removes
it from every rule.

### Add a rule

Select **Add rule** and choose the event:

| Group                  | Event                                 | Sent when                                                                                                                                                                                              |
| ---------------------- | ------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Server status          | **Server started**                    | Valmin started or restarted a server and its world loaded.                                                                                                                                             |
| Server status          | **Server stopped**                    | Valmin stopped a server: by hand, by auto-stop or for a power cut.                                                                                                                                     |
| Server status          | **Stopped unexpectedly**              | A server stopped or restarted on its own: a crash, running out of memory or a host reboot. Also a server the [watchdog](operations.md#restart-a-hung-server) found hung.                               |
| Server status          | **Backup failed**                     | A backup failed. Sent for every failure, unlike **Job failed**, which covers every job and posts once until the job succeeds.                                                                          |
| Server status          | **Server updated**                    | A game update installed a new build, or applying tested updates updated mods.                                                                                                                          |
| Server status          | **New game build**                    | Steam published a game build the panel has not seen before. Sent once per build, unlike **Update available**, which posts for each server that is behind. Administration page only.                    |
| Server status          | **Power cut soon**                    | A planned power cut is close: players are being warned. Administration page only.                                                                                                                      |
| Server status          | **Sign-ins blocked**                  | An account had too many failed sign-ins from anywhere and the panel is refusing it for a short while. At most once an hour per account, and only for an account that exists. Administration page only. |
| Problems               | **Crash loop**                        | A server is crashing repeatedly.                                                                                                                                                                       |
| Problems               | **Server error**                      | A server is in an error state and needs a check.                                                                                                                                                       |
| Problems               | **Unclean stop**                      | A server stopped before its world finished saving.                                                                                                                                                     |
| Problems               | **World not loaded**                  | The server started a new, empty world [instead of its saved one](operations.md#notice-a-world-that-was-not-loaded).                                                                                    |
| Problems               | **Save overdue**                      | A running server has [stopped saving its world](operations.md#notice-a-world-that-is-not-saved).                                                                                                       |
| Problems               | **Job failed**                        | A job failed and nothing has retried it.                                                                                                                                                               |
| Problems               | **Job stuck**                         | A job has been running unusually long.                                                                                                                                                                 |
| Problems               | **Backup needs a look**               | The [world check](operations.md#world-check) flagged a backup, and no later one has cleared it.                                                                                                        |
| Problems               | **Mods failed to load**               | The server's last start could not load some of its mods.                                                                                                                                               |
| Maintenance            | **Update available**                  | A new game build is available.                                                                                                                                                                         |
| Maintenance            | **Restart required**                  | A change is waiting for a restart.                                                                                                                                                                     |
| Maintenance            | **Backups stale**                     | Scheduled backups are neither producing archives nor finding the world unchanged since one.                                                                                                            |
| Maintenance            | **Mod updates**                       | Newer versions of a server's mods are available. Only checked while such a rule exists.                                                                                                                |
| Maintenance            | **Update test finished**              | An [update test on a copy](#test-an-update-on-a-copy) ended: how its mods loaded, and whether the updates are being applied.                                                                           |
| Maintenance            | **Low disk**                          | The host is running out of disk space. Administration page only.                                                                                                                                       |
| Players, Bosses, Raids | [Game events](#game-events-valmineye) | What happens in the game, reported by ValminEye.                                                                                                                                                       |

Then set up the rule:

- **Post to**: the channels. With only one channel, it is ticked for you. On a server's tab,
  shared channels are marked **shared**.
- **Thresholds**, for three events: a crash loop is a number of stops within some minutes (3
  in 30 by default), a stuck job has run longer than some minutes (60), and stale backups have
  missed a number of the schedule's runs, above 1 (2), counted on the schedule's own days. Leave a field empty to use
  the default.
- **Message**, filled with the default, beside a preview of the Discord post. A name in
  braces, such as `{world}`, is replaced by that value of the event, and the buttons under the
  box insert one where the cursor is. Every message can use `{server}` (the server's name in
  Valmin) and `{event}` (the headline, such as **The server keeps crashing**). A line whose
  every name has no value, such as a join code on a server without crossplay, is left out.
  `**bold**` works as in Discord. **Use the default** puts the default message back. A message
  is at most 1000 characters.
- **Timezone for times in the message**, for events that show a time. Left empty, times are
  in UTC.
- [Message style](#message-style) and [Quiet hours](#quiet-hours).

**Send test** posts the message to each ticked channel now, filled with the preview's sample
values, as a test notification, so you can see it in Discord before saving. Each person can
send five test messages a minute, counting both rule and channel tests. **Add rule**
saves it. Closing the dialog by clicking outside it or pressing Escape keeps your changes
open; **Cancel** discards them.

Add as many rules as you like, including several for the same event: for example, a short
**Player joined** line to one channel and a styled card to another. A channel named by two
rules for the same event gets one message.

Each rule in the list shows where it posts and its settings in brief. Its switch pauses it;
nothing is deleted. **Deliveries** (the clock) shows what it has sent in the last 30 days,
**Duplicate** (the copy icon) opens a copy to save as a new rule, the pencil edits it, and
the bin deletes it.

A problem or maintenance event is sent when it starts. When it clears, Valmin edits that same
Discord message: it turns green and its title reads **Resolved after 23 minutes: …**. If the
first message never arrived, or was deleted in Discord, the resolution is posted as a new
message instead. Server status events are sent each time they happen.

**Server started** waits until the server has loaded its world and, on crossplay, reports
its join code, so players can join as soon as it arrives (after 15 minutes without a code,
it is sent anyway). A code the server logged without an address is sent with a note that it may
not work. A server that stops before then is not reported as started. **Server
stopped** says why: who stopped it, **No players for N minutes**, or **Planned power cut**.
A server that stops on its own, or that Docker restarted without Valmin, is reported as
stopped unexpectedly instead.

**Stopped unexpectedly** and **Server error** name the cause Valmin saw. When the kernel
stopped the server for running out of memory, they say so and advise raising the server's
memory limit in its settings, or freeing memory on the host for a server without a limit.

**Mods failed to load** is checked right after each start, and every five minutes,
from the server's BepInEx log. It names the mods and the loader's reason for the first one,
and clears on the next start that loads them all. **Mod updates** is sent once when updates
appear and clears once they are applied; it does not show on the server card. **Server
updated** reports the new game build after a game update. Applying tested updates that also
change the game build sends the build and the updated mods as two messages.

**Recent deliveries**, at the bottom of both pages, is a table of every message, newest
first: its event, channel, server on the admin page, status, number of attempts, and when it
was created and last updated. A failed one shows the error under its row. It can be filtered
by channel and status. On a server's tab it lists only messages about that
server.

### Message style

**Message style** sets how a message looks in Discord:

- **One line**: a card titled with the server and the event, `Midgard · Player left`, with
  your message below.
- **Message only**: a card with just your message.
- **Plain text**: your message as an ordinary chat line, without a card. Add `{server}` or
  `{event}` to the message if readers need them.

For a card, **Link to the server** makes the title a link to the server's page in Valmin
(when `server.external_url` is set), **Show the time** adds the time under the card, and
**Own colour** replaces the event's colour on the card's edge.

### Quiet hours

Turn on **Quiet hours** to hold a rule's messages during a daily window in a chosen
timezone. The window may cross midnight. Alerts still open when quiet hours end are sent
then; one that opens and clears inside the window is not sent. Server status events are not
sent during quiet hours at all.

### Game events (ValminEye)

[ValminEye](https://github.com/valminhq/valmin-eye) is a server plugin that reports what
happens inside the game: who joined and left, boss fights, the first time each boss is
defeated, and raids. It opens no port, and players need nothing on their side.

Game events are rules like any other: add one on a server's **Notifications** tab for that
server, or on the Administration page for every server. Once a server has a game event rule,
its tab says whether the server has ValminEye. **Install ValminEye** opens the server's mod
search for it; restart the server afterwards. Once it is installed, **Plugin settings** opens
its config, `io.valmin.eye.cfg`, where each event and each optional field can be turned off.

| Group   | Event             | Posted when                                                | Fields                                                          |
| ------- | ----------------- | ---------------------------------------------------------- | --------------------------------------------------------------- |
| Players | **Player joined** | A player's character enters the world.                     | `player`, `id`                                                  |
| Players | **Player left**   | A player quits, loses connection, or is kicked.            | `player`, `id`                                                  |
| Bosses  | **Fight started** | A boss notices players. By default only undefeated bosses. | `boss`, `key`, `first`, `day`, `players`                        |
| Bosses  | **Fight ended**   | The fight ends: `kill`, `wipe` or `gone`.                  | `boss`, `key`, `first`, `outcome`, `day`, `duration`, `players` |
| Bosses  | **First defeat**  | A boss is defeated for the first time in this world.       | `boss`, `key`, `day`, `duration`, `wipes`, `players`            |
| Raids   | **Raid started**  | A raid begins near players.                                | `name`, `raid`, `players`                                       |
| Raids   | **Raid ended**    | The raid is over.                                          | `name`, `raid`, `players`                                       |

`{players}` lists the players as `Alex (2 deaths), Bo`, and `duration` is in seconds. A field
the plugin's config turns off is left empty. Formatting characters in a field, such as `*` or
`[`, are shown as written, so a player's name cannot add bold text or a link to the post. A
player's joins and leaves on one server are posted at most once a minute, so a player stuck
in a reconnect loop does not flood the channel.

## Use the Discord bot

The Discord bot lets people check, join and start servers from Discord with `/status`,
`/join` and `/start`. Everyone in a linked channel can use these commands, so link only
the servers you are happy for them to see and start. Bot admins can also restart, stop,
back up and update the linked servers, and plan
[power cuts](operations.md#stop-every-server-before-a-power-cut) with `/shutdown`.

1. In the Discord Developer Portal, create an application, add a bot, and copy
   its token. Turn off **Public Bot** so only you can invite it.
2. Open **Discord bot** in the header's **Administration** menu, paste the token,
   turn on **Run the bot**, and select **Save Discord settings**.
3. Once the page shows **Connected**, use **Invite the bot to a Discord server**. The invite
   asks for **View Channel**, **Send Messages** and **Embed Links**, which a
   [bot channel](#add-a-channel) needs. For a bot invited before it asked for them, grant
   them on the channel or invite it again.
4. Turn on **Developer Mode** in Discord's advanced settings, then right-click
   your Discord server (and a channel, if you want only that channel) and copy
   its ID. Under **Links**, select **Add link**, paste the IDs, tick the
   servers, and save.

Add one link per Discord server or channel; each sees only its own servers. A
channel's own link wins over its Discord server's, and a thread follows its
channel. Turn off **Allow /start** on a link to make it status-only. When the
last link to a Discord server is removed, the bot takes its commands out of that
server the next time it connects.

`/status` lists each linked server as online with its player count, starting,
stopping or offline. A running crossplay server's line adds its join code. A list too
long for one Discord message ends with how many servers it left out.

`/join` says how to join each linked server, or the one you pick: a crossplay server's
join code once the server has logged it, otherwise the [join address](#connections) with its
Steam link, and the profile code while the server's player mods still match it. It is
what the overview's join card shows, without the password. A server with no join address
says so.

`/start` starts a stopped server; with several linked
servers, pick one from the suggestions. The reply changes to say when the server
is online, or that it failed; the reason stays under Operations on the server's overview in the panel. Together with
[auto-stop](operations.md#stop-a-server-when-nobody-plays), players can start
an empty server themselves when they want to play.

The bot connects out to Discord, so nothing new listens on the host and no port needs
to be opened.

### Bot admins

Under **Bot admins**, list the Discord users or roles who may use the admin commands, one
ID per line: right-click a member or a role and copy its ID. Choose the time zone the
times they type are read in, then save.

The server commands act on the servers linked to the channel, whether or not the link
allows `/start`. With several linked servers, pick one from the suggestions.

- `/restart` restarts a running server and `/stop` stops it. Players are first told in game
  that the server restarts or stops when all of them have left, or in 5 minutes at the
  latest, and the command waits for that; `wait` sets the minutes, from 0 to 60. The warning
  needs an RCON mod on the server; without one the wait still applies. With `wait:0` the
  server restarts or stops at once. The wait shows under Operations in the panel, where you can
  cancel it.
- `/backup` backs up the server's world. A stopped server is backed up at once, unless its save
  folder holds nothing but its player lists, as before its first start, when the bot says it has
  no world. A running
  server stops for the backup and starts again, so players are warned and waited for first,
  as with `/restart`, and `wait` works the same way.
- `/update test` tries updates on a copy of the server, as
  [Test an update on a copy](#test-an-update-on-a-copy) does. `what` chooses the game, the
  mods or both (the default). With `apply:True`, the updates are applied when every mod
  loaded and nobody is on the server. Once the test ends, the reply says what the copy runs
  that is newer (the game build and how many mods), whether every mod loaded, which did not or why the test
  needs a look, and when nothing is newer, that the copy can be discarded.
- `/update apply` installs what the copy runs on the server, the same as **Apply to the
  server**. When the test did not pass, the reply says what it found.
- `/update discard` deletes the copy with its world and backups, stopping it first if it
  runs.

A reply follows its job for 14 minutes, the longest Discord lets it be edited. A job that runs
longer finishes in the panel, where Operations on the server's overview and
[notifications](#get-notified) report it. To keep admins informed in Discord, have the bot
post notifications in a private admin channel: add it as a **Discord bot** channel under
**Notifications** and a rule for the events you want, such as failed jobs, alerts or
**Update test finished**.

- `/shutdown add time:14:00` plans a power cut at the next 14:00, or give a date as
  `2026-10-09 14:00`. Every server on the panel stops before it, not only the linked ones.
- `/shutdown list` lists the planned power cuts in each reader's own time zone.
- `/shutdown cancel` cancels one; pick it from the suggestions.

Anyone else who tries an admin command is refused. A role ID lets every member of that role
update and stop the linked servers and plan a power cut for every server, so whoever can
assign roles in the Discord server decides who that is. List user IDs instead when that is
too broad. The audit log records what an admin does by `Discord: <name> (<user id>)`: a power
cut as `shutdowns.create` or `shutdowns.delete`, and a server command under the same action as
in the panel, such as `instances.restart` or `instances.update_test.apply`.
