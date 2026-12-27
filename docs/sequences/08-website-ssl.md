# Sequence: SSL Management

Two paths: **automatic Certbot** (job + SSE) and **manual upload**.

## SSL filesystem layout

```
/etc/letsencrypt  →  symlink to /storage/webconfig/ssl
```

| Path | Contents |
|------|-----|
| `ssl/live/default/cert.pem` | Self-signed boot default |
| `ssl/live/{domain}/cert.pem` | Placeholder on website create (Gosite) |
| `ssl/live/{domain}/fullchain.pem` | Let's Encrypt (after certbot) |
| `ssl/archive/{domain}/` | Certbot archive |
| `ssl/manual/{domain}/` | Uploaded certificate, never touched by certbot |

**Common conflict:** placeholder Gosite (`cert.pem` + `key.pem` as regular files) blocks Certbot because `/etc/letsencrypt/live/{domain}/` already exists but is not an LE lineage (`CertStorageError: live directory exists`).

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
    Note over Svc: swap SSL to default,<br/>reload, remove placeholder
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

### `prepareForCertbot` (before job is queued)

So `nginx -t` and Certbot do not fail:

1. If `ssl/live/{domain}/` holds the placeholder, the site switches to the **default** certificate, nginx reloads, and the placeholder is removed.
2. If it holds a certificate uploaded with an older version, that pair moves to `ssl/manual/{domain}/` and the site keeps using it until certbot succeeds.
3. Certbot can then create its own lineage in `live/{domain}/`. The job holds the config lock while certbot edits nginx files.

### Job worker

Same as manual cron run (`internal/infra/job/worker.go`):

- `Enqueue(job_id)` after DB insert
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

A site without a TLS listener is refused with a message instead of saving files that nginx would never read.

## C. Status SSL

**API:** `GET /api/v1/websites/{id}/ssl`

Reads the certificate path from the site config and returns the certificate, issuer, names, and expiry. The private key is never returned.

## Automatic renewal (default cron)

```
certbot renew --post-hook 'nginx -s reload'
```

Run by Go cron scheduler (`run_every: day`), not Laravel queue.

## Troubleshooting

| Symptom | Cause | Action |
|--------|----------|----------|
| `CertStorageError: live directory exists` | Placeholder Gosite di `live/{domain}` | `prepareForCertbot` (automatic) or manual delete + run certbot again |
| Stream putus, `status=pending` | Job not enqueued to worker | Ensure latest build (fix `worker.Enqueue`) |
| `nginx -t` fails before certbot | Cert path points to deleted file | `prepareForCertbot` swap ke default dulu |
| Certbot sukses tapi browser warning | Masih self-signed / DNS salah | Check `ssl_certificate` path in site.d points to `fullchain.pem` |

## CLI

`gosite ssl list` · `ssl show SITE` · `ssl issue SITE` · `ssl import SITE --cert FILE --key FILE`. See [cli.md](../guides/cli.md).

## API summary

| Method | Path |
|--------|------|
| GET | `/websites/{id}/ssl` |
| PUT | `/websites/{id}/ssl/manual` |
| POST | `/websites/{id}/ssl/certbot` |
| GET | `/websites/{id}/ssl/certbot/stream?job_id=` |
