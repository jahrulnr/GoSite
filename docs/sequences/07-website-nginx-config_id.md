# Sequence: Edit Nginx Config

**Status:** Implemented

File-nya adalah sumber kebenaran. gosite membacanya di setiap request dan tidak menyimpan salinan, jadi perubahan dari editor, panel, [command line](../guides/cli_id.md), atau certbot sama-sama berlaku.

## Cara setiap perubahan diterapkan

Semua perubahan ke `site.d` dan `active.d` lewat `nginx.Service.Apply`:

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

- Lock-nya `/storage/webconfig/.gosite.lock`, dipakai bersama oleh panel, CLI, dan job certbot. Menunggu lebih dari 30 detik menghasilkan `BUSY`.
- Tesnya mencakup semua site aktif bersama perubahan itu, ditambah config yang diubah kalau site-nya sedang nonaktif.
- Backup masuk ke `/storage/webconfig/backups/`. `gosite site restore` mengembalikannya.
- `nginx -s reload` hanya mengirim sinyal, jadi gosite menunggu sampai nginx menjalankan worker dengan config baru. Kalau nginx tetap memakai config lama, misalnya karena port sudah dipakai, perubahan dibatalkan dan alasannya dikembalikan sebagai `NGINX_RELOAD_FAILED`.
- Kalau ada file lain yang sudah rusak, panel mencoba [perbaikan otomatis](../operations/nginx-repair_id.md). CLI mengembalikan `NGINX_ALREADY_BROKEN`.

## A. Satu website

**API:** `GET/PUT /api/v1/websites/{id}/nginx-config`  
**CLI:** `gosite site config get|set SITE`

`GET` mengembalikan teks dan `hash`. Kirim balik hash-nya saat `PUT`. Kalau file berubah di antaranya, jawabannya 409 `CONFIG_CHANGED`.

Mengganti satu nilai lewat `PUT /websites/{id}` hanya mengubah nilai itu di dalam file. Komentar dan directive lain tetap. Ganti type butuh template, jadi config yang pernah diedit manual menghasilkan 409 `CONFIG_CUSTOMIZED` sampai request menyertakan `force`.

## B. Server default

**API:** `GET/PUT /api/v1/nginx/default`  
**CLI:** `gosite nginx config get|set default`  
**File:** `/etc/nginx/http.d/default.conf`

## C. nginx.conf global

**API:** `GET/PUT /api/v1/nginx/global`  
**CLI:** `gosite nginx config get|set global`  
**File:** `/etc/nginx/nginx.conf`

B dan C memakai urutan yang sama: lock, tes salinan, backup, tulis, reload, batalkan kalau gagal.

## Cara site dibaca

| Field | Diambil dari |
|-------|--------------|
| `domain`, `aliases` | `server_name` di server block utama |
| `type` | `proxy` kalau `location /` punya `proxy_pass`, `static` kalau punya `root`, selain itu `custom` |
| `path`, `upstream` | `root` dan `proxy_pass` |
| `ssl` | `ssl_certificate` |
| `active` | Ada tidaknya file di `active.d` |
| `problem` | Alasan file tidak bisa dibaca, misalnya kurung kurawal tidak ditutup |

## API ringkas

| Method | Path | File |
|--------|------|------|
| GET, PUT | `/websites/{id}/nginx-config` | `site.d/{conf}.conf` |
| POST | `/websites/{id}/nginx-config/test` | tidak ada, tes salinan |
| GET, PUT | `/nginx/default` | `http.d/default.conf` |
| GET, PUT | `/nginx/global` | `nginx.conf` |
| POST | `/nginx/reload` | reload dengan repair |
| POST | `/nginx/test` | tidak ada, tes salinan |
