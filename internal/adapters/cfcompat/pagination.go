package cfcompat

import (
	"net/http"
	"net/url"
	"strconv"

	"github.com/krun-dev/krun/internal/domain"
)

// Modern endpoints return arrays. Script endpoints retain their nested
// list and only opt into pagination when the caller requests it.
type numberedPage struct {
	items                []any
	key                  string
	page, perPage, total int
}

type pageOptions struct {
	key         string
	defaultSize int
	maxSize     int
}

func listPage(query url.Values, total int, options pageOptions, render func(int) any) (any, int, error) {
	if options.key != "" && !query.Has("page") && !query.Has("per_page") {
		items := make([]any, total)
		for i := range items {
			items[i] = render(i)
		}
		return map[string]any{options.key: items}, http.StatusOK, nil
	}

	page, perPage, err := pageNumbers(query, options)
	if err != nil {
		return nil, 0, err
	}
	out := numberedPage{items: []any{}, key: options.key, page: page, perPage: perPage, total: total}
	// Bound the page before computing the offset to avoid integer overflow.
	if page-1 <= total/perPage {
		start := (page - 1) * perPage
		for i := start; i < min(start+perPage, total); i++ {
			out.items = append(out.items, render(i))
		}
	}
	return out, http.StatusOK, nil
}

func pageNumbers(query url.Values, options pageOptions) (int, int, error) {
	page, perPage := 1, options.defaultSize
	var err error
	if query.Has("page") {
		page, err = strconv.Atoi(query.Get("page"))
		if err != nil || page < 1 {
			return 0, 0, domain.Invalid("INVALID_PAGE", "page must be a positive integer")
		}
	}
	if query.Has("per_page") {
		perPage, err = strconv.Atoi(query.Get("per_page"))
		if err != nil || perPage < 1 || perPage > options.maxSize {
			return 0, 0, domain.Invalid("INVALID_PAGE_SIZE", "per_page must be between 1 and "+strconv.Itoa(options.maxSize))
		}
	}

	return page, perPage, nil
}
