# Sequence: Enable / Disable Website

Toggle website aktif dengan symlink antara `site.d` dan `active.d`, lalu nginx memuat vhost aktif.

**Route:** `OPTIONS /admin/website/{id}/enableSite` → `enableSite()`

```mermaid
sequenceDiagram
    actor User
    participant WM as WebsiteManagerController
    participant DB as websites
    participant Site as Site library
    participant FS as active.d / site.d

    User->>WM: OPTIONS /admin/website/{domain}/enableSite
    WM->>DB: Website::getSite(domain)
    alt tidak ada
        WM-->>User: 400 JSON error
    end
    WM->>WM: site.active = !site.active
    WM->>Site: enableSite(domain, active)

    alt enable=true
        Site->>FS: symlink site.d/{domain}.conf → active.d/{domain}.conf
    else enable=false
        Site->>FS: unlink active.d/{domain}.conf
    end

    WM->>DB: save()
    WM-->>User: 200 JSON { msg: "actived/disabled successfully" }
```

## Bagaimana nginx memuat site aktif

```nginx
# nginx.conf
include /storage/webconfig/active.d/*.conf;
```

Hanya file di `active.d/` yang dilayani sebagai vhost tambahan.

## Catatan

- Toggle **memanggil `nginx reload`** (dengan test + auto-repair) — perbaikan dari legacy
- Lihat [nginx-repair.md](../operations/nginx-repair_id.md) untuk fallback jika config rusak

## GoSite

```
PATCH /api/v1/websites/{id}/toggle
```

Response:
```json
{ "id": 1, "active": true, "message": "Site actived successfully" }
```

Service:
1. Membaca status sekarang dari `active.d`
2. Menambah atau menghapus link lewat jalur perubahan yang sama dengan edit lainnya ([07](./07-website-nginx-config_id.md))
3. Reload, dan mengembalikan link kalau reload gagal

File biasa di `active.d` adalah config yang ditaruh langsung oleh seseorang. Menonaktifkannya memindahkan file itu ke `site.d`, jadi tidak ada yang hilang.

**CLI:** `gosite site enable SITE` · `gosite site disable SITE`
