# Permission & scope plugin

**Status:** Registry kanonik (v1.4). Token integrasi (`gs_pat_*`) ditegakkan di REST dan MCP, lihat [integration-tokens_id.md](./integration-tokens_id.md).

**Sumber route:** `internal/delivery/http/router.go` · EN lengkap: [plugin-permissions.md](./plugin-permissions.md)

## Ringkas

```text
manifest permissions[]  →  plafon (ack install)
        ↓ subset
token scopes[]          →  whitelist operator (generate / edit)
        ↓
API + MCP tools/list    →  enforcement
```

## Konvensi penamaan

```text
<domain>:<level>     level = read | write | manage
```

| Tier UI | Contoh |
|---------|--------|
| T0 Read | `system:read`, `websites:read`, `jobs:read` |
| T1 Write | `websites:write`, `cron:write` |
| T2 Manage | `docker:manage`, `nginx:manage` |
| T3 Kritis | `terminal:manage`, `plugins:manage`, `files:manage` |

## Registry scope (ringkas)

| Domain | read | write | manage |
|--------|------|-------|--------|
| `system` | info, network, disk-io, nginx-traffic | — | — |
| `websites` | list, get, validate, get nginx-config | create, update, delete, toggle | kirim atau uji nginx-config: butuh `nginx:manage` juga |
| `ssl` | status, certbot stream | manual, certbot start | — |
| `nginx` | default, global, test config yang dipakai | — | update default/global, test config kiriman, **reload** |
| `docker` | containers, logs | — | restart, stop |
| `files` | browse, content, raw | save, create, batch-save | actions, delete, execute |
| `mounts` | list | create, update, delete, enable | — |
| `cron` | list | create, update, delete | run + stream |
| `jobs` | query source `job` | — | — |
| `logs` | MCP `search_logs` | — | — |
| `query` | meta, search, tail, saved, file log, penampil database | saved CRUD | — |
| `metrics` | traffic series/summary | — | — |
| `terminal` | — | — | WS, sessions, kill |
| `plugins` | list, catalog, config get | — | install, enable, keyring, … |

Panel/MCP memanggil **`gosite :8080`** langsung — nginx `:80`/`:443` hanya website edge ([overview](../architecture/overview.md)).

## Runtime plugin (bukan REST)

| Permission | Arti |
|------------|------|
| `network.outbound` | HTTP keluar tier 0/1 (egress deferred) |
| `secrets:receive` | Secret config ke runtime/hook |

## Legacy → kanonik

| Lama | Ganti |
|------|-------|
| `nginx:reload:read-only` | `nginx:read` (+ `nginx:manage` untuk reload) |

## Manifest `gosite/mcp`

`system:read`, `websites:read/write`, `nginx:read/manage`, `docker:read/manage`, `ssl:write`, `logs:read`, `metrics:read`, `cron:read`, `plugins:read`. Alat mana butuh scope mana: [mcp-tools_id.md](./mcp-tools_id.md).

## Preset token UI

- **Read only** — semua `*:read` di manifest
- **Full manifest** — semua permission plugin

## Terkait

- [21-plugin-mcp.md](../sequences/21-plugin-mcp.md)
- [plugin-platform.md](../architecture/plugin-platform.md)
- [api-inventory.md](./api-inventory_id.md)
