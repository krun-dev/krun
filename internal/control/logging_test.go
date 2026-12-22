package control

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func captureJSONLogs(t *testing.T) (*bytes.Buffer, func()) {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	return &buf, func() {
		slog.SetDefault(prev)
	}
}

func decodeLogLines(t *testing.T, buf *bytes.Buffer) []map[string]any {
	t.Helper()
	var records []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if line == "" {
			continue
		}
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("invalid json log line %q: %v", line, err)
		}
		records = append(records, entry)
	}
	return records
}

func TestServeWithLoggingRecordsAPIRequestAndErrorCode(t *testing.T) {
	buf, restore := captureJSONLogs(t)
	defer restore()

	srv := &Server{
		mux:         http.NewServeMux(),
		internalMux: http.NewServeMux(),
	}
	srv.mux.HandleFunc("GET /api/v1/ok", func(w http.ResponseWriter, r *http.Request) {
		srv.json(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	srv.mux.HandleFunc("GET /api/v1/fail", func(w http.ResponseWriter, r *http.Request) {
		srv.writeError(w, r, problem(http.StatusServiceUnavailable, "WORKER_UNAVAILABLE", "Service target runtime is unavailable"))
	})
	srv.mux.HandleFunc("GET /api/v1/panic", func(w http.ResponseWriter, r *http.Request) {
		panic("boom")
	})
	srv.mux.HandleFunc("GET /api/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	srv.internalMux.HandleFunc("GET /api/internal/workers/{worker}/ping", func(w http.ResponseWriter, r *http.Request) {
		srv.json(w, http.StatusOK, map[string]string{"ok": "true"})
	})

	// 1. Public API 200 (query string must not appear in path)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/ok?token=secret-value", nil)
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	if rec.Header().Get("X-Request-ID") == "" {
		t.Fatal("expected X-Request-ID response header")
	}

	// 2. Public API 503 APIError logs both api error and access log with error_code
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/fail", nil)
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503, got %d", rec.Code)
	}

	// 3. Panic is recovered and returns 500 JSON
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/panic", nil)
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 on panic, got %d", rec.Code)
	}

	// 4. Healthz 200 logs at DEBUG
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/healthz", nil)
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on healthz, got %d", rec.Code)
	}

	// 5. Internal listener sets X-Request-ID, preserves PathValue on caller's request, and logs listener=internal
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/internal/workers/svc-a/ping", nil)
	srv.serveInternal(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on internal ping, got %d", rec.Code)
	}
	if rec.Header().Get("X-Request-ID") == "" {
		t.Fatal("expected X-Request-ID on internal listener")
	}
	if req.PathValue("worker") != "svc-a" {
		t.Fatalf("expected PathValue(worker)=svc-a on original request, got %q", req.PathValue("worker"))
	}

	records := decodeLogLines(t, buf)
	if strings.Contains(buf.String(), "secret-value") {
		t.Fatal("query string leaked into server logs")
	}

	var sawOK, sawFailAPIError, sawFailAccess, sawPanic, sawHealthzDebug, sawInternal bool
	for _, entry := range records {
		msg, _ := entry["msg"].(string)
		level, _ := entry["level"].(string)
		path, _ := entry["path"].(string)
		listener, _ := entry["listener"].(string)
		switch {
		case msg == "http request" && path == "/api/v1/ok" && level == "INFO" && listener == "public":
			sawOK = true
		case msg == "api error" && path == "/api/v1/fail" && level == "ERROR" && entry["code"] == "WORKER_UNAVAILABLE":
			sawFailAPIError = true
		case msg == "http request" && path == "/api/v1/fail" && level == "ERROR" && entry["error_code"] == "WORKER_UNAVAILABLE":
			sawFailAccess = true
		case msg == "http panic" && path == "/api/v1/panic" && level == "ERROR":
			sawPanic = true
		case msg == "http request" && path == "/api/healthz" && level == "DEBUG":
			sawHealthzDebug = true
		case msg == "http request" && path == "/api/internal/workers/svc-a/ping" && level == "INFO" && listener == "internal":
			sawInternal = true
		}
	}

	if !sawOK || !sawFailAPIError || !sawFailAccess || !sawPanic || !sawHealthzDebug || !sawInternal {
		t.Fatalf(
			"missing expected log records: ok=%v failAPIError=%v failAccess=%v panic=%v healthzDebug=%v internal=%v\nlogs:\n%s",
			sawOK, sawFailAPIError, sawFailAccess, sawPanic, sawHealthzDebug, sawInternal, buf.String(),
		)
	}
}
