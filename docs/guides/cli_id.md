# Command line

**Status:** Implemented

`gosite` mengelola website, nginx, sertifikat, dan cron dari shell di dalam container. Kode, lock, dan pengecekannya sama dengan panel, jadi perubahan dari sini langsung terlihat di panel dan sebaliknya. CLI tetap jalan walau server panel sedang mati.

```bash
docker exec gosite gosite site list
docker exec gosite gosite site create shop.example.com --proxy http://shop:3000
docker exec gosite gosite ssl issue shop.example.com
```

`gosite help` menampilkan semua perintah. `gosite help site create` menjelaskan satu perintah.

## Aturan untuk script dan agent

- Tambahkan `--json` untuk mendapat satu dokumen JSON di standard output. Proses yang berjalan, misalnya output certbot, masuk ke standard error.
- Tidak ada perintah yang bertanya balik. Langkah yang tidak bisa dibatalkan butuh flag (`site delete --files` butuh `--yes`).
- Perintah yang mengubah sesuatu menerima `--dry-run`. Semua pengecekan tetap jalan, termasuk `nginx -t`, dan diff-nya ditampilkan.
- `gosite help --json` mengembalikan seluruh daftar perintah beserta flag dan exit code.
- Jangan mengedit `/storage/db.sqlite`. Mengedit file di `site.d` dengan tangan boleh: gosite membacanya setiap kali dan tidak menyimpan salinan.

```json
{ "ok": true, "data": { "site": { "domain": "shop.example.com" }, "changed": true, "reloaded": true }, "warnings": [] }
{ "ok": false, "error": { "code": "NGINX_TEST_FAILED", "message": "...", "hint": "...", "exit_code": 6 } }
```

| Exit code | Arti |
|-----------|------|
| 0 | Berhasil |
| 1 | Gagal karena sebab lain, atau `doctor` menemukan error |
| 2 | Cara pakai salah |
| 3 | Tidak ditemukan |
| 4 | Nilai ditolak |
| 5 | Konflik: sudah ada, perubahan lain sedang jalan, file berubah di tengah jalan, atau config pernah diedit manual |
| 6 | nginx menolak config. Tidak ada yang berubah |
| 7 | Bukan root, atau bukan di dalam container |

`SITE` bisa berupa domain, alias, nama file config, atau id.

## Melihat kondisi

```bash
gosite status                 # versi, status nginx, jumlah site
gosite doctor                 # config rusak, sertifikat kedaluwarsa, upstream mati, sisa versi lama
gosite site diagnose shop.example.com --path /cart   # kenapa gagal: config, upstream, sertifikat, satu request
gosite site show shop.example.com
gosite site logs shop.example.com --error --lines 50
gosite site logs shop.example.com --status 5xx --since 24h --group-by path   # halaman mana yang gagal
gosite traffic --sort errors                                                 # situs mana paling banyak gagal
```

`doctor` hanya membaca. Exit code 1 kalau ada yang rusak, 0 kalau cuma peringatan.

## Mengubah site

```bash
gosite site create docs.example.com --root docs    # folder di dalam web root
gosite site update shop.example.com --proxy http://shop:4000
gosite site update shop.example.com --domain store.example.com --dry-run
gosite site disable shop.example.com
gosite site delete shop.example.com                # file website tetap ada, config di-backup
gosite site restore shop.example.com --enable
```

`site update` mengganti satu nilai di dalam config yang ada, jadi komentar dan directive buatan sendiri tetap aman. Mengganti `--type` menulis config baru dari template. Kalau config pernah diedit manual, perlu `--force`.

## Mengedit config nginx

```bash
gosite site config get shop.example.com --json     # config dan hash
gosite site config set shop.example.com --file new.conf --if-match HASH
cat new.conf | gosite site config set shop.example.com --file -
gosite site config backups shop.example.com
gosite site restore shop.example.com --backup NAME
```

Config baru dites bersama semua site aktif lain, di salinan. File baru diganti dan nginx di-reload hanya kalau tesnya lolos. Kalau reload gagal, misalnya karena port sudah dipakai, file lama dikembalikan. Dengan `--if-match`, perintah berhenti dengan exit code 5 kalau file sudah diubah orang lain setelah dibaca.

`gosite nginx config get|set global|default` berlaku sama untuk `nginx.conf` dan server default.

## Perbaikan otomatis

Panel mengomentari directive yang ditolak nginx. CLI tidak, karena script perlu melihat error-nya. Minta secara eksplisit dengan `site enable --repair` atau `gosite nginx repair`. Lihat [nginx-repair_id.md](../operations/nginx-repair_id.md).

## Sertifikat

```bash
gosite ssl list --expiring 30
gosite ssl issue shop.example.com --staging        # coba dulu ke environment tes
gosite ssl issue shop.example.com --all-names      # termasuk alias
gosite ssl import shop.example.com --cert fullchain.pem --key privkey.pem
```

Sertifikat yang diimpor disimpan di `/storage/webconfig/ssl/manual/{domain}/`. Tidak ada perintah yang menampilkan private key.

## Cron

```bash
gosite cron add --name backup --every day --command '/storage/backup.sh'
gosite cron run 3
```

Jadwal hanya berjalan selama server panel hidup. `cron run` bisa kapan saja.

## Agen AI

```bash
gosite skill show                          # panduan yang ditulis untuk agen
gosite skill export | tar -xC ~/.agents/skills
gosite mcp                                 # perintah yang sama sebagai alat MCP, hanya baca
```

Agen dengan shell di server ini cukup memakai command line dan skill-nya. Untuk agen tanpa shell, atau yang haknya dibatasi, lihat [mcp-operator_id.md](./mcp-operator_id.md).

## Siapa yang boleh menjalankan

Root di dalam container. Setiap perubahan dicatat di audit log sebagai user `cli`, terlihat di menu **Logs** pada panel.

Plugin berjalan di dalam server. Saat server hidup, CLI meneruskan hook-nya lewat `/run/gosite/gosite.sock` yang hanya bisa dibuka root. Saat server mati, perubahan tetap jalan dan output memberi peringatan kalau ada plugin aktif yang melewatkan event.

| Variabel | Default | Kegunaan |
|----------|---------|----------|
| `GOSITE_SOCKET` | `/run/gosite/gosite.sock` | Socket antara CLI dan server |

Shell yang dibuka tanpa environment container tidak punya setelan seperti `WEB_PATH`. `gosite status` menampilkan web root yang dipakai.
