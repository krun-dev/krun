package cfcompat

import (
	"mime"
	"net/http"
	"strings"

	"github.com/krun-dev/krun/internal/authorization"
	"github.com/krun-dev/krun/internal/domain"
)

func (s *Server) cfBucketList(st *domain.State, p authorization.Principal, r *http.Request) (any, int, error) {
	if jurisdiction := r.Header.Get("cf-r2-jurisdiction"); jurisdiction != "" && jurisdiction != "default" {
		return nil, 0, domain.Problem(422, "UNSUPPORTED_STORAGE_OPTION", "R2 jurisdictions are not supported")
	}
	out, err := s.Application(r).BucketList(st, p, accountID(r))
	if err != nil {
		return nil, 0, err
	}
	buckets := []any{}
	for _, bucket := range out {
		value := map[string]any{"name": bucket.Name, "creation_date": bucket.Created, "location": "auto", "storage_class": "Standard"}
		if r.PathValue("bucket") != "" {
			if bucket.Name == r.PathValue("bucket") && bucket.Enabled {
				return value, 200, nil
			}
			continue
		}
		if bucket.Enabled {
			buckets = append(buckets, value)
		}
	}
	if r.PathValue("bucket") != "" {
		return nil, 0, domain.Problem(404, "STORAGE_BUCKET_NOT_FOUND", "R2 bucket not found")
	}
	return map[string]any{"buckets": buckets}, 200, nil
}

func (s *Server) cfBucketCreate(st *domain.State, p authorization.Principal, r *http.Request) (any, int, error) {
	if jurisdiction := r.Header.Get("cf-r2-jurisdiction"); jurisdiction != "" && jurisdiction != "default" {
		return nil, 0, domain.Problem(422, "UNSUPPORTED_STORAGE_OPTION", "R2 jurisdictions are not supported")
	}
	var input struct {
		Name         string `json:"name"`
		LocationHint string `json:"locationHint,omitempty"`
		StorageClass string `json:"storageClass,omitempty"`
	}
	// Wrangler 4 sends its provisioning request as a JSON string with the
	// fetch default text/plain. Decode it strictly, without turning a typo
	// in bucket_name into a new bucket or relaxing other write endpoints.
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	provisioning := mediaType == "text/plain" && strings.HasPrefix(r.UserAgent(), "wrangler/")
	if provisioning {
		r = r.Clone(r.Context())
		r.Header.Set("Content-Type", "application/json")
	}
	if err := s.body(r, &input); err != nil {
		return nil, 0, err
	}
	if provisioning {
		return nil, 0, domain.Invalid("STORAGE_BUCKET_UNAVAILABLE",
			"Wrangler cannot provision an R2 bucket here. Check bucket_name and ensure the bucket is enabled, or create it first with krun r2 bucket create.")
	}
	if input.LocationHint != "" || input.StorageClass != "" && input.StorageClass != "Standard" {
		return nil, 0, domain.Problem(422, "UNSUPPORTED_STORAGE_OPTION", "Bucket placement and storage class are deployment configured")
	}
	out, err := s.Application(r).BucketCreate(st, p, accountID(r), input.Name)
	return map[string]any{"id": out.ID, "name": out.Name, "creation_date": out.Created, "location": "auto", "storage_class": "Standard"}, 200, err
}

func (s *Server) cfBucketDelete(st *domain.State, p authorization.Principal, r *http.Request) (any, int, error) {
	if jurisdiction := r.Header.Get("cf-r2-jurisdiction"); jurisdiction != "" && jurisdiction != "default" {
		return nil, 0, domain.Problem(422, "UNSUPPORTED_STORAGE_OPTION", "R2 jurisdictions are not supported")
	}
	name := r.PathValue("bucket")
	buckets, err := s.Application(r).BucketList(st, p, accountID(r))
	if err != nil {
		return nil, 0, err
	}
	for _, bucket := range buckets {
		if bucket.Name == name && bucket.Enabled {
			if _, err := s.Application(r).BucketSetEnabled(st, p, accountID(r), bucket.ID, false, bucket.Revision); err != nil {
				return nil, 0, err
			}
			return map[string]any{}, 200, nil
		}
	}
	return nil, 0, domain.Problem(404, "STORAGE_BUCKET_NOT_FOUND", "R2 bucket not found")
}
