# Install Valmin

[Documentation](README.md) / Install Valmin

Run the commands on the machine that will host your servers. The
[quick install](#quick-install) runs the published images with one command. The rest
of this guide builds the images from a checkout instead; Go and Node.js run inside the
build containers, so you do not need to install them on the host.

## Requirements

- Linux x86-64 with Docker Engine and Docker Compose v2.18 or later. Git and Make only to
  install from source.
- Permission to run Docker commands and `sudo` for the initial host setup.
- Storage for installations, saves, and backups. Below 2 GiB free, the panel refuses
  installs, updates and backups; allow additional space for each server and its backup
  history.
- Memory for the host and each server. The default per-server limit is 4096 MiB.
- TCP ports 80 and 443 available on the host, or [custom ports](configuration.md#use-a-different-https-port).
- Outbound access to container registries, Steam, and the mod registries
  (`thunderstore.io` and `valheim.hexium.gg`; mod downloads come from their CDNs).

Check Docker before proceeding:

```sh
docker info
docker compose version
```

The supplied deployment uses the host's local Docker daemon and UID/GID
`10000:10000`. The socket proxy restricts Docker API access, but creating containers
still gives the panel root-equivalent access to that host.

## Quick install

```sh
curl -fsSL https://github.com/valminhq/valmin/releases/latest/download/install.sh | sudo sh
```

The script installs the latest release. It:

1. Checks Docker, ports 80 and 443, and the Docker subnets before it changes anything.
2. Downloads the release's deployment files into `/opt/valmin` and verifies them
   against the release checksums.
3. Pulls `ghcr.io/valminhq/valmind` and `ghcr.io/valminhq/valheim` for that release
   and pins both by digest in `/opt/valmin/.env`.
4. Creates the `valmin` account (UID/GID `10000`) and the data directory `/srv/valmin`.
5. Starts the stack and prints the setup token and the address to open.

By default the panel address is this host's LAN IP with a local certificate. Pass
options after `sh -s --`:

```sh
curl -fsSL https://github.com/valminhq/valmin/releases/latest/download/install.sh \
  | sudo sh -s -- --domain valmin.example.com
```

| Option            | Default             | Meaning                                                                                |
| ----------------- | ------------------- | -------------------------------------------------------------------------------------- |
| `--domain`        | The host's LAN IP   | Browser hostname or IPv4 address. A hostname gets a public certificate.                |
| `--local`         | Off                 | Use Caddy's local CA for a hostname that is not public.                                |
| `--data-root`     | `/srv/valmin`       | Data directory on the host.                                                            |
| `--dir`           | `/opt/valmin`       | Where `compose.yaml` and `.env` go.                                                    |
| `--version`       | The latest release  | Release tag to install, such as `v1.7.0`.                                              |
| `--http-port`     | `80`                | Host port for HTTP.                                                                    |
| `--https-port`    | `443`               | Host port for HTTPS. For a LAN address the script also sets the matching browser origin; a public domain keeps port 443, forwarded by the router. |
| `--subnet-prefix` | `10.89`             | First two octets of the [Docker subnets](advanced-network-setup.md#change-the-docker-subnets), such as `172.30`. |
| `--upgrade`       | Off                 | [Upgrade](operations.md#update-the-panel-or-game) an install made by this script.      |
| `--restore FILE`  | Off                 | Install from an [installation export](operations.md#move-to-a-new-host) of another host. |

If the script stops, its message names the problem and usually the option that fixes
it; see [install script errors](troubleshooting.md#the-install-script-stops). Fix the
cause and run the same command again: it continues an install that has not finished.
Behind an HTTP proxy, `sudo` drops your
proxy variables; pass them through with `sudo HTTPS_PROXY=$HTTPS_PROXY sh`, and
configure [Docker's own proxy](https://docs.docker.com/engine/daemon/proxy/) for image
pulls.

Then [create the administrator](#start-the-panel-and-create-an-administrator) with the
printed token, [trust the local certificate](#trust-the-local-certificate) for a LAN
address, and [check network access](#check-network-access). Run the Compose commands
in this guide from `/opt/valmin` instead of `deploy/`.

## Build the images

```sh
git clone https://github.com/valminhq/valmin.git
cd valmin
make panel-image game-image
cp deploy/.env.example deploy/.env
```

Copy the example only for a new installation; it would overwrite an existing `.env`.
Keep these image settings for the images you just built:

```dotenv
VALMIN_IMAGE=valmin/valmind:dev
VALMIN_GAME_IMAGE=valmin/valheim:dev
VALMIN_HOST_DATA_ROOT=/srv/valmin
```

No registry login is needed for these two local images. The game image contains
runtime libraries; SteamCMD downloads Valheim when you create a server.

To use published images instead, set both to the same release, pinned by digest:
`ghcr.io/valminhq/valmind@sha256:…` and `ghcr.io/valminhq/valheim@sha256:…`.

## Choose the panel address

The panel answers only at the address you set here, so pick it by who should reach the
panel:

| Setup                                      | Who can open the panel                          | Router                                       |
| ------------------------------------------ | ----------------------------------------------- | -------------------------------------------- |
| [LAN only](#local-wifi-or-lan)             | Your network, once each device trusts Caddy's local CA | Nothing to change                     |
| [LAN only, trusted certificate](#lan-only-with-a-trusted-certificate) | Your network, with no certificate step; needs a DNS name | Nothing to forward; perhaps a DNS rebind exception |
| [Public name](#public-domain)              | Anyone on the internet                          | Forward ports 80 and 443                     |
| [Public name on another port](#public-domain-on-another-router-port) | Anyone on the internet | Forward another port, such as 15732 |

Not sure? Start with LAN only; you can [change the address later](#change-the-address-later).

Edit `deploy/.env` for the setup you chose; after the [quick install](#quick-install) the file
is `/opt/valmin/.env`. Keep shell values containing spaces in quotes because
`prepare-host.sh` also reads this file.

### Local WiFi or LAN

Use the server's LAN IP, replacing the example with your own:

```dotenv
VALMIN_DOMAIN=192.168.1.100
VALMIN_TLS='tls internal'
```

You will browse to **https://192.168.1.100**, on port **443**. Reserve the server's
IP in your router's DHCP settings so it does not change. No router port forwarding
is needed for clients on the same LAN. Allow HTTPS through the host firewall;
guest WiFi or client isolation can block connections between devices.

A local hostname also works if each device resolves it to the server's IP through
local DNS or a hosts-file entry. Use that hostname in `VALMIN_DOMAIN` and in the
browser. Do not include `https://`, a port, or a path in `VALMIN_DOMAIN`.

Caddy tells browsers to use HTTPS only for a year. A browser that has seen this then
offers no way past a certificate warning for that hostname, so with a local hostname,
set `VALMIN_HSTS=max-age=0` until every device trusts the local CA. Browsers ignore it
for an IP address.

Caddy issues a local certificate. After startup, [trust its CA](#trust-the-local-certificate)
on the devices you use to access the panel.

### Public domain

To reach the panel from outside your LAN, or to get a certificate every browser trusts,
give it a public name:

```dotenv
VALMIN_DOMAIN=valmin.example.com
VALMIN_TLS=
```

Point the name's DNS record at your router's public address. A home connection's
address changes from time to time, so keep the record current with a dynamic DNS
client, such as the one in your router. Free dynamic DNS names, such as DuckDNS, work.
A DuckDNS update needs the token from your DuckDNS account page and your name, such as
`example`; `duckdns.org` alone fails. In OpenWrt, put the name in the Domain field, the
full `example.duckdns.org` in Lookup Hostname, and the token in Password. The client's log
shows whether updates succeed.

The panel answers only at `VALMIN_DOMAIN`. Any other address, the server's LAN IP
included, gets a certificate error or a blank page, so devices on your LAN use the name
too. If the name does not work from inside the LAN, the router lacks NAT loopback; point
the name at the server's LAN IP in local DNS or the hosts file.

Caddy proves the name to the certificate authority on public port 80 or 443. Forward
both from the router to the same ports on the server's LAN IP, and reserve that IP in
the router's DHCP settings so the forward keeps working. A router that maps a different
public port to 443 cannot pass this check; use
[public domain on another router port](#public-domain-on-another-router-port) instead.

Forwarding a port puts the panel's sign-in page on the internet. Give every account a
strong password; to limit who can connect, see
[restrict the panel's ports](advanced-network-setup.md#restrict-the-panels-ports). If
your group already uses a single sign-on gateway such as Authelia or Authentik, Caddy can
sign members in through it; see
[sign in through a reverse proxy](configuration.md#sign-in-through-a-reverse-proxy).

### Public domain on another router port

When the panel is reached on another public port, such as 15732, Caddy proves the name
through your DNS provider's API instead of ports 80 and 443. With DuckDNS:

1. Create a name on [duckdns.org](https://www.duckdns.org) and copy the token shown on
   your account page.
2. Keep the name pointing at your public address with a dynamic DNS client, as described
   under [public domain](#public-domain).
3. On the router, forward the public TCP port, here 15732, to the same port on the
   server's LAN IP.
4. Build a Caddy image with the DuckDNS module on the server:

   ```sh
   docker build -t valmin/caddy-dns:local - <<'EOF'
   FROM caddy:2-builder-alpine AS build
   RUN xcaddy build --with github.com/caddy-dns/duckdns
   FROM caddy:2-alpine
   COPY --from=build /usr/bin/caddy /usr/bin/caddy
   EOF
   ```

5. Set these in `.env`, with your name, port and token, changing any of them already
   there:

   ```dotenv
   VALMIN_DOMAIN=example.duckdns.org
   VALMIN_TLS=
   VALMIN_HTTPS_PORT=15732
   VALMIN_EXTERNAL_URL=https://example.duckdns.org:15732
   VALMIN_ACME_DNS='acme_dns duckdns YOUR-DUCKDNS-TOKEN'
   VALMIN_CADDY_IMAGE=valmin/caddy-dns:local
   ```

   `VALMIN_EXTERNAL_URL` is the address browsers use, port included. With the same port
   on the router and the server, devices on your LAN reach that address too, through
   NAT loopback or a local DNS entry for the server's LAN IP. The file now holds the
   token, so make it private with `chmod 600 .env`; after the quick install, where root
   owns it, run the Compose commands with `sudo`.

6. Apply the change. On a running panel, run `docker compose up -d` beside `.env`; on a
   new install, carry on with [prepare the data directory](#prepare-the-data-directory)
   and start the panel there. `docker compose logs -f caddy` shows
   `certificate obtained successfully` once Caddy has the certificate.
7. Open `https://example.duckdns.org:15732` from a device outside your network, such as
   a phone on mobile data, and from one inside it. From a computer,
   `curl https://example.duckdns.org:15732/healthz` answers `ok`.

The forwarded port puts the sign-in page on the internet, as above. Other providers, and
how to update this image, are in
[certificates through your DNS provider](configuration.md#certificates-through-your-dns-provider).
If a step fails, see [HTTPS troubleshooting](troubleshooting.md#https-and-certificate-errors).

### LAN only with a trusted certificate

The DNS challenge also gives a panel that stays inside your network a certificate every
browser already trusts, so no device needs Caddy's local CA. Follow steps 1, 4, 5 and 6
of the previous section, with these differences:

- On your DNS provider's page, point the name at the server's LAN IP, such as
  `192.168.1.100`, and run no dynamic DNS client for it, since that would replace the
  address with your public one.
- Leave out `VALMIN_HTTPS_PORT` and `VALMIN_EXTERNAL_URL`; browsers use port 443.
- Forward no ports on the router.

Some routers, OpenWrt by default, drop a DNS answer that gives a public name a private
address. If the name does not resolve on your network, add it to the router's DNS
rebind protection exceptions.

### Change the address later

To move a running panel to another setup, such as from its LAN IP to a public name, set
the new setup's values in `.env`, and delete `VALMIN_EXTERNAL_URL`, `VALMIN_HTTP_PORT` and
`VALMIN_HTTPS_PORT` when it does not use them: a leftover address makes the panel reject
every sign-in. Then run `docker compose up -d` in the same directory.

The panel answers only at the new address, and the old one shows a certificate error or a
blank page, so tell your group where to find it. Invite links issued before the change
name the old address; give out new ones, or replace the address in the link. An rclone
connection you set up again later shows a new callback URL; register it with the provider.

## Prepare the data directory

From the repository root, after saving `deploy/.env`:

```sh
sudo ./deploy/prepare-host.sh /srv/valmin
```

If you changed `VALMIN_HOST_DATA_ROOT`, pass the same absolute path here. The script
argument defaults to `/srv/valmin`; it does not take the directory argument from `.env`.

The script creates the host account and directory, checks ownership, and obtains
missing game and SteamCMD images. It does not start the panel. Let it create a new
directory instead of creating one as root beforehand.

You normally run this once. It can be rerun to check the host or obtain newly
configured images. Changing only the browser address or TLS setting does not
require rerunning it. For an existing directory with the wrong owner, see
[ownership errors](troubleshooting.md#data-directory-ownership).

## Start the panel and create an administrator

```sh
cd deploy
docker compose config --quiet
docker compose up -d
docker compose ps
docker compose logs -f valmind
```

The panel must become healthy before Caddy starts. The logs should show the
first-run setup token. Press Ctrl+C to leave the log viewer; the containers keep running.

Open the HTTPS address you configured. For a LAN deployment, complete the certificate
trust step below. Enter the setup token and create an administrator account with a
password of at least eight characters.

The token expires after 15 minutes. Until an administrator exists,
`docker compose restart valmind` prints a new token. Use the newest one. After setup,
use [password recovery](troubleshooting.md#reset-an-account-password) if needed.

### Trust the local certificate

For `tls internal`, export Caddy's public root certificate on the server, from `deploy/`:

```sh
docker compose cp caddy:/data/caddy/pki/authorities/local/root.crt ./valmin-root.crt
```

Copy `valmin-root.crt` to each client device. Import it as a trusted certificate
authority in the operating system or browser. In Firefox, open Settings, search
for certificates, and use **View Certificates → Authorities → Import**. Enable
trust for identifying websites when prompted. A browser-specific import covers
that browser; other browsers may need their own trust configuration. See
[Firefox certificate guidance](https://support.mozilla.org/en-US/kb/what-does-your-connection-is-not-secure-mean).

Only copy `root.crt`, never Caddy's private key. The Caddy log message about
installing a certificate refers to its container, not your other devices.
Caddy cannot install trust remotely. See [Caddy's local HTTPS documentation](https://caddyserver.com/docs/automatic-https#local-https).

This is a one-time step while Caddy retains the same CA. Keep the `caddy_data`
volume across upgrades. Replacing that volume creates a new CA and requires
trusting the new root. A generic “Secure Connection Failed” message can also mean
a handshake failure; see [HTTPS troubleshooting](troubleshooting.md#https-and-certificate-errors).

## Check network access

| Traffic          | Default port             | Address to use                                     |
| ---------------- | ------------------------ | -------------------------------------------------- |
| Panel HTTPS      | TCP 443                  | `https://YOUR_IP_OR_HOSTNAME`                      |
| HTTP redirect    | TCP 80                   | Redirects to HTTPS.                                |
| HTTP/3, optional | UDP 443                  | Caddy's HTTPS transport. TCP HTTPS also works.     |
| Valheim game     | Two UDP ports per server | Host address and the base port shown in the panel. |

The daemon's port 8080 and Docker proxy port 2375 are internal. Do not use port
8080 in the browser. Game traffic goes directly to game containers, not through Caddy.

Valmin allocates port pairs starting at `2456–2457`, advancing by five:
`2461–2462`, `2466–2467`, and so on. Occupied blocks are skipped. Allow the assigned
pair through the host firewall. For direct game connections from outside your LAN,
forward that pair on the router as well.

Docker publishes ports through its own firewall rules, so `ufw` does not filter ports
80 and 443 or the game ports; see [restrict the panel's ports](advanced-network-setup.md#restrict-the-panels-ports).
Valmin's Docker networks use `10.89.13.0/24` to `10.89.15.0/24`; to move them, see
[change the Docker subnets](advanced-network-setup.md#change-the-docker-subnets).

Mods run their own code with the game server's network access. To stop them reaching
your LAN, the host or a cloud provider's metadata service, follow
[keep game servers off your LAN](advanced-network-setup.md#keep-game-servers-off-your-lan).
This is recommended on a cloud VPS.
To also run them behind a second kernel boundary, see
[sandboxed game servers](sandboxed-game-servers.md).

Next: [create your first server](usage.md#create-a-server) or check
[restart behavior after a reboot](operations.md#restart-after-a-reboot).
