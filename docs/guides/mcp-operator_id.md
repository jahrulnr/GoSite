# Menyambungkan agen AI (MCP)

> Terjemahan dari [mcp-operator.md](./mcp-operator.md).

GoSite adalah server MCP. Agen seperti Claude Code, Cursor, atau Codex bisa mencari tahu kenapa sebuah situs mengembalikan 502, melihat sertifikat yang mau habis, mencari di log, dan, kalau Anda izinkan, menambah proxy atau membatalkan perubahan. Daftar alatnya ada di [mcp-tools_id.md](../reference/mcp-tools_id.md).

Ada dua jalan masuk. Alat yang ditawarkan sama.

| | Lewat SSH | Lewat HTTP |
|---|---|---|
| Alamat | `gosite mcp` di dalam container | `https://PANEL/mcp` |
| Akses | siapa pun yang boleh menjalankan `docker exec` | token dari panel |
| Bawaan | hanya baca | scope yang Anda centang |
| Syarat | akses SSH ke server | plugin `gosite/mcp` aktif dan sertifikat yang dipercaya komputer agen |
| Cocok untuk | server sendiri, sedikit agen | beberapa orang atau agen, hak terbatas, tanpa SSH |

## Lewat SSH

Tidak ada yang perlu disiapkan di server. Pakai perintah ini sebagai server MCP lokal (stdio):

```bash
ssh USER@SERVER docker exec -i gosite gosite mcp
```

Kalau agen berjalan di server itu sendiri, hilangkan bagian `ssh`. Untuk Claude Code:

```bash
claude mcp add gosite -- ssh USER@SERVER docker exec -i gosite gosite mcp
```

Untuk Codex, di `~/.codex/config.toml`:

```toml
[mcp_servers.gosite]
command = "ssh"
args = ["USER@SERVER", "docker", "exec", "-i", "gosite", "gosite", "mcp"]
```

Untuk klien yang diatur dengan JSON:

```json
{
  "mcpServers": {
    "gosite": {
      "command": "ssh",
      "args": ["USER@SERVER", "docker", "exec", "-i", "gosite", "gosite", "mcp"]
    }
  }
}
```

SSH harus masuk dengan kunci, karena tidak ada yang bisa mengetik kata sandi di sana. Tambahkan `--allow-changes` di akhir untuk menawarkan alat yang mengubah server.

## Lewat HTTP

1. Di panel, buka **Plugins** dan aktifkan **GoSite MCP**.
2. Buka **MCP Integration** lalu pilih **Generate token**. Pilih scope. Awalnya hanya hak baca yang tercentang.
3. Salin teks untuk klien Anda. Token hanya ditampilkan sekali.

Isi yang diberikan halaman itu:

```bash
claude mcp add --transport http gosite https://PANEL/mcp --header "Authorization: Bearer gs_pat_..."
```

```toml
# Codex, ~/.codex/config.toml
[mcp_servers.gosite]
url = "https://PANEL/mcp"
http_headers = { Authorization = "Bearer gs_pat_..." }
```

```json
{
  "mcpServers": {
    "gosite": {
      "url": "https://PANEL/mcp",
      "headers": { "Authorization": "Bearer gs_pat_..." }
    }
  }
}
```

Yang terakhir untuk Cursor (`~/.cursor/mcp.json`). Di `.mcp.json` Claude Code, tambahkan `"type": "http"`.

Panel memakai sertifikat self-signed di awal, dan agen menolaknya. Taruh panel di belakang domain dengan sertifikat asli, atau pakai SSH.

`/mcp` tidak meminta basic auth panel (`AUTH_ENABLE`), karena header yang dipakai sama dengan token. Tanpa token yang sah jawabannya 401.

## Skill

Skill adalah panduan singkat yang dimuat agen ketika tugasnya cocok: alat mana untuk pertanyaan apa, cara kerja perubahan, apa saja penyebab 502. GoSite membawanya sendiri, jadi agen tidak perlu mencari dokumentasi dulu.

| Agen | Yang perlu dilakukan |
|---|---|
| Claude Code 2.1.353 atau lebih baru, VS Code dengan Copilot 1.147 atau lebih baru | Tidak ada. Skill dimuat dari server dan Anda ditanya sekali. |
| opencode 2.6 atau lebih baru, Kiro | Tidak ada. |
| Codex, Cursor, dan lainnya yang membaca skill dari file | Satu perintah, di bawah. |
| Agen tanpa skill | Tidak ada. Alat `read_guide` memberi teks yang sama. |

```bash
mkdir -p ~/.agents/skills
ssh USER@SERVER docker exec gosite gosite skill export | tar -xC ~/.agents/skills
```

Untuk Claude Code tanpa MCP, pakai `~/.claude/skills`. Jalankan lagi setelah GoSite diperbarui.

## Perubahan dan keamanan

- **Panggilan pertama tidak mengubah apa pun.** Alat yang mengubah sesuatu menjawab dengan diff dan sebuah kode. Hanya panggilan yang sama dengan kode itu yang benar-benar mengubah. Kalau config berubah di antaranya, kodenya tidak cocok lagi.
- **nginx menguji dulu.** Config yang ditolak tidak pernah dipakai, dan versi lama disimpan. `restore_site_config` mengembalikannya.
- **Semua dicatat.** Perubahan muncul di log audit sebagai `mcp` atau `mcp:LABEL` dari token.
- **Rahasia tetap di server.** Kata sandi, token, dan kunci di config, log, dan perintah cron tampil sebagai `[redacted]`. Ini bekerja dengan pola, jadi anggap sebagai jaring pengaman.
- **Isi log ditulis orang asing.** Siapa pun bisa menaruh teks di access log dengan membuka halaman. Alat menandai teks itu sebagai data dan membuang karakter tersembunyi, tetapi model tetap bisa tertipu. Pakai satu token untuk membaca log dan token lain untuk perubahan, dan biarkan permintaan izin di agen Anda tetap menyala untuk alat yang mengubah sesuatu.

## Command line atau MCP?

Kalau agen punya shell di server, [command line](./cli_id.md) sudah cukup dan juga mencakup cron, config nginx global, dan penghapusan file. MCP berguna ketika tidak ada shell, ketika agen hanya boleh membaca atau melakukan sebagian hal, ketika server dipakai beberapa orang, dan untuk pertanyaan soal log dan trafik, yang dihitung di server.

## Masalah

| Yang terlihat | Penyebab |
|---|---|
| 401 | Token salah, dicabut, atau kedaluwarsa, atau plugin tidak aktif |
| Ada alat yang tidak muncul | Scope-nya tidak ada di token. `server_overview` menyebutkan apa yang kurang. Scope baru seperti `logs:read` butuh plugin versi 0.3.0, lihat [catatan upgrade](../operations/upgrade-mcp_id.md) |
| Error sertifikat atau TLS | Sertifikat panel self-signed |
| 403 "cross-origin request" | Permintaan datang dari halaman web. Hanya program yang boleh tersambung |
| `gosite mcp` tidak mencetak apa pun | Memang begitu. Ia menunggu klien di standard input |

## Terkait

- [mcp-tools_id.md](../reference/mcp-tools_id.md)
- [integration-tokens_id.md](../reference/integration-tokens_id.md)
- [plugin-integration-auth_id.md](../architecture/plugin-integration-auth_id.md)
