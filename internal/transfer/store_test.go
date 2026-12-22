package transfer

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestStoreLifecycle(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStore(dir, 5*time.Minute, 10*time.Minute, 5, 1024*1024)
	if err != nil {
		t.Fatalf("NewStore failed: %v", err)
	}

	now := time.Now().UTC()
	sess, err := store.CreateSession(now)
	if err != nil {
		t.Fatalf("CreateSession failed: %v", err)
	}

	_, mobileSess, err := store.ClaimMobileToken(sess.MobileToken, now.Add(10*time.Second))
	if err != nil {
		t.Fatalf("ClaimMobileToken failed: %v", err)
	}

	// Second claim with the same QR token must succeed with a distinct session token (multidevice).
	_, secondSess, err := store.ClaimMobileToken(sess.MobileToken, now.Add(12*time.Second))
	if err != nil {
		t.Fatalf("expected second claim to succeed, got: %v", err)
	}
	if secondSess == mobileSess {
		t.Fatal("expected distinct mobile session token for second device")
	}

	tmpPath := filepath.Join(dir, "sample.txt")
	if err := os.WriteFile(tmpPath, []byte("hello"), 0600); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	f, err := store.AddFile(mobileSess, "sample.txt", "text/plain", tmpPath, "abc123", 5, now.Add(20*time.Second))
	if err != nil {
		t.Fatalf("AddFile failed: %v", err)
	}

	got, err := store.GetFileForDownload(f.ID, sess.DesktopSecret, now.Add(30*time.Second))
	if err != nil {
		t.Fatalf("GetFileForDownload failed: %v", err)
	}
	if got.OriginalName != "sample.txt" {
		t.Fatalf("unexpected file state: %+v", got)
	}

	// Wrong secret must fail.
	if _, err := store.GetFileForDownload(f.ID, "wrong", now.Add(30*time.Second)); err == nil {
		t.Fatal("expected unauthorized error")
	}

	// One-time download must delete the file from disk.
	store.CompleteDownload(f.ID, true)
	if _, err := os.Stat(tmpPath); !os.IsNotExist(err) {
		t.Fatalf("expected temp file to be deleted after one-time download, stat err=%v", err)
	}
}

func TestCleanupOrphanFiles(t *testing.T) {
	dir := t.TempDir()
	fileTTL := 5 * time.Minute
	store, err := NewStore(dir, 10*time.Minute, fileTTL, 5, 1024*1024)
	if err != nil {
		t.Fatalf("NewStore failed: %v", err)
	}

	now := time.Now().UTC()

	// Old orphan file (older than fileTTL) should be removed.
	oldOrphan := filepath.Join(dir, "old-orphan.bin")
	if err := os.WriteFile(oldOrphan, []byte("old"), 0600); err != nil {
		t.Fatalf("WriteFile oldOrphan failed: %v", err)
	}
	oldTime := now.Add(-fileTTL - time.Minute)
	if err := os.Chtimes(oldOrphan, oldTime, oldTime); err != nil {
		t.Fatalf("Chtimes failed: %v", err)
	}

	// Recent orphan file (newer than fileTTL) should be kept.
	freshOrphan := filepath.Join(dir, "fresh-orphan.bin")
	if err := os.WriteFile(freshOrphan, []byte("fresh"), 0600); err != nil {
		t.Fatalf("WriteFile freshOrphan failed: %v", err)
	}

	store.CleanupExpired(now)

	if _, err := os.Stat(oldOrphan); !os.IsNotExist(err) {
		t.Fatalf("expected old orphan file to be removed, stat err=%v", err)
	}
	if _, err := os.Stat(freshOrphan); err != nil {
		t.Fatalf("expected fresh orphan file to remain, stat err=%v", err)
	}
}

func TestMultiDeviceClaimAndTransfer(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStore(dir, time.Hour, time.Hour, 5, 1024*1024)
	if err != nil {
		t.Fatalf("NewStore failed: %v", err)
	}

	now := time.Now().UTC()
	sess, err := store.CreateSession(now)
	if err != nil {
		t.Fatalf("CreateSession failed: %v", err)
	}

	snap1, tok1, err := store.ClaimMobileToken(sess.MobileToken, now.Add(5*time.Second))
	if err != nil {
		t.Fatalf("ClaimMobileToken #1 failed: %v", err)
	}
	if snap1.MobileDeviceCount != 1 {
		t.Fatalf("expected MobileDeviceCount=1, got %d", snap1.MobileDeviceCount)
	}

	snap2, tok2, err := store.ClaimMobileToken(sess.MobileToken, now.Add(10*time.Second))
	if err != nil {
		t.Fatalf("ClaimMobileToken #2 failed: %v", err)
	}
	if tok1 == tok2 {
		t.Fatalf("expected distinct mobile session tokens for different devices")
	}
	if snap2.MobileDeviceCount != 2 || len(snap2.MobileDevices) != 2 {
		t.Fatalf("expected MobileDeviceCount=2 and 2 device names, got count=%d names=%v", snap2.MobileDeviceCount, snap2.MobileDevices)
	}
	if snap2.MobileDevices[0] == "" || snap2.MobileDevices[1] == "" || snap2.MobileDevices[0] == snap2.MobileDevices[1] {
		t.Fatalf("expected distinct non-empty random device names, got %v", snap2.MobileDevices)
	}

	n1, err := store.AddText(tok1, "dari hp 1", now.Add(15*time.Second))
	if err != nil {
		t.Fatalf("AddText from device 1 failed: %v", err)
	}
	n2, err := store.AddText(tok2, "dari hp 2", now.Add(20*time.Second))
	if err != nil {
		t.Fatalf("AddText from device 2 failed: %v", err)
	}
	if n1.SenderName != snap2.MobileDevices[0] || n2.SenderName != snap2.MobileDevices[1] {
		t.Fatalf("expected sender names %q and %q, got %q and %q", snap2.MobileDevices[0], snap2.MobileDevices[1], n1.SenderName, n2.SenderName)
	}

	got, err := store.GetDesktopSession(sess.ID, sess.DesktopSecret, now.Add(25*time.Second))
	if err != nil {
		t.Fatalf("GetDesktopSession failed: %v", err)
	}
	if got.MobileDeviceCount != 2 || len(got.Texts) != 2 {
		t.Fatalf("expected 2 devices and 2 texts, got devices=%d texts=%d", got.MobileDeviceCount, len(got.Texts))
	}
}
