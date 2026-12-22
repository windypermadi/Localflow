package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"simetris-transfer-file/internal/config"
	"simetris-transfer-file/internal/transfer"
)

func main() {
	cfg, err := config.Load(".env")
	if err != nil {
		log.Fatalf("configuration error: %v", err)
	}

	store, err := transfer.NewStore(
		cfg.UploadDir,
		cfg.SessionTTL,
		cfg.FileRetention,
		cfg.MaxFilesPerSess,
		cfg.MaxTotalStorageBytes(),
	)
	if err != nil {
		log.Fatalf("init transfer store: %v", err)
	}

	stopCleanup := make(chan struct{})
	go store.StartCleanupLoop(stopCleanup)

	h := transfer.NewHandler(store, transfer.HandlerOptions{
		MobileBaseURL:     cfg.MobileBaseURL,
		MaxUploadBytes:    cfg.MaxUploadBytes(),
		OneTimeDownload:   cfg.OneTimeDownload,
		SecureCookies:     strings.HasPrefix(strings.ToLower(cfg.AppBaseURL), "https://"),
		APIKey:            cfg.APIKey,
		AllowedExtensions: cfg.AllowedExtensions,
		AllowedOrigins:    cfg.AllowedOrigins,
	})

	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":          "ok",
			"env":             cfg.AppEnv,
			"mobile_base_url": cfg.MobileBaseURL,
			"time_utc":        time.Now().UTC().Format(time.RFC3339),
		})
	})

	// Web pages
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		http.ServeFile(w, r, "web/templates/desktop.html")
	})
	mux.HandleFunc("GET /upload", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		http.ServeFile(w, r, "web/templates/mobile.html")
	})

	// API & WebSocket
	mux.HandleFunc("POST /api/sessions", h.CreateSession)
	mux.HandleFunc("GET /api/sessions/{id}", h.GetSession)
	mux.HandleFunc("GET /api/sessions/{id}/ws", h.ServeWS)
	mux.HandleFunc("POST /api/sessions/claim", h.ClaimMobile)
	mux.HandleFunc("POST /api/sessions/upload", h.UploadFile)
	mux.HandleFunc("POST /api/sessions/{id}/desktop-upload", h.DesktopUpload)
	mux.HandleFunc("POST /api/sessions/{id}/desktop-text", h.DesktopSendText)
	mux.HandleFunc("GET /api/mobile/session", h.GetMobileSession)
	mux.HandleFunc("GET /api/mobile/files", h.MobileFiles)
	mux.HandleFunc("GET /api/mobile/texts", h.MobileTexts)
	mux.HandleFunc("GET /api/mobile/files/{fileId}", h.MobileDownload)
	mux.HandleFunc("POST /api/sessions/text", h.SendText)
	mux.HandleFunc("GET /api/files/{fileId}/preview", h.PreviewFile)
	mux.HandleFunc("GET /api/files/{fileId}/download", h.DownloadFile)

	httpHandler := transfer.CORSMiddleware(cfg.CORSOrigins, cfg.AppEnv == "development", mux)

	srv := &http.Server{
		Addr:              cfg.AppAddr,
		Handler:           httpHandler,
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		log.Printf("Lokaflow (Local File Sharing) listening on http://%s (mobile_url=%s)", cfg.AppAddr, cfg.MobileBaseURL)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("http server error: %v", err)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop

	close(stopCleanup)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
}
