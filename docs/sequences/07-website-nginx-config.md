# Sequence: Edit Nginx Config

**Status:** Implemented

The files are the source of truth. gosite reads them on every request and keeps no copy, so an edit made in an editor, by the panel, by the [command line](../guides/cli.md), or by certbot is equally valid.

## How every change is applied

All changes to `site.d` and `active.d` go through `nginx.Service.Apply`:

```mermaid
flowchart LR
    A[Lock] --> B[Copy the live tree with the change]
    B --> C{nginx -t on the copy}
    C -- fails --> X[Error, nothing changed]
    C -- passes --> D[Back up the old files]
    D --> E[Replace files one by one, atomically]
    E --> F{Reload}
    F -- fails --> U[Put the old files back]
    F -- works --> G[Done]
```

- The lock is `/storage/webconfig/.gosite.lock`. The panel, the CLI, and certbot jobs share it. Waiting longer than 30 seconds returns `BUSY`.
- The test covers all enabled sites together with the change, plus the changed config itself when it is disabled.
- Backups go to `/storage/webconfig/backups/`. `gosite site restore` brings one back.
- `nginx -s reload` only sends a signal, so gosite waits until nginx has started workers with the new config. If nginx keeps the old config, for example because a port is taken, the change is undone and the reason is returned as `NGINX_RELOAD_FAILED`.
- When another file is already broken, the panel tries the [automatic repair](../operations/nginx-repair.md). The CLI returns `NGINX_ALREADY_BROKEN` instead.

## A. One website

**API:** `GET/PUT /api/v1/websites/{id}/nginx-config`  
**CLI:** `gosite site config get|set SITE`

`GET` returns the text and its `hash`. Send the hash back with `PUT`. If the file changed in between, the answer is 409 `CONFIG_CHANGED`.

Changing a single value with `PUT /websites/{id}` edits only that value inside the file. Comments and other directives stay. A type change needs the template, so a config that was edited by hand returns 409 `CONFIG_CUSTOMIZED` until the request says `force`.

## B. Default server

**API:** `GET/PUT /api/v1/nginx/default`  
**CLI:** `gosite nginx config get|set default`  
**File:** `/etc/nginx/http.d/default.conf`

## C. Global nginx.conf

**API:** `GET/PUT /api/v1/nginx/global`  
**CLI:** `gosite nginx config get|set global`  
**File:** `/etc/nginx/nginx.conf`

B and C follow the same order: lock, test a copy, back up, write, reload, undo on failure.

## How a site is read

| Field | Taken from |
|-------|------------|
| `domain`, `aliases` | `server_name` of the main server block |
| `type` | `proxy` with a `proxy_pass` in `location /`, `static` with a `root`, otherwise `custom` |
| `path`, `upstream` | `root` and `proxy_pass` |
| `ssl` | `ssl_certificate` |
| `active` | Whether `active.d` has the file |
| `problem` | Why the file could not be read, for example an unclosed brace |

## API summary

| Method | Path | File |
|--------|------|------|
| GET, PUT | `/websites/{id}/nginx-config` | `site.d/{conf}.conf` |
| POST | `/websites/{id}/nginx-config/test` | none, tests a copy |
| GET, PUT | `/nginx/default` | `http.d/default.conf` |
| GET, PUT | `/nginx/global` | `nginx.conf` |
| POST | `/nginx/reload` | reload with repair |
| POST | `/nginx/test` | none, tests a copy |
