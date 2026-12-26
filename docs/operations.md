# Back up, restore, and upgrade

[Documentation](README.md) / Back up, restore, and upgrade

## Back up or restore a world

Open **Backups** on a server. Two buttons make a backup now:

- **Stop and back up** makes a consistent archive. Valmin stops a running server,
  waits for the world save to finish, makes the archive, and starts the server again.
  The server is offline for the whole backup, so on a running server the button asks first,
  as **Stop** does, and can [wait for the players to leave](usage.md#start-stop-and-restart)
  before it stops the server. A server that was already stopped stays stopped.
- **Back up without stopping** is best-effort: an active save can produce an
  incomplete archive that may not restore. Use it only when you cannot allow downtime.

A stopped server with no world on disk, such as a new server that has never started, has
nothing to back up. Both buttons say so instead of starting a backup.

Each archive in the history shows when it was made, the world when it is not the server's
current one, whether it is **Consistent** or **Best-effort** (amber: it may not restore), why
it was made (manual, scheduled, pre update, pre restore or pre import), and its size. An
archive that retention will remove at the next prune is marked **Pending deletion**, and one a
mod history version keeps is marked **Kept with a version**; for those who may see the mod
history it links to the version, or to Mod history when several keep it. Which mods the world
was played with is told when you restore it.
Below the time is the game the world was last played with and the version of its save format, such
as **Valheim 1.0.32 (world 42)**. A game opens worlds up to its own world version; an older game
starts a new, empty world instead, so **Restore** is not available for a backup whose world the
installed game cannot open, and the row says so. A row shows only what Valmin knows: for a backup made by an
earlier release, Valmin reads the world version from the archive in the background after it starts.
Below the archive size is the size of the world inside it, and an archive whose world needs
a look carries a **Needs a look** box. Under **Consistent** or **Best-effort**, every other row
says **Checked** or **Not checked** with the reason (see [World check](#world-check)). Each row has
**Restore**, then icon buttons for the rest, each named on hover and to a screen reader.
**Download** saves an archive to your computer, and **Delete** (the bin) removes it after you
type the server's name; a backup a mod history version keeps says so on its row, and its
**Delete** stays unavailable while any version keeps it. A backup a job took before changing the server
cannot be deleted until that job has ended. The pin, **Keep**, holds on to a backup
you choose ([backup settings](#backup-settings)). While an
[off-host destination](remote-backups.md) is configured and enabled, **Upload now** sends an
existing archive to it. Downloading needs operator access; deleting needs
`backups.restore`.

Valmin keeps one backup of a world that has not changed. Every backup and snapshot compares
the files it archived, by name and content but not by time, with the server's earlier
backups. When one already holds exactly those files, Valmin keeps it and discards the new
archive: the job says the world is unchanged since that backup, retention removes nothing for
it, and the kept backup shows **World unchanged as of** the time it was found so. This is what
a scheduled backup of a stopped server, a backup after a stop that already backed up, a
snapshot before a mod update with no play since the last backup, or a second restore without
playing in between usually find. Only a consistent backup is kept in place of a new one, and
only by a consistent one: **Back up without stopping** always records its own copy. The
buttons above, schedules and stops keep only an earlier backup made by one of them, never a
snapshot; a snapshot may keep any consistent backup. The earlier backup's
archive is read first, and if it is missing or no longer matches what was recorded, the new
archive is recorded instead. The kept backup
records the mods its world was saved with; when they differ from the server's, restoring it,
or choosing it for a setup rollback, says so. Backups made before Valmin recorded their files
are never matched.

When the freshest backup, counting one found still holding the world, is consistent and heads
the history, its row says everything. Otherwise **Newest backup** and **Newest consistent
backup** above the buttons give the time, age and world check of each, so you can see what you could rely on. A backup found still holding the world counts from that moment and
says when. When none of the loaded backups is consistent, an amber warning says so. While older
backups remain unloaded it reads **None among the backups loaded so far**, so use **Load older
backups** to look further.

The history lists the most recent archives. Use **Load older backups** below it to
reach the rest of what retention has kept.

### Backup settings

The **Backups** section of the server's **Settings** sets retention: how many **consistent** and how
many **best-effort** backups to keep. A server created with **Back up automatically** on
keeps 7 consistent backups and backs up on restarts and automatic stops; one created without
it keeps 2, and a server made from a template keeps the template's counts unless the form
changed them. The two counts are separate, so a run of
best-effort copies never pushes out your consistent ones. A count of `0` keeps all
backups of that type.

Besides those counts, retention keeps one consistent backup for each of the last **7** days and
each of the last **4** weeks that have one, on every server unless you change **Days to keep** and
**Weeks to keep**; `0` turns either off. The newest backup of a day or a week stands for it, days
and weeks are counted in UTC, and a week starts on Monday. The current day and week do not use up
one of the numbers. A backup that needs a look never stands for a day or a week, so a damaged
world cannot push out the good backups of the days before it. With the default settings this
reaches back three to four weeks and holds 11 to 16 consistent backups, depending on how often you
back up, so allow for their size on the disk.

To keep one backup for as long as you like, choose the pin (**Keep**) on its row; this needs
`backups.restore`. A backup marked **Kept** is outside every count, retention never removes it,
and it cannot be deleted until you choose **Stop keeping**. Only the archive on this host is
kept: [off-host copies](remote-backups.md) follow their own counts.

Snapshots taken before a restore, import, or update have their own
limit, equal to the consistent count. A snapshot an automatic setup links (see
[Recover a saved setup](#recover-a-saved-setup)) is kept outside these counts until the setup
is removed. Older backups are deleted after the next backup that writes a new archive, or the
scheduled cleanup; the backup's progress line says how many retention removed, and its log
names them. The scheduled cleanup skips a server that has a job running, until its next run.
Retention counts a backup kept in place of a new one as made when it was last
found still holding the world. Before you take a backup by hand, the page says what retention
would remove if the world has changed, and **Stop and back up** repeats it in its
confirmation. A restore, import or reset
over a save directory with no files in it takes no snapshot, since there is nothing to keep.

**Back up on restarts and automatic stops** makes a consistent backup after the stop of every
restart, every [auto-stop](#stop-a-server-when-nobody-plays) and every stop a schedule runs,
including the stop step of a schedule's chain. A restart waits for the backup between the stop
and the start, so large worlds add a few minutes of downtime; an automatic stop finishes once the
backup is written, so its notification arrives after the backup. A stop you make by hand, a
planned power cut and the stops of an update test never back up. If the stop did not confirm the
world save, the data root is below the [free-space floor](configuration.md#daemon-settings), or the world does not fit
beside what other tasks still write, no archive is taken and the operation says so; the stop itself always goes ahead, and so does one whose finished
backup cannot be added to the backup list, which removes the file. If Valmin is killed while one
of these backups is being written, the unfinished file, or a finished one that never reached the
backup list, is removed when Valmin next starts. A schedule that stops the server and
then runs its own Back up step keeps one backup: the step finds the world unchanged since the
stop's.

To back up on a schedule, see [Schedule maintenance](#schedule-maintenance). To keep
copies off the host, see [off-host copies](remote-backups.md) or download archives to
another machine.

### World check

A world is usually lost when the server dies or the disk fills while it is saving, and the
world is left cut short. A schedule then keeps archiving the broken world, and retention would
push the good archives out. To catch this, Valmin opens every backup it makes, apart from
safety copies, and checks the world inside. The result shows on the backup's row:

| Result | Meaning |
|---|---|
| **Checked** | The world's files were read and nothing looked wrong, or you acknowledged the warning. |
| **Needs a look** | Something looked wrong; the box says what. |
| **Not checked** | The world's files were not read, for the reason given: a safety copy, a backup made without a check (a clone's first one, or one older than the check), or a world version this Valmin does not know. |

**Checked** is not a promise that nothing is missing: a check cannot tell that one house is gone.
A check never refuses or deletes a backup. When it finds something it marks the backup, writes
the same to the job log, and raises the **Backup needs a look** alert
([notifications](usage.md#get-notified)). Check the server log around that time, then decide.

What the check looks for:

- **The world shrank to under half** of the newest earlier backup that passed the check. Worlds
  shrink a little between saves; halving is what a cut-short save or a replaced world looks
  like. A zone reset run by a mod outside Valmin (FreshWorld, for example) shrinks the world
  this much too, so expect the flag after one and acknowledge it.
- **The world file is under half of the copy the game kept from its previous save**, for worlds
  in the format before Valheim 1.0 (`<world>.db` against `<world>.db.old`).
- For Valheim 1.0 worlds: the newest save is missing one of its `_main.<n>` files, those files
  disagree on the world version, a chunk the save's index lists is missing, empty or not the
  one indexed, or the compressed world data in `_main.<n>.db2` is cut short or corrupt. These
  checks run for the world versions whose layout has been measured, 41 and 42. A game update that
  brings another version leaves new backups **Not checked** until you run a Valmin that knows it;
  their size is still compared. Backups made before that stay **Not checked**, unless a later
  backup finds the world unchanged and keeps one of them, which then takes the new result.
  A backup made before this result was shown reads **Checked** unless nothing was measured, so
  one of a newer version made back then reads so too.
- **The world is there twice**, as the folder of Valheim 1.0 and later and as the `.db` and `.fwl`
  files of an older game. This happens when an older game was started on a newer world: it does not
  see the folder and starts an empty world beside it. A restore puts both back, and the game opens
  the one with the newer file date, so check which of the two you want. A backup that an earlier
  release already checked keeps its result, even when a later backup finds the same world.

Restoring, importing, updating mods and running a world tool each take a snapshot first, and
the size comparison starts again after a snapshot, even one that kept an earlier backup of the
same world in its place, so these deliberate changes are not flagged. Snapshots themselves are
not checked. An earlier backup a later one found still holding the world counts as the newest
for the comparison and for the alert, from that moment.

For each kind, **consistent** and **best-effort**, retention keeps the newest backup without a
warning and the newest that is **Checked**, even past the counts. They are usually the same one.
So neither a broken world archived every day nor a run of backups nothing could check can push
out the last backup worth restoring. The same applies to [off-host copies](remote-backups.md).

If the world is damaged, restore the newest backup without a warning from before the warnings
began. A later one without a warning may hold the same damage: every mod update takes a safety
copy, and those are not checked.

If the change was intended, choose **Acknowledge** on the flagged backup (needs
`backups.restore`): its warning clears and later backups are compared against it. If it then reads **Checked**, the older backup
is no longer kept past the count.

The alert closes when a later backup without a warning is made, when you acknowledge the flagged
one, or when that one is deleted. A backup that is **Not checked** does not close it for one that
was checked, so the alert can name a backup that is no longer the newest. Retention can still
remove the flagged backup after enough newer ones, which closes the alert too.

### Compare two backups

To see what happened between two backups, choose **Compare two backups** above the backup
list, tick two backups, then choose **Show what happened between them**. The order you pick
them in does not matter. The panel builds the report from what it recorded between the two
backups. It does not open the archives or compare the world files, so it cannot say what was
built, explored or destroyed.

- **World**: the change in world size between the two backups, how many other backups were
  taken in between, and any [world check](#world-check) warning the newer backup has that
  the older did not.
- **Players** (needs `stats.read`): the peak player count, player-hours, how long at least
  one player was online, and how much of the period the panel observed, or that no player
  counts were observed in the period. Player counts are
  kept for 30 days, so for an older period this section says it is not covered.
- **Operations**: every job that finished on the server in the period, or started and is
  still running, such as starts, stops, restarts, mod changes, game updates and restores,
  with who started it and how it ended. An operation that ran others, such as a rollback, holds all
  of them as its steps, also one that ran before the period. A restore, import, world deletion or game update
  records the snapshot it took first before it changes anything, so that job is listed in the
  period that starts at its snapshot, not the one that ends there.
  Finished jobs are kept for 30 days by default (`jobs.retention_days`) and at most the
  newest 500 of each kind per server, so an old period, or a long one on a busy server, may
  be incomplete.
- **Other changes** (administrators only): audit log entries for the server that are not
  jobs, such as configuration edits. When the period holds more entries than the dialog
  reads, a link opens the audit log for those days.

### Restore a backup

To restore, stop the server, select an archive, and confirm. Restore
replaces the server's entire `worlds_local` directory and leaves the server stopped.
Restored files keep the dates they had in the backup. Start the server after checking the job
result.

If the replaced files cannot be deleted, the restore still succeeds and its result names the folder to
delete. While `worlds_local.old` is beside `worlds_local`, a restore is refused before the server is
stopped, because it would delete that folder: rename a copy you keep there. If the panel is stopped during a restore, it finishes or undoes
the restore when it starts again and leaves the server in the error state for you to check.

A restore and an import put the backup of the world they replace in the list before they replace
it, and deleting a world does so before it removes anything. The backup is there even if the panel
stops or the power fails in between.

The confirmation is a single click, because the world being replaced is backed up first. Once
the restore finishes, its result offers **Undo**, which opens the restore of that backup.
When the backup is not among the newest, the page loads older ones until it finds it, or says that
the backup is no longer kept. If you have opened a dialog or are filling in a field by then, it only
says that the backup is in the list.
Undo is offered only when the server's own world was there to back up: a save folder holding
only player lists or other worlds is still archived, but that archive cannot be restored.
Importing a world, loading another world, deleting or resetting a world, and running a world
tool work the same way. Deleting a backup or a server, which nothing can undo, and a rollback
that also restores a world, whose Undo would bring back the world but not the mods, still ask
you to type the server's name.

When the archive's world was played with other mods than are installed, the confirmation says so,
and **Start the server again when done** starts off, since the world would start with mods it was
not played with. If a mod history version holds the
archive's mods and you may see the mod history, **Roll back to** that version **with this world
instead** in the confirmation opens the rollback to that version under the archive's row, with the archive chosen under **World**, so the
mods and the world go back together. **Compare first** opens it on **Mod history** to see what
the rollback changes.

To put a world from one server's backup on another server, or from a deleted server's
leftover archive, use [import a world](usage.md#import-a-world) on the target instead.
A restore always replaces the same server's `worlds_local`; an import installs one world
under the target's world name.

An archive holds the server's whole `worlds/` directory except a top-level `cache/`
directory and the game's own rolling saves (`<world>_backup_auto-*` in `worlds_local`):
`worlds_local` with every world in it, and the player lists `adminlist.txt`,
`bannedlist.txt`, and `permittedlist.txt` beside it. A restore unpacks only the
`worlds_local` part and swaps it in by rename, so it replaces every world in that
directory, not only the one the backup was named for. The game's rolling saves already on
disk are moved into the restored directory, so a restore does not delete them. It does not
touch the player lists, mods, configuration, or server files, so the player lists in an
archive are never restored.

A restore needs a stopped server. On a running server, someone who may stop it sees
**Stop and restore** instead: one job that disconnects players, stops the server (which saves the
world), restores the backup and, with **Start the server again when done** left on, starts it
again. The job list shows it as **Stop and restore**, with its stop, restore and start steps
beside it. Nothing starts the server after a failed restore. It first takes a **pre restore**
archive of the current `worlds/` directory,
with the same contents as any other archive and kept apart from your own backups, so the
world you replace can be restored in turn; when a backup already holds that world, such as the
one restored last if nobody played since, that backup is kept in its place. It
cannot be cancelled. If it fails, the server is set to the `error` state and its
overview shows **This server needs a check** until you choose **Check this server**.

## Recover a saved setup

On **Mod history**, under **Save a version now**, save a named setup before changing a server's mods or settings, while it
runs or once it is stopped. Valmin stores the installed package files along with mod versions,
registries, locks, enabled states, client tags, launch and backup settings, and every
file the config editor lists in `BepInEx/config` and its subfolders, YAML, JSON and text
files included, apart from the RCON plugin's file, which holds the console password. A
file the editor leaves out for its limits is not saved, a restore leaves it as it is, and
the setup says so. Each config file is stored once however many setups hold the same
bytes. The saved package files support recovery when a registry or download cache is
unavailable. If a required package cannot be captured, the save job fails without
publishing the setup.

A package kept from the download cache shares the cached file's disk space rather than
copying it, while both are on the same file system, and every setup holding the same
package version shares one copy. Turn off **Keep package files** to save a **Light** setup
instead: it keeps only mods whose installed files differ from their registry download, or
whose registry is turned off, and fetches the rest on restore, from the download cache or else from the registry. A light
setup takes almost no space, but restoring it fails once the cache has lost a version and
the registry no longer lists it; the restore preview reports such a mod. Keep package
files for a setup you must be able to restore offline.

A restore makes the config files match the setup: it writes the saved ones and removes
those the setup does not hold. Each file it replaces or removes is kept in that file's
history first. A setup saved before setups held every config file is marked
**Top-level .cfg only**; restoring it changes only the `.cfg` files directly in
`BepInEx/config` and leaves the rest alone, so load an older version of a YAML or JSON file
from its history if an older mod needs it. A setup saved before mods recorded the config
files they ship lets the next update of those mods keep such files as they are; later
updates follow the mod again.

Before it changes anything, a restore saves the server's current setup as an
**Automatic** one named **Before rolling back**, linked to the pre-update
snapshot the restore takes of the world when it changes mods. Restore that setup to undo the
restore. The restore also [skips the mod versions](usage.md#undo-a-mod-update) it lowers, so no schedule installs
them again.

Every mod change saves one the same way, named after the change and the person who made it. An
install or a removal saves the setup alone. An update first takes its pre-update snapshot of the
world and links the setup to it (see [Undo a mod update](usage.md#undo-a-mod-update)). An update
keeps both even when it fails. Disabling or enabling a mod saves nothing, and neither do the
installs that create a server. The **Mod history** section of the server's **Settings** turns
this off, or saves light setups; the `setup_before_update` instance field holds the choice
(`full`, `light` or `off`). A game update always saves one, also when this is off. Copies made
to test an update never save one. No automatic setup is saved when the server's newest setup
already holds the same game build, settings, mod files and configuration files, and is not light
where the automatic one would be full, as long as the change takes no world snapshot or the
newest setup is waiting for one and is linked to it, or already links the same one. A capture reuses the package copy of the
newest setup for every mod whose files are unchanged since, as long as that copy still verifies.

Each server keeps its newest ten automatic setups, from restores and changes together, and the
newest three of those that link a world snapshot keep it. Both numbers are set under **Mod
history** on the **Settings** page (`setup_versions_kept`, 1 to 100, and `setup_worlds_kept`, 0 to 100). On top of
them, on each older game version the server keeps, the last setup stays, and the last one with a
world snapshot keeps it (see [Older game versions](#older-game-versions)). Lowering one applies
when saved. A [kept setup](usage.md#keep-a-version) is outside both counts. Delete an automatic
setup like any other setup. A pruned automatic setup, or one past the world count, releases its
snapshot to normal retention. If the current setup cannot be saved, for example because an
installed mod's files are missing, the restore or change goes ahead and its job log says so.

Every backup records the managed mods its world was last played with: each mod's name, version
and enabled state, as installed when the server last started, or as recorded by the backup a
world restore brought back. After a world import, a restore of a backup that recorded no mods, or
deleting the selected world, the installed mods count as the world's, as they do when Valmin
starts for a server whose world's mods were never recorded. A clone takes its source's. Until
one of these has happened, as on a new server that has not started yet, its backups record no
mods. A rollback to a setup can restore any backup of the server on disk, so a server that ran
for weeks on one mod set can go back to its newest world rather than the one kept with the
setup. A backup whose world was played with other mods than the setup's is marked so, and
choosing it warns that the world would start with mods it was not played with. Only the kept
backup is outside retention; the others are removed by retention like any other, so set
retention to keep as far back as you may want to go.

A setup saved with **The backup the next mod or game update takes**, the default, waits for the
pre-update snapshot the next mod update, game update or setup restore takes, and is linked to it. That
snapshot is the world just before the change, with exactly the setup's mods installed. A change
to the installed mods that takes no snapshot first (installing a new mod, removing one, or
disabling or enabling one, even back to the same set) ends the wait, and so does an update on a
server with no world yet: the setup then keeps no backup. A restore that changes only config
files leaves it waiting. The update's job log names each setup it links.

You can also link a consistent backup from the same server, or, on a stopped server, choose
**Back up the world now** to take one while the setup is saved and link it. That backup is consistent, since the server is
stopped, and is checked like **Stop and back up**: its world size and what the check found
show on **Backups**. If the archive fails its check, or the data root is below its
free-space floor, the save fails and keeps nothing; save again without the backup if you need
the setup anyway. A server whose world was never saved gets no backup, and the save job
says so when it finishes. Linked backups do not count toward retention and cannot be
deleted until all setups that link to them are deleted, so each one adds to disk use; the setup
shows its size. A linked backup is a reference to a world archive, not a second copy of it.

Before rolling back, compare the setup with the current server and review the preview. A
rollback is one job, `setup_rollback`. It first checks that everything is there and that
the disk has room, then unpacks the setup and checks the world backup while the server
keeps running. Then it stops the server, restores the setup and the chosen world as one
change, and starts the server again if asked. The stop, the restore and the start also
appear as jobs of their own.

A rollback either happens completely or not at all. If anything fails before the
restored version is recorded, the server has its old game, mods, configs, settings and world,
and the message starts with **Nothing was changed**. A server that was already stopped
for the rollback then stays stopped, so start it yourself. The same holds when the panel
is killed or the power fails: the next start of the panel puts the old files back, or
finishes the rollback when the version was already recorded, and never starts the
server. If files cannot be moved, for example because the disk reports an error, the
server shows **This server needs a check**, and **Check this server** tries again. See
[A rollback could not be finished](troubleshooting.md#a-rollback-could-not-be-finished).

A stopped server that someone starts while the version is unpacked is not stopped again: the
rollback fails and changes nothing. A server that stops by itself in that time, for example
because a mod crashes it, is rolled back all the same and left stopped.

A rollback waits for other jobs of the server. A scheduled backup that has stopped the server first
finishes and starts it again, and a restart with queued mod changes first applies them and starts
the server. Then the rollback stops it. It also waits for work that all servers share, such as a
setup being saved on another server. Mod changes queued for the next stop wait until the rollback
has ended. A rollback on a stopped server checks the preview's fingerprint, which expires when the
server state changes; reload it before retrying.

Any mix of mods, config files, settings, game and world can go back as one rollback; what is not
ticked stays. A member who may manage mods can roll back mods and config files. The game comes
from Valmin's own copy of that build and needs the right to update the game. When it cannot read
the server's world, the rollback runs only once you choose a world backup that fits or agree that a new,
empty world may start; the world is then backed up first, and that backup is kept. A rollback never changes
the name of the selected world or the server password. The world
changes only if the rollback restores a backup, following the
[world restore procedure](#back-up-or-restore-a-world). The current world is
backed up once before it, so a rollback adds at most one archive.

## Schedule maintenance

On **Maintenance**, open **Add a schedule** (open already while nothing is scheduled), choose
**What to run** and **How often**, then choose **Add schedule** to run backups, restarts, game
updates or update tests on their own. Editing a schedule opens the same form.

Four buttons above the form fill it with a common schedule, for you to adjust and add:
**Nightly restart with warning** restarts at 04:00 once players have left, waiting at most
15 minutes and warning them in chat when the RCON mod is installed. **Daily backup when
empty** backs up at 04:00 once players have left, waiting at most 2 hours. **Test updates
nightly and apply if clean** tests game and mod updates on a copy at 05:00 and applies them when every
mod loads and nobody is on. **Tested update with warning** is a sequence that tests the game
update at 05:00 and applies it once players have left (see
[Test an update before it is applied](#test-an-update-before-it-is-applied)). Each shows only
to someone who may schedule what it runs.

New schedules use the browser's time zone, including across daylight saving changes.
Existing schedules keep the time zone they were created with (UTC for schedules created
before this change) until you move them, as described below. Upcoming runs, each
schedule's next run, and skipped and failed runs are shown in your browser's time zone. Each
row shows its next run, says when it runs in words, such as "Every day at 04:00", with its
zone in brackets when that is not yours. Zones that keep the same clock over the next year,
such as Europe/Kyiv and Europe/Kiev, count as the same zone. A cron expression you wrote by
hand is shown as written when it is not one of the builder's daily, weekly, monthly or
every-few-hours shapes, followed by its zone when that is not yours; otherwise the expression
is in the edit form and the delete dialog. Runs of one kind that were skipped or failed for
the same reason are listed once, with how many there were and since when.

On the days the clocks change, a schedule still runs once. A time in the hour the clocks
skip runs when they jump past it, and a time in the hour they repeat runs the first time the
clock reaches it.

Backups, restarts and game updates stop the server, so their schedules may run at most once
an hour, as may a sequence with a step that stops it and an update test, which can apply
what it tested. `@every` expressions are not accepted.

A schedule keeps running after its author loses access to the server, and after their
account is deleted, when it shows an unnamed author. Disable or delete schedules you no
longer want.

To change a schedule, choose the pencil on its row. The form below the list fills with its
time, its steps and its waiting rules; change any of them and choose **Save changes**. What it
runs cannot change, and the schedule keeps its run history and its author. Only the fields you
changed are saved, so editing a sequence's steps or the waiting rules leaves its next run as it
was. Changing the time moves the next run to the new time. A run already waiting for players
stops waiting when you change the time, turn waiting off, or leave the sequence with no step
that stops the server, which also turns waiting off.

The times in the form are in the schedule's own time zone, which the form names. When that
differs from yours, the form offers a switch, **Run it in** followed by your zone and
**instead**, that moves the schedule to your zone; the times in the form are then read in
your zone. An expression written by hand that sets one time of day, such as `0 4 * * *`, on
every day, on listed days from Monday to Sunday in order, or on a day of the month up to the
28th, opens in the controls; any other expression you wrote opens as **Cron expression**, as
written.

When some of a server's schedules run in a zone other than yours, a line above the list says
how many and offers **Move to** your zone, unless a schedule is open in the form below. After you confirm, each keeps its clock times and
reads them in your zone, so a schedule that ran at 04:00 UTC now runs at 04:00 your time and
its next run changes. A run already waiting for players stops waiting, as for any change of
time.

To try a schedule without waiting for its time, choose the play button (**Run now**) on its
row and confirm.
It runs at once, as saved and as it would on its time: a sequence runs its steps in order,
and a stop step backs up as a scheduled stop does under **Back up on restarts and automatic
stops**. It does not wait for players, and its next run stays as it is. Changes still open
in the form are not part of the run; save them first. The job history shows the run as
**Schedule, run by** your name. A schedule that is waiting for players to leave offers no
play button; turn its waiting off to let the held run start within a minute. A paused
schedule can be run this way too.

**Upcoming runs** shows while a run waits for players, listing the next runs of every enabled
schedule, held runs first, then the rest earliest first; otherwise each row already says when it
runs next.

A scheduled restart or backup stops the server and disconnects its players. To avoid that,
turn on **Wait until no players are connected** when you add or edit the schedule. A due
run then waits until the server is empty. **Wait at most** caps the wait; after it, the run
starts with players connected. Valmin reads the player count from the server log, and it can
be unknown for up to 10 minutes after the server starts. **If the player count is unknown**
chooses what that means: **Wait, as if players are connected** or **Run, as if the server
is empty**. A waiting run shows a **waiting for players** badge in the schedule list, heads
**Upcoming runs**, and shows a notice on the server's overview page, each with the latest
time it will start.

If the server has the `Tristan-ValheimRcon` mod, Valmin warns players in chat with the
mod's `say` command when a run starts waiting, and again 5 minutes before the latest
time. A wait of 5 minutes or less gets only the first warning. Without the mod, the run
waits the same way but players are not told.

### Run a sequence of steps

Choose **Run a sequence of steps** to chain several actions on one schedule, such as a
warning, a pause, a world backup, a stop, a game update and a start. Choose **Add step**
for each one, in order. A step is one of:

- **Send a console command**, which needs the `Tristan-ValheimRcon` mod. It is skipped when
  the server is not running or has no mod, and is sent again for up to 30 seconds while a
  server that has just started brings its command channel up.
- **Wait**, from 1 second to 1 hour.
- **Wait for the server**, until it is ready or has no players, for at most the time you
  set, from 1 second to 1 hour. If the time passes first, the sequence goes on and the job
  log records a warning. A wait for no players needs the server to be running, and treats a
  player count that is not known yet as the schedule's **If the player count is unknown**
  setting says.
- **Back up the world**, **Stop the server**, **Start the server**, **Restart the server**
  or **Update the game**.
- **Test the update on a copy**, with **Also update mods** to try the pending mod updates
  with the game. See [Test an update before it is applied](#test-an-update-before-it-is-applied).

Any step can have **Only if** conditions; when its turn comes, the step runs only if all of
them hold, and otherwise is skipped with the reason in the job log:

- **No players are connected**: the server is stopped, or running with a player count of
  zero. A count that is not known yet follows the schedule's **If the player count is
  unknown** setting.
- **The update test passed**: the sequence's **Test the update on a copy** step, earlier in
  the same run, came out clean.
- **A mod has a release newer than the game build**: the server has no mods, or one of its
  enabled, unlocked mods has a release in the catalogue, not a skipped one or one that needs a skipped version, published after the
  server's game build went live on Steam. The catalogue is refreshed every 6 hours, so a release can take
  that long to count.

Each step runs as the job it normally is and appears in the job history. The next step starts
when the previous one has finished, and the sequence stops at the first step that fails; the
sequence then shows as **Failed**, and the server stays as that step left it. Stopping a stopped
server, or starting a running one, counts as done. A step the server cannot take, such as a
command or a wait on a stopped server, is skipped, and so is a backup of a stopped server whose
save folder holds nothing but its player lists, as before its first start. On a scheduled run,
including **Run now**, a restart is skipped too when the server was stopped as the sequence
began and is still stopped; a sequence that began with the server running fails at a restart its
own steps left stopped. The job's last line then says how many steps were skipped, and its log
says which and why. After a game update that line also says what changed and which version was
saved first. Backing up a running server stops it for the backup and starts it again before the
next step. On a scheduled run, a start that follows a stop step, whether the stop ran or was
skipped, is skipped when the server was stopped as the sequence began and still is, so a server
stopped on purpose or by a power cut stays stopped. On a scheduled run a stop step that comes
before a backup, an update test or a game update fails, and the server keeps running, when the disk has no room for
all of them, the copy that tests the update included. The backup the stop itself takes does not count.

#### Test an update before it is applied

On a scheduled run, including **Run now**, **Update the game** always tests the update on a
copy of the server first, with or without mods; a person's **Update** and **Stop and update**
are not tested. The test is a **Test the update on a copy** step, or, when the sequence has
none before the update, part of the update step itself. It copies the server, which keeps
running, installs the new game build on the copy, with the pending mod updates when the step
asks for them, starts it and judges it as
[Test an update on a copy](usage.md#test-an-update-on-a-copy) does. **Update the game** then
installs what a clean copy runs: a running server is stopped, updated and started again, and a
stopped server is updated and stays stopped. The update is not applied when the copy was
discarded meanwhile, the server's mods changed after the copy was made, mod changes are queued
for the server, or a power cut is planned within 15 minutes. Once the update is being applied,
the sequence cannot be cancelled. An update on a running server
stops it even with players on, so protect them with **Only if no players are connected**, or a
warning and a wait before it.

The test is skipped, with nothing copied, when the server's branch has no newer build the
panel knows of, when the server has a copy a person made, which a schedule never touches, or
when the host has too little memory or free disk space for the copy. A copy an earlier scheduled run made is
replaced, unless the copy did not boot, started a new world, or its mods did not load or newly crashed while loading, and
since then no newer game build or mod release has come out and you have not [skipped](usage.md#skip-a-mod-version)
an update; then the run waits and the copy stays for you to look at. A test that
only [needs a look](usage.md#test-an-update-on-a-copy), because the copy was slow to load, did
not confirm its save, or ran a mod that crashed with no earlier start to compare it with, applies nothing and is tried again on the next run. A test
that fails for another reason, such as a download error, deletes its copy, so the next run
tries again. A copy that runs nothing newer than the server is deleted. A run whose test ran sends one **Update test finished**
notification when it ends, saying whether the update was applied and, if not, why.

The **Tested update with warning** recipe sets this up: it tests the update, and only if the
test passed it tells the players an update is ready, waits up to 10 minutes for them to leave
and updates the game, only once nobody is on; if players are still on, it waits for the next
run. On a night when the game is current, or the test does not pass,
nothing touches the server. Add **Only if a mod has a release newer than the game build** to
its first step to wait for mod authors to catch up with a new game build.

A sequence written as **Stop the server**, **Update the game**, **Start the server** still
works, with the update tested, but it stops and starts the server on every run, also when there
is nothing to update; the recipe does not.

Only one sequence runs on a server at a time. You can add only the steps you could run by
hand: an operator can stop, start, restart and back up a server and send the commands
listed under [send server commands](usage.md#send-server-commands), and only an
administrator can add an update step or a command outside that list. **Wait until no
players are connected** works for a sequence with a step that stops the server, and holds
the whole sequence until the server is empty.

### Update the game on a schedule

**Update the game** works the same on servers with and without mods, stopped or running.
Each run first checks whether the server's branch has a newer build than the server runs; if
not, if the server [skips that build](usage.md#skip-a-game-version), or if the panel's update check has
not seen the branch yet, the run is skipped and nothing is copied, warned or stopped. Otherwise it tests the update on a copy, as described
in [Test an update before it is applied](#test-an-update-before-it-is-applied), and applies
it only if the copy came out clean: a running server is stopped, updated and started again,
and a stopped server is updated and stays stopped.

**Wait until no players are connected** is on for a new game update schedule. Players are then
warned only after a clean test, given up to **Wait at most** (at most an hour) to leave, and
warned again 5 minutes before the wait ends; after it, the update goes ahead with players
connected. Stopping the server during the wait fails that run without updating; the next
run tests again. **If the player count is unknown** applies to this wait too. **Run now** does
not wait. The wait happens after the test, so the schedule list never shows a game update
waiting for players. Game update schedules made before this had waiting turned on, with
their wait capped at an hour.

Turn on **Also update mods** to put the pending mod updates on the copy and apply them with
the game; locked mods and [skipped versions](usage.md#skip-a-mod-version) are left out. Turn on **Wait for a mod release** to skip runs
until one of the server's mods has a release newer than the game build, so a new game
version is tried once mod authors have caught up. A server without mods never waits for it.

### Test updates on a schedule

Choose **Test updates on a copy**, which administrators can schedule, to try pending game and
mod updates without applying them unless you choose to. Each run does what [Test an update on a copy](usage.md#test-an-update-on-a-copy) does by hand: it
copies the server, installs the new game build and the pending mod updates on the copy,
starts it and reads what the mod loader said. The game is tried unless the panel's hourly
update check found the server current or the server [skips the build](usage.md#skip-a-game-version), and the mods when any update is pending that
is not [skipped](usage.md#skip-a-mod-version). A run with
no game or mod update to try is skipped, and so is one while the server still has a copy
from an earlier test: apply or discard that copy first. **Wait for a mod release** works as
for a game update schedule.

Turn on **Apply when every mod loads and nobody is on** to finish the job unattended. When the
test ends, the updates are applied as **Apply to the server** applies them, but only if the
copy reported ready, started no new world, its mod loader finished, named every enabled mod and reported no failure,
the copy confirmed that it saved its world when it was stopped, and the server is stopped or running with nobody on it. A server whose player count is unknown counts as
occupied. Otherwise the copy is kept for you to look at, apply or discard. A copy that runs
nothing newer than the server is only removed: the server is not stopped. The apply shows in
the job history as part of the schedule.

Add an alert rule for **Update test finished** to hear how each test went: whether every mod
loaded, which ones failed or why the test needs a look, and whether the updates are being applied or why not. An apply
that updates the server also sends **Server updated**.

**Skipped and failed runs** lists the scheduled runs, among the last 50, that did not
complete. A run is **Skipped** when the server is busy with another task, is in a state
the task cannot run from, or the disk has no room for it. The next run is the next one on the schedule. A scheduled game update is skipped when the game is current, when the server skips the new build, when
the update check has not seen its branch yet, or while it waits for a mod release. A
scheduled backup of a stopped server whose
save folder holds nothing but its player lists, as before its first start, is skipped with **the
server has no world on disk**. **Run now** and **Back up now** refuse it with the same
reason, so no failed backup is recorded. A stopped server that has never
been backed up raises no stale-backup alert while it has no world; one with backups whose world
has gone still does. A **Failed** run started and did not
finish. A **Cancelled** run was cancelled by a person, or stopped when Valmin shut down.
Skipped and failed runs show the reason under them.

## Stop a server when nobody plays

An idle server keeps using CPU with nobody connected. To save power, open **Settings**,
turn on **Stop when empty** under **Power**, choose how many minutes (5 to 1440) the
server may sit empty, and select **Save changes**. Once the server has had no players for
that long, Valmin stops it the normal way, saving the world first, and makes a backup when
[**Back up on restarts and automatic stops**](#backup-settings) is on. Players cannot join until
someone starts it again.

Valmin reads the player count from the server log. While the count is unknown, the server
counts as occupied, and the count can stay unknown for up to 10 minutes after the server
starts. A server nobody joins therefore stops at most about 10 minutes plus the chosen delay
after it starts. The idle time restarts from zero when Valmin itself restarts, and an
auto-stop waits while another task is running on the server.

An auto-stop appears in the job history as requested by **Panel**, in the audit log as
**Auto-stop**, and sends `server_stopped` with the reason **No players for N minutes** to the
channels of the **Server stopped** [rules](usage.md#add-a-rule) that cover that server.

## Restart a hung server

A mod can leave the game process alive while its main loop is stuck. Docker still reports the
server as running, and players cannot join. To be told, or to have Valmin restart it, open
**Settings** and choose under **Power**, **When the server stops responding**:

- **Do nothing** leaves it alone. A server made by an older release, or recovered from a
  container, has this until you change it.
- **Alert me**, the choice of every new server, sends one **Server stopped unexpectedly** notification, to the channels of a
  [Stopped unexpectedly rule](usage.md#add-a-rule), when the server stops responding, and
  leaves it running.
- **Alert me and restart the server** sends the same notification and restarts the server. It
  needs the right to restart the server as well as to change its settings, and Valmin restarts a
  server this way at most once an hour. A server that hangs again inside the hour is reported at
  once and restarted when the hour is up. The hour is counted in memory, so it starts again when
  Valmin does.

The game writes a status line (`Connections N ZDOS:N …`) to its log every 10 minutes while its
main loop runs, with or without players. A running server counts as not responding when it has
logged none for 15 minutes, or for 25 minutes after it starts, which leaves room for the first
line. The watchdog reads this from the log, so it works for private and crossplay servers and
needs no open port. Before it acts, Valmin reads the server's log once more, and it counts silence
only from the moment it could last read the log, so a log stream that stalled or a Docker outage
does not make a healthy server look hung. A server that has logged no status line since it started
is only reported, never restarted, because how long a large world takes to load is not known. A
server whose log never shows the line, for example because a mod filters the log, is reported 25
minutes after every start; turn the watchdog off for it. A host or Valmin that was suspended does
not count as silence: the clock restarts when Valmin runs again, and also when Valmin starts, so a
hung server is noticed up to 15 minutes after Valmin comes up. A restart waits for the next check
while another task is working on the server; the hang is reported meanwhile.

A stuck game may not be able to save, so a restart may wait the whole stop timeout, after which
Docker kills the server. If Docker still shows the container running after that, Valmin does not start it again: the
server is held in the error state until someone checks it. Otherwise the server starts again and
the world goes back to its last autosave, up to 30 minutes old. The restart records
that the save was not confirmed, so **Unclean stop** opens in the operations inbox, and no backup
is taken even with [**Back up on restarts and automatic stops**](#backup-settings) on. The
restart appears in the job history as requested by **Panel** and in the audit log as
**Watchdog**. Each report also counts toward the **Crash loop** alert.

Valmin does not use a query to the game's port for this. In a test, a server answered it only
while public listing was on and crossplay was off, and it kept answering with the game's main
loop stopped for several minutes, so it cannot tell a stuck game from a healthy one.

## Notice a world that is not saved

A running server saves its world every 30 minutes by default. If the saves stop, for example
because the disk is full, everything since the last one may be lost at the next stop. The
overview's **Resources** card shows **Last saved**, and the **Save overdue** alert
([notifications](usage.md#get-notified)) opens after about two missed saves.

Valmin counts the status lines the game writes to its log every 10 minutes. With the default
interval, seven of them without a finished save open the alert, so 60 to 75 minutes after the
last one. A `-saveinterval` among the server's **Extra arguments** moves that point. Counting the
game's own lines means a suspended host raises no false alarm. Just after Valmin starts it needs
about a minute to read the log; an alert that is open stays open meanwhile.

When it opens, do not stop the server first: that may lose everything since the last save. Check
the free disk space and the console. The alert clears on the next finished save, and also when the
server stops or starts again.

What it cannot tell:

- A mod that makes the game save less often can raise it on a healthy server.
- A game update that rewords the save line, or a mod that hides it, raises it on every such server.
  Set the new line under [log patterns](configuration.md#override-log-patterns).
- Only the default interval was measured with a real server, not a custom `-saveinterval`.
- It does not open for a hung server, or for one whose log never shows the status line, for
  example because a mod filters the log. The [watchdog](#restart-a-hung-server) covers a hung
  server.
- It reads **Resolved** after a crash too, though the progress since the last save is lost.
- Docker keeps only the last 10 to 20 MB of a server's log. If a mod fills that before Valmin
  restarts, Valmin counts from what is left: an open alert can clear and open again later, and
  **Last saved** can read **No save since it started**.

## Notice a world that was not loaded

A Valheim server that cannot use its saved world does not stop. It starts a new, empty one under the same
name and looks healthy. Valmin [refuses the starts](troubleshooting.md#the-world-was-saved-by-a-newer-game)
it knows would end that way. At every other start it reads in the server's log what the game did, also when
Docker restarts a crashed server by itself.

The **World not loaded** alert ([notifications](usage.md#get-notified)) opens when the game finds no data for
a world that was saved before that start. That is when the game opens its world, about a minute after the
start. The alert is marked as critical on the server's card, and the server's overview shows it with the ways
on. Valmin does not stop the server: that is for you to decide.

1. Stop the server, so nobody plays in the new world. Another start can delete what was played in it.
2. [Restore](#restore-a-backup) the newest backup from before the time the alert names.
3. If the world was from before Valheim 1.0, or was upgraded from there, first read
   [why the game may do it again](troubleshooting.md#a-world-from-before-valheim-10).

The alert stays until another world is in place: after a restore, an import, a rollback that brings back a
world, or once you delete the new one. The next start does not end it, because it loads the new world without
trouble while the saved one is still missing.

To go on with the world the server has now, press **Keep this world** on the overview. That needs the right to
replace the world, ends the alert and changes no file. It is also the way to end the alert when the saved world
is back without a restore, for example once the right game version is installed again.

- A server's first start, a chosen seed, a world deleted in Valmin and
  [**Start anyway**](troubleshooting.md#start-a-server-on-a-world-its-game-cannot-read) raise nothing: a new
  world is expected there. Neither does a [copy made to test updates](usage.md#test-an-update-on-a-copy): its
  test fails instead. **Start anyway** does not end an alert that is already open.
- If the log shows neither that the world loaded nor that it is missing, Valmin says nothing. A mod that
  filters the log can cause that, and so can a game update that rewords the lines: set the new ones under
  [log patterns](configuration.md#override-log-patterns).

## Reset or upgrade the world with mods

**World tools** on **Maintenance** runs two world-maintenance mods from the panel:
[Upgrade World](https://thunderstore.io/c/valheim/p/JereKuusela/Upgrade_World/) and
[FreshWorld](https://thunderstore.io/c/valheim/p/sighsorry/FreshWorld/). Both run inside the
game, which is the only safe way to change a world's zones. Install the mod you want and
`Tristan-ValheimRcon` from **Mods**; until then the actions are greyed out with a link to the mod.
The card is shown to administrators only, because the commands go over RCON unrestricted.

| Action          | Mod           | Sends                         | Does                                                                                 |
| --------------- | ------------- | ----------------------------- | ------------------------------------------------------------------------------------ |
| Reset zones     | Upgrade World | `zones_reset start [min=<m>]` | Empties generated zones away from player bases; they generate again when visited.    |
| Content upgrade | Upgrade World | `upgrade <operation> start`   | Adds content from a game update, such as `tarpits` or `bearcave`, to explored areas. |
| World clean     | Upgrade World | `world_clean start`           | Removes objects and locations of uninstalled mods, duplicates and extra saved data.  |
| Run now         | FreshWorld    | `freshworld`                  | Restores zones, resources and locations as the mod's own config file describes.      |

After you confirm, Valmin backs up the world as a **pre update**
backup, starts the server, waits for the world to load, and sends the command over RCON. On a
running server, which only someone who may stop it can do this for, the backup disconnects
players and stops the server first, and archives nothing unless the game confirms the world was
saved. The backup and the start show in the job history as jobs of their own.
The server keeps running. If a step fails, the job stops there and the server stays as that
step left it: stopped if the backup failed, running if the command could not be sent. The job
ends once the command is sent; the mod then works for a while
and reports its progress in the server log. The game saves the result at its next autosave or
when the server stops. If the result is not what you wanted, choose **Undo** on the job result,
which restores the pre update backup.

Upgrade World operations ending in `_worldgen` are refused, because they move rivers and can
destroy bases. Upgrade World accepts commands from the server console only while its
**Root users** setting is empty or contains `-1`. Base protection follows each mod's own
config file.

## Stop every server before a power cut

If the host runs on an outage timetable, open **Power cuts** in the header's
**Administration** menu, enter the date and time the power goes off, and select
**Add power cut**. The time is read in your [time zone](usage.md#set-your-time-zone-and-time-format).
Valmin stops servers early enough that a stop taking the whole `game.stop_timeout` still
ends before the cut: the stop timeout plus 40 seconds, rounded up to whole minutes, and never
less than two minutes. With the default 120-second timeout that is three minutes. Five
minutes before that, players on a server with the RCON mod are told in chat that it shuts
down in five minutes; a player who joins later is still told. **Power cuts** shows each cut's
stop time. At the stop time, Valmin stops every running server the normal way, saving the
world first, and
keeps stopping any server that is started again until the power goes off. A server busy
with another task, such as a backup, is stopped as soon as the task ends. From 15 minutes
before a cut, scheduled backups, restarts and game updates are skipped, and queued mod
installs wait until after it, so none of them is cut off midway. Work started by hand, and
the Discord bot's `/start`, still runs in that window.

At the same moment, Valmin sends one `power_cut_soon` notification with the time of the
cut, when the servers stop, and which servers are running, to the channels of the
**Power cut soon** [rules](usage.md#add-a-rule). The stops
appear in the audit log as **Planned shutdown**. Stopped servers stay stopped
when the host comes back; start them from the panel or with the Discord bot's `/start`.
Passed power cuts disappear from the list. Bot admins can plan and cancel power cuts from
Discord too; see [Use the Discord bot](usage.md#use-the-discord-bot).

The panel itself survives a power cut: its database can lose the last few seconds of
changes but is never left damaged, and on the next start it marks interrupted jobs as
failed and matches every server's state to Docker.

## Back up the whole installation

A world archive does not include panel accounts, settings, secrets, or installed
mods. With the default configuration, the data root contains:

| Path                     | Contents                                                         |
| ------------------------ | ---------------------------------------------------------------- |
| `panel.db`               | SQLite database, with WAL sidecar files while in use.            |
| `secret.key`             | Master key for stored secrets. Keep it with the database backup. |
| `instances/<id>/server/` | Game installation, mods, and their configuration.                |
| `instances/<id>/worlds/` | Saves and player list files.                                     |
| `instances/<id>/logs/`   | Game logs.                                                       |
| `backups/`               | World backup archives and pre-upgrade database copies.           |
| `cache/steam/896660/`    | Downloaded game builds, one directory per build of any branch.   |
| `cache/<registry>/`      | Downloaded mod packages, one directory per registry.             |
| `cache/catalogue.db`     | The registries' mod catalogue. A cache; it needs no backup.      |
| `setups/blobs/`          | Package and config files retained for saved setups.              |
| `exports/`               | The latest [installation export](#move-to-a-new-host).           |

To move to another host, an [installation export](#move-to-a-new-host) is smaller and
needs no manual copy. For a full offline copy, stop every game server through the panel and wait for
active jobs to finish. From `deploy/`, run `docker compose stop valmind`, then copy
the entire host data root to separate storage, preserving ownership and permissions.
Save `deploy/.env`, `deploy/compose.override.yaml` if used, and any Compose or Caddy
changes too. Caddy's certificates and local CA live separately in the `caddy_data`
Docker volume. Preserve that volume to keep existing client certificate trust;
it is not included in a copy of `/srv/valmin`.
After the copy finishes, run `docker compose start valmind` and start your game
servers through the panel.

Game containers run alongside Compose services. Stopping the Compose stack does
not stop those game containers. On recovery, restore the data with UID/GID
`10000:10000`, start the panel, and start the servers you want running.

## Reclaim cache space

Valmin never deletes a downloaded game build or mod archive on its own, so `cache/` grows
with every game update and every mod version a server has ever installed. Open **Cache**
in the header menu (it needs `panel.settings`) to see what is cached, what uses each item
and how much a prune would free, then select **Prune cache**.

A prune removes:

- a mod archive no server has installed and no saved setup holds, light or not, in any version;
- a game build no server runs, has recorded, was installing when an update was interrupted, or keeps
  as one of its [older game versions](#older-game-versions), and no [kept version](usage.md#keep-a-version)
  was saved on. A build that only other saved setups name is removed. The confirmation names every game build that goes, with up to three of the setups saved on
  it;
- a saved setup file no saved setup holds any more, such as one left by a deleted setup;
- an unfinished download.

It keeps anything written or used in the last hour, so a server being created keeps the
game build it is copying, and leaves `cache/catalogue.db` alone. The prune holds every
server's lock and takes seconds; jobs on servers, sequences, saved-setup jobs and exports
are refused while it runs, and it is refused while any of them runs, so it never cuts a
sequence between two steps. While a game build is downloading, it leaves the game builds for
the next prune.

A saved setup that keeps package files shares the disk space of the cached mod archive, so
removing one of the two frees nothing while the other remains; **Cache** counts such
bytes once. On btrfs or most XFS disks, a server's game files share blocks with the build they were
copied from, so freeing a build can free less than its listed size.

A pruned mod is downloaded again when it is needed. An old game build usually cannot be: Steam
serves only the current build of each branch, so a build no branch points to any more is gone
for good. A mod version its registry no longer lists cannot be downloaded again once its archive
is gone: save a setup that keeps package files for any server you may need to rebuild offline.

### Older game versions

After a game update, the server's previous game build stays in the cache, because Steam rarely
offers it again. Each server keeps the last two builds it ran before the one it runs now, in the
order it ran them and not by their numbers. Set **Older game versions to keep** under **Mod
history** on the server's **Settings** page (`game_builds_kept`, 0 to 10) to change that; it
needs the right to manage setups.

On each of those builds, the last setup stays, and the last one with a world snapshot keeps it,
even when the counts for automatic setups would remove them. To go back to one, [roll
back](usage.md#save-and-restore-a-setup) to a setup saved on it with **Game** ticked.

A build takes about 2 GB, once for all servers that keep it. Builds beyond that number stay on
disk until someone prunes the cache, so lower the number and prune to free space; one that a
kept version was saved on stays. To hold on to one game version for longer, [keep a
version](usage.md#keep-a-version) saved on it. With 0, a server keeps no older build, and a copy
made to test an update never does. When you delete a server, its older builds are no longer kept
for it.

**Cache** lists the game versions no server runs under **Older game versions**, with their size,
who keeps each and the saved versions made on it. **Delete** removes one of them alone, also one
that a server or a kept version still needs; the confirmation names both. The saved versions
stay, without their game. A version used in the last hour cannot be deleted yet, and one a
server runs is not listed there. Like a prune, it is refused while a job runs on a server. A
newer build that no server runs yet, such as one left from a discarded update test, is listed
there too; deleting it only means downloading it again.

When you upgrade from a release without this setting, Valmin finds the builds a server ran
before in its setups, its backups and its past game updates. It cannot know every one: a release
up to v1.12 did not record the build with a backup. Before the first prune after such an
upgrade, read which game builds the confirmation names.

### Delete what a deleted server left

A server deleted with its worlds kept leaves its world folders under
`instances/<id>/worlds/` and its backup archives under `backups/<id>/`. **Cache** lists them
under **Deleted servers**, with the server's name, when it was deleted, its worlds, how many
backups it left and how much space each part takes. A directory that no server claims and that
the audit log has no deletion for is listed by its id. A server whose folder there is a symbolic
link is not listed, since deleting it would remove only the link; remove it by hand.

**Prune cache** never removes them, because a world cannot be downloaded again. Select
**Delete** on a row and type the server's name to remove both directories for good. The
deletion is written to the audit log. Copies on a
[remote backup destination](remote-backups.md) are not touched. The data directory of a
container Valmin created but no server claims is not listed: [recover the
server](usage.md#recover-an-unclaimed-server) or remove the container first. Telling those
apart needs Docker, so the list shows an error instead while Docker is unreachable.

Until you delete them, another server can still
[import a world](usage.md#import-a-world) from the archives.

## Move to a new host

An installation export is one archive with everything the new host cannot download again, except
the [older game versions](#older-game-versions) this host keeps. The installer turns it into a
new installation, and the panel downloads the rest when it starts.

1. On the old host, stop the game servers. An export of a running server copies its world
   as it is at that moment, and the job log warns about it.
2. Open **Administration → Export installation**, choose **Light** or **Full**, and select
   **Export**. While the export is written, the panel refuses every job on a stopped server,
   scheduled ones and a power cut's stops included; cancel the export from its job if one is
   due. A running server keeps being watched, and its jobs still run. A new export replaces the
   previous one in `exports/` under the data root once it is complete. An export does not start while
   the data root is below its [free-space floor](configuration.md#deployment-variables). If it falls below
   while the export is written, the export stops and is removed. Space that other running tasks
   have reserved does not count as free.
3. Select **Download**, and copy the archive to the new host.
4. On the new host, install with `--restore` and the usual install options:

   ```sh
   curl -fsSL https://github.com/valminhq/valmin/releases/latest/download/install.sh |
     sudo sh -s -- --restore /root/valmin-export-light-20261025T120000Z.tar.gz
   ```

   The restore puts the database at `panel.db`, the key at `secret.key` and the rclone
   configuration at `rclone/rclone.conf` under the data root, and refuses to run while
   `db.dsn`, `secrets.master_key_file` or `remote_backups.rclone_config` names another
   place. Move a file after the restore if you want it elsewhere.

5. Sign in with an existing account. On its first start, the panel queues a game update for
   every stopped server, which installs the game, downloads the mods at their recorded
   versions and puts the kept files back. A server that was in an error state stays in it,
   and one never provisioned stays unprovisioned. Start each server once its update has
   finished.
6. Keep the old panel stopped. Both panels would otherwise upload to the same remote backup
   destination and apply its retention.

What each mode keeps:

| Data                                                            | Light | Full |
| --------------------------------------------------------------- | ----- | ---- |
| Database: accounts, settings, mods and versions, history, audit | yes   | yes  |
| `secret.key`, the rclone configuration                          | yes   | yes  |
| Worlds and player lists, with the game's rolling saves          | yes   | yes  |
| Mod configs, with their earlier versions                        | yes   | yes  |
| Files mods wrote outside their packages, and disabled mods      | yes   | yes  |
| Game builds the servers run                                     | no    | yes  |
| Mod packages the servers use                                    | no    | yes  |
| Local world backups                                             | no    | yes  |
| Package files of saved setups                                   | no    | yes  |

Neither mode includes the game logs, the downloaded caches the servers do not use, the [older
game versions](#older-game-versions) a server or a kept setup keeps, or Caddy's certificates.
The new host gets new certificates, and with `--local` every device has to trust its new local
CA. Neither mode includes `deploy/.env` either: the installer writes a new one from its options.

A light export is usually tens of megabytes. Restoring it needs Steam and the mod
registries, and has these limits:

- Each server gets the current build of its Steam branch, which may be newer than the one
  it ran. A mod that does not load on that build is reported as a failed load at the first
  start.
- A mod version that the registry no longer lists cannot be downloaded. The update of that
  server fails and names the package; the server keeps its world and configs.
- The local backups are not carried, and the panel forgets them. Copies on a
  [remote backup destination](remote-backups.md) stay listed, but cannot be restored in place:
  download one, then [import the world](usage.md#import-a-world) from the file.
- Saved setups keep their settings and configs, but rolling back to one fails, since the
  package files it restores from are not carried.

A full export adds about 2 GB per game build in use, plus the mods, backups and saved-setup
files. The servers come back on the exact build they ran, even one Steam no longer serves.

The archive holds the database and the master key, so anyone who has it can read every
stored password. Keep it as safe as the host. The new panel must be the same release as the
old one or newer; an older one refuses the archive before writing anything. If a restore
fails or is interrupted, the panel does not start on the half-restored data; run the
installer again with the same options and it starts the restore over.

## Update the panel or game

The server list tells administrators when a newer Valmin is out, with links to its release notes
and to this section. The panel never upgrades itself. To turn the check off, see
[check for a newer Valmin](configuration.md#check-for-a-newer-valmin).

Before a panel upgrade, [take a full backup](#back-up-the-whole-installation).

For an installation from the install script, run it again with `--upgrade`:

```sh
curl -fsSL https://github.com/valminhq/valmin/releases/latest/download/install.sh \
  | sudo sh -s -- --upgrade
```

It moves the install to the latest release, or to `--version`, and pins both images by
digest in `/opt/valmin/.env`. It keeps the rest of `.env` and `compose.override.yaml`,
replaces the other deployment files with the release's, and keeps the previous
`compose.yaml` and `Caddyfile` as `*.old`. Running game servers keep running. The
script does not go back to an older release; for that, see the rollback steps below.
A Caddy image you built for the [DNS challenge](configuration.md#certificates-through-your-dns-provider)
stays as it is; rebuild it to update Caddy.

To upgrade by hand instead, pull both images of the new release and note their
digests:

```sh
docker pull ghcr.io/valminhq/valmind:v1.8.0
docker pull ghcr.io/valminhq/valheim:v1.8.0
docker image inspect -f '{{index .RepoDigests 0}}' ghcr.io/valminhq/valmind:v1.8.0 ghcr.io/valminhq/valheim:v1.8.0
```

Set `VALMIN_IMAGE` and `VALMIN_GAME_IMAGE` in `/opt/valmin/.env` to those two
digests, then from `/opt/valmin` run `docker compose up -d` and
`docker compose logs --tail=100 valmind`. Write the new tag, such as `v1.8.0`, into
`/opt/valmin/.install-complete` so a later `--upgrade` knows the running release. If
the release archive's
`deploy/compose.yaml` or `deploy/Caddyfile` differs from the copy in `/opt/valmin`,
replace that copy first, keeping any changes you made to it.

A browser tab that was open during the upgrade shows a "Valmin was updated" notice with a
Reload button once it notices the new build, and its next link click loads the new page
in full.

For an installation from source, at the revision you want to deploy, rebuild and
recreate the panel:

```sh
make panel-image
cd deploy
docker compose up -d --force-recreate valmind
docker compose logs --tail=100 valmind
```

After the panel restarts, open **Diagnostics** to confirm it reaches Docker, the data
root, and the images it needs. See [troubleshooting](troubleshooting.md#check-the-diagnostics-page).

Migrations run at startup and are forward-only.

Before it applies a migration, the panel copies the database to
`backups/panel-pre-<version>-<time>.db` under the data root, where `<version>` is the
first migration about to run. The copy is readable only by the panel account. The
three newest copies are kept; older ones are deleted. If the copy fails, the panel
does not start. The startup log names the file.

An older build refuses to start on a database that a newer build has migrated. To
roll back:

1. From `deploy/`, run `docker compose stop valmind`.
2. In the data root, replace `panel.db` with the matching `backups/panel-pre-*.db`
   copy, and delete `panel.db-wal` and `panel.db-shm` if they exist. Keep the owner
   `10000:10000`.
3. Set the previous image and run `docker compose up -d valmind`.

Changes made in the panel after the upgrade are lost. World files are not part of
the database and are not affected.

Use the server's update action to update the Valheim installation. On a modded server,
[test the update on a copy](usage.md#test-an-update-on-a-copy) first: the copy downloads the
new build into the cache and applying it reuses that download. To do this unattended, see
[Test updates on a schedule](#test-updates-on-a-schedule). The game build and mod
packages stay cached on the host after a test, and discarding the copy does not remove
them. Rebuilding the runtime image alone does not download a new game build. Preload any new runtime
or SteamCMD image before configuring Valmin to use it: the daemon does not pull images.

## Rotate encryption keys

Server passwords, Steam branch passwords, WebDAV passwords, webhook URLs and
the Discord bot token are encrypted
with keys derived from the master key in `secret.key`. Administrators open **Encryption
keys** in the header's **Administration** menu and choose **Rotate derived keys** to
re-encrypt every stored secret under a new key generation. Nothing has to be entered
again, no server is stopped, and open panel tabs keep working. Every rotation starts a
new generation. If one is interrupted, running it again also moves what the first left
behind.

Rotation does not replace the master key. If `secret.key` itself has leaked, rotating
does not protect the secrets: restore onto a host with a new master key and enter the
passwords again.

## Recover from a lost master key

`secret.key` encrypts server passwords, Steam branch passwords, WebDAV
passwords, webhook URLs, and the Discord bot token in `panel.db`. The panel creates it only on a first start. Later, if the file is
missing or does not match the database, the panel refuses to start.

First, restore `secret.key` from the backup taken with this `panel.db`, with owner
`10000:10000` and mode `0600` (or the stricter `0400`), and start the panel.

If the key is lost for good, accept a new one from `deploy/`, with the panel stopped:

```sh
docker compose stop valmind
docker compose run --rm --no-deps valmind valmind admin accept-new-key --confirm-key-loss
```

The command creates a new `secret.key` when the file is missing, or uses the key
set in `VALMIN_MASTER_KEY` or `VALMIN_MASTER_KEY_FILE`. Then it:

- gives each server whose password it cannot read a new random password, and prints
  each server's name and password. The next start recreates the container;
- disables webhook destinations whose URL it cannot read, and lists them. Send each
  URL again with `PATCH /api/v1/admin/webhooks/{id}` and `{"url": "...", "enabled": true}`,
  or delete the channel on the **Notifications** page, or on its server's **Notifications**
  tab for a server's own channel, and add it again, then add it back to its rules;
- turns off the Discord bot and clears its token if it cannot read it. Paste the token
  again on the **Discord bot** page and turn the bot back on;
- turns off the remote backup destination and clears its WebDAV password if it cannot
  read it. Enter the password again on the **Remote backups** page and turn it back on;
- clears Steam branch passwords it cannot read, and lists the servers. Enter each again in
  the server's settings before its next game update;
- keeps sessions valid. Reload open panel tabs to get a new CSRF token.

If the key already matches, it reports that and changes nothing. Running it again
is safe. Back up the new `secret.key` with the database.

## Change your own password

Any signed-in account, the owner included, can change its own password from the account
menu, without shell access. See [change your password](usage.md#change-your-password).
The account's other sessions end and the current one stays signed in. If you cannot
sign in, use [password recovery](troubleshooting.md#reset-an-account-password) instead.

The audit log records each change as `users.password.change` with the detail
`{"target_user_id": "<your user id>"}` and the outcome `succeeded`. Neither password
appears in the entry, and an attempt the panel refuses, such as a wrong current password,
writes no entry.

## Restart after a reboot

The panel, Caddy, Docker proxy, and managed game containers use `unless-stopped`.
Docker restarts them after a reboot if they were left running. Deliberately stopped
containers stay stopped. When a game server comes back this way, Valmin sends a
"Server stopped unexpectedly" notification once it is running again, to the channels of a
[Stopped unexpectedly rule](usage.md#add-a-rule). See [Docker restart policies](https://docs.docker.com/engine/containers/start-containers-automatically/).

Docker itself must start at boot. On a systemd host:

```sh
sudo systemctl enable docker
```

Before a planned reboot, stop game servers through the panel and let shutdown
finish so the game can save. Start those servers through the panel after reboot;
`unless-stopped` will preserve your deliberate stop.

From `deploy/`, check the stack after boot with `docker compose ps`. Check game
states in the panel; game containers are not listed as Compose services.

`docker compose down` removes the panel stack's containers and networks. Run
`docker compose up -d` to recreate them. Avoid `docker compose down -v` for routine
maintenance: it also deletes the named Caddy volumes, including the local CA.
