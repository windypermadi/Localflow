# Lokaflow

**Local File Sharing** — *Fast. Local. Private.*

Aplikasi standalone berbasis **Go + WebSocket** untuk transfer file dan teks dua arah antara **PC dan Smartphone** melalui **QR Code** di jaringan lokal (Wi-Fi / LAN), tanpa login, tanpa database, dan tanpa koneksi internet.

---

## Identitas Produk

| Atribut | Keterangan |
| --- | --- |
| **Nama** | Lokaflow |
| **Kategori** | Local File Transfer |
| **Platform** | PC dan Smartphone |
| **Koneksi** | Wi-Fi / Local Network |
| **Metode Koneksi** | QR Code |
| **Internet** | Tidak diperlukan |

---

## Fitur Utama

- **Pairing Cepat via QR Code** — Scan QR dari kamera HP langsung terhubung ke PC tanpa mengetik alamat IP manual.
- **Transfer Dua Arah (HP ↔ PC)** — Kirim dan terima file maupun teks/catatan secara real-time melalui WebSocket.
- **Pratinjau & Unduh Langsung** — Lihat pratinjau gambar, PDF, atau teks langsung di browser sebelum mengunduh.
- **Multi-Perangkat** — Bisa menghubungkan lebih dari satu HP ke sesi yang sama melalui tombol *Tambah HP*.
- **Sesi Tanpa Batas Waktu (Opsional)** — Mendukung `SESSION_TTL_SECONDS=0` dan `FILE_RETENTION_SECONDS=0` agar sesi dan file tetap aktif selama QR tidak diganti baru.
- **Tahan Refresh Browser** — Sesi tersimpan di `localStorage`, sehingga refresh halaman di PC maupun HP tetap terhubung tanpa perlu scan ulang.
- **Standalone & Privat** — Semua file disimpan sementara di PC lokal Anda sendiri (`./storage/uploads`), tanpa server cloud pihak ketiga.

---

## Prasyarat

- **Go** `1.26` atau lebih baru
- PC dan Smartphone berada di **jaringan Wi-Fi / LAN yang sama**

---

## Instalasi & Menjalankan

1. **Clone repository**
   ```bash
   git clone <url-repo-anda>
   cd tools-localsend
   ```

2. **Siapkan file konfigurasi `.env`**
   Salin `.env.example` menjadi `.env` (di Windows PowerShell):
   ```powershell
   Copy-Item .env.example .env
   ```
   Untuk pemakaian lokal di PC sendiri, sesuaikan isi `.env` (lihat bagian [Konfigurasi](#konfigurasi-env)).

3. **Jalankan server**
   ```powershell
   go mod tidy
   go run ./cmd/server
   ```

   Atau build menjadi executable standalone:
   ```powershell
   go build -o bin/transfer-server.exe ./cmd/server
   .\bin\transfer-server.exe
   ```

   > **Catatan:** Pastikan menjalankan binary dari root folder project agar `.env` dan folder `web/templates/` dapat terbaca. Jika muncul prompt Windows Defender Firewall, pilih **Allow access** agar HP dapat mengakses port `8090`.

---

## Cara Menggunakan

1. Buka `http://localhost:8090` di browser PC — QR Code otomatis dibuat.
2. Scan **QR Code** menggunakan kamera HP untuk membuka halaman `/upload`.
3. Mulai kirim file atau pesan teks antara HP dan PC secara langsung.
4. Klik **Buat Ulang QR** / **QR Baru** di PC kapan saja jika ingin mengakhiri sesi lama dan membuat QR baru.

---

## Konfigurasi (`.env`)

| Variabel | Contoh Lokal | Keterangan |
| --- | --- | --- |
| `APP_ENV` | `development` | Mode aplikasi (`development` / `production`) |
| `APP_ADDR` | `0.0.0.0:8090` | Alamat dan port server |
| `APP_BASE_URL` | `http://localhost:8090` | Base URL aplikasi di PC |
| `MOBILE_BASE_URL` | *(kosong)* | Kosongkan agar otomatis mendeteksi IP LAN PC |
| `UPLOAD_DIR` | `./storage/uploads` | Direktori penyimpanan file sementara |
| `MAX_UPLOAD_MB` | `50` | Batas ukuran maksimal per file (MB) |
| `MAX_FILES_PER_SESSION` | `10` | Jumlah maksimal file per sesi |
| `MAX_TOTAL_STORAGE_MB` | `500` | Batas total penyimpanan sementara (MB) |
| `SESSION_TTL_SECONDS` | `0` | Masa aktif sesi dalam detik (`0` = unlimited selama QR tidak diganti) |
| `FILE_RETENTION_SECONDS` | `0` | Masa simpan file dalam detik (`0` = unlimited selama sesi aktif) |
| `ONE_TIME_DOWNLOAD` | `false` | `false` agar file tetap bisa diunduh ulang |
| `ALLOWED_EXTENSIONS` | `.pdf,.jpg,.jpeg,.png,.docx,.xlsx,.txt` | Daftar ekstensi file yang diizinkan |

---

## Pengujian

Jalankan unit test Go dengan perintah:
```powershell
go test ./...
```

---

## Struktur Proyek

```text
.
├── cmd/server/          # Entry point aplikasi HTTP & WebSocket server
├── internal/config/     # Loader konfigurasi .env & deteksi IP LAN
├── internal/transfer/   # Handler API, WebSocket, dan in-memory store
├── web/templates/       # UI Desktop (desktop.html) & Mobile (mobile.html)
├── deploy/              # Konfigurasi deployment
├── docs/                # Dokumentasi tambahan
├── .env.example         # Contoh konfigurasi environment
├── Dockerfile           # Konfigurasi container
└── docker-compose.yml   # Konfigurasi Docker Compose
```
