# Upgrade: server MCP jadi bagian dari GoSite

> Terjemahan dari [upgrade-mcp.md](./upgrade-mcp.md).

**Status:** Sudah diterapkan

Sebelumnya agen harus menjalankan program terpisah yang memanggil API panel, dan panel menyarankan `npx -y @gosite/mcp`. Paket itu tidak pernah diterbitkan oleh proyek ini. Jangan jalankan perintah tersebut. Hapus dari konfigurasi agen Anda.

Sekarang GoSite menjawab agen sendiri, di `/mcp` dan dengan `gosite mcp`. Lihat [mcp-operator_id.md](../guides/mcp-operator_id.md).

## Langkah

1. Jalankan image baru.
2. Pilih jalan masuk dari panduan dan ganti entri lama di konfigurasi agen.
3. Hanya kalau Anda memakai HTTP dan ingin agen mencari di log, melihat trafik, atau meminta sertifikat: buka **Plugins**, pindahkan **GoSite MCP** ke versi 0.3.0, lalu tambahkan `logs:read`, `metrics:read`, atau `ssl:write` ke token. Versi 0.2.0 yang aktif tetap aktif dan tetap jalan tanpa ketiganya.

Token tetap memegang scope yang sudah ada. Tidak ada yang mendapat scope baru dengan sendirinya.

## Perubahan lain

| Sebelumnya | Sekarang |
|---|---|
| Enam alat dengan nama area API, seperti `websites` dan `jobs` | Alat dengan nama pertanyaan atau tugas, daftarnya di [mcp-tools_id.md](../reference/mcp-tools_id.md) |
| `POST /nginx/test` dengan config menerima `nginx:read` | Butuh `nginx:manage`. Body kosong menguji config yang sedang dipakai dan butuh `nginx:read` |
| `POST /websites/{id}/nginx-config/test` menerima `websites:read` | Butuh `websites:write` dan `nginx:manage` |
| `PUT /websites/{id}/nginx-config` menerima `websites:write` | Butuh `nginx:manage` juga |
| Penampil database mengembalikan semua kolom `users` | Kolom kata sandi tampil sebagai `[hidden]` |
| Aksi container menolak nama dengan `_` atau `.` | Bisa dipakai |

Perubahan scope berlaku untuk token integrasi. Pengguna yang masuk ke panel tidak merasakan bedanya. Skrip yang mengirim config utuh dengan token perlu `nginx:manage` di token itu.

## Kembali ke versi lama

Image lama tidak mengenal `/mcp`. Token yang punya scope baru tetap berfungsi di sana untuk hal lainnya.
