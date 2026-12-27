# Alat MCP

> Terjemahan dari [mcp-tools.md](./mcp-tools.md).

Yang didapat agen dari `gosite mcp` dan `/mcp`. Cara memasang: [mcp-operator_id.md](../guides/mcp-operator_id.md).

**Kode:** `internal/mcpserver` · **Protokol:** 2024-11-05 sampai 2026-07-28, SDK Go resmi

## Membaca

| Alat | Menjawab | Scope |
|---|---|---|
| `server_overview` | Apakah semua baik-baik saja? Masalah dikelompokkan per penyebab, sumber daya, dan apa yang boleh dilakukan sambungan ini | `websites:read`; sumber daya butuh `system:read` |
| `list_sites` | Situs apa saja yang ada, sertifikat mana yang habis dalam N hari | `websites:read` |
| `get_site` | Satu situs, bisa dengan config dan riwayatnya | `websites:read` |
| `diagnose_site` | Kenapa situs ini gagal? | `websites:read`; error terbaru butuh `logs:read`, status container butuh `docker:read` |
| `search_logs` | Halaman, klien, atau pesan mana, didaftar atau dihitung | `logs:read` |
| `traffic_summary` | Situs mana yang paling banyak request atau error | `metrics:read` |
| `list_containers`, `container_logs` | Status dan keluaran Docker | `docker:read` |
| `list_cron_jobs` | Daftar cron dan hasil terakhirnya | `cron:read` |
| `read_guide` | Teks skill, untuk klien tanpa skill | tidak ada |

## Mengubah

| Alat | Fungsi | Scope |
|---|---|---|
| `create_site` | Menambah situs proxy atau statis | `websites:write` |
| `update_site` | Mengubah upstream, folder, domain, atau tipe; mengaktifkan atau mematikan | `websites:write` |
| `edit_site_config` | Mengganti potongan config nginx yang persis | `websites:write` dan `nginx:manage` |
| `restore_site_config` | Membatalkan perubahan atau mengembalikan situs yang dihapus | `websites:write` |
| `delete_site` | Menghapus config, file tetap ada | `websites:write` |
| `issue_certificate` | Menjalankan certbot | `ssl:write` |
| `reload_nginx` | Menguji lalu reload | `nginx:manage` |
| `restart_container` | Restart satu container, tidak pernah GoSite sendiri | `docker:manage` |

Agen hanya melihat alat yang diizinkan tokennya. `gosite mcp` tanpa token punya semua alat baca, dan sisanya dengan `--allow-changes`.

## Cara kerja perubahan

```mermaid
sequenceDiagram
  participant A as Agen
  participant G as GoSite
  A->>G: update_site {site, upstream}
  G->>G: susun config baru, nginx -t pada salinan
  G-->>A: diff + kode confirm, belum ada yang berubah
  A->>G: panggilan yang sama + confirm
  G->>G: diperiksa lagi, kode harus masih cocok
  G->>G: simpan versi lama, tulis, reload, log audit
  G-->>A: hasil dan cara membatalkannya
```

Kode itu adalah hash dari nama alat, argumennya, dan config sebelum dan sesudah. Server tidak mengingat apa pun di antara dua panggilan.

## Bentuk jawaban

- Satu dokumen JSON ringkas. Config, diff, dan keluaran menyusul sebagai teks biasa.
- Daftar dibagi per halaman, paling banyak 100 baris. Teks berhenti di 24 KB, satu baris di 500 karakter. Pencarian log membaca 8 MB terakhir.
- Error diawali kode seperti `NOT_FOUND`, menjelaskan masalahnya, dan menyebut alat yang membantu.
- Rahasia diganti `[redacted]` di semua jawaban. Edit yang berisi penanda itu ditolak.
- Jawaban yang mengutip log diawali catatan bahwa teksnya adalah data.
- Tiap alat membawa petunjuk `readOnlyHint` dan `destructiveHint`, yang dipakai klien untuk memutuskan kapan bertanya kepada Anda.

## Skill

`internal/mcpserver/skill/gosite` adalah satu-satunya salinan. Skill disajikan lewat ekstensi MCP `io.modelcontextprotocol/skills` (`skills/list`, `skills/get`, file dengan digest SHA-256), sebagai resource di `skill://gosite/`, lewat `read_guide`, dan lewat `gosite skill export`. Ada tes yang memastikan skill hanya menyebut alat yang benar-benar ada.

## Detail HTTP

`POST /mcp`, streamable HTTP tanpa sesi dengan jawaban JSON. `Authorization: Bearer gs_pat_...` atau `X-Gosite-Access-Token`. Token diperiksa di setiap permintaan, jadi pencabutan langsung berlaku. Permintaan dari halaman web origin lain ditolak, isi permintaan paling besar 1 MB.

## Plugin `gosite/mcp`

Plugin ini adalah sakelar untuk `/mcp` dan halaman pengelola token. Servernya sendiri bagian dari GoSite. Mematikan plugin menangguhkan token-tokennya. Manifest-nya membatasi scope yang bisa dimiliki token; lihat [plugin-permissions_id.md](./plugin-permissions_id.md).
