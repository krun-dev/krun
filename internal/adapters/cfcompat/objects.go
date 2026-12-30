package cfcompat

import (
	"context"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/krun-dev/krun/internal/authorization"
	"github.com/krun-dev/krun/internal/domain"
)

// Wrangler uses a non-replayable stream for PUT. Limit concurrent relays and
// never run the body through the JSON endpoint or its transaction.
func (s *Server) cfObject(w http.ResponseWriter, r *http.Request) {
	r, err := s.cfRequest(r)
	if err != nil {
		s.WriteError(w, r, err)
		return
	}
	action := "storage.object.read"
	switch r.Method {
	case http.MethodPut:
		action = "storage.object.write"
	case http.MethodDelete:
		action = "storage.object.delete"
	}
	var bucket domain.WorkerBucket
	err = s.cfCall(r, false, func(st *domain.State, p authorization.Principal) error {
		var authErr error
		bucket, authErr = s.Application(r).AuthorizeBucket(st, p, accountID(r), r.PathValue("bucket"), action, true)
		return authErr
	})
	if err != nil {
		s.WriteError(w, r, err)
		return
	}
	if j := r.Header.Get("cf-r2-jurisdiction"); j != "" && j != "default" {
		s.WriteError(w, r, domain.Problem(422, "UNSUPPORTED_STORAGE_OPTION", "R2 jurisdictions are not supported"))
		return
	}
	if c := r.Header.Get("cf-r2-storage-class"); c != "" && c != "Standard" {
		s.WriteError(w, r, domain.Problem(422, "UNSUPPORTED_STORAGE_OPTION", "Only Standard storage is supported"))
		return
	}
	if s.Objects == nil || s.Objects() == nil {
		s.WriteError(w, r, domain.Unavailable("OBJECT_STORAGE_NOT_CONFIGURED", "Object storage is not configured"))
		return
	}
	objects := s.Objects()
	ctx, cancel := context.WithTimeout(r.Context(), 150*time.Second)
	defer cancel()
	key := r.PathValue("key")
	switch r.Method {
	case http.MethodHead:
		err = domain.Problem(405, "INVALID_REQUEST", "Use GET to download the object")
	case http.MethodGet:
		var grant domain.BucketObjectAccess
		grant, err = objects.Access(ctx, bucket, domain.BucketObjectAccessInput{Key: key, Operation: "download"})
		if err == nil {
			w.Header().Set("Location", grant.URL)
			w.WriteHeader(http.StatusFound)
			return
		}
	case http.MethodDelete:
		err = objects.Delete(ctx, bucket, key)
	case http.MethodPut:
		err = s.putObject(ctx, w, r, bucket, key)
	}
	if err != nil {
		s.WriteError(w, r, err)
		return
	}
	s.JSON(w, 200, Result(map[string]any{}))
}

func (s *Server) uploadSlots() chan struct{} {
	s.objectUploadOnce.Do(func() { s.objectUploadSlots = make(chan struct{}, 16) })
	return s.objectUploadSlots
}

func (s *Server) putObject(ctx context.Context, w http.ResponseWriter, r *http.Request, bucket domain.WorkerBucket, key string) error {
	if r.ContentLength < 0 {
		return domain.Problem(411, "INVALID_REQUEST", "Content-Length required")
	}
	if r.ContentLength > 300<<20 {
		return domain.Problem(413, "INVALID_REQUEST", "Wrangler uploads cannot exceed 300 MiB")
	}
	slots := s.uploadSlots()
	select {
	case slots <- struct{}{}:
		defer func() { <-slots }()
	default:
		return domain.Unavailable("OBJECT_UPLOAD_BUSY", "Object upload capacity reached")
	}
	metadata := map[string]string{}
	for header, field := range map[string]string{"Content-Type": "contentType", "Content-Language": "contentLanguage", "Content-Encoding": "contentEncoding", "Content-Disposition": "contentDisposition", "Cache-Control": "cacheControl"} {
		if v := r.Header.Get(header); v != "" {
			metadata[field] = v
		}
	}
	if raw := r.Header.Get("Expires"); raw != "" {
		expiry, err := http.ParseTime(raw)
		if err != nil {
			seconds, e := strconv.ParseInt(raw, 10, 64)
			if e != nil {
				return domain.Invalid("INVALID_REQUEST", "Invalid Expires header")
			}
			expiry = time.Unix(seconds, 0)
		}
		metadata["cacheExpiry"] = expiry.UTC().Format(time.RFC3339)
	}
	grant, err := s.Objects().RelayUpload(ctx, bucket, key, r.ContentLength, metadata)
	if err != nil {
		return err
	}
	// The public listener's 20s read timeout is too short for large uploads.
	// Extend it only after authorization, capacity and grant checks. The
	// transport context alone cannot interrupt a stalled incoming body read.
	if deadline, ok := ctx.Deadline(); ok {
		_ = http.NewResponseController(w).SetReadDeadline(deadline)
	}
	// Forward only the storage grant's headers. The original Authorization and
	// cookies must never reach the storage provider. Never follow a redirect.
	up, err := http.NewRequestWithContext(ctx, http.MethodPut, grant.URL, io.LimitReader(r.Body, r.ContentLength))
	if err != nil {
		return domain.Unavailable("OBJECT_STORAGE_UNAVAILABLE", "Cannot prepare object upload")
	}
	up.ContentLength = r.ContentLength
	if r.ContentLength == 0 {
		up.Body = http.NoBody
	}
	for k, v := range grant.Headers {
		up.Header.Set(k, v)
	}
	res, err := http.DefaultTransport.RoundTrip(up)
	if err != nil {
		return domain.Unavailable("OBJECT_STORAGE_UNAVAILABLE", "Object upload failed")
	}
	defer res.Body.Close()
	// Drain small acknowledgements and XML errors so the transport can reuse
	// the connection. Bound the cost of an unexpected response body.
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return domain.Problem(502, "OBJECT_STORAGE_UNAVAILABLE", "Object upload failed")
	}
	return nil
}
