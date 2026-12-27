# Sequence: SSL Management

Dua jalur: **Certbot otomatis** (job + SSE) dan **upload manual**.

## Layout filesystem SSL

```
/etc/letsencrypt  →  symlink ke /storage/webconfig/ssl
```

| Path | Isi |
|------|-----|
| `ssl/live/default/cert.pem` | Self-signed boot default |
| `ssl/live/{domain}/cert.pem` | Placeholder saat website create (Gosite) |
| `ssl/live/{domain}/fullchain.pem` | Let's Encrypt (setelah certbot) |
| `ssl/archive/{domain}/` | Archive certbot |
| `ssl/manual/{domain}/` | Sertifikat yang di-upload, tidak pernah disentuh certbot |

**Konflik umum:** placeholder Gosite (`cert.pem` + `key.pem` sebagai file biasa) memblokir Certbot karena `/etc/letsencrypt/live/{domain}/` sudah ada tetapi bukan lineage LE (`CertStorageError: live directory exists`).

## A. Install SSL via Certbot (async)

**API:**

| Method | Path |
|--------|------|
| POST | `/api/v1/websites/{id}/ssl/certbot` |
| GET | `/api/v1/websites/{id}/ssl/certbot/stream?job_id=` |

```mermaid
sequenceDiagram
    actor User
    participant UI as SslModal
    participant API as SSLHandler
    participant Svc as ssl.Service
    participant Worker as job.Worker
    participant Certbot

    User->>UI: Certbot
    UI->>API: POST /ssl/certbot
    API->>Svc: EnqueueCertbot
    Svc->>Svc: prepareForCertbot
    Note over Svc: swap SSL ke default,<br/>reload, hapus placeholder
    Svc->>Svc: INSERT job_runs (pending)
    Svc->>Worker: Enqueue(job_id)
    API-->>UI: 202 { job_id }

    UI->>API: GET /ssl/certbot/stream (SSE)
    API->>Worker: StreamSSE
    Worker->>Certbot: sh -c certbot --nginx -d domain
    Certbot-->>Worker: stdout/stderr chunks
    Worker-->>API: data: ... / event: done
    API-->>UI: stream until done
```

### Command

```bash
certbot --non-interactive --agree-tos --register-unsafely-without-email --nginx --no-redirect -d {domain}
```

### `prepareForCertbot` (sebelum job di-queue)

Agar `nginx -t` dan Certbot tidak gagal:

1. Kalau `ssl/live/{domain}/` berisi placeholder, site pindah ke sertifikat **default**, nginx reload, lalu placeholder dihapus.
2. Kalau isinya sertifikat yang di-upload dari versi lama, pasangan itu pindah ke `ssl/manual/{domain}/` dan tetap dipakai sampai certbot berhasil.
3. Setelah itu certbot bisa membuat lineage-nya sendiri di `live/{domain}/`. Job memegang lock config selama certbot mengedit file nginx.

### Job worker

Sama dengan cron manual run (`internal/infra/job/worker.go`):

- `Enqueue(job_id)` setelah insert DB
- `StreamSSE` poll output sampai `status=ok|failed`
- Event SSE: `data:` lines + `event: done`

## B. Manual SSL upload

**API:** `PUT /api/v1/websites/{id}/ssl/manual`

```mermaid
sequenceDiagram
    actor User
    participant Svc as ssl.Service
    participant NGX as nginx.Service

    User->>Svc: { public, private } PEM
    Svc->>Svc: check that key and certificate match
    Svc->>Svc: write ssl/manual/{domain}/fullchain.pem and privkey.pem
    Svc->>NGX: point the site at them, test, reload
    Note over Svc,NGX: on failure the old pair comes back
```

Site tanpa listener TLS ditolak dengan pesan yang jelas, bukan menyimpan file yang tidak pernah dibaca nginx.

## C. Status SSL

**API:** `GET /api/v1/websites/{id}/ssl`

Membaca path sertifikat dari config site lalu mengembalikan sertifikat, penerbit, nama domain, dan masa berlaku. Private key tidak pernah dikembalikan.

## Renewal otomatis (cron default)

```
certbot renew --post-hook 'nginx -s reload'
```

Dijalankan oleh cron scheduler Go (`run_every: day`), bukan Laravel queue.

## Troubleshooting

| Gejala | Penyebab | Tindakan |
|--------|----------|----------|
| `CertStorageError: live directory exists` | Placeholder Gosite di `live/{domain}` | `prepareForCertbot` (otomatis) atau hapus manual + jalankan certbot lagi |
| Stream putus, `status=pending` | Job tidak di-enqueue ke worker | Pastikan build terbaru (fix `worker.Enqueue`) |
| `nginx -t` gagal sebelum certbot | Cert path mengarah ke file terhapus | `prepareForCertbot` swap ke default dulu |
| Certbot sukses tapi browser warning | Masih self-signed / DNS salah | Cek `ssl_certificate` path di site.d sudah ke `fullchain.pem` |

## CLI

`gosite ssl list` · `ssl show SITE` · `ssl issue SITE` · `ssl import SITE --cert FILE --key FILE`. Lihat [cli_id.md](../guides/cli_id.md).

## API ringkas

| Method | Path |
|--------|------|
| GET | `/websites/{id}/ssl` |
| PUT | `/websites/{id}/ssl/manual` |
| POST | `/websites/{id}/ssl/certbot` |
| GET | `/websites/{id}/ssl/certbot/stream?job_id=` |
