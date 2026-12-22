# Dokumentasi REST & WebSocket API — SIMETRIS Transfer File

Base URL lokal: `http://10.124.0.189:8090` (atau domain publik/tunnel Anda).

---

## 1. Autentikasi & CORS

### CORS
- Semua route `/api/*` mendukung CORS preflight (`OPTIONS`) dan header `Authorization`, `Content-Type`, `X-API-Key`, `X-Desktop-Secret`, `X-Mobile-Session`.
- Pada `APP_ENV=development`, semua `Origin` diizinkan.
- Pada `APP_ENV=production`, isi `CORS_ALLOWED_ORIGINS` di `.env` (dipisah koma, misalnya `https://transfer-ui.domainanda.com,https://simetris.domainanda.com`).

### Metode Autentikasi
Setiap endpoint mendukung **Header/Bearer** (untuk frontend terpisah / integrasi backend) sekaligus **Cookie `HttpOnly`** (untuk same-origin):
- **Create Session (`POST /api/sessions`)**: Opsional `X-API-Key: <API_KEY>` atau `Authorization: Bearer <API_KEY>` (wajib jika `API_KEY` diisi di `.env`).
- **Endpoint Desktop (`GET /api/sessions/{id}`, `GET /api/sessions/{id}/ws`, `GET /api/files/{fileId}/download`)**:
  - `Authorization: Bearer <desktop_secret>`, atau `X-Desktop-Secret: <desktop_secret>`, atau cookie `simetris_transfer_desktop`.
- **Endpoint Upload HP (`POST /api/sessions/upload`)**:
  - `Authorization: Bearer <mobile_session_token>`, atau `X-Mobile-Session: <mobile_session_token>`, atau cookie `simetris_transfer_mobile`.

---

## 2. Daftar Endpoint

### `GET /health`
Cek status server.
```json
{
  "env": "development",
  "mobile_base_url": "http://10.124.0.189:8090",
  "status": "ok",
  "time_utc": "2026-12-09T01:25:00Z"
}
```

### `POST /api/sessions`
Membuat sesi transfer baru & URL QR Code. (Rate limit: 15 req/menit/IP)

**Headers opsional (wajib jika `API_KEY` aktif):**
`X-API-Key: <API_KEY>`

**Response `201 Created`:**
```json
{
  "session_id": "d290f1ee-6c54-4b01-90e6-d701748f0851",
  "desktop_secret": "9f8e7d...",
  "qr_url": "http://10.124.0.189:8090/upload#t=1a2b3c...",
  "expires_at": "2026-12-09T01:30:00Z",
  "ttl_seconds": 300
}
```

### `GET /api/sessions/{id}`
Mengambil status sesi dan daftar file yang sudah masuk.

**Auth:** `Authorization: Bearer <desktop_secret>` (atau `X-Desktop-Secret` / cookie)

**Response `200 OK`:**
```json
{
  "id": "d290f1ee-6c54-4b01-90e6-d701748f0851",
  "mobile_claimed": true,
  "mobile_connected": true,
  "created_at": "2026-12-09T01:25:00Z",
  "expires_at": "2026-12-09T01:30:00Z",
  "files": [
    {
      "id": "f47ac10b-58cc-4372-a567-0e02b2c3d479",
      "session_id": "d290f1ee-6c54-4b01-90e6-d701748f0851",
      "original_name": "hasil_lab.pdf",
      "content_type": "application/pdf",
      "size": 245120,
      "sha256": "e3b0c442...",
      "uploaded_at": "2026-12-09T01:26:10Z",
      "expires_at": "2026-12-09T01:36:10Z",
      "downloaded": false
    }
  ]
}
```

### `GET /api/sessions/{id}/ws` (WebSocket)
Menerima event real-time untuk sesi desktop (`Origin` divalidasi oleh server).

Event JSON dari server:
- `{"type":"mobile_connected","data":{"session_id":"..."}}`
- `{"type":"file_ready","data":{...UploadedFile...}}`

### `POST /api/sessions/claim`
Mengklaim token QR dari HP (sekali pakai per QR) dan menghasilkan `mobile_session_token`. (Rate limit: 20 req/menit/IP)

**Request:**
```json
{
  "token": "1a2b3c..."
}
```

**Response `200 OK`:**
```json
{
  "status": "connected",
  "session_id": "d290f1ee-6c54-4b01-90e6-d701748f0851",
  "mobile_session_token": "7c6b5a...",
  "expires_at": "2026-12-09T01:30:00Z",
  "max_mb": 50,
  "allowed_exts": [".pdf", ".jpg", ".jpeg", ".png", ".docx", ".xlsx", ".txt"]
}
```

### `POST /api/sessions/upload`
Mengunggah file dari HP (`multipart/form-data`, field `file`). (Rate limit: 30 req/menit/IP)

**Auth:** `Authorization: Bearer <mobile_session_token>` (atau `X-Mobile-Session` / cookie)

**Response `201 Created`:**
```json
{
  "status": "uploaded",
  "file": {
    "id": "f47ac10b-58cc-4372-a567-0e02b2c3d479",
    "original_name": "hasil_lab.pdf",
    "size": 245120,
    "sha256": "e3b0c442..."
  }
}
```

### `POST /api/sessions/text`
Mengirim teks/clipboard dari HP ke komputer (maks. 50.000 karakter).

**Auth:** `Authorization: Bearer <mobile_session_token>` (atau `X-Mobile-Session` / cookie)

**Request:**
```json
{
  "text": "Teks dari HP"
}
```

### `GET /api/files/{fileId}/preview`
Menampilkan file secara inline (`Content-Disposition: inline`) untuk gambar (`.jpg`, `.jpeg`, `.png`), PDF (`.pdf`), dan teks (`.txt`) tanpa menghapus file sementara dari disk.

**Auth:** `Authorization: Bearer <desktop_secret>` (atau `X-Desktop-Secret` / cookie)

### `GET /api/files/{fileId}/download`
Mengunduh file ke komputer (`Content-Disposition: attachment`). Jika `ONE_TIME_DOWNLOAD=true`, file di disk langsung dihapus setelah download selesai.

**Auth:** `Authorization: Bearer <desktop_secret>` (atau `X-Desktop-Secret` / cookie)

---

## 3. Contoh Penggunaan Frontend Terpisah (Vanilla JS)

Jika `mobile.html` ditaruh di server publik terpisah, cukup tambahkan `<script>window.TRANSFER_API_BASE = "https://api-transfer.domainanda.com";</script>` sebelum `<script>` utama di `mobile.html`.

