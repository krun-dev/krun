package cfcompat

import (
	"context"
	"net/http"

	"github.com/krun-dev/krun/internal/authorization"
	"github.com/krun-dev/krun/internal/domain"
	workerapp "github.com/krun-dev/krun/internal/workers"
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

func (s *Server) cfBuildList(st *domain.State, p authorization.Principal, r *http.Request) (any, int, error) {
	page, size, err := pageNumbers(r.URL.Query(), pageOptions{defaultSize: 50, maxSize: 200})
	if err != nil {
		return nil, 0, err
	}
	ref := workerRef(r)
	ref.Environment = ""
	builds, err := s.Application(r).BuildPage(r.Context(), st, p, ref, workerapp.HistoryPageOptions{Page: page, Size: size})
	if err != nil {
		return nil, 0, err
	}
	out := numberedPage{page: page, perPage: size, total: builds.Total, items: []any{}}
	for _, b := range builds.Items {
		item := map[string]any{"build_uuid": b.ID, "created_on": b.Created}
		switch b.State {
		case "queued":
			item["status"] = "queued"
		case "fetching":
			item["status"] = "initializing"
		case "succeeded", "failed":
			item["status"] = "stopped"
			item["stopped_on"] = b.Finished
			item["build_outcome"] = "success"
			if b.State == "failed" {
				item["build_outcome"] = "fail"
			}
		default:
			item["status"] = "running"
		}
		out.items = append(out.items, item)
	}
	return out, http.StatusOK, nil
}
