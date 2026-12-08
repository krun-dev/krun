package cfcompat

import (
	"context"
	"net/http"

	"github.com/krun-dev/krun/internal/authorization"
	"github.com/krun-dev/krun/internal/domain"
)

type cfBuildLogResult struct {
	Cursor    string   `json:"cursor"`
	Lines     [][2]any `json:"lines"`
	Truncated bool     `json:"truncated"`
}

func (s *Server) cfBuildLogs(st *domain.State, p authorization.Principal, r *http.Request) (any, int, error) {
	service := s.Application(r)
	read, err := service.ResolveWorkerBuildLog(r.Context(), st, p, workerRef(r))
	if err != nil {
		return nil, http.StatusOK, err
	}
	cursor := r.URL.Query().Get("cursor")
	return deferred{run: func(ctx context.Context) (any, int, error) {
		lines, next, err := service.ReadWorkerBuildLogPage(ctx, read, cursor, 128)
		if err != nil {
			return nil, http.StatusOK, err
		}
		out := cfBuildLogResult{Cursor: next, Lines: make([][2]any, 0, len(lines))}
		for _, line := range lines {
			out.Lines = append(out.Lines, [2]any{line.Timestamp.Unix(), line.Message})
		}
		return out, http.StatusOK, nil
	}}, http.StatusOK, nil
}
