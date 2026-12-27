# Sequence: Hapus Website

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

| clean | Efek |
|-------|------|
| `true` | Document root ikut dihapus |
| `false` / tidak dikirim | Document root dibiarkan |

`clean=true` ditolak kalau foldernya adalah web root itu sendiri, di luar web root, atau berisi root site lain.

### Yang tetap ada

- Backup config di `webconfig/backups/`. `gosite site restore SITE --enable` mengembalikan site-nya.
- Sertifikat di `ssl/`
- File log

---

## Legacy BangunSite

**Route:** `DELETE /admin/website/{domain}/enableSite`

Legacy bug: parameter `clean` pernah selalu dianggap true — di GoSite `clean` eksplisit via query string.

Regression test: `internal/regression/legacy_bugs_test.go` — `Delete clean=false` keeps files.
