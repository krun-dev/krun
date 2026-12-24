package control

import (
	"net/http"
	"slices"

	"github.com/krun-dev/krun/internal/domain"
)

func bucketResourcePath(st *State, bucket domain.WorkerBucket) string {
	if ws, ok := st.Workspaces[bucket.Organization]; ok {
		return workspaceResourcePath(ws.Organization, ws.ID, "buckets", bucket.ID)
	}
	return resourcePath(st, bucket.Organization, "buckets", bucket.Name)
}

func (s *Server) workerBucketList(st *State, p Principal, r *http.Request) (any, int, error) {
	query, err := workerListOptions(r)
	if err != nil {
		return nil, 0, err
	}
	buckets, err := s.workerApplication(r).BucketList(st, p, requestAccountID(r))
	if err != nil {
		return nil, 0, err
	}
	for i := range buckets {
		buckets[i].ResourcePath = bucketResourcePath(st, buckets[i])
	}
	// Native clients can read the complete name-ordered collection. Only
	// console list requests opt into pagination; CF uses its own handler.
	if !r.URL.Query().Has("limit") && !r.URL.Query().Has("after") && !r.URL.Query().Has("q") {
		return map[string]any{"items": buckets}, 200, nil
	}
	after, err := parseCreationCursor(query.after)
	if err != nil {
		return nil, 0, err
	}
	if after.ID != "" && after.Created == nil {
		for _, bucket := range buckets {
			if bucket.ID == after.ID {
				after.Created = &bucket.Created
				break
			}
		}
	}
	items := []domain.WorkerBucket{}
	for _, bucket := range buckets {
		if after.ID != "" && (after.Created == nil || compareCreated(bucket.Created, bucket.ID, *after.Created, after.ID) <= 0) {
			continue
		}
		if query.matches(bucket.ID, bucket.Name) {
			items = append(items, bucket)
		}
	}
	slices.SortFunc(items, func(a, b domain.WorkerBucket) int {
		return compareCreated(a.Created, a.ID, b.Created, b.ID)
	})
	return inventoryPage(items, query.limit, func(bucket domain.WorkerBucket) string {
		return creationCursor(bucket.Created, bucket.ID)
	}, nil)
}

func (s *Server) workerBucketGet(st *State, p Principal, r *http.Request) (any, int, error) {
	out, err := s.workerApplication(r).BucketGet(st, p, requestAccountID(r), r.PathValue("bucket"))
	out.ResourcePath = bucketResourcePath(st, out)
	return out, 200, err
}

func (s *Server) workerBucketUpdate(st *State, p Principal, r *http.Request) (any, int, error) {
	var input struct {
		Enabled  *bool `json:"enabled"`
		Revision int64 `json:"revision"`
	}
	if err := body(r, &input); err != nil {
		return nil, 0, err
	}
	if input.Enabled == nil {
		return nil, 0, problem(422, "INVALID_REQUEST", "enabled is required")
	}
	out, err := s.workerApplication(r).BucketSetEnabled(st, p, requestAccountID(r), r.PathValue("bucket"), *input.Enabled, input.Revision)
	out.ResourcePath = bucketResourcePath(st, out)
	return out, 200, err
}
