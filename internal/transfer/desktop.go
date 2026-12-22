package transfer

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
)

func (h *Handler) DesktopUpload(w http.ResponseWriter, r *http.Request) {
	id, secret := r.PathValue("id"), extractDesktopSecret(r)
	session, err := h.store.GetDesktopSession(id, secret, time.Now())
	if err != nil {
		h.writeStoreErr(w, err)
		return
	}
	if !session.MobileClaimed {
		writeError(w, http.StatusConflict, "mobile_not_connected", "Pindai QR Code dengan HP terlebih dahulu")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, h.maxUploadBytes+2*1024*1024)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_upload", "File terlalu besar atau tidak valid")
		return
	}
	defer r.MultipartForm.RemoveAll()
	src, header, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "missing_file", "Pilih file terlebih dahulu")
		return
	}
	defer src.Close()
	ext := strings.ToLower(filepath.Ext(header.Filename))
	if header.Size <= 0 || header.Size > h.maxUploadBytes || !h.isAllowedExtension(ext) {
		writeError(w, http.StatusBadRequest, "invalid_file", "Ukuran atau jenis file tidak diizinkan")
		return
	}
	sniff := make([]byte, 512)
	n, readErr := io.ReadFull(src, sniff)
	if readErr != nil && readErr != io.EOF && readErr != io.ErrUnexpectedEOF {
		writeError(w, http.StatusBadRequest, "read_error", "Gagal membaca file")
		return
	}
	if !isAllowedContentMIME(ext, http.DetectContentType(sniff[:n])) {
		writeError(w, http.StatusBadRequest, "invalid_mime", "Isi file tidak sesuai dengan ekstensi")
		return
	}
	if _, err := src.Seek(0, io.SeekStart); err != nil {
		writeError(w, http.StatusBadRequest, "read_error", "Gagal membaca file")
		return
	}
	path := filepath.Join(h.store.uploadDir, uuid.NewString()+ext)
	dst, err := os.Create(path)
	if err != nil {
		writeError(w, 500, "storage_error", "Gagal menyimpan file")
		return
	}
	written, err := io.Copy(dst, io.LimitReader(src, h.maxUploadBytes+1))
	closeErr := dst.Close()
	if err != nil || closeErr != nil || written != header.Size {
		_ = os.Remove(path)
		writeError(w, 500, "storage_error", "Gagal menyimpan file")
		return
	}
	s := h.store
	s.mu.Lock()
	sess := s.sessions[id]
	if sess == nil || !constantTimeEqual(sess.DesktopSecret, secret) || isExpired(sess.ExpiresAt, time.Now()) {
		s.mu.Unlock()
		_ = os.Remove(path)
		h.writeStoreErr(w, ErrUnauthorized)
		return
	}
	if !sess.MobileClaimed {
		s.mu.Unlock()
		_ = os.Remove(path)
		writeError(w, http.StatusConflict, "mobile_not_connected", "Pindai QR Code dengan HP terlebih dahulu")
		return
	}
	if (s.maxFilesPerSess > 0 && len(sess.Files) >= s.maxFilesPerSess) || (s.maxTotalBytes > 0 && s.totalBytes+written > s.maxTotalBytes) {
		s.mu.Unlock()
		_ = os.Remove(path)
		h.writeStoreErr(w, ErrStorageQuotaFull)
		return
	}
	now := time.Now().UTC()
	file := &UploadedFile{ID: uuid.NewString(), SessionID: id, OriginalName: sanitizeFilename(header.Filename), StoragePath: path, Size: written, UploadedAt: now, ExpiresAt: calcExpiresAt(now, s.fileRetention), FromDesktop: true}
	sess.Files = append(sess.Files, file)
	s.files[file.ID] = file
	s.totalBytes += written
	s.mu.Unlock()
	writeJSON(w, http.StatusCreated, file)
}

func (h *Handler) DesktopSendText(w http.ResponseWriter, r *http.Request) {
	id, secret := r.PathValue("id"), extractDesktopSecret(r)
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

	s := h.store
	s.mu.Lock()
	sess := s.sessions[id]
	if sess == nil || !constantTimeEqual(sess.DesktopSecret, secret) || isExpired(sess.ExpiresAt, time.Now()) {
		s.mu.Unlock()
		h.writeStoreErr(w, ErrUnauthorized)
		return
	}
	if !sess.MobileClaimed {
		s.mu.Unlock()
		writeError(w, http.StatusConflict, "mobile_not_connected", "Pindai QR Code dengan HP terlebih dahulu")
		return
	}
	if len(sess.Texts) >= 50 {
		s.mu.Unlock()
		h.writeStoreErr(w, ErrTooManyFiles)
		return
	}
	note := &TextNote{
		ID:          uuid.NewString(),
		SessionID:   id,
		Content:     text,
		CreatedAt:   time.Now().UTC(),
		FromDesktop: true,
	}
	sess.Texts = append(sess.Texts, note)
	s.mu.Unlock()

	writeJSON(w, http.StatusCreated, note)
}

func (h *Handler) MobileTexts(w http.ResponseWriter, r *http.Request) {
	s := h.store
	s.mu.RLock()
	defer s.mu.RUnlock()
	id, ok := s.byMobileSession[extractMobileSessionToken(r)]
	sess := s.sessions[id]
	if !ok || sess == nil || isExpired(sess.ExpiresAt, time.Now()) {
		h.writeStoreErr(w, ErrUnauthorized)
		return
	}
	texts := make([]*TextNote, 0)
	for _, note := range sess.Texts {
		if note.FromDesktop {
			cp := *note
			texts = append(texts, &cp)
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, texts)
}

func (h *Handler) GetMobileSession(w http.ResponseWriter, r *http.Request) {
	mobileSessToken := extractMobileSessionToken(r)
	if mobileSessToken == "" {
		h.writeStoreErr(w, ErrUnauthorized)
		return
	}
	s := h.store
	s.mu.RLock()
	id, ok := s.byMobileSession[mobileSessToken]
	sess := s.sessions[id]
	if !ok || sess == nil || !hasMobileSessionLocked(sess, mobileSessToken) {
		s.mu.RUnlock()
		h.writeStoreErr(w, ErrUnauthorized)
		return
	}
	if isExpired(sess.ExpiresAt, time.Now()) {
		s.mu.RUnlock()
		h.writeStoreErr(w, ErrSessionExpired)
		return
	}
	deviceName := sess.MobileDeviceNames[mobileSessToken]
	sessID := sess.ID
	sessMode := sess.Mode
	expiresAt := ""
	if !sess.ExpiresAt.IsZero() {
		expiresAt = sess.ExpiresAt.Format(time.RFC3339)
	}
	s.mu.RUnlock()

	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"status":               "connected",
		"session_id":           sessID,
		"mode":                 sessMode,
		"device_name":          deviceName,
		"mobile_session_token": mobileSessToken,
		"expires_at":           expiresAt,
		"max_mb":               h.maxUploadBytes / (1024 * 1024),
		"allowed_exts":         h.allowedExtList(),
	})
}

func (h *Handler) MobileFiles(w http.ResponseWriter, r *http.Request) {
	s := h.store
	s.mu.RLock()
	defer s.mu.RUnlock()
	id, ok := s.byMobileSession[extractMobileSessionToken(r)]
	sess := s.sessions[id]
	if !ok || sess == nil || isExpired(sess.ExpiresAt, time.Now()) {
		h.writeStoreErr(w, ErrUnauthorized)
		return
	}
	files := make([]*UploadedFile, 0)
	for _, file := range sess.Files {
		if file.FromDesktop && s.files[file.ID] != nil && !isExpired(file.ExpiresAt, time.Now()) {
			copy := *file
			files = append(files, &copy)
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, files)
}

func (h *Handler) MobileDownload(w http.ResponseWriter, r *http.Request) {
	s := h.store
	s.mu.RLock()
	id, ok := s.byMobileSession[extractMobileSessionToken(r)]
	sess := s.sessions[id]
	file := s.files[r.PathValue("fileId")]
	if !ok || sess == nil || isExpired(sess.ExpiresAt, time.Now()) || file == nil || !file.FromDesktop || file.SessionID != id || isExpired(file.ExpiresAt, time.Now()) {
		s.mu.RUnlock()
		h.writeStoreErr(w, ErrUnauthorized)
		return
	}
	copy := *file
	s.mu.RUnlock()
	f, err := os.Open(copy.StoragePath)
	if err != nil {
		h.writeStoreErr(w, ErrFileNotFound)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, sanitizeFilename(copy.OriginalName)))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, copy.OriginalName, copy.UploadedAt, f)
}
