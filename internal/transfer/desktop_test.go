package transfer

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestDesktopUploadRequiresMobileClaim(t *testing.T) {
	store, err := NewStore(t.TempDir(), time.Minute, time.Minute, 10, 1024*1024)
	if err != nil {
		t.Fatal(err)
	}
	session, err := store.CreateSession(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(store, HandlerOptions{MaxUploadBytes: 1024, AllowedExtensions: map[string]bool{".txt": true}})
	upload := func() int {
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		file, err := form.CreateFormFile("file", "hello.txt")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := file.Write([]byte("hello")); err != nil {
			t.Fatal(err)
		}
		if err := form.Close(); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/", &body)
		req.SetPathValue("id", session.ID)
		req.Header.Set("X-Desktop-Secret", session.DesktopSecret)
		req.Header.Set("Content-Type", form.FormDataContentType())
		response := httptest.NewRecorder()
		handler.DesktopUpload(response, req)
		return response.Code
	}
	if status := upload(); status != http.StatusConflict {
		t.Fatalf("before claim: got %d", status)
	}
	if _, _, err := store.ClaimMobileToken(session.MobileToken, time.Now()); err != nil {
		t.Fatal(err)
	}
	if status := upload(); status != http.StatusCreated {
		t.Fatalf("after claim: got %d", status)
	}
}
