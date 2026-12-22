package transfer

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/google/uuid"
)

var (
	ErrSessionNotFound     = errors.New("transfer session not found")
	ErrSessionExpired      = errors.New("transfer session expired")
	ErrUnauthorized        = errors.New("unauthorized")
	ErrFileNotFound        = errors.New("file not found")
	ErrTokenAlreadyClaimed = errors.New("qr token already claimed by another device")
	ErrTooManySessions     = errors.New("too many active transfer sessions")
	ErrTooManyFiles        = errors.New("file limit per session reached")
	ErrStorageQuotaFull    = errors.New("server temporary storage quota full")
)

const maxActiveSessions = 500

type UploadedFile struct {
	ID           string    `json:"id"`
	SessionID    string    `json:"session_id"`
	OriginalName string    `json:"original_name"`
	StoragePath  string    `json:"-"`
	ContentType  string    `json:"content_type"`
	Size         int64     `json:"size"`
	SHA256       string    `json:"sha256,omitempty"`
	SenderName   string    `json:"sender_name,omitempty"`
	UploadedAt   time.Time `json:"uploaded_at"`
	ExpiresAt    time.Time `json:"expires_at"`
	Downloaded   bool      `json:"downloaded"`
	FromDesktop  bool      `json:"from_desktop,omitempty"`
}

type TextNote struct {
	ID          string    `json:"id"`
	SessionID   string    `json:"session_id"`
	Content     string    `json:"content"`
	SenderName  string    `json:"sender_name,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	FromDesktop bool      `json:"from_desktop,omitempty"`
}

type Session struct {
	ID                  string          `json:"id"`
	Mode                string          `json:"mode,omitempty"`
	MobileToken         string          `json:"mobile_token,omitempty"`
	MobileSessionToken  string          `json:"mobile_session_token,omitempty"`
	MobileSessionTokens map[string]bool   `json:"-"`
	MobileDeviceNames   map[string]string `json:"-"`
	MobileDevices       []string          `json:"mobile_devices,omitempty"`
	MobileDeviceCount   int               `json:"mobile_device_count"`
	MobileClaimed       bool            `json:"mobile_claimed"`
	DesktopSecret       string          `json:"desktop_secret,omitempty"`
	MobileConnected     bool            `json:"mobile_connected"`
	CreatedAt           time.Time       `json:"created_at"`
	ExpiresAt           time.Time       `json:"expires_at"`
	Files               []*UploadedFile `json:"files"`
	Texts               []*TextNote     `json:"texts"`
}

type Event struct {
	Type string `json:"type"`
	Data any    `json:"data,omitempty"`
}

type Store struct {
	mu              sync.RWMutex
	sessions        map[string]*Session
	byMobileToken   map[string]string
	byMobileSession map[string]string
	files           map[string]*UploadedFile
	subscribers     map[string]map[chan Event]struct{}
	uploadDir       string
	sessionTTL      time.Duration
	fileRetention   time.Duration
	maxFilesPerSess int
	maxTotalBytes   int64
	totalBytes      int64
}

func isExpired(expiresAt, now time.Time) bool {
	return !expiresAt.IsZero() && now.UTC().After(expiresAt)
}

func calcExpiresAt(now time.Time, ttl time.Duration) time.Time {
	if ttl <= 0 {
		return time.Time{}
	}
	return now.UTC().Add(ttl)
}

func NewStore(uploadDir string, sessionTTL, fileRetention time.Duration, maxFilesPerSess int, maxTotalBytes int64) (*Store, error) {
	if err := os.MkdirAll(uploadDir, 0750); err != nil {
		return nil, err
	}
	return &Store{
		sessions:        make(map[string]*Session),
		byMobileToken:   make(map[string]string),
		byMobileSession: make(map[string]string),
		files:           make(map[string]*UploadedFile),
		subscribers:     make(map[string]map[chan Event]struct{}),
		uploadDir:       uploadDir,
		sessionTTL:      sessionTTL,
		fileRetention:   fileRetention,
		maxFilesPerSess: maxFilesPerSess,
		maxTotalBytes:   maxTotalBytes,
	}, nil
}

func (s *Store) CreateSession(now time.Time, mode ...string) (*Session, error) {
	id := uuid.NewString()
	mobileToken, err := randomHex(24)
	if err != nil {
		return nil, err
	}
	desktopSecret, err := randomHex(24)
	if err != nil {
		return nil, err
	}

	sessMode := ""
	if len(mode) > 0 {
		sessMode = mode[0]
	}

	sess := &Session{
		ID:                  id,
		Mode:                sessMode,
		MobileToken:         mobileToken,
		MobileSessionTokens: make(map[string]bool),
		MobileDeviceNames:   make(map[string]string),
		MobileDevices:       make([]string, 0),
		DesktopSecret:       desktopSecret,
		CreatedAt:           now.UTC(),
		ExpiresAt:           calcExpiresAt(now, s.sessionTTL),
		Files:               make([]*UploadedFile, 0),
		Texts:               make([]*TextNote, 0),
	}

	s.mu.Lock()
	if len(s.sessions) >= maxActiveSessions {
		s.mu.Unlock()
		return nil, ErrTooManySessions
	}
	s.sessions[id] = sess
	s.byMobileToken[mobileToken] = id
	s.mu.Unlock()

	return cloneSession(sess, true), nil
}

// DeleteSessionByDesktopSecret revokes an existing desktop session and removes its temp files from disk.
func (s *Store) DeleteSessionByDesktopSecret(desktopSecret string) {
	if desktopSecret == "" {
		return
	}
	var pathsToRemove []string

	s.mu.Lock()
	for sessID, sess := range s.sessions {
		if constantTimeEqual(sess.DesktopSecret, desktopSecret) {
			for _, f := range sess.Files {
				if _, exists := s.files[f.ID]; exists {
					pathsToRemove = append(pathsToRemove, f.StoragePath)
					s.totalBytes -= f.Size
					delete(s.files, f.ID)
				}
			}
			delete(s.byMobileToken, sess.MobileToken)
			for tok := range sess.MobileSessionTokens {
				delete(s.byMobileSession, tok)
			}
			if sess.MobileSessionToken != "" {
				delete(s.byMobileSession, sess.MobileSessionToken)
			}
			delete(s.sessions, sessID)
			break
		}
	}
	if s.totalBytes < 0 {
		s.totalBytes = 0
	}
	s.mu.Unlock()

	for _, p := range pathsToRemove {
		_ = os.Remove(p)
	}
}

func (s *Store) GetDesktopSession(id, desktopSecret string, now time.Time) (*Session, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	sess, ok := s.sessions[id]
	if !ok {
		return nil, ErrSessionNotFound
	}
	if !constantTimeEqual(sess.DesktopSecret, desktopSecret) {
		return nil, ErrUnauthorized
	}
	if isExpired(sess.ExpiresAt, now) {
		return nil, ErrSessionExpired
	}
	return cloneSession(sess, false), nil
}

// ClaimMobileToken issues a dedicated mobile session token for each mobile device scanning the session QR token.
func (s *Store) ClaimMobileToken(mobileToken string, now time.Time) (*Session, string, error) {
	mobileSessToken, err := randomHex(24)
	if err != nil {
		return nil, "", err
	}

	s.mu.Lock()
	sessID, ok := s.byMobileToken[mobileToken]
	if !ok {
		s.mu.Unlock()
		return nil, "", ErrSessionNotFound
	}
	sess, ok := s.sessions[sessID]
	if !ok {
		s.mu.Unlock()
		return nil, "", ErrSessionNotFound
	}
	if isExpired(sess.ExpiresAt, now) {
		s.mu.Unlock()
		return nil, "", ErrSessionExpired
	}

	if sess.MobileSessionTokens == nil {
		sess.MobileSessionTokens = make(map[string]bool)
	}
	if sess.MobileDeviceNames == nil {
		sess.MobileDeviceNames = make(map[string]string)
	}
	deviceName := assignMobileDeviceNameLocked(sess)
	sess.MobileClaimed = true
	sess.MobileConnected = true
	sess.MobileSessionToken = mobileSessToken
	sess.MobileSessionTokens[mobileSessToken] = true
	sess.MobileDeviceNames[mobileSessToken] = deviceName
	sess.MobileDevices = append(sess.MobileDevices, deviceName)
	sess.MobileDeviceCount = len(sess.MobileSessionTokens)
	s.byMobileSession[mobileSessToken] = sessID

	snap := cloneSession(sess, false)
	s.mu.Unlock()

	s.publish(sessID, Event{
		Type: "mobile_connected",
		Data: map[string]any{
			"session_id":          sessID,
			"device_name":         deviceName,
			"mobile_devices":      snap.MobileDevices,
			"mobile_device_count": snap.MobileDeviceCount,
		},
	})
	return snap, mobileSessToken, nil
}

var mobileDeviceNamePool = []string{
	"Kucing Biru",
	"Elang Emas",
	"Panda Hijau",
	"Rubah Merah",
	"Lumba Perak",
	"Rusa Senja",
	"Harimau Pagi",
	"Gajah Putih",
	"Koala Teduh",
	"Nuri Cerah",
	"Penyu Laut",
	"Kancil Kilat",
}

func assignMobileDeviceNameLocked(sess *Session) string {
	used := make(map[string]bool, len(sess.MobileDevices))
	for _, name := range sess.MobileDevices {
		used[name] = true
	}
	var unused []string
	for _, candidate := range mobileDeviceNamePool {
		if !used[candidate] {
			unused = append(unused, candidate)
		}
	}
	if len(unused) > 0 {
		var b [1]byte
		_, _ = rand.Read(b[:])
		return unused[int(b[0])%len(unused)]
	}
	return fmt.Sprintf("Perangkat %d", len(sess.MobileDevices)+1)
}

func hasMobileSessionLocked(sess *Session, mobileSessToken string) bool {
	if mobileSessToken == "" || sess == nil {
		return false
	}
	if sess.MobileSessionTokens != nil && sess.MobileSessionTokens[mobileSessToken] {
		return true
	}
	return constantTimeEqual(sess.MobileSessionToken, mobileSessToken)
}

func (s *Store) ValidateMobileSession(mobileSessToken string, size int64, now time.Time) (string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	sessID, ok := s.byMobileSession[mobileSessToken]
	if !ok {
		return "", ErrUnauthorized
	}
	sess, ok := s.sessions[sessID]
	if !ok {
		return "", ErrSessionNotFound
	}
	if !hasMobileSessionLocked(sess, mobileSessToken) {
		return "", ErrUnauthorized
	}
	if isExpired(sess.ExpiresAt, now) {
		return "", ErrSessionExpired
	}
	if s.maxFilesPerSess > 0 && len(sess.Files) >= s.maxFilesPerSess {
		return "", ErrTooManyFiles
	}
	if s.maxTotalBytes > 0 && s.totalBytes+size > s.maxTotalBytes {
		return "", ErrStorageQuotaFull
	}
	return sessID, nil
}

func (s *Store) AddFile(mobileSessToken, originalName, contentType, storagePath, sha256Hex string, size int64, now time.Time) (*UploadedFile, error) {
	s.mu.Lock()
	sessID, ok := s.byMobileSession[mobileSessToken]
	if !ok {
		s.mu.Unlock()
		return nil, ErrUnauthorized
	}
	sess, ok := s.sessions[sessID]
	if !ok {
		s.mu.Unlock()
		return nil, ErrSessionNotFound
	}
	if !hasMobileSessionLocked(sess, mobileSessToken) {
		s.mu.Unlock()
		return nil, ErrUnauthorized
	}
	if isExpired(sess.ExpiresAt, now) {
		s.mu.Unlock()
		return nil, ErrSessionExpired
	}
	if s.maxFilesPerSess > 0 && len(sess.Files) >= s.maxFilesPerSess {
		s.mu.Unlock()
		return nil, ErrTooManyFiles
	}
	if s.maxTotalBytes > 0 && s.totalBytes+size > s.maxTotalBytes {
		s.mu.Unlock()
		return nil, ErrStorageQuotaFull
	}

	file := &UploadedFile{
		ID:           uuid.NewString(),
		SessionID:    sessID,
		OriginalName: filepath.Base(originalName),
		StoragePath:  storagePath,
		ContentType:  contentType,
		Size:         size,
		SHA256:       sha256Hex,
		SenderName:   sess.MobileDeviceNames[mobileSessToken],
		UploadedAt:   now.UTC(),
		ExpiresAt:    calcExpiresAt(now, s.fileRetention),
	}
	sess.Files = append(sess.Files, file)
	s.files[file.ID] = file
	s.totalBytes += size
	s.mu.Unlock()

	s.publish(sessID, Event{
		Type: "file_ready",
		Data: file,
	})
	return file, nil
}

func (s *Store) AddText(mobileSessToken, content string, now time.Time) (*TextNote, error) {
	s.mu.Lock()
	sessID, ok := s.byMobileSession[mobileSessToken]
	if !ok {
		s.mu.Unlock()
		return nil, ErrUnauthorized
	}
	sess, ok := s.sessions[sessID]
	if !ok {
		s.mu.Unlock()
		return nil, ErrSessionNotFound
	}
	if !hasMobileSessionLocked(sess, mobileSessToken) {
		s.mu.Unlock()
		return nil, ErrUnauthorized
	}
	if isExpired(sess.ExpiresAt, now) {
		s.mu.Unlock()
		return nil, ErrSessionExpired
	}
	if len(sess.Texts) >= 50 {
		s.mu.Unlock()
		return nil, ErrTooManyFiles
	}

	note := &TextNote{
		ID:         uuid.NewString(),
		SessionID:  sessID,
		Content:    content,
		SenderName: sess.MobileDeviceNames[mobileSessToken],
		CreatedAt:  now.UTC(),
	}
	sess.Texts = append(sess.Texts, note)
	s.mu.Unlock()

	s.publish(sessID, Event{
		Type: "text_ready",
		Data: note,
	})
	return note, nil
}

func (s *Store) GetFileForDownload(fileID, desktopSecret string, now time.Time) (*UploadedFile, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	file, ok := s.files[fileID]
	if !ok {
		return nil, ErrFileNotFound
	}
	sess, ok := s.sessions[file.SessionID]
	if !ok || !constantTimeEqual(sess.DesktopSecret, desktopSecret) {
		return nil, ErrUnauthorized
	}
	if isExpired(file.ExpiresAt, now) {
		return nil, ErrFileNotFound
	}
	copyFile := *file
	return &copyFile, nil
}

func (s *Store) CompleteDownload(fileID string, removeFromDisk bool) {
	var pathToRemove string

	s.mu.Lock()
	if file, ok := s.files[fileID]; ok {
		file.Downloaded = true
		if removeFromDisk {
			pathToRemove = file.StoragePath
			s.totalBytes -= file.Size
			if s.totalBytes < 0 {
				s.totalBytes = 0
			}
			delete(s.files, fileID)
		}
	}
	s.mu.Unlock()

	if pathToRemove != "" {
		_ = os.Remove(pathToRemove)
	}
}

func (s *Store) Subscribe(sessionID, desktopSecret string, now time.Time) (chan Event, func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	sess, ok := s.sessions[sessionID]
	if !ok {
		return nil, nil, ErrSessionNotFound
	}
	if !constantTimeEqual(sess.DesktopSecret, desktopSecret) {
		return nil, nil, ErrUnauthorized
	}
	if now.UTC().After(sess.ExpiresAt) {
		return nil, nil, ErrSessionExpired
	}

	ch := make(chan Event, 16)
	if s.subscribers[sessionID] == nil {
		s.subscribers[sessionID] = make(map[chan Event]struct{})
	}
	s.subscribers[sessionID][ch] = struct{}{}

	cancel := func() {
		s.mu.Lock()
		if subs, exists := s.subscribers[sessionID]; exists {
			delete(subs, ch)
			if len(subs) == 0 {
				delete(s.subscribers, sessionID)
			}
		}
		s.mu.Unlock()
		close(ch)
	}
	return ch, cancel, nil
}

func (s *Store) CleanupExpired(now time.Time) {
	now = now.UTC()
	var pathsToRemove []string
	var activePaths map[string]struct{}

	s.mu.Lock()
	for fileID, file := range s.files {
		if isExpired(file.ExpiresAt, now) {
			pathsToRemove = append(pathsToRemove, file.StoragePath)
			s.totalBytes -= file.Size
			delete(s.files, fileID)
		}
	}
	if s.totalBytes < 0 {
		s.totalBytes = 0
	}
	activePaths = make(map[string]struct{}, len(s.files))
	for _, file := range s.files {
		activePaths[file.StoragePath] = struct{}{}
	}
	for sessID, sess := range s.sessions {
		hasActiveFiles := false
		for _, f := range sess.Files {
			if _, exists := s.files[f.ID]; exists && !isExpired(f.ExpiresAt, now) {
				hasActiveFiles = true
				break
			}
		}
		if isExpired(sess.ExpiresAt, now) && !hasActiveFiles {
			delete(s.byMobileToken, sess.MobileToken)
			for tok := range sess.MobileSessionTokens {
				delete(s.byMobileSession, tok)
			}
			if sess.MobileSessionToken != "" {
				delete(s.byMobileSession, sess.MobileSessionToken)
			}
			delete(s.sessions, sessID)
		}
	}
	s.mu.Unlock()

	for _, p := range pathsToRemove {
		_ = os.Remove(p)
	}

	s.cleanupOrphanFiles(now, activePaths)
}

func (s *Store) cleanupOrphanFiles(now time.Time, activePaths map[string]struct{}) {
	if s.fileRetention <= 0 {
		return
	}
	entries, err := os.ReadDir(s.uploadDir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		fullPath := filepath.Join(s.uploadDir, entry.Name())
		if _, active := activePaths[fullPath]; active {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		// Skip files newer than fileRetention so in-flight uploads are not deleted before registration.
		if now.Sub(info.ModTime()) > s.fileRetention {
			_ = os.Remove(fullPath)
		}
	}
}

func (s *Store) StartCleanupLoop(stop <-chan struct{}) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			s.CleanupExpired(time.Now().UTC())
		case <-stop:
			return
		}
	}
}

func (s *Store) publish(sessionID string, ev Event) {
	s.mu.RLock()
	subs := s.subscribers[sessionID]
	targets := make([]chan Event, 0, len(subs))
	for ch := range subs {
		targets = append(targets, ch)
	}
	s.mu.RUnlock()

	for _, ch := range targets {
		select {
		case ch <- ev:
		default:
		}
	}
}

func cloneSession(src *Session, includeSecrets bool) *Session {
	out := &Session{
		ID:                src.ID,
		Mode:              src.Mode,
		MobileDevices:     append([]string(nil), src.MobileDevices...),
		MobileDeviceCount: src.MobileDeviceCount,
		MobileClaimed:     src.MobileClaimed,
		MobileConnected:   src.MobileConnected,
		CreatedAt:         src.CreatedAt,
		ExpiresAt:         src.ExpiresAt,
		Files:             make([]*UploadedFile, 0, len(src.Files)),
		Texts:             make([]*TextNote, 0, len(src.Texts)),
	}
	if includeSecrets {
		out.MobileToken = src.MobileToken
		out.DesktopSecret = src.DesktopSecret
	}
	for _, f := range src.Files {
		cf := *f
		out.Files = append(out.Files, &cf)
	}
	for _, t := range src.Texts {
		ct := *t
		out.Texts = append(out.Texts, &ct)
	}
	return out
}

func constantTimeEqual(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func randomHex(nBytes int) (string, error) {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
