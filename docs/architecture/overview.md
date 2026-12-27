# GoSite Architecture

**Status:** Aligned with **v1.3.1** (plugin platform + remote install wave G). ADR: [plugin-platform.md](./plugin-platform.md).

## Current runtime

One Docker container runs **two independent listeners**. They do **not** proxy traffic to each other.

| Process | Published ports (compose) | Role |
|---------|---------------------------|------|
| `nginx` | `80`, `443` (+ UDP/QUIC) | **Website edge** — `active.d/` vhosts + default welcome under `/www` |
| `gosite serve` | `8080` (prod: `1100→8080`) | **Control panel** — REST `/api/v1`, embedded SPA, job worker, nginx watchdog |

**Traffic split** (`compose.yml`, `compose.prod.yml`):

- Panel users → **`https://<host>:8080`** (or `:1100` on BangunSoft) → `gosite` directly.
- Website visitors → **`:80` / `:443`** → nginx only (static or `proxy_pass` upstream).
- `gosite` **manages** nginx (write `site.d` / `active.d`, `nginx -t`, `nginx -s reload`, [nginx-repair](../operations/nginx-repair.md)) but **hosted site traffic does not pass through gosite**.

No PHP. No legacy BangunSite `server-proxy` binary.

```mermaid
flowchart TB
    subgraph Clients
        Panel["Panel / API client"]
        Visitor["Website visitor"]
    end

    subgraph Container["gosite container"]
        APP["gosite serve :8080\nAPI + SPA + jobs"]
        NGX["nginx :80 / :443"]
        VHOST["active.d vhosts"]
        WWW["default /www"]
        STG["/storage"]
    end

    Panel -->|":8080 published"| APP
    Visitor -->|":80 / :443 published"| NGX
    NGX --> VHOST
    NGX --> WWW
    VHOST --> STG
    APP --> STG
    APP -.->|"config, reload, repair"| NGX
```

**Panel delivery:** SPA embedded in Go when `FE_EMBED=true`. Served at **`/` on `:8080`**, not via nginx. Dev: Vite `:5173` proxies `/api` → `https://localhost:8080`.

## Startup sequence

Details: [sequences/01-container-startup.md](../sequences/01-container-startup.md)

`config/start.sh`:

1. `mkdir /storage/logs` + `/storage/www`; migrate legacy Laravel logs
2. Seed `/var/setup/nginx` → `/storage/nginx` (`cp -a -n`; persisted files win)
3. `gosite init` — storage layout, symlinks, migrate, seed
4. Generate default self-signed SSL if missing → prepare `/www/default`
5. Consume staging: `cp -a -n` webconfig → `/storage/webconfig`, remove `/var/setup`
6. **`gosite nginx-repair`** — `nginx -t` + auto-fix ([nginx-repair.md](../operations/nginx-repair.md))
7. Substitute `__PUBLIC_HTTPS_PORT__` → `fstab_mounter.sh` → start `nginx`
8. `exec gosite serve` (PID 1; job worker + nginx watchdog)

## Go application layers

```
HTTP Request
  → Gin middleware (CORS, BasicAuth, session)
  → Handler (internal/delivery/http/handler)
  → Service (internal/service/*)
  → Repository (SQLite) | Infrastructure (nginx, job, docker, commander)
  → JSON / SSE
```

Preact frontend (`web/`) calls `/api/v1/*` only. Navigation labels and feature flags come from `GET /ui/meta`.

### Hook bus (plugins)

Before irreversible side effects (nginx reload, SSL issue, job run, Docker action), services dispatch lifecycle hooks to **enabled** tier-0 webhooks and tier-1 go-plugin subprocesses. See [plugin-platform.md](./plugin-platform.md) and [sequences/19-plugin-installer.md](../sequences/19-plugin-installer.md).

## Backend modules

| Module | Package | Responsibility |
|--------|---------|----------------|
| `auth` | `internal/service/auth` | Session, lockscreen, basic auth gate |
| `site` | `internal/service/site` | Reads websites from nginx files, id and label |
| `website` | `internal/service/website` | CRUD, enable/disable, validate |
| `nginx` | `internal/infra/nginx` | Config parser, tested changes with undo, reload, repair, templates |
| `cli` | `internal/cli` | Command line over the same services |
| `control` | `internal/control` | Local socket that passes hooks from the command line to plugins |
| `ssl` | `internal/service/ssl` | Certbot job, manual PEM, prepare certbot |
| `cron` | `internal/service/cron` + `infra/job` | Cron CRUD, manual run SSE |
| `docker` | `internal/service/docker` | Container ops |
| `files` | `internal/service/files` | File manager |
| `mount` | `internal/service/mount` | fstab |
| `logs` | `internal/service/logs` | Log viewer |
| `splunklite` | `internal/observability/splunklite` | Audit + log query |
| `grafanalite` | `internal/observability/grafanalite` | Traffic metrics (log buckets) |
| `nginxlite` | `internal/observability/nginxlite` | stub_status + VTS (localhost poll) |
| `database` | `internal/service/database` | SQLite viewer |
| `system` | `internal/service/system` | CPU, RAM, disk, network |
| `settings` | `internal/service/settings` | User profile |
| `uimeta` | `internal/service/uimeta` | UI hints & labels |
| `plugin` | `internal/service/plugin` | Registry, hooks, tier 0/1 runtime, remote install (`remote/`), catalog, health supervisor |
| `terminal` | `internal/terminal` | Floating xterm.js (topbar popup) — PTY session registry, rolling dump 256KB to `/tmp`, 12h sticky TTL, 1-writer-N-readers multi-attach |

## CLI (`cmd/gosite`)

| Command | Role |
|---------|------|
| `gosite init` | Storage layout, symlinks, migrate, demo seed |
| `gosite migrate` | Apply SQL migrations only |
| `gosite serve` | HTTP API + optional embedded SPA + in-process job worker |
| `gosite site\|nginx\|ssl\|cron ...`, `status`, `doctor` | Operator and agent commands ([cli.md](../guides/cli.md)) |
| `gosite nginx-repair` | `nginx -t` + safe auto-fix ([nginx-repair.md](../operations/nginx-repair.md)) |
| `gosite plugin list\|resolve\|install\|catalog` | Operator CLI over the same install APIs ([sequence 20](../sequences/20-plugin-remote-distribution-impl.md)) |

Boot order in production: `start.sh` → `init` → `nginx-repair` → `nginx` → `gosite serve`.

## Nginx: config vs enabled

| Path | Role |
|------|------|
| `/storage/webconfig/site.d/{conf}.conf` | The website itself. Read on every request, no copy in SQLite |
| `/storage/webconfig/active.d/{conf}.conf` | Symlink to `site.d` when the site is enabled |
| `/etc/nginx/nginx.conf` | Includes `active.d/*.conf` (not `site.d`) |

Production `nginx -t` loads **all** active vhosts + `http.d/default.conf`.

Every change is tested on a copy of that whole set first ([07](../sequences/07-website-nginx-config.md)).

## Nginx observability (no Prometheus)

Production image rebuilds nginx with **nginx-module-vts** (`docker/nginx-vts/build.sh`). Internal-only status endpoints:

| Endpoint | Module | Polled by |
|----------|--------|-----------|
| `127.0.0.1:18081/nginx_status` | stub_status | `nginxlite.Collector` (30s) |
| `127.0.0.1:18082/status/format/json` | VTS | `nginxlite.VTSCollector` (30s) |

Access-log traffic buckets remain in Grafana Lite (5m). Details: [sequences/22-nginx-metrics.md](../sequences/22-nginx-metrics.md).

## SSL & Let's Encrypt

| Symlink | Target |
|---------|--------|
| `/etc/letsencrypt` | `/storage/webconfig/ssl` |

Certbot and website placeholder SSL share the `live/{domain}/` namespace. See [sequences/08-website-ssl.md](../sequences/08-website-ssl.md).

## Persistent paths

| Path | Contents |
|------|----------|
| `/storage/db.sqlite` | Panel SQLite |
| `/storage/webconfig/site.d/` | Draft nginx per domain |
| `/storage/webconfig/active.d/` | Active vhost symlinks |
| `/storage/webconfig/ssl/` | Certificates (LE layout) |
| `/storage/logs/` | Nginx access/error + gosite (logrotate: 14-day rotation) |
| `/storage/nginx/` | Source of truth for `/etc/nginx` — image templates are only copied when missing; persisted edits are never overwritten (manual reconciliation on upgrade) |
| `/storage/plugins/` | Installed plugin artifacts `{plugin_id}/{version}/` |
| `/storage/plugins/keyring.json` | Trusted vendor signing keys (default; override `PLUGIN_KEYRING_PATH`) |
| `/www/` | Document roots (`/storage/www`) |

## Related docs

| Topic | Document |
|-------|----------|
| Plugin ADR | [plugin-platform.md](./plugin-platform.md) |
| Installer + lifecycle | [sequences/19-plugin-installer.md](../sequences/19-plugin-installer.md) |
| Remote distribution | [sequences/20-plugin-remote-distribution.md](../sequences/20-plugin-remote-distribution.md) |
| MCP integration (design) | [sequences/21-plugin-mcp.md](../sequences/21-plugin-mcp.md) · [plugin-integration-auth.md](./plugin-integration-auth.md) · [integration-tokens.md](../reference/integration-tokens.md) · [mcp-tools.md](../reference/mcp-tools.md) · [guides/mcp-operator.md](../guides/mcp-operator.md) |
| Nginx metrics (stub_status + VTS) | [sequences/22-nginx-metrics.md](../sequences/22-nginx-metrics.md) |
| Log rotation & SQLite maintenance | [operations/log-rotation.md](../operations/log-rotation.md) |
| API surface | [api-inventory.md](../reference/api-inventory.md), [plugin-permissions.md](../reference/plugin-permissions.md), `api/openapi.yaml` |
| Doc maintenance | [DOCS-MAINTENANCE.md](../DOCS-MAINTENANCE.md) |

## Legacy (BangunSite)

BangunSite ran nginx + PHP artisan :8000 + Go proxy :8080 + PHP cron. Legacy diagrams remain in sequence docs under collapsible sections.

On BangunSoft production, edge nginx proxies to upstreams (BangunInfo, Grafana, etc.). GoSite vhost format (`site-proxy.conf`) stays compatible.
