# Sequence: Create Website

Check the input, write the nginx config, test it, enable it, and reload.

**Status:** Implemented

The website *is* its file in `site.d`. SQLite keeps only an id and a label. The panel, the API, and the [command line](../guides/cli.md) use the same service.

**API:** `POST /api/v1/websites`  
**Check only:** `POST /api/v1/websites/validate`  
**CLI:** `gosite site create DOMAIN --root DIR | --proxy URL`

```mermaid
sequenceDiagram
    actor User
    participant UI as Panel or CLI
    participant Svc as website.Service
    participant NGX as nginx.Service
    participant FS as site.d / active.d
    participant DB as site_meta

    User->>UI: Validate (optional)
    UI->>Svc: Create(dry run)
    Svc->>NGX: Apply(dry run), nginx -t on a staged copy
    UI-->>User: valid or the reason

    User->>UI: Save
    UI->>Svc: Create(input)
    Svc->>NGX: Lock (shared by all gosite processes)
    Svc->>FS: create document root and placeholder certificate
    Svc->>NGX: Apply(change)
    NGX->>NGX: nginx -t on a staged copy
    NGX->>FS: write site.d, link active.d
    NGX->>NGX: reload, undo the files if it fails
    Svc->>DB: store id and label
    UI-->>User: website
```

### What gets created

| Type | Files |
|------|-------|
| `static` | Document root with a welcome page, if the folder is missing or empty |
| All | Self-signed placeholder in `ssl/live/{domain}/`, unless a certificate is already there |
| All | `site.d/{domain}.conf` from the template |
| `active=true` | Link in `active.d/` |

| Type | Template |
|------|----------|
| static | `webconfig/site.conf` |
| proxy | `webconfig/site-proxy.conf` |

Placeholders: `<domain>`, `<path>`, `<ssl_cert>`, `<ssl_key>`, `<upstream>`.

### Validate changes nothing

`POST /websites/validate` runs the same code as saving, as a dry run. It writes only to a temporary copy.

### Checks

| Check | Error code |
|-------|------------|
| Domain format | `DOMAIN_INVALID` |
| Domain or config file already used | `CONFLICT` |
| Path used by another site | `PATH_DUPLICATE` |
| Path inside the web root | `PATH_INVALID` / `PATH_TRAVERSAL` |
| Path is a file | `PATH_IS_FILE` |
| Proxy has an http(s) upstream | `VALIDATION` |
| nginx accepts the whole config | `NGINX_TEST_FAILED` |

### When it fails

Nothing stays behind: no config, no link, and no folder that this call created.

---

## Legacy BangunSite

**Route:** `POST /admin/website` → `WebsiteManagerController@store`

See historical diagram in git history; same flow (validate → DB → `Site::createConfig`) without a separate validate endpoint and without automatic `nginx reload` on all paths.

## API

| Method | Path | Body |
|--------|------|------|
| POST | `/api/v1/websites/validate` | `{ domain, path, type, upstream?, active, id? }` |
| POST | `/api/v1/websites` | `{ name, domain, path, type, upstream?, active }` |
