# Arsitektur GoSite

**Status:** Selaras **v1.3.1**. ADR plugin: [plugin-platform.md](./plugin-platform.md).

## Runtime saat ini

Satu container Docker menjalankan **dua listener independen**. Traffic panel **tidak** melalui nginx.

| Proses | Port publish (compose) | Peran |
|--------|------------------------|-------|
| `nginx` | `80`, `443` | **Edge website** — vhost `active.d/` + welcome `/www` |
| `gosite serve` | `8080` (prod: `1100→8080`) | **Panel kontrol** — REST `/api/v1`, SPA, job worker, watchdog nginx |

**Pemisahan traffic** (`compose.yml`, `compose.prod.yml`):

- Pengguna panel → **`https://<host>:8080`** (atau `:1100` di BangunSoft) → langsung ke `gosite`.
- Pengunjung website → **`:80` / `:443`** → hanya nginx (static atau `proxy_pass`).
- `gosite` **mengontrol** nginx (tulis config, `nginx -t`, reload, [nginx-repair](../operations/nginx-repair_id.md)) — bukan reverse proxy untuk traffic website.

Tidak ada PHP. Tidak ada binary `server-proxy` legacy.

```mermaid
flowchart TB
    subgraph Clients
        Panel["Klien panel / API"]
        Visitor["Pengunjung website"]
    end

    subgraph Container["container gosite"]
        APP["gosite serve :8080\nAPI + SPA + jobs"]
        NGX["nginx :80 / :443"]
        VHOST["vhost active.d"]
        WWW["default /www"]
        STG["/storage"]
    end

    Panel -->|":8080 publish"| APP
    Visitor -->|":80 / :443 publish"| NGX
    NGX --> VHOST
    NGX --> WWW
    VHOST --> STG
    APP --> STG
    APP -.->|"config, reload, repair"| NGX
```

**Panel:** SPA di-embed di Go (`FE_EMBED=true`), dilayani di **`/` pada port `:8080`**, bukan lewat nginx.

## Startup sequence

Detail: [sequences/01-container-startup.md](../sequences/01-container-startup_id.md)

`config/start.sh`:

1. `mkdir /storage/logs` + `/storage/www`; migrasi log legacy Laravel
2. Seed `/var/setup/nginx` → `/storage/nginx` (`cp -a -n`; file persisten menang)
3. `gosite init` — storage layout, symlink, migrate, seed
4. SSL default self-signed jika belum ada → siapkan `/www/default`
5. Konsumsi staging: `cp -a -n` webconfig → `/storage/webconfig`, hapus `/var/setup`
6. **`gosite nginx-repair`** — `nginx -t` + auto-fix ([nginx-repair.md](../operations/nginx-repair_id.md))
7. Substitusi `__PUBLIC_HTTPS_PORT__` → `fstab_mounter.sh` → start `nginx`
8. `exec gosite serve` (PID 1; job worker + watchdog nginx)

## Layer aplikasi Go

```
HTTP Request (port :8080)
  → Gin middleware (CORS, BasicAuth, session)
  → Handler → Service → Repository / infra
  → JSON / SSE / WebSocket
```

Navigasi UI dari `GET /ui/meta`. Hook plugin sebelum side-effect nginx/SSL/job.

## Modul backend

| Modul | Paket | Tanggung jawab |
|-------|-------|----------------|
| `auth` | `internal/service/auth` | Session, lockscreen, basic auth |
| `site` | `internal/service/site` | Membaca website dari file nginx, id dan label |
| `website` | `internal/service/website` | CRUD, enable/disable, validate |
| `nginx` | `internal/infra/nginx` | Parser config, perubahan yang dites dan bisa dibatalkan, reload, repair |
| `cli` | `internal/cli` | Command line di atas service yang sama |
| `control` | `internal/control` | Socket lokal yang meneruskan hook dari CLI ke plugin |
| `ssl` | `internal/service/ssl` | Certbot, manual PEM |
| `cron` | `internal/service/cron` + `infra/job` | Cron + SSE |
| `docker` | `internal/service/docker` | Container ops |
| `files` | `internal/service/files` | File manager |
| `mount` | `internal/service/mount` | fstab |
| `logs` | `internal/service/logs` | Log viewer |
| `splunklite` | `internal/observability/splunklite` | Audit + query |
| `grafanalite` | `internal/observability/grafanalite` | Traffic metrics (log buckets) |
| `nginxlite` | `internal/observability/nginxlite` | stub_status + VTS (poll localhost) |
| `database` | `internal/service/database` | SQLite viewer |
| `system` | `internal/service/system` | CPU, RAM, disk, network |
| `settings` | `internal/service/settings` | Profile (`PUT /settings/profile`) |
| `uimeta` | `internal/service/uimeta` | Labels navigasi |
| `plugin` | `internal/service/plugin` | Registry, hooks, remote install, catalog |
| `terminal` | `internal/terminal` | Terminal mengambang PTY |

## CLI

`gosite status` · `doctor` · `site` · `nginx` · `ssl` · `cron` ([cli_id.md](../guides/cli_id.md))

`gosite init` · `migrate` · `serve` · `nginx-repair` · `plugin list|resolve|install|catalog`

## Nginx: config vs aktif

| Path | Peran |
|------|-------|
| `/storage/webconfig/site.d/{conf}.conf` | Website itu sendiri. Dibaca di setiap request, tanpa salinan di SQLite |
| `/storage/webconfig/active.d/{conf}.conf` | Symlink saat site aktif |
| `/etc/nginx/nginx.conf` | Include `active.d/*.conf` |

## Path persisten

| Path | Isi |
|------|-----|
| `/storage/db.sqlite` | SQLite panel (VACUUM harian setelah retention purge) |
| `/storage/webconfig/` | nginx draft + SSL |
| `/storage/nginx/` | Sumber kebenaran `/etc/nginx` — template image hanya disalin jika belum ada; editan persisten tidak ditimpa (rekonsiliasi manual saat upgrade) |
| `/storage/plugins/` | Artifact plugin |
| `/www/` | Document root website |

## Observability nginx (tanpa Prometheus)

Image production mengompilasi ulang nginx + VTS (`docker/nginx-vts/build.sh`). Endpoint internal:

- `127.0.0.1:18081/nginx_status` → stub_status
- `127.0.0.1:18082/status/format/json` → VTS

Detail: [22-nginx-metrics_id.md](../sequences/22-nginx-metrics_id.md).

## Legacy (BangunSite)

BangunSite: nginx + PHP :8000 + Go proxy :8080. GoSite: nginx hanya untuk website; panel di `:8080` terpisah.
