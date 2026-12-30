package cfcompat

import (
	"net/http"
	"strings"

	"github.com/krun-dev/krun/internal/authorization"
	"github.com/krun-dev/krun/internal/domain"
)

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
	return listPage(query, total, pageOptions{defaultSize: 10, maxSize: 100}, func(i int) any {
		return s.workerVersion(versions[i], total-i)
	})
}
