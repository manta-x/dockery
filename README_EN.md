# Dockery

A self-hosted Docker registry. One executable serves Distribution 3.1.0, the Dockery API, and the React Web UI on one public port.

[中文](./README.md) · [Deployment guide (CN)](./docs/deployment.md) · [Design doc (CN)](./docs/dockery-design.md) · [Changelog](./CHANGELOG.md)

## Features

- 📦 Push / pull / browse OCI + Docker v2 images
- 🔐 CLI + Web UI share one user store; three roles (`admin` / `write` / `view`) with per-user glob repo patterns
- 🔑 Ed25519-signed short-lived registry JWTs (5 min default, verified by registry via JWKS)
- 🛡️ Dynamically configurable tag overwrite protection (off by default)
- 🌐 React 19 UI: login, route guards, user & permission management, password change
- 🐳 Single image, single port, SQLite + filesystem blob storage; back up `/data`

**Out of scope for v0.1:** image scanning, cosign signing, replication, multi-tenancy, HA, pull-through cache.

## Screenshots

<table>
<tr>
<td colspan="2" valign="top" align="center"><img src="./docs/screenshots/02-catalog.png" alt="Catalog" /><br/><sub>Catalog — all repositories at a glance, with search</sub></td>
</tr>
<tr>
<td width="50%" valign="top"><img src="./docs/screenshots/03-tag-list.png" alt="Tag list" /><br/><sub>Tag list — sort, bulk multi-select, multi-arch badge, pagination</sub></td>
<td width="50%" valign="top"><img src="./docs/screenshots/04-tag-detail.png" alt="Tag detail" /><br/><sub>Tag detail drawer — pull command, config, layer history, per-arch digests</sub></td>
</tr>
<tr>
<td valign="top"><img src="./docs/screenshots/05-admin-users.png" alt="Users" /><br/><sub>Users — roles, enable/disable, per-user repo glob patterns</sub></td>
<td valign="top"><img src="./docs/screenshots/06-admin-maintenance.png" alt="Maintenance / GC" /><br/><sub>Maintenance — trigger garbage collection to reclaim orphan blobs</sub></td>
</tr>
<tr>
<td valign="top"><img src="./docs/screenshots/07-admin-audit.png" alt="Audit log" /><br/><sub>Audit log — login / token / admin events, filterable by actor / action / time</sub></td>
<td valign="top"><img src="./docs/screenshots/01-login.png" alt="Login" /><br/><sub>Login</sub></td>
</tr>
</table>

## Quick start

Build with Go 1.25+ and Node.js 24, or unpack the matching native archive from Releases.

```bash
make build
./bin/dockery
```

First boot creates `~/.dockery/config.yml`. Dockery binds to `127.0.0.1:6000`, stores images in `~/.dockery/data/`, and stores SQLite metadata in `~/.dockery/meta.db`. Without `DOCKERY_ADMIN_PASSWORD`, it generates a password for `admin` in `~/.dockery/admin-password`. Remove that file after changing the initial password.

Web browsers generally block HTTP port 6000. Docker CLI can connect directly. Use the Vite development server on port 5173 or a reverse proxy on a browser-accessible port for the Web UI.

On macOS, run `deploy/macos/install-service.sh` to install `/usr/local/bin/dockery` and register a system LaunchDaemon running as your user. Administrator rights are required.

Containers retain the existing SQLite, signing key, and Registry volume layout under `/data`. Stop the old instance before switching the service over.

### Push an image

```bash
docker login localhost:6000
docker tag hello-world localhost:6000/demo/hello:1
docker push localhost:6000/demo/hello:1
```

## Run in production

For container deployments, pull the prebuilt image — [`ghcr.io/bizjs/dockery`](https://github.com/bizjs/Dockery/pkgs/container/dockery) — instead of building from source. Pin a concrete version tag; rolling `:latest` can surprise you. Put TLS in front (nginx / Caddy / Traefik); until then, docker clients need `localhost:6000` (or your host) in `insecure-registries`.

### Option A — `docker run`

```bash
docker run -d \
  --name dockery \
  --restart unless-stopped \
  -p 6000:5000 \
  -v /srv/dockery:/data \
  -e DOCKERY_ADMIN_PASSWORD='change-me-on-first-boot' \
  -e REGISTRY_AUTH_TOKEN_REALM='https://registry.example.com/token' \
  ghcr.io/bizjs/dockery:0.1.0
```

`-v /srv/dockery:/data` bind-mounts a host directory — recommended in production for easy backup. A named volume (`-v dockery-data:/data`) is fine for a quick try. See [Storage](#storage--data-common).

### Option B — `docker compose`

Use [`docker-compose.ghcr.yml`](./docker-compose.ghcr.yml) from this repo:

```bash
export DOCKERY_ADMIN_PASSWORD='change-me-on-first-boot'
export REGISTRY_AUTH_TOKEN_REALM='https://registry.example.com/token'
export DOCKERY_IMAGE='ghcr.io/bizjs/dockery:0.1.0'   # pin a version

docker compose -f docker-compose.ghcr.yml pull
docker compose -f docker-compose.ghcr.yml up -d
```

First boot seeds the admin account; subsequent boots ignore `DOCKERY_ADMIN_PASSWORD` (change it via the UI or `dockery user passwd`).

## User & permission management

**Web UI (admin menu → Manage users)** — create users, edit role, reset password, enable/disable, delete, and manage per-user repo patterns in a drawer for `write` / `view` accounts. Users with the `view` role don't see the tag-delete button. Everyone can self-service password change via the avatar menu.

**CLI fallback** (no HTTP server required):

```bash
docker exec -it dockery dockery user list
docker exec -it dockery dockery user create alice write
docker exec -it dockery dockery user grant  alice 'alice/*,shared/app'
docker exec -it dockery dockery user passwd alice
docker exec -it dockery dockery user revoke 42       # permission id
docker exec -it dockery dockery user delete alice
```

Deleting or demoting the last admin is refused.

## Tag overwrite protection

Admins can switch **Settings → Registry → Tag overwrite protection** at runtime without restarting services. It is off by default so upgrades preserve existing CI behavior. An empty database uses that default without inserting a setting row; shared SQLite `system_settings` keys are created or updated only after an administrator actually changes the policy. When enabled, creating a tag and re-pushing the same digest remain valid, while moving an existing tag to a different digest returns a registry-native `409 DENIED`. Exact tag names such as `latest` can be added to an overwrite-exception list when rolling tags are required; the list is empty by default and does not accept wildcards. A deleted tag name may also be reused.

## Configuration

### Environment

Grouped by tier: **required** to boot, **common** to set in production, and **other** advanced passthroughs.

**Required**

| Variable | Notes |
|---|---|
| `DOCKERY_ADMIN_PASSWORD` | Optional first-boot password override for the binary. The published-image Compose file requires it. |

**Common** (production)

| Variable | Default | Notes |
|---|---|---|
| `DOCKERY_DATA_DIR` | Native `~/.dockery`, container `/data` | Also settable with `-data-dir`. |
| `DOCKERY_LISTEN` | Native `127.0.0.1:6000`, container `0.0.0.0:5000` | Also settable with `-listen`. |
| `DOCKERY_PUBLIC_URL` | Derived from the native listen port, or `http://localhost:6000` in the container | Public HTTP(S) origin. Also settable with `-public-url`. |
| `REGISTRY_AUTH_TOKEN_REALM` | `http://localhost:6000/token` | URL distribution advertises to the docker CLI in `WWW-Authenticate`. **Must be reachable from the CLI** — e.g. `https://registry.example.com/token`. Wrong value → `docker push` 401s. |
| `DOCKERY_ADMIN_USERNAME` | `admin` | First-boot admin username. Only used when the users table is empty. |
| `DOCKERY_IMAGE` *(compose only)* | `ghcr.io/bizjs/dockery:latest` | Pin a concrete tag, e.g. `ghcr.io/bizjs/dockery:0.1.0`. |

**Other** (advanced)

| Variable | Notes |
|---|---|
| `REGISTRY_STORAGE_*` | Forwarded verbatim to distribution. Switch blob backend to S3 / OSS / Azure, etc. See [distribution configuration](https://distribution.github.io/distribution/about/configuration/). |
| Any other `REGISTRY_*` | `REGISTRY_<SECTION>_<FIELD>` is consumed by distribution (log level, HTTP headers, etc.). |
| `DOCKERY_OTEL_ENDPOINT` | Optional OTLP/HTTP endpoint, e.g. `http://jaeger:4318`, for Registry request tracing. |

Token TTL, issuer, session cookies etc. live in `docker/rootfs/etc/dockery/config.yaml` (baked into the image). To customize, mount your own over `/etc/dockery/`.

### Storage — `/data` (common)

All persistent state lives under a single container path, `/data`. In production, **bind-mount a host directory** onto it so backups and inspection are just filesystem operations:

```bash
-v /srv/dockery:/data      # docker run
```

```yaml
# docker-compose.*.yml — replace the named volume
volumes:
  - /srv/dockery:/data
```

Named Docker volumes (as in the quick-start examples) also work and are fine for single-host setups, but a host path is easier to back up, snapshot, and migrate.

Layout inside `/data`:

```
/data/
├── registry/          image blobs (filesystem driver, default)
├── db/dockery.db      SQLite (users / repo_permissions / audit_log)
└── config/
    ├── jwt-private.pem  Ed25519 private key (0600) — single source of truth
    └── jwt-jwks.json    JWKS derived from the private key on every boot
```

**Back up `/data` as a whole.** Lose `jwt-private.pem` → all issued tokens are void; lose `dockery.db` → user table reset.

> Switching blob storage to S3 / OSS / Azure via `REGISTRY_STORAGE_*` only moves `registry/`. `db/` and `config/` still need `/data` mounted.

## Architecture

The `dockery` executable serves the Web UI, `/api/`, `/token`, and `/v2/` on one public listener. Distribution runs in the Go process and verifies tokens with Dockery's JWKS. Manifest writes pass through the tag-overwrite guard. The API uses a loopback listener for direct Registry calls. Garbage collection drains active Registry requests before collecting image storage.

## Local development

```bash
DOCKERY_ADMIN_PASSWORD='change-me' make run
cd apps/web-ui && npx --yes pnpm@9 install && npx --yes pnpm@9 dev
```

Vite reloads the UI on `:5173` and proxies API and Registry requests to `:6000`.

## Releases

A `v*` tag triggers GitHub Actions to publish macOS and Linux binaries for amd64 and arm64 with checksums, alongside the multi-architecture Linux container image.

## Acknowledgments

- [`distribution/distribution`](https://github.com/distribution/distribution) — the registry protocol implementation Dockery embeds.
- [`joxit/docker-registry-ui`](https://github.com/joxit/docker-registry-ui) — referenced for UX patterns while designing Dockery's catalog and tag views (layout, size formatting, manifest-detail flows). Dockery reimplements them from scratch in React 19 on top of its own auth-aware `/api/registry/*` endpoints.

## License

See [LICENSE](LICENSE). Contributions welcome — please open an issue or discussion first for larger changes.
