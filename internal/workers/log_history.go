package workers

import (
	"context"
	"time"

	"github.com/krun-dev/krun/internal/adapters/workerlog"
	"github.com/krun-dev/krun/internal/authorization"
	"github.com/krun-dev/krun/internal/domain"
)

type WorkerLogOptions struct {
	From  time.Time
	To    time.Time
	Level string
	Limit int
}

type WorkerLogHistory struct {
	Enabled bool              `json:"enabled"`
	Entries []workerlog.Entry `json:"entries"`
}

// ReadWorkerLogHistory queries storage after the state snapshot is released.
func (s *Service) ReadWorkerLogHistory(ctx context.Context, target authorization.Target, opts WorkerLogOptions) (WorkerLogHistory, error) {
	base := s.Config.Workers.WorkerLogQueryURL
	if base == "" {
		return WorkerLogHistory{Entries: []workerlog.Entry{}}, nil
	}
	entries, err := workerlog.Read(ctx, base, workerlog.Query{
		Organization: workerAccount(target),
		Worker:       target.ID,
		Environment:  target.Environment,
		From:         opts.From,
		To:           opts.To,
		Level:        opts.Level,
		Limit:        opts.Limit,
	})
	if err != nil {
		return WorkerLogHistory{}, domain.Unavailable("LOG_UNAVAILABLE", "Log storage unavailable")
	}
	return WorkerLogHistory{Enabled: true, Entries: entries}, nil
}
