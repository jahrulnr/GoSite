# Sequence: Delete Website

**Status:** Implemented

**API:** `DELETE /api/v1/websites/{id}?clean=true|false`  
**CLI:** `gosite site delete SITE [--files --yes]`

```mermaid
sequenceDiagram
    actor User
    participant Svc as website.Service
    participant NGX as nginx.Service
    participant FS as filesystem
    participant DB as site_meta

    User->>Svc: Delete(id, clean)
    opt clean=true
        Svc->>Svc: refuse a root that is shared or outside the web root
    end
    Svc->>NGX: Apply, test the config without this site
    NGX->>FS: back up, then remove site.d and active.d entries
    NGX->>NGX: reload, undo the files if it fails
    opt clean=true
        Svc->>FS: delete the document root
    end
    Svc->>DB: forget id and label
```

### Parameter `clean`

| clean | Effect |
|-------|--------|
| `true` | Also deletes the document root |
| `false` / omitted | Keeps the document root |

`clean=true` is refused when the folder is the web root itself, lies outside it, or contains the root of another site.

### What stays

- A backup of the config in `webconfig/backups/`. `gosite site restore SITE --enable` brings the site back.
- The certificate in `ssl/`
- The log files

---

## Legacy BangunSite

**Route:** `DELETE /admin/website/{domain}/enableSite`

Legacy bug: parameter `clean` was always treated as true — in GoSite `clean` is explicit via query string.

Regression test: `internal/regression/legacy_bugs_test.go` — `Delete clean=false` keeps files.
