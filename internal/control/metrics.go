package control

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"net/http"
	"runtime"
	"sync/atomic"
	"time"
)

type listenerMetrics struct {
	inFlight       atomic.Int64
	status2xx      atomic.Uint64
	status3xx      atomic.Uint64
	status4xx      atomic.Uint64
	status5xx      atomic.Uint64
	durationMicros atomic.Uint64
	durationCount  atomic.Uint64
}

type controlMetrics struct {
	startedAt time.Time
	public    listenerMetrics
	internal  listenerMetrics
}

func newControlMetrics() *controlMetrics {
	return &controlMetrics{startedAt: time.Now()}
}

func (m *listenerMetrics) record(status int, duration time.Duration) {
	switch {
	case status >= 500:
		m.status5xx.Add(1)
	case status >= 400:
		m.status4xx.Add(1)
	case status >= 300:
		m.status3xx.Add(1)
	default:
		m.status2xx.Add(1)
	}
	if micros := duration.Microseconds(); micros > 0 {
		m.durationMicros.Add(uint64(micros))
	}
	m.durationCount.Add(1)
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(p []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.ResponseWriter.Write(p)
}

func (r *statusRecorder) Flush() {
	if flusher, ok := r.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (r *statusRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hijacker, ok := r.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("hijacker not supported")
	}
	return hijacker.Hijack()
}

func (r *statusRecorder) Unwrap() http.ResponseWriter {
	return r.ResponseWriter
}

func (m *controlMetrics) observe(listener string, w http.ResponseWriter, next func(http.ResponseWriter)) {
	if m == nil {
		next(w)
		return
	}
	bucket := &m.public
	if listener == "internal" {
		bucket = &m.internal
	}
	bucket.inFlight.Add(1)
	start := time.Now()
	rec := &statusRecorder{ResponseWriter: w}
	defer func() {
		bucket.inFlight.Add(-1)
		status := rec.status
		if status == 0 {
			status = http.StatusOK
		}
		bucket.record(status, time.Since(start))
	}()
	next(rec)
}

func (s *Server) metricsHandler(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	metrics := s.metrics
	if metrics == nil {
		metrics = newControlMetrics()
	}
	ready := 1
	if s.shuttingDown.Load() {
		ready = 0
	}
	uptime := time.Since(metrics.startedAt).Seconds()
	pool := s.Store.PoolStats()

	_, _ = fmt.Fprintf(w, "# HELP krun_control_ready Control plane readiness state (1=ready, 0=shutting_down).\n")
	_, _ = fmt.Fprintf(w, "# TYPE krun_control_ready gauge\n")
	_, _ = fmt.Fprintf(w, "krun_control_ready %d\n", ready)

	_, _ = fmt.Fprintf(w, "# HELP krun_control_process_uptime_seconds Control plane process uptime in seconds.\n")
	_, _ = fmt.Fprintf(w, "# TYPE krun_control_process_uptime_seconds gauge\n")
	_, _ = fmt.Fprintf(w, "krun_control_process_uptime_seconds %.3f\n", uptime)

	_, _ = fmt.Fprintf(w, "# HELP krun_control_go_goroutines Current number of Go goroutines.\n")
	_, _ = fmt.Fprintf(w, "# TYPE krun_control_go_goroutines gauge\n")
	_, _ = fmt.Fprintf(w, "krun_control_go_goroutines %d\n", runtime.NumGoroutine())

	_, _ = fmt.Fprintf(w, "# HELP krun_control_db_pool_connections PostgreSQL connection pool counts.\n")
	_, _ = fmt.Fprintf(w, "# TYPE krun_control_db_pool_connections gauge\n")
	_, _ = fmt.Fprintf(w, "krun_control_db_pool_connections{state=\"total\"} %d\n", pool.TotalConns)
	_, _ = fmt.Fprintf(w, "krun_control_db_pool_connections{state=\"acquired\"} %d\n", pool.AcquiredConns)
	_, _ = fmt.Fprintf(w, "krun_control_db_pool_connections{state=\"idle\"} %d\n", pool.IdleConns)
	_, _ = fmt.Fprintf(w, "krun_control_db_pool_connections{state=\"max\"} %d\n", pool.MaxConns)

	_, _ = fmt.Fprintf(w, "# HELP krun_control_http_requests_in_flight Currently executing HTTP requests.\n")
	_, _ = fmt.Fprintf(w, "# TYPE krun_control_http_requests_in_flight gauge\n")
	_, _ = fmt.Fprintf(w, "krun_control_http_requests_in_flight{listener=\"public\"} %d\n", metrics.public.inFlight.Load())
	_, _ = fmt.Fprintf(w, "krun_control_http_requests_in_flight{listener=\"internal\"} %d\n", metrics.internal.inFlight.Load())

	_, _ = fmt.Fprintf(w, "# HELP krun_control_http_requests_total Total handled HTTP requests by listener and status class.\n")
	_, _ = fmt.Fprintf(w, "# TYPE krun_control_http_requests_total counter\n")
	for _, entry := range []struct {
		name string
		m    *listenerMetrics
	}{
		{"public", &metrics.public},
		{"internal", &metrics.internal},
	} {
		_, _ = fmt.Fprintf(w, "krun_control_http_requests_total{listener=%q,status_class=\"2xx\"} %d\n", entry.name, entry.m.status2xx.Load())
		_, _ = fmt.Fprintf(w, "krun_control_http_requests_total{listener=%q,status_class=\"3xx\"} %d\n", entry.name, entry.m.status3xx.Load())
		_, _ = fmt.Fprintf(w, "krun_control_http_requests_total{listener=%q,status_class=\"4xx\"} %d\n", entry.name, entry.m.status4xx.Load())
		_, _ = fmt.Fprintf(w, "krun_control_http_requests_total{listener=%q,status_class=\"5xx\"} %d\n", entry.name, entry.m.status5xx.Load())
	}

	_, _ = fmt.Fprintf(w, "# HELP krun_control_http_request_duration_seconds_sum Total HTTP request duration in seconds.\n")
	_, _ = fmt.Fprintf(w, "# TYPE krun_control_http_request_duration_seconds_sum counter\n")
	_, _ = fmt.Fprintf(w, "krun_control_http_request_duration_seconds_sum{listener=\"public\"} %.6f\n", float64(metrics.public.durationMicros.Load())/1e6)
	_, _ = fmt.Fprintf(w, "krun_control_http_request_duration_seconds_sum{listener=\"internal\"} %.6f\n", float64(metrics.internal.durationMicros.Load())/1e6)

	_, _ = fmt.Fprintf(w, "# HELP krun_control_http_request_duration_seconds_count Total timed HTTP requests.\n")
	_, _ = fmt.Fprintf(w, "# TYPE krun_control_http_request_duration_seconds_count counter\n")
	_, _ = fmt.Fprintf(w, "krun_control_http_request_duration_seconds_count{listener=\"public\"} %d\n", metrics.public.durationCount.Load())
	_, _ = fmt.Fprintf(w, "krun_control_http_request_duration_seconds_count{listener=\"internal\"} %d\n", metrics.internal.durationCount.Load())
}
