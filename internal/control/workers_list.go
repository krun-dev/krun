package control

import (
	"net/http"
	"slices"
	"strconv"
	"strings"

	workerapp "github.com/krun-dev/krun/internal/workers"
)

type workerListQuery struct {
	limit  int
	after  string
	search string
}

func workerListOptions(r *http.Request) (workerListQuery, error) {
	query := workerListQuery{
		limit:  100,
		after:  r.URL.Query().Get("after"),
		search: strings.TrimSpace(r.URL.Query().Get("q")),
	}
	if raw := r.URL.Query().Get("limit"); raw != "" {
		limit, err := strconv.Atoi(raw)
		if err != nil || limit < 1 || limit > 200 {
			return query, problem(422, "PAGE_INVALID", "limit must be between 1 and 200")
		}
		query.limit = limit
	}
	return query, nil
}

// Older clients consume the full list. Opt in to cursor pagination explicitly.
func workerHistoryOptions(r *http.Request) ([]workerapp.VersionPageOptions, error) {
	values := r.URL.Query()
	if !values.Has("limit") && !values.Has("after") && !values.Has("q") {
		return nil, nil
	}
	query, err := workerListOptions(r)
	if err != nil {
		return nil, err
	}
	return []workerapp.VersionPageOptions{{Limit: query.limit, After: query.after, Search: query.search}}, nil
}

func (query workerListQuery) matches(id string, names ...string) bool {
	search := strings.ToLower(query.search)
	if strings.Contains(strings.ToLower(id), search) {
		return true
	}
	for _, name := range names {
		if strings.Contains(strings.ToLower(name), search) {
			return true
		}
	}
	return false
}

// The cursor follows the storage candidate order, including candidates hidden
// by environment permissions, so a partially visible page can still advance.
func workerPage(st *State, r *http.Request, summaries []workerapp.WorkerSummary) (any, int, error) {
	query, err := workerListOptions(r)
	if err != nil {
		return nil, 0, err
	}
	workerID := workerFilter(r)
	workspace := r.PathValue("workspace")
	ids := []string{}
	for _, resource := range st.Resources {
		if resource.Kind != "worker" || resource.Organization != r.PathValue("org") || (workspace != "" && resource.Workspace != workspace) {
			continue
		}
		if workerID != "" {
			if resource.ID == workerID {
				ids = append(ids, resource.ID)
			}
		} else if query.matches(resource.ID, resource.Name, resource.Locator) {
			ids = append(ids, resource.ID)
		}
	}
	slices.SortFunc(ids, func(a, b string) int {
		return compareCreated(st.Resources[a].Created, a, st.Resources[b].Created, b)
	})
	next := ""
	if len(ids) > query.limit {
		ids = ids[:query.limit]
		last := st.Resources[ids[len(ids)-1]]
		next = creationCursor(last.Created, last.ID)
	}
	visible := make(map[string]workerapp.WorkerSummary, len(summaries))
	for _, summary := range summaries {
		visible[summary.ID] = summary
	}
	items := make([]workerapp.WorkerSummary, 0, len(ids))
	for _, id := range ids {
		if summary, ok := visible[id]; ok {
			summary.Resource = presentResource(st, summary.Resource)
			items = append(items, summary)
		}
	}
	out := map[string]any{"items": items}
	if next != "" {
		out["next_after"] = next
	}
	return out, http.StatusOK, nil
}
