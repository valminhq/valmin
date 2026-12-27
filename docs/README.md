# Valmin documentation

## Run a panel

Start with [installation](installation.md), then [create your first server](usage.md#create-a-server).
For home WiFi, use the [LAN setup](installation.md#local-wifi-or-lan) and
[certificate trust instructions](installation.md#trust-the-local-certificate).

| Guide                                               | Contents                                                                                       |
| --------------------------------------------------- | ---------------------------------------------------------------------------------------------- |
| [Installation](installation.md)                     | Build images, prepare the host, configure HTTPS, open game ports, and create an administrator. |
| [Use the panel](usage.md)                           | Servers, worlds, mods, configuration, players, templates, access, alerts, and the Discord bot. |
| [Backups, restore, and upgrades](operations.md)     | World backups, schedules, auto-stop, power cuts, full installation copies, keys, and updates.  |
| [Remote backups](remote-backups.md)                 | Copy world backups to WebDAV or any rclone remote, and recover after losing the host.          |
| [Configuration](configuration.md)                   | Daemon settings, environment variables, and host/container paths.                              |
| [Advanced network setup](advanced-network-setup.md) | Docker subnets, restricting the panel's ports, and keeping game servers off the LAN.           |
| [Sandboxed game servers](sandboxed-game-servers.md) | Run game servers under gVisor or Kata Containers, and the DNS they need.                       |
| [Troubleshooting](troubleshooting.md)               | Diagnostics page, support bundle, logs, startup failures, and password recovery.               |

## Find a feature

| I want to                                        | Read                                                                                                |
| ------------------------------------------------ | --------------------------------------------------------------------------------------------------- |
| Create a server, with mods or an existing world  | [Create a server](usage.md#create-a-server)                                                         |
| Back up a new server from the start              | [Back up the new server](usage.md#back-up-the-new-server)                                           |
| Copy a server                                    | [Clone a server](usage.md#clone-a-server)                                                           |
| Bring back a server the panel lost track of      | [Recover an unclaimed server](usage.md#recover-an-unclaimed-server)                                 |
| Find where a server setting lives                | [Server settings](usage.md#server-settings)                                                         |
| Rename a server or change its password           | [Change server settings](usage.md#change-server-settings)                                           |
| Set memory and CPU limits                        | [Resource limits](usage.md#resource-limits)                                                         |
| Update Valheim                                   | [Update the game](usage.md#update-the-game)                                                         |
| Stay on this game version for now                | [Skip a game version](usage.md#skip-a-game-version)                                                 |
| Pass over one release of a mod                   | [Skip a mod version](usage.md#skip-a-mod-version)                                                   |
| Fix a world the installed game cannot open       | [The world was saved by a newer game](troubleshooting.md#the-world-was-saved-by-a-newer-game)       |
| Start a server on such a world anyway            | [Start anyway](troubleshooting.md#start-a-server-on-a-world-its-game-cannot-read)                   |
| Try an update before changing a server           | [Test an update on a copy](usage.md#test-an-update-on-a-copy)                                       |
| Update a server unattended, tested on a copy     | [Update the game on a schedule](operations.md#update-the-game-on-a-schedule)                        |
| Delete a server                                  | [Delete a server](usage.md#delete-a-server)                                                         |
| Read the console or send commands                | [Send server commands](usage.md#send-server-commands)                                               |
| Search or download a server's whole log          | [Search and copy the console log](usage.md#search-and-copy-the-console-log)                         |
| Find out why a mod did not load or keeps failing | [When a mod does not load](usage.md#when-a-mod-does-not-load)                                       |
| Find out what changed before a failed start      | [What changed before a failed start](usage.md#find-out-what-changed-before-a-failed-start)          |
| Install, update, lock or downgrade mods          | [Manage mods](usage.md#manage-mods)                                                                 |
| Reach the panel from the internet by name        | [Public domain](installation.md#public-domain), [on another router port](installation.md#public-domain-on-another-router-port) |
| Choose or change the panel's address             | [Choose the panel address](installation.md#choose-the-panel-address), [Change the address later](installation.md#change-the-address-later) |
| Stop mods reaching my LAN or the host            | [Keep game servers off your LAN](advanced-network-setup.md#keep-game-servers-off-your-lan)          |
| Sandbox game servers with gVisor or Kata         | [Sandboxed game servers](sandboxed-game-servers.md)                                                 |
| Read what a mod update changes                   | [Read what changed in a mod](usage.md#read-what-changed-in-a-mod)                                   |
| Know what a mod update does to its config files  | [Config files a mod ships](usage.md#config-files-a-mod-ships)                                       |
| Give players the mod list they need              | [Tell players which mods they need](usage.md#tell-players-which-mods-they-need)                     |
| Label many mods for players at once              | [Tell players which mods they need](usage.md#tell-players-which-mods-they-need)                     |
| Edit mod settings                                | [Edit mod configuration](usage.md#edit-mod-configuration)                                           |
| Keep mod passwords and tokens from viewers       | [The settings form](usage.md#the-settings-form)                                                     |
| Edit a mod's YAML or JSON files in subfolders    | [Edit as raw text](usage.md#edit-as-raw-text)                                                       |
| See or undo earlier versions of a config file    | [Compare with an earlier version](usage.md#compare-with-an-earlier-version)                         |
| Import, reset or roll back a world               | [Manage worlds](usage.md#manage-worlds)                                                             |
| Back up and restore a world                      | [Back up or restore a world](operations.md#back-up-or-restore-a-world)                              |
| Move a world or backup to another server         | [Import a world](usage.md#import-a-world)                                                           |
| Keep backups off the host                        | [Remote backups](remote-backups.md)                                                                 |
| Find out when a backup holds a broken world      | [World check](operations.md#world-check)                                                            |
| Keep one backup, or older ones, for longer       | [Backup settings](operations.md#backup-settings)                                                    |
| See what happened between two backups            | [Compare two backups](operations.md#compare-two-backups)                                            |
| Undo a bad mod or config change                  | [Save and restore a setup](usage.md#save-and-restore-a-setup)                                       |
| Undo a setup restore                             | [Recover a saved setup](operations.md#recover-a-saved-setup)                                        |
| Roll back mods and the world in one step         | [Save and restore a setup](usage.md#save-and-restore-a-setup)                                       |
| Roll back a mod update                           | [Undo a mod update](usage.md#undo-a-mod-update)                                                     |
| Undo a rollback                                  | [Save and restore a setup](usage.md#save-and-restore-a-setup)                                       |
| Go back to the game from before an update        | [Save and restore a setup](usage.md#save-and-restore-a-setup)                                       |
| Save a setup without copying mod packages        | [Recover a saved setup](operations.md#recover-a-saved-setup)                                        |
| Share a server's setup with another panel        | [Share a server as a template](usage.md#share-a-server-as-a-template)                               |
| See how two servers differ                       | [Compare two servers](usage.md#compare-two-servers)                                                 |
| Ban, allow or make players admins                | [Player lists](usage.md#player-lists)                                                               |
| Ban a player on every server                     | [Players across servers](usage.md#players-across-servers)                                           |
| See when people play                             | [Player activity](usage.md#player-activity)                                                         |
| See which names a player has used, on any server | [Names](usage.md#names), [Players across servers](usage.md#players-across-servers)                  |
| Show server status to people without an account  | [Public status page](usage.md#public-status-page)                                                   |
| Give friends access                              | [Share access](usage.md#share-access)                                                               |
| Give one friend several servers at once          | [Invite someone](usage.md#invite-someone), or **Give server access** under [Users](usage.md#create-a-user) |
| Show friends how to join a server                | [The overview](usage.md#the-overview), [Connections](usage.md#connections)                          |
| Sign in with our SSO (Authelia, Authentik)       | [Sign in through a reverse proxy](configuration.md#sign-in-through-a-reverse-proxy)                 |
| Restart or stop once players have left           | [Start, stop and restart](usage.md#start-stop-and-restart)                                          |
| Back up, restart or update on a timetable        | [Schedule maintenance](operations.md#schedule-maintenance)                                          |
| Test a schedule without waiting for its time     | [Schedule maintenance](operations.md#schedule-maintenance)                                          |
| Stop servers nobody is playing on                | [Stop a server when nobody plays](operations.md#stop-a-server-when-nobody-plays)                    |
| Be told about, or restart, a hung server         | [Restart a hung server](operations.md#restart-a-hung-server)                                        |
| Be told when a server stops saving its world     | [Notice a world that is not saved](operations.md#notice-a-world-that-is-not-saved)                  |
| Be told when a server starts an empty world      | [Notice a world that was not loaded](operations.md#notice-a-world-that-was-not-loaded)              |
| Bring a world from before 1.0 to Valheim 1.0     | [A world from before Valheim 1.0](troubleshooting.md#a-world-from-before-valheim-10)                |
| Reset or upgrade the world with mods             | [Reset or upgrade the world with mods](operations.md#reset-or-upgrade-the-world-with-mods)          |
| Shut everything down before a power outage       | [Stop every server before a power cut](operations.md#stop-every-server-before-a-power-cut)          |
| Get alerts in Discord or elsewhere               | [Get notified](usage.md#get-notified)                                                               |
| Know when mods fail to load or updates appear    | [Add a rule](usage.md#add-a-rule)                                                                   |
| Let friends start servers from Discord           | [Use the Discord bot](usage.md#use-the-discord-bot)                                                 |
| Have the Discord bot post notifications          | [Add a channel](usage.md#add-a-channel)                                                             |
| Restart, back up or update servers from Discord  | [Bot admins](usage.md#bot-admins)                                                                   |
| See who changed what                             | [Read the audit log](usage.md#read-the-audit-log)                                                   |
| Check the panel's health or report a bug         | [Check the diagnostics page](troubleshooting.md#check-the-diagnostics-page)                         |
| Back up the whole panel or upgrade it            | [Back up the whole installation](operations.md#back-up-the-whole-installation)                      |
| Know when a newer Valmin is out                  | [Update the panel or game](operations.md#update-the-panel-or-game)                                  |
| Move the panel to a new host                     | [Move to a new host](operations.md#move-to-a-new-host)                                              |
| Keep a version and its game                      | [Keep a version](usage.md#keep-a-version)                                                           |
| Keep or delete older game versions               | [Older game versions](operations.md#older-game-versions)                                            |
| Free disk space taken by old builds and mods     | [Reclaim cache space](operations.md#reclaim-cache-space)                                            |
| Free disk space a deleted server left behind     | [Delete what a deleted server left](operations.md#delete-what-a-deleted-server-left)                |
| Set my time zone, theme or change my password    | [Your account](usage.md#your-account)                                                               |

## Integrate or contribute

- [Contributing](../CONTRIBUTING.md): issue reports, contribution workflow, and checks before a PR.
- [HTTP API and WebSockets](api.md): authentication, request examples, jobs, common endpoints, and subscriptions.
- [Development](development.md): local setup, stub servers, builds, and checks.
- [Frontend](../web/README.md): run and check the UI separately.

## Understand the implementation

[Architecture](architecture.md) explains the daemon, frontend, Docker deployment,
storage layout, and background jobs. Public guides describe implemented behavior;
source links point to the code that defines the contract.
