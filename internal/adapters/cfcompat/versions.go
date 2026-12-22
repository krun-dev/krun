package cfcompat

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/krun-dev/krun/internal/authorization"
	"github.com/krun-dev/krun/internal/domain"
)

// The workers/workers API returns a paged array with flat version fields.
// Wrangler still reads the scripts API's unpaged result.items representation.
type versionPage struct {
	items                []any
	page, perPage, total int
}

func (s *Server) workerVersion(v domain.WorkerVersion, number int) map[string]any {
	urls := make([]string, 0, len(v.PreviewHosts))
	for _, host := range v.PreviewHosts {
		urls = append(urls, s.cfHostURL(host))
	}
	annotations := map[string]string{"workers/tag": v.Tag, "workers/message": v.Message}
	if v.PreviewAlias != "" {
		annotations["workers/alias"] = v.PreviewAlias
	}
	return map[string]any{
		"urls": urls,
		"id":   v.ID, "number": number, "created_on": v.Created,
		"annotations":         annotations,
		"bindings":            versionBindings(v),
		"compatibility_date":  v.CompatibilityDate,
		"compatibility_flags": append([]string{}, v.CompatibilityFlags...),
	}
}

// Only match unambiguous UUID prefixes within the authorized production versions.
func findWorkerVersion(versions []domain.WorkerVersion, id string) (int, error) {
	match := -1
	for i, v := range versions {
		if v.ID == id || (i == 0 && id == "latest") {
			return i, nil
		}
		if len(id) >= 8 && len(v.ID) == 36 && strings.HasPrefix(v.ID, id) {
			if match != -1 {
				return -1, domain.Invalid("AMBIGUOUS_VERSION", "Specify a longer version ID")
			}
			match = i
		}
	}
	if match < 0 {
		return -1, domain.NotFound()
	}
	return match, nil
}

func (s *Server) cfWorkerVersions(st *domain.State, p authorization.Principal, r *http.Request) (any, int, error) {
	versions, err := s.readableVersions(st, p, r)
	if err != nil {
		return nil, 0, err
	}
	query := r.URL.Query()
	if query.Has("include") {
		return nil, 0, domain.Invalid("UNSUPPORTED_INCLUDE", "Version module downloads are not supported")
	}
	total := len(versions)
	if id := r.PathValue("version"); id != "" {
		i, err := findWorkerVersion(versions, id)
		if err != nil {
			return nil, 0, err
		}
		return s.workerVersion(versions[i], total-i), http.StatusOK, nil
	}
	page, perPage := 1, 10
	if query.Has("page") {
		page, err = strconv.Atoi(query.Get("page"))
	}
	if err != nil || page < 1 {
		return nil, 0, domain.Invalid("INVALID_PAGE", "page must be a positive integer")
	}
	if query.Has("per_page") {
		perPage, err = strconv.Atoi(query.Get("per_page"))
	}
	if err != nil || perPage < 1 || perPage > 100 {
		return nil, 0, domain.Invalid("INVALID_PAGE_SIZE", "per_page must be between 1 and 100")
	}
	out := versionPage{items: []any{}, page: page, perPage: perPage, total: total}
	// Bound the page before computing its offset, including for very large input.
	if page-1 <= total/perPage {
		start := (page - 1) * perPage
		for i := start; i < min(start+perPage, total); i++ {
			out.items = append(out.items, s.workerVersion(versions[i], total-i))
		}
	}
	return out, http.StatusOK, nil
}
