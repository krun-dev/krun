package control

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/krun-dev/krun/internal/config"
	"github.com/krun-dev/krun/internal/domain"
	workerapp "github.com/krun-dev/krun/internal/workers"
)

func (s *Server) workerLogEntries(st *State, p Principal, r *http.Request) (any, int, error) {
	ref := workerRef(r)
	if !config.WorkerEnvValid(ref.Environment) {
		return nil, 0, domain.NotFound()
	}
	service := s.workerApplication(r)
	target, err := service.WorkerTarget(st, ref, ref.Environment, "worker.read", p)
	if err != nil {
		return nil, 0, err
	}
	if _, exists := st.Workers.Workers[target.ID].Environments[target.Environment]; !exists {
		return nil, 0, domain.NotFound()
	}
	opts, err := workerLogOptions(r.URL.Query(), time.Now().UTC())
	if err != nil {
		return nil, 0, err
	}
	return deferredResponse{run: func(ctx context.Context) (any, int, error) {
		result, err := service.ReadWorkerLogHistory(ctx, target, opts)
		return result, http.StatusOK, err
	}}, http.StatusOK, nil
}

func workerLogOptions(values url.Values, now time.Time) (workerapp.WorkerLogOptions, error) {
	opts := workerapp.WorkerLogOptions{To: now, Limit: 100, Level: values.Get("level")}
	switch opts.Level {
	case "", "debug", "log", "info", "warn", "error":
	default:
		return opts, domain.Invalid("LOG_QUERY_INVALID", "Invalid log level")
	}
	var err error
	if raw := values.Get("limit"); raw != "" {
		opts.Limit, err = strconv.Atoi(raw)
		if err != nil || opts.Limit < 1 || opts.Limit > 200 {
			return opts, domain.Invalid("LOG_QUERY_INVALID", "Log limit must be between 1 and 200")
		}
	}
	if raw := values.Get("to"); raw != "" {
		opts.To, err = time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			return opts, domain.Invalid("LOG_QUERY_INVALID", "Log timestamps must be RFC3339")
		}
	}
	opts.From = opts.To.Add(-time.Hour)
	if raw := values.Get("from"); raw != "" {
		opts.From, err = time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			return opts, domain.Invalid("LOG_QUERY_INVALID", "Log timestamps must be RFC3339")
		}
	}
	if !opts.From.Before(opts.To) || opts.To.Sub(opts.From) > 24*time.Hour {
		return opts, domain.Invalid("LOG_QUERY_INVALID", "Log time range must be positive and no more than 24 hours")
	}
	return opts, nil
}
