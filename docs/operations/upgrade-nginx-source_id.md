# Upgrade: file nginx menggantikan tabel websites

**Status:** Implemented

Versi lama menyimpan salinan setiap website di SQLite dan menulis file nginx dari situ. Keduanya jadi beda setiap kali ada yang mengedit file. Sekarang file di `site.d` dan `active.d` adalah satu-satunya sumber. SQLite hanya menyimpan id dan label per file di `site_meta`.

## Yang terjadi saat upgrade

Migrasi `011_site_meta.sql` berjalan saat pertama kali start. Migrasi ini menyalin id dan nama dari setiap baris `websites`, tidak lebih. File nginx, sertifikat, dan document root tidak diubah, dan tabel `websites` dibiarkan apa adanya. Id tetap sama, jadi client API dan plugin tetap jalan.

Setelah start:

- Site yang config-nya ditulis manual sekarang muncul di panel.
- Nilainya diambil dari file. Kalau dulu panel menampilkan hal lain, file itulah yang sebenarnya dilayani nginx.
- Site yang hanya ada di tabel lama tidak punya file, jadi memang tidak pernah dilayani nginx. Site itu hilang dari daftar dan disebut oleh `gosite doctor`.

## Langkah

1. Backup volume storage, seperti upgrade lainnya.
2. Jalankan image baru.
3. Jalankan `docker exec gosite gosite doctor` dan baca hasilnya.

`doctor` bisa melaporkan HTTP/3 mati di site static lama. Template lamanya memakai opsi socket yang hanya boleh dipakai sekali di nginx, lalu perbaikan otomatis mengomentari barisnya. Ganti menjadi `listen 443 quic;` untuk menyalakan HTTP/3.

## Perubahan untuk client API

| Endpoint | Perubahan |
|----------|-----------|
| `GET /websites` | Tambah `aliases`, `conf`, dan `problem`. `type` bisa `custom`. `path` kosong untuk proxy. `config` dihapus |
| `PUT /websites/{id}` | Field yang tidak dikirim tetap nilainya. Ganti type di config yang diedit manual menghasilkan 409 `CONFIG_CUSTOMIZED` kecuali `force` bernilai true |
| `GET /websites/{id}/nginx-config` | Tambah `hash` |
| `PUT /websites/{id}/nginx-config` | Kirim balik `hash` supaya dapat 409 `CONFIG_CHANGED`, bukan menimpa versi yang lebih baru |
| `GET /websites/{id}/ssl` | `private_pem` dihapus. Tambah `issuer`, `dns_names`, dan `self_signed` |

## Balik ke versi lama

Tabel lama masih berisi data di hari upgrade. Supaya perubahan sesudahnya ikut, segarkan tabelnya tepat sebelum menjalankan image lama:

```bash
docker exec gosite gosite site export-legacy
```

Lalu jalankan versi lama. Versi lama mengabaikan tabel `site_meta`. Dua hal yang perlu diketahui:

- Versi lama mencari config berdasarkan domain, jadi file yang namanya beda dari domain tampil dengan nama filenya.
- Menyimpan site dari panel versi lama akan menulis ulang config-nya dari template.

Upgrade untuk kedua kalinya akan membaca file sesuai kondisinya saat itu.
