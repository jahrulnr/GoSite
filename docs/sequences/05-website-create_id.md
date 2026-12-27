# Sequence: Buat Website

Cek input, tulis config nginx, tes, aktifkan, lalu reload.

**Status:** Implemented

Website *adalah* file-nya di `site.d`. SQLite hanya menyimpan id dan label. Panel, API, dan [command line](../guides/cli_id.md) memakai service yang sama.

**API:** `POST /api/v1/websites`  
**Cek saja:** `POST /api/v1/websites/validate`  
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

### Yang dibuat

| Tipe | File |
|------|------|
| `static` | Document root dengan halaman sambutan, kalau foldernya belum ada atau kosong |
| Semua | Placeholder self-signed di `ssl/live/{domain}/`, kecuali sudah ada sertifikat |
| Semua | `site.d/{domain}.conf` dari template |
| `active=true` | Link di `active.d/` |

| Tipe | Template |
|------|----------|
| static | `webconfig/site.conf` |
| proxy | `webconfig/site-proxy.conf` |

Placeholder: `<domain>`, `<path>`, `<ssl_cert>`, `<ssl_key>`, `<upstream>`.

### Validate tidak mengubah apa pun

`POST /websites/validate` menjalankan kode yang sama dengan simpan, sebagai dry run. Yang ditulis hanya salinan sementara.

### Pengecekan

| Cek | Kode error |
|-----|------------|
| Format domain | `DOMAIN_INVALID` |
| Domain atau file config sudah dipakai | `CONFLICT` |
| Path dipakai site lain | `PATH_DUPLICATE` |
| Path di dalam web root | `PATH_INVALID` / `PATH_TRAVERSAL` |
| Path adalah file | `PATH_IS_FILE` |
| Proxy punya upstream http(s) | `VALIDATION` |
| nginx menerima seluruh config | `NGINX_TEST_FAILED` |

### Kalau gagal

Tidak ada sisa: config, link, dan folder yang dibuat oleh panggilan ini dihapus lagi.

---

## Legacy BangunSite

**Route:** `POST /admin/website` → `WebsiteManagerController@store`

Lihat diagram historis di git history; alur sama (validasi → DB → `Site::createConfig`) tanpa endpoint validate terpisah dan tanpa `nginx reload` otomatis pada semua path.

## API

| Method | Path | Body |
|--------|------|------|
| POST | `/api/v1/websites/validate` | `{ domain, path, type, upstream?, active, id? }` |
| POST | `/api/v1/websites` | `{ name, domain, path, type, upstream?, active }` |
