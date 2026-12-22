package transfer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"
)

const (
	desktopCookieName = "lokaflow_transfer_desktop"
	mobileCookieName  = "lokaflow_transfer_mobile"
)

type Handler struct {
	store             *Store
	mobileBaseURL     string
	maxUploadBytes    int64
	oneTimeDownload   bool
	secureCookies     bool
	apiKey            string
	allowedExtensions map[string]bool
	allowedOrigins    []string
	createLimiter     *RateLimiter
	claimLimiter      *RateLimiter
	uploadLimiter     *RateLimiter
}

type HandlerOptions struct {
	MobileBaseURL     string
	MaxUploadBytes    int64
	OneTimeDownload   bool
	SecureCookies     bool
	APIKey            string
	AllowedExtensions map[string]bool
	AllowedOrigins    []string
}

func NewHandler(store *Store, opts HandlerOptions) *Handler {
	return &Handler{
		store:             store,
		mobileBaseURL:     strings.TrimRight(opts.MobileBaseURL, "/"),
		maxUploadBytes:    opts.MaxUploadBytes,
		oneTimeDownload:   opts.OneTimeDownload,
		secureCookies:     opts.SecureCookies,
		apiKey:            strings.TrimSpace(opts.APIKey),
		allowedExtensions: opts.AllowedExtensions,
		allowedOrigins:    opts.AllowedOrigins,
		createLimiter:     NewRateLimiter(15, time.Minute),
		claimLimiter:      NewRateLimiter(20, time.Minute),
		uploadLimiter:     NewRateLimiter(30, time.Minute),
	}
}

func (h *Handler) CreateSession(w http.ResponseWriter, r *http.Request) {
	if h.apiKey != "" && !h.verifyAPIKey(r) {
		writeError(w, http.StatusUnauthorized, "invalid_api_key", "API Key tidak valid")
		return
	}

	ip := ClientIP(r)
	now := time.Now().UTC()
	if !h.createLimiter.Allow(ip, now) {
		writeError(w, http.StatusTooManyRequests, "rate_limited", "Terlalu banyak permintaan, coba beberapa saat lagi")
		return
	}

	if prevSecret := extractDesktopSecret(r); prevSecret != "" {
		h.store.DeleteSessionByDesktopSecret(prevSecret)
	}

	mode := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("mode")))
	if mode != "receive" && mode != "send" {
		mode = ""
	}

	sess, err := h.store.CreateSession(now, mode)
	if err != nil {
		h.writeStoreErr(w, err)
		return
	}

	cookieMaxAge := 315360000
	expiresAt := ""
	ttlSeconds := 0
	if !sess.ExpiresAt.IsZero() {
		ttlSeconds = int(sess.ExpiresAt.Sub(now).Seconds())
		cookieMaxAge = ttlSeconds + 600
		expiresAt = sess.ExpiresAt.Format(time.RFC3339)
	}

	// Only set desktop cookie when not managing multiple isolated mode sessions without credentials.
	if mode == "" {
		http.SetCookie(w, &http.Cookie{
			Name:     desktopCookieName,
			Value:    sess.DesktopSecret,
			Path:     "/",
			MaxAge:   cookieMaxAge,
			HttpOnly: true,
			SameSite: http.SameSiteLaxMode,
			Secure:   h.secureCookies,
		})
	}

	// Use URL fragment (#t=...) so QR token is never logged in HTTP query strings.
	mobileTarget := h.mobileBaseURL
	if !strings.HasSuffix(mobileTarget, ".html") && !strings.HasSuffix(mobileTarget, "/upload") {
		mobileTarget += "/upload"
	}
	qrURL := fmt.Sprintf("%s#t=%s", mobileTarget, sess.MobileToken)
	if mode != "" {
		qrURL = fmt.Sprintf("%s#t=%s&m=%s", mobileTarget, sess.MobileToken, mode)
	}
	log.Printf("[AUDIT] event=session_created session=%s mode=%s ip=%s", sess.ID, mode, ip)

	writeJSON(w, http.StatusCreated, map[string]any{
		"session_id":     sess.ID,
		"mode":           sess.Mode,
		"desktop_secret": sess.DesktopSecret,
		"qr_url":         qrURL,
		"expires_at":     expiresAt,
		"ttl_seconds":    ttlSeconds,
		"max_mb":         h.maxUploadBytes / (1024 * 1024),
		"allowed_exts":   h.allowedExtList(),
	})
}

func (h *Handler) GetSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	secret := extractDesktopSecret(r)

	sess, err := h.store.GetDesktopSession(id, secret, time.Now().UTC())
	if err != nil {
		h.writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, sess)
}

func (h *Handler) ClaimMobile(w http.ResponseWriter, r *http.Request) {
	ip := ClientIP(r)
	now := time.Now().UTC()
	if !h.claimLimiter.Allow(ip, now) {
		writeError(w, http.StatusTooManyRequests, "rate_limited", "Terlalu banyak percobaan scan, coba lagi nanti")
		return
	}

	var body struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Format payload tidak valid")
		return
	}
	token := strings.TrimSpace(body.Token)
	if token == "" {
		writeError(w, http.StatusBadRequest, "missing_token", "Token QR wajib diisi")
		return
	}

	sess, mobileSessToken, err := h.store.ClaimMobileToken(token, now)
	if err != nil {
		h.writeStoreErr(w, err)
		return
	}

	mobileCookieMaxAge := 315360000
	mobileExpiresAt := ""
	if !sess.ExpiresAt.IsZero() {
		mobileCookieMaxAge = int(sess.ExpiresAt.Sub(now).Seconds())
		mobileExpiresAt = sess.ExpiresAt.Format(time.RFC3339)
	}

	http.SetCookie(w, &http.Cookie{
		Name:     mobileCookieName,
		Value:    mobileSessToken,
		Path:     "/",
		MaxAge:   mobileCookieMaxAge,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   h.secureCookies,
	})

	log.Printf("[AUDIT] event=mobile_claimed session=%s ip=%s", sess.ID, ip)

	deviceName := ""
	if len(sess.MobileDevices) > 0 {
		deviceName = sess.MobileDevices[len(sess.MobileDevices)-1]
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"status":               "connected",
		"session_id":           sess.ID,
		"mode":                 sess.Mode,
		"device_name":          deviceName,
		"mobile_session_token": mobileSessToken,
		"expires_at":           mobileExpiresAt,
		"max_mb":               h.maxUploadBytes / (1024 * 1024),
		"allowed_exts":         h.allowedExtList(),
	})
}

func (h *Handler) UploadFile(w http.ResponseWriter, r *http.Request) {
	ip := ClientIP(r)
	now := time.Now().UTC()
	if !h.uploadLimiter.Allow(ip, now) {
		writeError(w, http.StatusTooManyRequests, "rate_limited", "Terlalu banyak upload, coba lagi nanti")
		return
	}

	mobileSessToken := extractMobileSessionToken(r)
	if mobileSessToken == "" {
		writeError(w, http.StatusUnauthorized, "unauthorized", "Sesi HP tidak valid, silakan scan ulang QR Code")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, h.maxUploadBytes+2*1024*1024)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeError(w, http.StatusBadRequest, "upload_too_large", "Ukuran file melebihi batas maksimal")
		return
	}

	file, header, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "missing_file", "Pilih file terlebih dahulu")
		return
	}
	defer file.Close()

	if header.Size <= 0 || header.Size > h.maxUploadBytes {
		writeError(w, http.StatusRequestEntityTooLarge, "file_too_large", "Ukuran file tidak valid atau melebihi batas maksimal")
		return
	}

	ext := strings.ToLower(filepath.Ext(header.Filename))
	if !h.isAllowedExtension(ext) {
		writeError(w, http.StatusBadRequest, "disallowed_file_type", "Tipe file tidak diizinkan ("+ext+")")
		return
	}

	if _, err := h.store.ValidateMobileSession(mobileSessToken, header.Size, now); err != nil {
		h.writeStoreErr(w, err)
		return
	}

	// Read first 512 bytes for content-based MIME verification.
	sniffBuf := make([]byte, 512)
	n, readErr := io.ReadFull(file, sniffBuf)
	if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
		writeError(w, http.StatusBadRequest, "read_error", "Gagal membaca isi file")
		return
	}
	sniffBuf = sniffBuf[:n]
	detectedMIME := http.DetectContentType(sniffBuf)
	if !isAllowedContentMIME(ext, detectedMIME) {
		writeError(w, http.StatusBadRequest, "invalid_mime", "Isi file tidak sesuai dengan ekstensi ("+detectedMIME+")")
		return
	}

	storedName := uuid.NewString() + ext
	storagePath := filepath.Join(h.store.uploadDir, storedName)

	dst, err := os.Create(storagePath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "storage_error", "Gagal menyimpan file")
		return
	}

	hasher := sha256.New()
	multiReader := io.MultiReader(bytes.NewReader(sniffBuf), file)
	written, copyErr := io.Copy(io.MultiWriter(dst, hasher), io.LimitReader(multiReader, h.maxUploadBytes+1))
	closeErr := dst.Close()
	if copyErr != nil || closeErr != nil {
		_ = os.Remove(storagePath)
		writeError(w, http.StatusInternalServerError, "storage_error", "Gagal menulis file")
		return
	}
	if written > h.maxUploadBytes {
		_ = os.Remove(storagePath)
		writeError(w, http.StatusRequestEntityTooLarge, "file_too_large", "Ukuran file melebihi batas maksimal")
		return
	}

	shaHex := hex.EncodeToString(hasher.Sum(nil))
	cleanName := sanitizeFilename(header.Filename)

	uploaded, err := h.store.AddFile(mobileSessToken, cleanName, detectedMIME, storagePath, shaHex, written, now)
	if err != nil {
		_ = os.Remove(storagePath)
		h.writeStoreErr(w, err)
		return
	}

	log.Printf("[AUDIT] event=file_uploaded session=%s file_id=%s name=%q size=%d sha256=%s ip=%s",
		uploaded.SessionID, uploaded.ID, uploaded.OriginalName, uploaded.Size, shaHex, ip)

	writeJSON(w, http.StatusCreated, map[string]any{
		"status": "uploaded",
		"file":   uploaded,
	})
}

func (h *Handler) SendText(w http.ResponseWriter, r *http.Request) {
	ip := ClientIP(r)
	now := time.Now().UTC()
	if !h.uploadLimiter.Allow(ip, now) {
		writeError(w, http.StatusTooManyRequests, "rate_limited", "Terlalu banyak permintaan, coba lagi nanti")
		return
	}

	mobileSessToken := extractMobileSessionToken(r)
	if mobileSessToken == "" {
		writeError(w, http.StatusUnauthorized, "unauthorized", "Sesi HP tidak valid, silakan scan ulang QR Code")
		return
	}

	var body struct {
		Text string `json:"text"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128*1024)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Format payload tidak valid")
		return
	}

	text := strings.TrimSpace(body.Text)
	if text == "" {
		writeError(w, http.StatusBadRequest, "empty_text", "Teks tidak boleh kosong")
		return
	}
	if len(text) > 50000 {
		writeError(w, http.StatusRequestEntityTooLarge, "text_too_long", "Teks maksimal 50.000 karakter")
		return
	}

	note, err := h.store.AddText(mobileSessToken, text, now)
	if err != nil {
		h.writeStoreErr(w, err)
		return
	}

	log.Printf("[AUDIT] event=text_sent session=%s text_id=%s len=%d ip=%s",
		note.SessionID, note.ID, len(note.Content), ip)

	writeJSON(w, http.StatusCreated, map[string]any{
		"status": "sent",
		"text":   note,
	})
}

func (h *Handler) PreviewFile(w http.ResponseWriter, r *http.Request) {
	fileID := r.PathValue("fileId")
	secret := extractDesktopSecret(r)

	file, err := h.store.GetFileForDownload(fileID, secret, time.Now().UTC())
	if err != nil {
		h.writeStoreErr(w, err)
		return
	}

	f, err := os.Open(file.StoragePath)
	if err != nil {
		writeError(w, http.StatusNotFound, "file_not_found", "File tidak ditemukan atau sudah kedaluwarsa")
		return
	}
	defer f.Close()

	safeName := sanitizeFilename(file.OriginalName)
	ext := strings.ToLower(filepath.Ext(safeName))
	contentType := "application/octet-stream"
	disposition := "attachment"
	switch ext {
	case ".jpg", ".jpeg":
		contentType = "image/jpeg"
		disposition = "inline"
	case ".png":
		contentType = "image/png"
		disposition = "inline"
	case ".pdf":
		contentType = "application/pdf"
		disposition = "inline"
	case ".txt":
		contentType = "text/plain; charset=utf-8"
		disposition = "inline"
	}

	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", fmt.Sprintf(`%s; filename="%s"`, disposition, safeName))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	http.ServeContent(w, r, safeName, file.UploadedAt, f)
}

func (h *Handler) DownloadFile(w http.ResponseWriter, r *http.Request) {
	fileID := r.PathValue("fileId")
	secret := extractDesktopSecret(r)

	file, err := h.store.GetFileForDownload(fileID, secret, time.Now().UTC())
	if err != nil {
		h.writeStoreErr(w, err)
		return
	}

	f, err := os.Open(file.StoragePath)
	if err != nil {
		writeError(w, http.StatusNotFound, "file_not_found", "File tidak ditemukan atau sudah kedaluwarsa")
		return
	}
	defer f.Close()

	safeName := sanitizeFilename(file.OriginalName)
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, safeName))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	http.ServeContent(w, r, safeName, file.UploadedAt, f)

	if r.Method == http.MethodGet {
		h.store.CompleteDownload(file.ID, false)
	}
	log.Printf("[AUDIT] event=file_downloaded session=%s file_id=%s name=%q one_time=%v ip=%s",
		file.SessionID, file.ID, safeName, false, ClientIP(r))
}

func (h *Handler) ServeWS(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	secret := extractDesktopSecret(r)

	ch, cancel, err := h.store.Subscribe(id, secret, time.Now().UTC())
	if err != nil {
		h.writeStoreErr(w, err)
		return
	}
	defer cancel()

	var acceptOpts *websocket.AcceptOptions
	if len(h.allowedOrigins) > 0 {
		acceptOpts = &websocket.AcceptOptions{
			OriginPatterns: h.allowedOrigins,
		}
	}

	conn, err := websocket.Accept(w, r, acceptOpts)
	if err != nil {
		return
	}
	defer conn.CloseNow()

	ctx, ctxCancel := context.WithCancel(r.Context())
	defer ctxCancel()

	go func() {
		defer ctxCancel()
		for {
			if _, _, err := conn.Read(ctx); err != nil {
				return
			}
		}
	}()

	pingTicker := time.NewTicker(25 * time.Second)
	defer pingTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			payload, err := json.Marshal(ev)
			if err != nil {
				continue
			}
			writeCtx, wCancel := context.WithTimeout(ctx, 5*time.Second)
			err = conn.Write(writeCtx, websocket.MessageText, payload)
			wCancel()
			if err != nil {
				return
			}
		case <-pingTicker.C:
			pingCtx, pCancel := context.WithTimeout(ctx, 5*time.Second)
			err := conn.Ping(pingCtx)
			pCancel()
			if err != nil {
				return
			}
		}
	}
}

func (h *Handler) isAllowedExtension(ext string) bool {
	if len(h.allowedExtensions) == 0 {
		return false
	}
	return h.allowedExtensions[strings.ToLower(ext)]
}

func (h *Handler) allowedExtList() []string {
	out := make([]string, 0, len(h.allowedExtensions))
	for ext := range h.allowedExtensions {
		out = append(out, ext)
	}
	return out
}

func isAllowedContentMIME(ext, detected string) bool {
	mimeType := strings.ToLower(strings.TrimSpace(strings.Split(detected, ";")[0]))
	switch ext {
	case ".jpg", ".jpeg":
		return mimeType == "image/jpeg"
	case ".png":
		return mimeType == "image/png"
	case ".pdf":
		return mimeType == "application/pdf"
	case ".docx", ".xlsx":
		return mimeType == "application/zip" || mimeType == "application/octet-stream"
	case ".txt":
		return strings.HasPrefix(mimeType, "text/plain")
	default:
		return false
	}
}

func sanitizeFilename(name string) string {
	base := filepath.Base(strings.ReplaceAll(name, `\`, "/"))
	var b strings.Builder
	for _, r := range base {
		if r < 32 || r == '"' || r == '\\' || r == '/' || r == ':' || r == '*' || r == '?' || r == '<' || r == '>' || r == '|' {
			continue
		}
		b.WriteRune(r)
	}
	cleaned := strings.TrimSpace(b.String())
	if cleaned == "" || cleaned == "." || cleaned == ".." {
		return "file"
	}
	return cleaned
}

func (h *Handler) verifyAPIKey(r *http.Request) bool {
	key := strings.TrimSpace(r.Header.Get("X-API-Key"))
	if key == "" {
		key = extractBearerToken(r)
	}
	return constantTimeEqual(h.apiKey, key)
}

func extractBearerToken(r *http.Request) string {
	authz := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(authz) > 7 && strings.EqualFold(authz[:7], "Bearer ") {
		return strings.TrimSpace(authz[7:])
	}
	return ""
}

func extractDesktopSecret(r *http.Request) string {
	if tok := extractBearerToken(r); tok != "" {
		return tok
	}
	if hdr := strings.TrimSpace(r.Header.Get("X-Desktop-Secret")); hdr != "" {
		return hdr
	}
	if c, err := r.Cookie(desktopCookieName); err == nil && strings.TrimSpace(c.Value) != "" {
		return strings.TrimSpace(c.Value)
	}
	if q := strings.TrimSpace(r.URL.Query().Get("secret")); q != "" {
		return q
	}
	return ""
}

func extractMobileSessionToken(r *http.Request) string {
	if tok := extractBearerToken(r); tok != "" {
		return tok
	}
	if hdr := strings.TrimSpace(r.Header.Get("X-Mobile-Session")); hdr != "" {
		return hdr
	}
	if c, err := r.Cookie(mobileCookieName); err == nil && strings.TrimSpace(c.Value) != "" {
		return strings.TrimSpace(c.Value)
	}
	return ""
}

func (h *Handler) writeStoreErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrSessionNotFound), errors.Is(err, ErrFileNotFound):
		writeError(w, http.StatusNotFound, "not_found", "Sesi atau file tidak ditemukan")
	case errors.Is(err, ErrSessionExpired):
		writeError(w, http.StatusGone, "session_expired", "Sesi QR sudah kedaluwarsa, silakan buat ulang QR")
	case errors.Is(err, ErrTokenAlreadyClaimed):
		writeError(w, http.StatusConflict, "token_already_claimed", "QR Code ini sudah diklaim oleh perangkat lain")
	case errors.Is(err, ErrTooManySessions):
		writeError(w, http.StatusServiceUnavailable, "too_many_sessions", "Server sedang sibuk, coba beberapa saat lagi")
	case errors.Is(err, ErrTooManyFiles):
		writeError(w, http.StatusBadRequest, "too_many_files", "Batas jumlah file per sesi sudah tercapai")
	case errors.Is(err, ErrStorageQuotaFull):
		writeError(w, http.StatusInsufficientStorage, "storage_full", "Kapasitas sementara server penuh, coba lagi nanti")
	case errors.Is(err, ErrUnauthorized):
		writeError(w, http.StatusUnauthorized, "unauthorized", "Akses tidak diizinkan")
	default:
		writeError(w, http.StatusInternalServerError, "internal_error", "Terjadi kesalahan sistem")
	}
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]string{
		"code":  code,
		"error": message,
	})
}
