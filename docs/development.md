# Development

[Documentation](README.md) / Development

Use the Go version in [go.mod](../go.mod) (currently `1.27.0`), Node.js 24 or 26 as
tested in CI — [web/.nvmrc](../web/.nvmrc) names the one the release artefact is built
on — npm, Make, and Docker. For `make lint`, install the golangci-lint
version specified in [CI](../.github/workflows/ci.yml).

For a persistent panel used by other people, follow [installation](installation.md).
`make dev` is an interactive development setup with a separate data directory.

From the repository root:

```sh
make build
make dev-setup
make stub-image
make dev GAME=valmin/valheim-stub:dev
```

`make build` installs frontend dependencies, builds the SPA, and embeds it in
`bin/valmind`. `make dev-setup` uses sudo to create the development account and
`/srv/valmin-dev`, grant Docker access, and prepare filesystem permissions.
This is separate from production's `prepare-host.sh` and `/srv/valmin`.
Run these Make targets as your own user; do not run the whole target under sudo.

Open `http://localhost:5173`. Vite proxies API and WebSocket traffic to the daemon
on `127.0.0.1:8080`. The daemon listens on loopback only; to point a Vite on another
machine at it with `VALMIN_DEV_PANEL`, widen it with `make dev DEV_LISTEN=0.0.0.0:8080`.
The stub setup exercises panel workflows without downloading or running Valheim.

To develop against the real game:

```sh
make game-image
make dev STEAMCMD=steamcmd/steamcmd:latest
```

This uses the same development data directory. To keep stub data apart from real
servers, set `DEV_DATA` on both `make dev-setup` and `make dev` to a separate path.
For a daemon on another machine, use an SSH tunnel so the browser still reaches
`http://localhost:5173`:

```sh
ssh -N -L 5173:localhost:5173 YOUR_USER@YOUR_HOST
```

Non-localhost HTTP origins cannot store the panel's Secure session cookies. For
direct remote browser access, serve the dev frontend through HTTPS and set
`DEV_URL` to that HTTPS origin.

| Command                          | Checks                                                                                                                                                    |
| -------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `make test`                      | Go and frontend unit tests. `test-go` and `test-web` run one half.                                                                                        |
| `make lint`                      | Go lint and formatting, frontend lint, and Svelte type checks. `lint-go` and `lint-web` run one half.                                                     |
| `make test-integration`          | Tests using real Docker and stub game downloads; builds the required images. `INTEGRATION_JOBS` sets how many packages and tests run at once (default 8). |
| `make test-integration-as-panel` | Integration tests as UID 10000; requires `make dev-setup`.                                                                                                |
| `make images`                    | The integration images alone. `save-images` and `load-images` move them between machines as `images.tar`.                                                 |
| `make race`                      | Race checks for backups, jobs, and mods.                                                                                                                  |
| `make fuzz FUZZ_TIME=30s`        | Bounded configuration parser fuzzing.                                                                                                                     |
| `make contract`                  | Rewrites `web/src/lib/api/contract`; run after changing a checked response view.                                                                          |

Backend code lives in `cmd/valmind` and `internal`; frontend code lives in `web`.
Frontend tests named `*.svelte.test.ts` render a screen in jsdom and drive it against the
fake daemon in `web/src/lib/testing`; prefer them to asserting on a component's source.
The frontend's types for the API responses and socket messages that the Go `TestContract`
tests list are checked against JSON those tests write from the Go structs
(`internal/contracttest`, `web/src/lib/api/contract.test.ts`). `make test-go` fails when
that JSON is out of date, and svelte-check names the frontend field that no longer matches.
Nested objects are checked for their shape, not for keys an empty row leaves out. The same
tests write the daemon's closed sets (actions, error codes, server states, job kinds, mod
registries, schedule kinds, audit actions), and vitest fails on a value the frontend names
that the daemon does not have, or on an audit action it has no label for. One of these
files is also read by the app itself: `notifications.json` carries the daemon's default
notification messages, headlines, colours and thresholds, which the rule editor and its
preview show as they are.
Deployment files are in `deploy`, and container definitions are in `docker`.
See [Architecture](architecture.md) for how the components fit together and
[the API guide](api.md) for the browser/backend contract.

## Related repositories

- [ValminEye](https://github.com/valminhq/valmin-eye) is a server-only BepInEx plugin, in
  development, that reports joins, leaves, boss fights and raids as JSON lines in the game
  log. Valmin reads them with the same log reader it uses for readiness, and sends them
  through game event rules. Its README defines the line format, and
  `internal/instance/testdata/valmin-eye.log` holds the lines Valmin is tested against.

## Remote backup checks

The remote backup code has its own targets:

- `make test-remote-race` for queue, worker, and provider concurrency checks.
- `make test-rclone-templates` to parse the example configurations offline.
- `make test-remote-integration` for the real rclone adapter against a local TLS
  WebDAV server.
- `make test-remote-smoke REMOTE_SMOKE_REMOTE=drive-backups REMOTE_SMOKE_CONFIG=/absolute/path/rclone.conf`
  for a configured account. Optionally set `REMOTE_SMOKE_FOLDER`, such as an S3
  bucket prefix. Repeat for each configured provider.

Smoke tests create and delete only uniquely named test objects. They do not
modify an existing backup. Without account configuration, cloud smoke tests skip
with an explicit message.

## Release a version

Releases come from a tag. Before the first release, create a `release` environment
under **Settings → Environments** and add yourself as a required reviewer. Without it,
the publish step runs without waiting for approval.

1. Tag the commit and push the tag:

   ```sh
   git tag v1.2.3
   git push origin v1.2.3
   ```

2. The [release workflow](../.github/workflows/release.yml) runs the CI checks, creates
   a draft GitHub release, and pushes the `valmind` and `valheim` images tagged with the
   version.
3. When the `publish` job shows **Waiting**, check the draft release. To publish it, open
   the run in the **Actions** tab and choose **Review deployments → release → Approve and
   deploy**.
4. The job points the `:latest` images at the release and publishes the draft. A
   prerelease tag, such as `v1.2.3-rc1`, is published without moving `:latest`.

Do not publish the draft from the Releases page. Doing so leaves `:latest` on the
previous version. If an approval expires after 30 days, re-run the `publish` job.
