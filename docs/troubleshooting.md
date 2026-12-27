# Troubleshooting

[Documentation](README.md) / Troubleshooting

## Check the diagnostics page

Administrators find **Diagnostics** in the panel header. It reports, on one page, most of
what the sections below ask you to check by hand:

- Whether Docker answers, and the API version it negotiated.
- Whether the game and SteamCMD images are present on the host.
- Free space on the data root, its filesystem type, and the account the daemon runs as.
- Whether the host data path and game network checks passed at startup.
- Whether Thunderstore and Hexium are enabled and reachable, when each last synced,
  and whether its latest refresh failed or its catalogue is stale.
- When Steam last reported a build.
- Whether the external URL lets a browser store the panel's session cookies.
- Whether each running server publishes the UDP ports it was allocated.
- Whether a game server can reach a cloud provider's metadata service, or an address on
  your LAN that you name.

The page opens with one line saying what needs attention: failing checks, warnings, checks
not measured and servers with problems, then how many checks passed, or **Everything
passing**. Under **Checks**, each group
lists its problems first; its passing checks fold into a line such as **5 passing**, which
opens them.

The server table includes the last reported free space, container restart count, and
last exit code, including out-of-memory termination, under **Free space, restarts and
links** below each server. That line is open for a server with problems and folded for
the rest. A server whose container runs another image than `game.image` says so under its
name; recreate the container to move it. A failed mod read or container inspection says
**Could not check** and shows its error. Server links open the overview, backups, or mods.
**Failed operations** opens job details without leaving diagnostics: the error and its
code, who started the job, how long it ran, its outcome, and a link to the screen to check
next when the operation has one. **No error details recorded.** appears only for a failed
job with no error and no message.

**Show problems only** hides passing checks and servers without reported problems.
Missing measurements remain visible for running servers. The latest registry refresh
outcome is recorded from the first refresh after upgrading.

Every entry states where its answer came from and when it was measured: `startup` for a
check the panel recorded when it started, `job` for one the deep checks recorded. Each live
probe waits at most five seconds, so a Docker engine or registry that hangs shows as failing
rather than stalling the page. An entry marked
`unknown` was never measured. Read it as a missing answer, not as a pass.

**Run deep checks** repeats the host data path, game network, and Steam checks, looks up a
public name and tries two addresses from the game network. Each starts a temporary container, so it runs as a job
instead of during a page load. The job succeeds even when a check fails, so no failed-job
alert fires; the result is on this page.

The two address checks open a TCP connection from a temporary game container, waiting up
to three seconds:

- **Cloud metadata from game servers** tries `169.254.169.254:80`, where cloud providers
  hand a machine its credentials.
- **LAN from game servers** tries the address in
  [`VALMIN_GAME_LAN_PROBE_ADDRESS`](configuration.md#daemon-settings), such as your router's
  IP and port 80. Without one it reads **not checked**, never as safe.

A connection that opens, or one the address refuses, is a warning: a refusal still means a
packet got there. Its entry links to
[keep game servers off your LAN](advanced-network-setup.md#keep-game-servers-off-your-lan).
No answer within three seconds passes, but it is not proof that the address is blocked:
nothing may be listening there. Outside a cloud, the metadata check usually gets no answer.
A firewall rule that rejects rather than drops looks like a refusal. Any other answer, such
as a network that reports no route to the address, reads as unknown with the message shown
beneath it.

**Name lookups from game servers** resolves `api.steampowered.com` from a temporary game
container set up as a game server is. A failure is a warning: crossplay and mods that look up
names fail too. Under a [sandboxed runtime](sandboxed-game-servers.md#dns), check
`VALMIN_GAME_DNS` and that a firewall on the game network lets those resolvers through.

Published ports are not proof that players can connect. The page compares the ports a
server was allocated against the ports Docker publishes for it, inside this host. It cannot
test your router or firewall; see
[game server runs but players cannot connect](#game-server-runs-but-players-cannot-connect).

### Support bundle

**Download support bundle** produces a zip file for a bug report. It contains the
diagnostics report, the applied schema history, and the daemon's settings.

The bundle is built to be posted unedited. It does not collect secrets, the database DSN,
the master key path, absolute filesystem paths, the external URL's host, world names,
player identifiers, or any console output. Facts derived from those paths, such as free
space, filesystem type, and the UID the daemon runs as, are reported in their place.

Servers are named `server-1`, `server-2` and so on, by their position in the report; their
ids, which are random, stay. Image references other than the shipped `valmin/valheim` and
`steamcmd/steamcmd`, and a Thunderstore URL other than `https://thunderstore.io`, read
`custom`, followed by the image digest when the reference has one. A shipped image keeps
a `dev`, `latest` or version tag; any other tag reads `custom`.

It also omits the verbatim error text from a failed check, because those messages name
filesystem paths. That text is on the diagnostics page. Quote the part you are willing to
share.

When you cannot sign in, produce the same bundle from the command line. Use `-T` so the
zip is not written through a terminal:

```sh
docker compose exec -T valmind valmind diagnose > valmin-support.zip
```

If the panel container will not stay running, use a one-off container instead:

```sh
docker compose run --rm --no-deps -T valmind valmind diagnose > valmin-support.zip
```

Neither form needs a session, and neither opens the panel's database, so the checks
recorded at startup and the last Steam result report `unknown`. The configuration, data
root, and Thunderstore checks still run. The Docker checks run when the socket answers and
report `unknown` when it does not, which is itself the answer you are looking for on a host
where the panel will not start. The whole run stops after a minute.

`valmind diagnose` reads the same configuration as the daemon. When that configuration
is invalid, it prints the same error the daemon does and writes no bundle; fix the
setting it names first.

## Inspect the deployment

Run from `deploy/` on the server:

```sh
docker compose ps
docker compose logs --tail=100 valmind caddy docker-proxy
docker compose exec valmind valmind version
docker compose exec valmind valmind healthcheck
```

The last two commands require a running panel container. If it is restarting,
read its logs first. `valmind diagnose` writes the same facts as a
[support bundle](#support-bundle). Caddy waits for the panel's healthcheck, so a panel startup
failure can also leave HTTPS unavailable. Remove setup tokens and other credentials
before sharing logs.

## Registry says denied or an image is missing

A registry `denied` response can mean the image is private or the reference is
unavailable. It does not establish that your Docker installation is broken. If the panel
is running, [Diagnostics](#check-the-diagnostics-page) reports which of the two configured
images are present on the host.

For an installation from source, build both images from the repository root:

```sh
make panel-image game-image
```

Use their local names in `deploy/.env`:

```dotenv
VALMIN_IMAGE=valmin/valmind:dev
VALMIN_GAME_IMAGE=valmin/valheim:dev
```

Then run `sudo ./deploy/prepare-host.sh /srv/valmin` from the repository root,
substituting your configured data directory. The script obtains missing game and
SteamCMD images; it does not build images or obtain the panel image.

For the published images, `denied` from `ghcr.io` usually means the release tag does
not exist; check the tag against the [releases page](https://github.com/valminhq/valmin/releases).
`toomanyrequests` is an anonymous pull limit, common from shared or CGNAT addresses:
run `sudo docker login` for that registry (`docker.io` for SteamCMD, Caddy and the
socket proxy) and run the same command again.

If you intentionally use a private registry, authenticate with that registry and
verify the exact image reference. The script runs Docker as root, whose registry
credentials and Docker context can differ from your login user's. This deployment
expects both to reach the same local Docker Engine.

## The install script stops

The install script checks the host before it downloads or writes most things. After
any of these errors, fix the cause and run the same command again; it continues an
install that has not finished.

| Message                                         | Fix                                                                                                                                         |
| ----------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------- |
| `cannot reach github.com` / `cannot download`   | Check the host's DNS and internet access. Behind an HTTP proxy, see [quick install](installation.md#quick-install).                         |
| `no published release yet`                      | Pass `--version` with a tag from the [releases page](https://github.com/valminhq/valmin/releases).                                          |
| `cannot pull ghcr.io/…`                         | See [registry errors](#registry-says-denied-or-an-image-is-missing).                                                                        |
| `port 80 is already in use` (or 443)            | Stop the other web server. For a LAN address, you can pass `--http-port 8081 --https-port 8443` instead; a public certificate needs ports 80 and 443 reachable from the internet. |
| `… is already routed on this host`              | A LAN, VPN or Docker network uses that range. Pass `--subnet-prefix` with a free pair, such as `172.30`.                                    |
| `a network named valmin-games already exists`   | Left by `make dev`. Remove it with `docker network rm valmin-games`.                                                                        |
| `… is not owned by 10000:10000`                  | The data directory was created by another account. Remove it if it is empty, or pass another `--data-root`. See [ownership](#data-directory-ownership). |
| `the default route goes through VPN interface`  | Pass `--domain` with the address browsers will use.                                                                                         |
| `cannot detect this host's address`             | Pass `--domain`.                                                                                                                            |
| `… does not resolve`                            | Create the DNS record first, or pass `--local` for a hostname only your LAN resolves.                                                       |
| `… is already installed in /opt/valmin`         | An earlier run finished. To upgrade, run it with `--upgrade`; see [update the panel](operations.md#update-the-panel-or-game).              |
| `no install made by this script`                | `--upgrade` found no finished install in `--dir`. Pass the `--dir` you installed to, or upgrade [by hand](operations.md#update-the-panel-or-game). |
| `… is older than the running …`                 | `--upgrade` never goes back. To roll back, follow [update the panel](operations.md#update-the-panel-or-game).                              |
| `another Valmin stack` / `already holds a Valmin database` | An installation from source uses that stack or data directory. Upgrade it instead, or install with another `--data-root`.     |
| `Docker runs with iptables disabled` (warning)  | Remove `"iptables": false` from `/etc/docker/daemon.json`; without it, published ports and container downloads do not work.                 |

If the stack does not start, the installer prints where to look:
`docker compose logs valmind caddy` from `/opt/valmin`. Fix the cause and run the
installer again.

## Containers cannot reach Steam or Thunderstore

The host can download but server installs or mod downloads fail or stall. Run
**Diagnostics → Run deep checks**: it asks Steam for the current build through
SteamCMD and checks the mod registries from the panel's own container.

- **DNS.** When the host resolves only through a resolver on the host itself, such as
  dnsmasq on `127.0.0.1`, containers cannot use it, and Docker falls back to Google's
  public DNS, which some networks block. Set `"dns": ["<your router or DNS server>"]`
  in `/etc/docker/daemon.json` and restart Docker.
- **MTU.** On links with an MTU below 1500, such as some VPS networks and PPPoE, small
  requests succeed while large downloads stall. Set `"mtu"` in `daemon.json` to the
  host interface's MTU (`ip link`), and add the same value to each network in
  `compose.yaml` as `driver_opts: {com.docker.network.driver.mtu: "1450"}`.

## The mod catalogue is empty or out of date

The panel searches its own copy of each registry's index and refreshes it on the
interval set by `VALMIN_THUNDERSTORE_SYNC_INTERVAL`, six hours by default. A fresh
install has no catalogue until that first refresh finishes, and the **Mods** screen
says which registry it is still waiting for.

The catalogue is the file `cache/catalogue.db` under the data root. It holds nothing the
registries cannot send again, so deleting it, with its `-wal` and `-shm` files, while the
panel is stopped is safe: the panel creates it empty and the startup refresh fills it. With
`VALMIN_THUNDERSTORE_SYNC_INTERVAL=0` there is no startup refresh, so an admin starts one.

Diagnostics shows the latest refresh result for each registry separately. A run that
fails for one registry still records the other, and the panel keeps serving the last
index it stored. A catalogue older than two refresh intervals is marked out of date.

If one registry is permanently missing from search, check it is enabled and that its
`base_url` is reachable from the panel container. The daemon refuses to start on an
absolute-URL failure, so a running panel with a missing registry points at a network
or upstream problem rather than a typo.

Hexium serves no cache validators, so it re-downloads its whole index on every
refresh by design. That is expected traffic of a few megabytes per interval and not
a fault; set `VALMIN_HEXIUM_ENABLED=false` if it is unwanted.

A mod download that fails with "download exceeds size limit: … downloaded N bytes,
mod_versions declared M" is not a size cap: the registry now serves different bytes under
that version than the catalogue recorded, because Hexium republishes versions in place. An
admin can refresh the catalogue with the button beside **Catalogue updated** on **Browse
mods**; otherwise the next scheduled refresh fixes it. Then try again.

## A profile code is not found

Pasting an r2modman or Gale code under **New from template** answers that no profile has
the code when neither Thunderstore nor Hexium serves it. Profile codes expire, so ask for a
new one. If the answer says the registry could not be reached, check the registry on the
diagnostics page and try again. Profile codes use the registries' experimental endpoints,
which can change without notice.

## Data directory ownership

The panel and game containers use UID/GID `10000:10000`.
[Diagnostics](#check-the-diagnostics-page) reports the account the daemon itself runs as.
Inspect the configured host directory:

```sh
stat -c '%u:%g %a %n' /srv/valmin
```

For a newly created directory, `prepare-host.sh` sets ownership to `10000:10000`
and mode `2775`. It refuses to change an existing directory's ownership.

If the directory belongs to this Valmin installation and the reported owner is
`10000:0`, fix the top-level group and inheritance:

```sh
sudo chgrp 10000 /srv/valmin
sudo chmod 2775 /srv/valmin
```

Rerun `prepare-host.sh` with that path. These commands do not change files inside
the directory. If existing saves have different ownership, stop their server and
inspect those files before correcting them. Do not recursively change ownership
of an unrelated directory to make the check pass.

## Host data path check fails

`VALMIN_DATA_ROOT` is the path inside the panel container. `VALMIN_DATA_HOST_ROOT`
is the same directory as seen by Docker on the host. Compose derives the latter
from `VALMIN_HOST_DATA_ROOT` in `.env`.

For example, a bind mount `/mnt/games/valmin:/srv/valmin` needs `/mnt/games/valmin`
as the host root. Verify the configured game image exists too: the path check
uses that image to read a temporary file through Docker. See [configuration](configuration.md#compose-and-data-paths).

This check runs at every startup, and the panel does not start when it fails. On a running
panel, [Diagnostics](#check-the-diagnostics-page) shows when it last passed, and
**Run deep checks** repeats it.

## HTTPS and certificate errors

Use the exact address configured for the panel: for example,
`https://192.168.1.100`, on port 443. Do not use `https://192.168.1.100:8080`.
For LAN access, set `VALMIN_TLS='tls internal'` and recreate changed services with
`docker compose up -d`.

Different errors need different fixes:

| Symptom                                         | Next step                                                                                                                                            |
| ----------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------- |
| Connection refused or timed out                 | Check `docker compose ps`, the host firewall, the IP, and WiFi client isolation.                                                                     |
| Unknown issuer or untrusted certificate         | [Trust Caddy's local CA](installation.md#trust-the-local-certificate) on the client.                                                                 |
| Certificate belongs to a different address      | Make the browser URL match `VALMIN_DOMAIN`, then apply any configuration changes.                                                                    |
| Blank white page                                | The browser address is not `VALMIN_DOMAIN`, and Caddy answers an unknown address with an empty page. Use the configured name, or [change it](installation.md#choose-the-panel-address). |
| Generic “Secure Connection Failed”              | Record the browser's exact error code. Check Caddy logs; a TLS handshake failure is not necessarily a trust problem.                                 |
| Login succeeds but immediately returns to login | Use HTTPS. Browsers reject the panel's Secure cookies on non-localhost HTTP. [Diagnostics](#check-the-diagnostics-page) warns about this.            |
| `403 origin_rejected`                           | Match the configured external URL to the browser's scheme, address, and port: set `VALMIN_EXTERNAL_URL` when the port is not 443. See [custom HTTPS ports](configuration.md#use-a-different-https-port). |
| Public domain: Caddy logs ACME or challenge errors | Check that the domain's A record, and any AAAA record, point at this host; the CA tries IPv6 first. Forward public ports 80 and 443 to the same ports on the host. With another public port, or behind CGNAT, use the [DNS challenge](configuration.md#certificates-through-your-dns-provider). |
| Caddy keeps restarting with `module not registered: dns.providers.…` | `VALMIN_ACME_DNS` names a provider that `VALMIN_CADDY_IMAGE` was not built with. [Build an image](installation.md#public-domain-on-another-router-port) with that provider's module. |
| DNS challenge: Caddy logs a timeout while `checking DNS propagation` | Caddy's resolver cannot reach the provider's name servers. In `deploy/Caddyfile`, replace the `{$VALMIN_TLS}` line with a `tls` block holding `resolvers 1.1.1.1 8.8.8.8`, run `docker compose restart caddy`, and carry the edit over after an upgrade. |
| Public domain works outside the LAN but not inside | The router lacks NAT loopback. Point the name at the server's LAN IP in local DNS or the hosts file.                                |

Caddy logging `certificate obtained successfully` confirms issuance, not that your
client trusts the certificate. “Certificate installed properly in linux trusts”
refers to the Caddy container. The `certutil` and Java trust messages do not mean
certificate issuance failed.

From a client with curl, check the response and certificate error:

```sh
curl -v https://192.168.1.100/healthz
```

Replace the IP with your configured address. With the exported CA file on that
client, verify explicitly:

```sh
curl --cacert valmin-root.crt https://192.168.1.100/healthz
```

A working connection returns `ok`. If this works but the browser fails, check the
browser's CA trust settings. If TLS itself fails, capture the curl error and the
browser error code before changing certificates.

## Setup token is rejected

The token expires after 15 minutes and changes on every restart until the first
administrator exists. From `deploy/`:

```sh
docker compose restart valmind
docker compose logs --tail=80 valmind
```

Use the newest token. Once setup is complete, restarting does not reopen it.

## Sign-ins are blocked for an account

The panel refuses an account's sign-ins for a short while after too many failed attempts for
it from any address: 30 in a minute. The sign-in page then says to try again shortly, and
anyone who signed in to the account from the same browser before can still sign in there. The
audit log records **Sign-ins blocked** with the address of the first refused attempt, and an
administrator can have the **Sign-ins blocked** event sent to a destination from the
administration page. If the attempts are not yours, change the account's password; if they are
a person who forgot it, wait a minute and use the right one, or
[reset the password](#reset-an-account-password).

## Reset an account password

While you are signed in, change your own password from the account menu instead; see
[change your password](usage.md#change-your-password). The command below is for an account
you cannot sign in to.

From `deploy/`:

```sh
docker compose exec valmind valmind admin reset --username YOUR_USERNAME
```

The command prints a new password and revokes that user's sessions. If the panel
cannot stay running, the recovery command can run in a one-off container:

```sh
docker compose run --rm --no-deps valmind valmind admin reset --username YOUR_USERNAME
```

Run beside a panel that is up, the command uses the panel's database as it is and changes no
schema, so run it with the image the panel runs. Recovery needs the configured database and
writable data directory, but does not need a working Docker proxy connection from the panel.

## Panel does not start after an upgrade or restore

The panel exits at startup and the log shows one of these errors.

`migrations: database was written by a newer valmind: ...` means this build is older
than the database. Run the newer build again, or
[roll back](operations.md#update-the-panel-or-game) by restoring the
`backups/panel-pre-*.db` copy taken before the upgrade.

`back up the database before migrating: ...` means the panel could not copy the
database before a migration. Check free space and that the panel account can
write `backups/` under the data root.

`master key: master key file is missing at ...` means `secret.key` is gone but the
database already uses a key. The panel does not create a new one.

`master key: the master key does not match this database; ...` means `secret.key`,
`VALMIN_MASTER_KEY`, or `VALMIN_MASTER_KEY_FILE` holds a different key from the one
the database was set up with.

For both key errors, restore the `secret.key` backed up with this `panel.db`. If the
key is lost for good, see
[Recover from a lost master key](operations.md#recover-from-a-lost-master-key).

## Panel does not start with a sandboxed runtime

`startup gate: game network self-check: could not run a probe container under runtime ...`
means Docker cannot run `VALMIN_GAME_RUNTIME`. `unknown or invalid runtime name` says the
runtime is not registered: compare `docker info --format '{{json .Runtimes}}'` with the
setting, and see [sandboxed game servers](sandboxed-game-servers.md). Any other message is
the runtime failing to start a container; for Kata, check that `/dev/kvm` exists. To start
the panel meanwhile, remove the setting and run `docker compose up -d`.

## The data disk is full

When the data root has less free space than `data.free_space_floor_bytes` (2 GiB by
default), the panel still starts, and its home page shows the low-disk condition. Mod
installs, game updates, new servers, clones, backups, restores, world imports, world
tools and setup saves, restores and rollbacks are refused with `insufficient_disk` until there is
room again. Starting and stopping servers, editing configs and deleting backups, worlds,
setups and servers still work, so delete what you no longer need from the panel.
[Prune the cache](operations.md#reclaim-cache-space) too: old game builds and mod archives
nothing uses are often the largest thing on the disk. A game version a server still keeps can be
deleted there too, under [Older game versions](operations.md#older-game-versions). The refusal lifts as soon as enough
space is free, without a restart.

**There is not enough free disk space: this needs about …** means that one job would not fit, even
above that floor. A game update, for example, needs room for the download, a second copy of the
game, the mods and a world backup until it is done. The message also says how much other running
tasks still need: when they finish, try again. A request refused this way stopped and changed
nothing.

## A rollback could not be finished

A server that shows **This server needs a check** after a rollback has files that could not be
moved, and the message gives the reason. The server cannot be started until they are. Fix the
reason, then choose **Check this server**: it finishes the rollback when the version was already
recorded, and puts the old files back otherwise. A restart of the panel does the same.

- `the server is running although this instance is recorded as stopped`: the game was started
  outside Valmin. Files are not replaced under a running game, so run the `docker stop` command
  from the message on the host. It lets the game save first, as a stop in the panel does. When the
  rollback also restores a world, **Check this server** then puts that world in place, and
  everything played since the rollback is lost. To keep it, copy the server's
  `worlds/worlds_local` folder elsewhere before you check.
- `no space left on device`: free some space, as under
  [The data disk is full](#the-data-disk-is-full).
- `permission denied`: something changed the owner or the rights of the server's folder. The panel
  needs uid 10000 to own it.
- `a job of this server is still running`: wait until that job ends.

A job that says `a job ended without being recorded; restart the panel to settle it` waited for one
whose end could not be written, for example because the disk was full. Free some space, then restart
the panel. It then finishes or undoes what that job left.

Do not delete the server's `.rollback` folder: it holds the only copy of the replaced files.

## A backup needs a look

The [world check](operations.md#world-check) found something in the world when the backup was
made. The backup is kept either way. Read what the box on **Backups** lists, then open the
server's console and look at the log around the time of the backup:

- A crash, an out-of-memory kill or a disk-full warning near the last save means the world
  was probably written short. Stop the server and restore the newest backup without a warning
  from before the warnings began. A later one without a warning may be an unchecked safety copy
  of the damaged world.
- A mod or console command that deleted or reset zones, or a world swapped by hand, explains a
  smaller world. Choose **Acknowledge** on the backup so later backups compare against it.

If every new backup is flagged, the world on disk is still damaged: restore before the next
backup runs.

## A container is not claimed by any server

The server list names a container Valmin created but has no record of, for example after
restoring an older `panel.db`. Choose **Review and recover**. If its image was removed (for
example by `docker rmi -f`) or its files are gone from the data directory, the page says so and
offers **Remove container** instead; see
[Recover an unclaimed server](usage.md#recover-an-unclaimed-server). Until it is recovered or
removed, it keeps its UDP ports.

## A game server does not start or mods do not load

When a start fails, or a running server's mods did not load or crashed while loading, the top of
the server's **Overview** explains what the panel observed, for users who can read the console. The first
cause is open and the others fold under it. Each explanation quotes the log line it rests on,
lists what to do, and links to the screen where you fix it. It covers:

- The kernel stopped the server for running out of memory.
- A mod failed to load. Mods skipped because of it are listed under it, not as separate failures.
- A mod crashed while loading. The loader counts it as loaded, but it may work only in part. The
  error that stopped it is quoted.
- The server exited before it was ready. The first error the mod loader recorded is quoted,
  otherwise the last line the server printed.
- The start timed out while the server was still running. The first start after a game update
  may still be converting the world.
- A modded server started without its mod loader running.

Below the explanation, the overview lists
[what changed before the start](usage.md#find-out-what-changed-before-a-failed-start) and offers
to undo it, or to disable the mod at fault.

Anything else shows up only in the console itself. The same explanation is available from
`GET /api/v1/instances/{id}/diagnosis`. For the full story, **Download log** on the console
saves the server's whole recorded log, and **Loader log** on the **Mods** page saves the mod
loader's own log; see [when a mod does not load](usage.md#when-a-mod-does-not-load).

A start that fails with Docker's "port is already allocated" names the UDP port another
program holds. When choosing ports for a new server, the panel skips ports its own servers
and running containers use. It cannot see a program on the host outside Docker, or a stopped
container that publishes the port once started. Stop that program, then start the server
again.

## The world was saved by a newer game

"This world was saved by a newer Valheim" means the installed game is older than the one that last
saved the world. An older game does not say that it cannot open such a world. It starts a new, empty
one in its place, and what is played there can be deleted at a later start. Valmin compares the two
before anything changes:

- **Start** is refused and the server stays stopped. An administrator can
  [start it anyway](#start-a-server-on-a-world-its-game-cannot-read).
- **Restart**, by hand or on a schedule, is refused and the server keeps running. A scheduled run is
  listed as skipped, with the reason.
- **Stop and back up** and a scheduled backup of a running server are refused, because it could not start
  again afterwards. **Back up without stopping** still works, and so does any backup once the server is
  stopped. Cloning a running server and starting it again is refused too, and so is a **Stop** step in a
  scheduled sequence that starts the server again later.
- **Update the game** to an older build is refused and the server keeps the build it has, unless an
  administrator confirms it. A scheduled update and an update test are never confirmed.
- **Restoring a backup**, rolling back with its world, and **importing a world** are refused, and the
  current world stays.

It usually follows a switch to an older Steam branch, or a world brought from a server or a computer
with a newer game. There are three ways out:

- Install a game that reads the world: choose the newer branch under **Settings**, **Game version**,
  then **Update the game** on the overview.
- Keep the older game and [restore a backup](operations.md#restore-a-backup) it can read. **Backups**
  shows the game each world was last played on, and does not offer **Restore** for one that is too new.
- Start the server on it anyway, for example to play a new world on the older game.

A world folder that was only left beside the older game's `.db` and `.fwl` files counts too, because
the game picks between the two by file date. Move the one you do not want out of `worlds_local`, or
into a folder of its own there.

A game that does not state which worlds it opens is never refused. When the server has a world, the
start's job log then says that it was not checked.

### Start a server on a world its game cannot read

When **Start** is refused, a dialog names both games and, for someone who may restore backups, the newest
consistent backup without a warning that the installed game can read. **Backups** may list others. An administrator can also choose **Start anyway** there, after typing
the server's name.

- **Back up the world first** is on. Valmin takes a backup, keeps it until you delete it, and starts the
  server only if the backup succeeded.
- The game then starts a new, empty world. What is played in it can be lost at the next start.
- The confirmation counts for this one start. **Restart**, a scheduled start and every later start are
  refused again, and a backup of the running server has to use **Back up without stopping**. Docker
  restarts a server that crashed by itself, and Valmin cannot ask before that.

To go back, stop the server, install the newer game and, before you start it, restore the backup taken
before the first **Start anyway**. A later one can hold both worlds, which its **Needs a look** box says,
and the game opens the one with the newer file date: the world made on the older game.

## The server started a new world

The **World not loaded** alert means the game found no data for the saved world and started a new, empty one.
Stop the server first: another start can delete what was played since. Then do one of these:

- [Restore a backup](operations.md#restore-a-backup) from before the time the alert names.
- Bring back the copy the game itself moved aside, if there is one. It lies in the server's
  `worlds/worlds_local` folder as `<world>_backup_<date>-<time>`, and **Backups** lists it under
  [**Worlds on disk**](usage.md#worlds-on-disk), **Game backups**.
- Go on with the new world: press **Keep this world** on the server's overview.

If the world's files were deleted or moved on the host, or its disk was not mounted, the game also finds
nothing and the same alert opens.

### A world from before Valheim 1.0

Valheim 1.0 can move a good world aside while it upgrades it, or at the start after that. In our tests with
1.0.32 and a small world, that happened when other files of the same world lay beside it:

| Start                              | Beside the world                                         | Result                                     |
| ---------------------------------- | -------------------------------------------------------- | ------------------------------------------ |
| First start on 1.0                 | Nothing                                                  | The world loaded                           |
| First start on 1.0                 | A `.fwl.old` file or one of the game's automatic backups | Sometimes loaded, more often moved aside   |
| Second start, after a good upgrade | The `<world>_backup_…` files the upgrade leaves          | Moved aside each time                      |
| Second start, after a good upgrade | Nothing                                                  | The world loaded                           |

So restoring the same backup again may not help. With the server stopped, before its first start on 1.0 and
again before the second:

1. Back up the server from **Backups**.
2. In `worlds/worlds_local`, make a folder such as `kept`.
3. Move every `<world>_backup_…` file and folder into it, and every `<world>.db.old` and `<world>.fwl.old`.
   Leave the world itself: the `<world>.db` and `<world>.fwl` files before the upgrade, the `<world>` folder
   after it.
4. Start the server, and check that no **World not loaded** alert appears.

If the world was already moved aside, first bring it back: on **Backups**, under
[**Worlds on disk**](usage.md#worlds-on-disk), open **Game backups** and choose **Restore** beside the newest copy
that has the size of your world. Then do the steps above before you start the server.

## A game install or update fails on a branch

`Failed to set beta '<branch>'` in the job's error means Steam refused the branch: its
password is wrong, or the branch does not exist right now. A test branch such as
`public-test` exists only while the game's developers run a test, and they can change its
password. Enter the current name and password under **Game version** on the **Settings**
page, or pick a listed branch.

`steam installed branch public ... when <branch> was asked for` means SteamCMD reported
success but installed another branch. Nothing was published; run the update again.

## A game download looks stuck or fails

While SteamCMD downloads a build, the job's progress line says how much it has put on disk
and for how long it has run, every 15 seconds. A test or apply that is waiting on the
download shows the same line after its own. A number that keeps rising is a download that is
still moving; one that stays put for a long time is worth checking with `sudo docker ps
--filter label=io.valmin.throwaway=steamcmd`, which lists the helper while it runs.

A failed attempt is retried twice, and each retry is written to the job's log. When all three
fail, the job's error carries the last lines SteamCMD printed.

## Game server runs but players cannot connect

Start with **Check reachability** on the server's connection card (see
[check that friends can connect](usage.md#check-that-friends-can-connect)): it tells you whether
the server answers on its public address, and lists the usual causes when it does not (a missing
port forward, a firewall, a router without NAT loopback, carrier-grade NAT).
Then check the assigned UDP port pair, firewall/NAT rules, server password, client
mod versions, and that players chose the server's branch in Steam (Valheim's
**Properties**, **Betas**). [Diagnostics](#check-the-diagnostics-page) confirms only the first hop: that
Docker publishes the ports the server was allocated. Only the server's
**Check reachability** button tries the public address, and it does so from this host. Wait for the panel to report the server ready, then check its game
logs. The panel's HTTPS port is unrelated to the game's UDP ports.

## Console commands are unavailable or fail

The note under the console input says why it is disabled: the server lacks the
`Tristan-ValheimRcon` mod, your role cannot send commands, or the server is not
running. See [send server commands](usage.md#send-server-commands). When a command
is refused:

- **Some values are invalid**: the command is empty, over 1,024 bytes, or not
  allowed for your role.
- **This action is unavailable in the server's current state**: the server is not
  running. Start it and wait until it is ready.
- **Too many requests**: the server's command limit was reached. Wait a minute.
- **Valmin is temporarily unavailable**: the panel could not reach or sign in to the
  mod. Check that `BepInEx/config/org.tristan.rcon.cfg` has a `Port` under
  `[1. Rcon]` and that the game network check on
  [Diagnostics](#check-the-diagnostics-page) passes. The daemon log entry with the
  error's request ID names the cause.

## A setting shows Hidden, or sharing and comparing are missing

A member without `config.edit` on a server sees credentials in mod settings as **Hidden**:
settings named like a password, token, secret, API key or webhook, values that look like a
URL, a bot token or a long key, and every setting of the RCON plugin's file and of
**Server root** files. A harmless URL, such as a mod's update address, is hidden as well.

**Share as a template** on **Settings** and **Compare with another server** need
`instance.settings`, `mods.list` and `config.edit`, on both servers for a comparison. An
administrator grants `config.edit` on the server's **Panel access** page; see
[give access on a server](usage.md#give-access-on-a-server).
