package config

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	AppEnv            string
	AppAddr           string
	AppBaseURL        string
	MobileBaseURL     string
	UploadDir         string
	MaxUploadMB       int64
	MaxFilesPerSess   int
	MaxTotalStorageMB int64
	SessionTTL        time.Duration
	FileRetention     time.Duration
	OneTimeDownload   bool
	APIKey            string
	AllowedExtensions map[string]bool
	AllowedOrigins    []string
	CORSOrigins       []string
}

func Load(envPath string) (*Config, error) {
	if envPath != "" {
		if err := loadDotEnv(envPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("load %s: %w", envPath, err)
		}
	}

	maxUploadMB := parsePositiveInt64("MAX_UPLOAD_MB", 50)
	maxFilesPerSess := int(parsePositiveInt64("MAX_FILES_PER_SESSION", 10))
	maxTotalStorageMB := parsePositiveInt64("MAX_TOTAL_STORAGE_MB", 500)
	sessionTTL := time.Duration(parseNonNegativeInt64("SESSION_TTL_SECONDS", 3600)) * time.Second
	fileRetention := time.Duration(parseNonNegativeInt64("FILE_RETENTION_SECONDS", 3600)) * time.Second
	oneTimeDownload := !strings.EqualFold(strings.TrimSpace(os.Getenv("ONE_TIME_DOWNLOAD")), "false")

	allowedExts := parseExtensions(getEnvOrDefault("ALLOWED_EXTENSIONS", ".pdf,.jpg,.jpeg,.png,.docx,.xlsx,.txt"))

	appAddr := getEnvOrDefault("APP_ADDR", "0.0.0.0:8090")
	appBaseURL := strings.TrimRight(getEnvOrDefault("APP_BASE_URL", "http://localhost:8090"), "/")
	mobileBaseURL := strings.TrimRight(strings.TrimSpace(os.Getenv("MOBILE_BASE_URL")), "/")
	if mobileBaseURL == "" {
		mobileBaseURL = resolveMobileBaseURL(appBaseURL, appAddr)
	}

	uploadDir := getEnvOrDefault("UPLOAD_DIR", "./storage/uploads")
	absUploadDir, err := filepath.Abs(uploadDir)
	if err != nil {
		return nil, fmt.Errorf("resolve UPLOAD_DIR: %w", err)
	}

	origins := buildAllowedOrigins(appBaseURL, mobileBaseURL, os.Getenv("ALLOWED_ORIGINS"))
	corsOrigins := parseCommaList(os.Getenv("CORS_ALLOWED_ORIGINS"))
	if len(corsOrigins) == 0 {
		for _, h := range origins {
			corsOrigins = append(corsOrigins, "http://"+h, "https://"+h)
		}
	}

	return &Config{
		AppEnv:            getEnvOrDefault("APP_ENV", "development"),
		AppAddr:           appAddr,
		AppBaseURL:        appBaseURL,
		MobileBaseURL:     mobileBaseURL,
		UploadDir:         absUploadDir,
		MaxUploadMB:       maxUploadMB,
		MaxFilesPerSess:   maxFilesPerSess,
		MaxTotalStorageMB: maxTotalStorageMB,
		SessionTTL:        sessionTTL,
		FileRetention:     fileRetention,
		OneTimeDownload:   oneTimeDownload,
		APIKey:            strings.TrimSpace(os.Getenv("API_KEY")),
		AllowedExtensions: allowedExts,
		AllowedOrigins:    origins,
		CORSOrigins:       corsOrigins,
	}, nil
}

func (c *Config) MaxTotalStorageBytes() int64 {
	return c.MaxTotalStorageMB * 1024 * 1024
}

func parseExtensions(raw string) map[string]bool {
	out := make(map[string]bool)
	for _, part := range strings.Split(raw, ",") {
		ext := strings.ToLower(strings.TrimSpace(part))
		if ext == "" {
			continue
		}
		if !strings.HasPrefix(ext, ".") {
			ext = "." + ext
		}
		out[ext] = true
	}
	return out
}

func parseCommaList(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		v := strings.TrimRight(strings.TrimSpace(part), "/")
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

func buildAllowedOrigins(appBaseURL, mobileBaseURL, extraRaw string) []string {
	seen := make(map[string]bool)
	var out []string
	add := func(raw string) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return
		}
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" {
			return
		}
		host := strings.ToLower(u.Host)
		if !seen[host] {
			seen[host] = true
			out = append(out, host)
		}
	}
	add(appBaseURL)
	add(mobileBaseURL)
	for _, part := range strings.Split(extraRaw, ",") {
		add(part)
	}
	return out
}

func (c *Config) MaxUploadBytes() int64 {
	return c.MaxUploadMB * 1024 * 1024
}

func parsePositiveInt64(key string, fallback int64) int64 {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || v <= 0 {
		return fallback
	}
	return v
}

func parseNonNegativeInt64(key string, fallback int64) int64 {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || v < 0 {
		return fallback
	}
	return v
}

func getEnvOrDefault(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func loadDotEnv(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		idx := strings.IndexByte(line, '=')
		if idx <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:idx])
		val := strings.TrimSpace(line[idx+1:])
		if len(val) >= 2 && ((val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'')) {
			val = val[1 : len(val)-1]
		}
		if _, exists := os.LookupEnv(key); !exists {
			_ = os.Setenv(key, val)
		}
	}
	return scanner.Err()
}

func resolveMobileBaseURL(appBaseURL, appAddr string) string {
	u, err := url.Parse(appBaseURL)
	if err == nil {
		host := u.Hostname()
		if host != "" && host != "localhost" && host != "127.0.0.1" && host != "::1" {
			return strings.TrimRight(appBaseURL, "/")
		}
	}

	port := "8090"
	if _, p, err := net.SplitHostPort(appAddr); err == nil && p != "" {
		port = p
	}
	if ip := detectLANIPv4(); ip != "" {
		scheme := "http"
		if u != nil && u.Scheme != "" {
			scheme = u.Scheme
		}
		return fmt.Sprintf("%s://%s:%s", scheme, ip, port)
	}
	return strings.TrimRight(appBaseURL, "/")
}

func detectLANIPv4() string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			ipNet, ok := addr.(*net.IPNet)
			if !ok || ipNet.IP == nil {
				continue
			}
			ip4 := ipNet.IP.To4()
			if ip4 != nil && !ip4.IsLoopback() {
				return ip4.String()
			}
		}
	}
	return ""
}

