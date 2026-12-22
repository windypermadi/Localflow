# Panduan Deploy Production (Docker Lokal + Subdomain Publik)

## 1. Jalankan Backend di Server Docker Lokal
1. Sesuaikan `MOBILE_BASE_URL`, `ALLOWED_ORIGINS`, dan `CORS_ALLOWED_ORIGINS` di [docker-compose.yml](../docker-compose.yml) dengan domain subdomain publik Anda.
2. Jalankan:
   ```bash
   docker compose up -d --build
   ```
3. Backend berjalan di jaringan lokal pada port `8090` (`http://10.124.0.189:8090`).

## 2. Pasang Frontend HP di Subdomain Publik
1. Upload seluruh isi folder `deploy/public-mobile/` (`index.html` dan `config.js`) ke folder web subdomain publik (misal `/var/www/simetris-transfer-mobile/`).
2. **Opsi A (Disarankan — Reverse Proxy):** Pasang [nginx-subdomain.conf](public-mobile/nginx-subdomain.conf) pada server subdomain publik dan biarkan `window.TRANSFER_API_BASE = '';` di [config.js](public-mobile/config.js).
3. **Opsi B (Tanpa Reverse Proxy — Cross-Origin):** Jika API backend punya domain HTTPS sendiri, isi `window.TRANSFER_API_BASE = 'https://api-transfer.domainanda.com';` di [config.js](public-mobile/config.js).

