package control

import (
	"bufio"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"runtime/debug"
	"strings"
	"time"
)

func recordRequestErrorCode(w http.ResponseWriter, code string) {
	if w == nil || code == "" {
		return
	}
	for current := w; current != nil; {
		if rec, ok := current.(*requestLogWriter); ok {
			rec.errorCode = code
			return
		}
		unwrapper, ok := current.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			return
		}
		current = unwrapper.Unwrap()
	}
}

type requestLogWriter struct {
	http.ResponseWriter
	status      int
	bytes       int
	wroteHeader bool
	errorCode   string
}

func (w *requestLogWriter) WriteHeader(code int) {
	if w.wroteHeader {
		return
	}
	w.status = code
	w.wroteHeader = true
	w.ResponseWriter.WriteHeader(code)
}

func (w *requestLogWriter) Write(p []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	n, err := w.ResponseWriter.Write(p)
	w.bytes += n
	return n, err
}

func (w *requestLogWriter) Flush() {
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (w *requestLogWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hijacker, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("response writer does not support hijacking")
	}
	return hijacker.Hijack()
}

func (w *requestLogWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func (s *Server) serveWithLogging(
	listener string,
	w http.ResponseWriter,
	r *http.Request,
	next func(http.ResponseWriter, *http.Request),
) {
	started := time.Now()
	rec := &requestLogWriter{ResponseWriter: w, status: http.StatusOK}

	defer func() {
		if recovered := recover(); recovered != nil {
			slog.Error(
				"http panic",
				"listener", listener,
				"request_id", r.Header.Get("X-Krun-Request-ID"),
				"method", r.Method,
				"path", r.URL.Path,
				"panic", recovered,
				"stack", string(debug.Stack()),
			)
			if !rec.wroteHeader {
				s.writeError(rec, r, problem(http.StatusInternalServerError, "INTERNAL_ERROR", "Internal server error"))
			}
		}

		durationMS := time.Since(started).Milliseconds()
		attrs := []any{
			"listener", listener,
			"request_id", r.Header.Get("X-Krun-Request-ID"),
			"method", r.Method,
			"path", r.URL.Path,
			"status", rec.status,
			"duration_ms", durationMS,
			"bytes", rec.bytes,
		}
		if rec.errorCode != "" {
			attrs = append(attrs, "error_code", rec.errorCode)
		}

		level := requestLogLevel(r.URL.Path, rec.status)
		slog.Log(r.Context(), level, "http request", attrs...)
	}()

	next(rec, r)
}

func requestLogLevel(path string, status int) slog.Level {
	if status >= 500 {
		return slog.LevelError
	}
	if status >= 400 {
		return slog.LevelWarn
	}
	if path == "/api/healthz" || !strings.HasPrefix(path, "/api/") {
		return slog.LevelDebug
	}
	return slog.LevelInfo
}
