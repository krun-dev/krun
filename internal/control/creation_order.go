package control

import (
	"slices"
	"strings"
	"time"

	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/storage"
)

// Keep the timestamp in new cursors so paging survives deletion of the last
// row. Existing bookmarks and CLI clients can still pass a bare resource ID.
func creationCursor(created time.Time, id string) string {
	return created.UTC().Format(time.RFC3339Nano) + "~" + id
}

func parseCreationCursor(raw string) (storage.CreationCursor, error) {
	stamp, id, ok := strings.Cut(raw, "~")
	if !ok {
		return storage.CreationCursor{ID: raw}, nil
	}
	created, err := time.Parse(time.RFC3339Nano, stamp)
	if err != nil || id == "" {
		return storage.CreationCursor{}, problem(422, "PAGE_INVALID", "Invalid page cursor")
	}
	return storage.CreationCursor{Created: &created, ID: id}, nil
}

func compareCreated(a time.Time, aID string, b time.Time, bID string) int {
	if order := b.Compare(a); order != 0 {
		return order
	}
	return strings.Compare(aID, bID)
}

func keyItems(keys []domain.APIKey) (any, int, error) {
	slices.SortFunc(keys, func(a, b domain.APIKey) int {
		return compareCreated(a.Created, a.ID, b.Created, b.ID)
	})
	return items(keys)
}
