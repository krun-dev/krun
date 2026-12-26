package workers

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	objectstore "github.com/krun-dev/krun/internal/adapters/objectstore"
	domain "github.com/krun-dev/krun/internal/domain"
	storage "github.com/krun-dev/krun/internal/storage"
)

var errInvalidArtifactCleanupKey = errors.New("invalid artifact cleanup key")

func isSHA256Hex(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func validPathSegment(seg string) bool {
	if seg == "" || seg == "." || seg == ".." || strings.ContainsAny(seg, "/\\") {
		return false
	}
	return strings.IndexFunc(seg, func(r rune) bool { return r < 32 || r == 127 }) < 0
}

func validArtifactObjectKey(a domain.WorkerArtifact) bool {
	if !validPathSegment(a.Organization) || !isSHA256Hex(a.ArchiveDigest) {
		return false
	}
	return a.ObjectKey == "v1/"+a.Organization+"/sha256/"+a.ArchiveDigest+"/bundle.tar.gz"
}

// validArtifactAssetPrefix verifies that an inventory prefix strictly matches
// (pub|int)/<a.Organization>/<worker>/<a.ArchiveDigest>/. Multiple workers in
// the same workspace may legitimately share an artifact, so the worker segment
// is checked as a valid single path segment rather than pinned to one worker.
func validArtifactAssetPrefix(a domain.WorkerArtifact, prefix string) bool {
	if !validPathSegment(a.Organization) || !isSHA256Hex(a.ArchiveDigest) {
		return false
	}
	if prefix == "" || strings.Contains(prefix, "\\") || strings.IndexFunc(prefix, func(r rune) bool { return r < 32 || r == 127 }) >= 0 {
		return false
	}
	parts := strings.Split(prefix, "/")
	if len(parts) != 5 || parts[4] != "" {
		return false
	}
	if parts[0] != "pub" && parts[0] != "int" {
		return false
	}
	if parts[1] != a.Organization || !validPathSegment(parts[2]) || parts[3] != a.ArchiveDigest {
		return false
	}
	return true
}

func WorkerArtifactManifestKey(a domain.WorkerArtifact) string {
	return strings.TrimSuffix(a.ObjectKey, "bundle.tar.gz") + "manifest.json"
}

func (w *Controller) validateArtifactCleanup(ctx context.Context, a domain.WorkerArtifact) error {
	if !validArtifactObjectKey(a) {
		return fmt.Errorf("%w: artifact %s has invalid object_key %q (org=%q digest=%q)", errInvalidArtifactCleanupKey, a.ID, a.ObjectKey, a.Organization, a.ArchiveDigest)
	}
	prefixes, err := w.Service.Store.ArtifactAssetObjects(ctx, a.ID, 1000)
	if err != nil {
		return err
	}
	for _, prefix := range prefixes {
		if !validArtifactAssetPrefix(a, prefix) {
			return fmt.Errorf("%w: artifact %s has invalid asset prefix %q (org=%q digest=%q)", errInvalidArtifactCleanupKey, a.ID, prefix, a.Organization, a.ArchiveDigest)
		}
	}
	return nil
}

func (w *Controller) CollectArtifactAssets(ctx context.Context, a domain.WorkerArtifact) (bool, error) {
	prefixes, err := w.Service.Store.ArtifactAssetObjects(ctx, a.ID, 1000)
	if err != nil {
		return false, err
	}
	// Validate every prefix in this batch before listing or deleting any object.
	for _, prefix := range prefixes {
		if !validArtifactAssetPrefix(a, prefix) {
			return false, fmt.Errorf("%w: artifact %s has invalid asset prefix %q (org=%q digest=%q)", errInvalidArtifactCleanupKey, a.ID, prefix, a.Organization, a.ArchiveDigest)
		}
	}
	moreWork := len(prefixes) == 1000
	for _, prefix := range prefixes {
		batch := make([]string, 0, 1000)
		truncated := false
		for obj := range w.S3.ListObjects(ctx, a.Bucket, objectstore.ListObjectsOptions{Prefix: prefix, Recursive: true}) {
			if obj.Err != nil {
				return false, obj.Err
			}
			if len(batch) == 1000 {
				truncated = true
				break
			}
			batch = append(batch, obj.Key)
		}
		if len(batch) > 0 {
			if err = w.removeObjectKeys(ctx, a.Bucket, batch); err != nil {
				return false, err
			}
		}
		if truncated {
			moreWork = true
			continue
		}
		if err = w.Service.Store.DeleteArtifactAssetObjects(ctx, a.ID, []string{prefix}); err != nil {
			return false, err
		}
	}
	if moreWork {
		err = w.Service.Store.ReleaseArtifactGCClaim(ctx, a.ID, w.Replica)
		return false, err
	}
	return true, nil
}

func (w *Controller) removeObjectKeysWithFailures(ctx context.Context, bucket string, keys []string) ([]string, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	objects := make(chan objectstore.ObjectInfo, len(keys))
	for _, key := range keys {
		objects <- objectstore.ObjectInfo{Key: key}
	}
	close(objects)
	var (
		failedKeys []string
		failures   []error
	)
	for result := range w.S3.RemoveObjects(ctx, bucket, objects, objectstore.RemoveObjectsOptions{}) {
		if result.Err != nil {
			if result.ObjectName != "" {
				failedKeys = append(failedKeys, result.ObjectName)
			}
			failures = append(failures, result.Err)
		}
	}
	if err := errors.Join(failures...); err != nil {
		return failedKeys, err
	}
	return nil, ctx.Err()
}

func (w *Controller) removeObjectKeys(ctx context.Context, bucket string, keys []string) error {
	_, err := w.removeObjectKeysWithFailures(ctx, bucket, keys)
	return err
}

// collectWorkerObjects bounds every object family produced by builds and edge
// publication. Metadata for artifacts is removed only after S3 cleanup
// succeeds, retaining enough information to retry after an outage.
func (w *Controller) CollectWorkerObjects(ctx context.Context) error {
	artifacts, err := w.Service.Store.GarbageArtifacts(ctx, time.Now().UTC().Add(-storage.WorkerArtifactRetain), 256)
	if err != nil {
		return err
	}
	var failures []error
	if err := w.RemoveWorkerObjects(ctx, "build-logs/", func(_ string, modified time.Time) bool {
		return !modified.IsZero() && modified.Before(time.Now().UTC().Add(-7*24*time.Hour))
	}); err != nil {
		failures = append(failures, err)
	}
	for _, artifact := range artifacts {
		if artifact.StorageLocation != w.Config.ArtifactStorage.LocationID || artifact.Bucket != w.Config.ArtifactStorage.Bucket {
			blocked, blockErr := w.Service.Store.BlockGarbageArtifact(ctx, artifact.ID, w.Replica, artifact.UseRevision)
			if blockErr != nil {
				failures = append(failures, blockErr)
			} else if blocked {
				failures = append(failures, fmt.Errorf("artifact %s cleanup blocked: storage location %q bucket %q is not managed by this controller", artifact.ID, artifact.StorageLocation, artifact.Bucket))
			}
			continue
		}
		if err := w.validateArtifactCleanup(ctx, artifact); err != nil {
			if errors.Is(err, errInvalidArtifactCleanupKey) {
				if _, blockErr := w.Service.Store.BlockGarbageArtifact(ctx, artifact.ID, w.Replica, artifact.UseRevision); blockErr != nil {
					failures = append(failures, blockErr)
				}
			}
			failures = append(failures, err)
			continue
		}
		claimed, err := w.Service.Store.ClaimGarbageArtifact(ctx, artifact.ID, w.Replica, artifact.UseRevision)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		if !claimed {
			continue
		}
		if err := w.S3.RemoveObject(ctx, artifact.Bucket, artifact.ObjectKey, objectstore.RemoveObjectOptions{}); err != nil {
			failures = append(failures, err)
			continue
		}

		complete, err := w.CollectArtifactAssets(ctx, artifact)
		if err != nil {
			if errors.Is(err, errInvalidArtifactCleanupKey) {
				if _, blockErr := w.Service.Store.BlockGarbageArtifact(ctx, artifact.ID, w.Replica, artifact.UseRevision); blockErr != nil {
					failures = append(failures, blockErr)
				}
			}
			failures = append(failures, err)
			continue
		}
		if !complete {
			continue
		}
		if err := w.S3.RemoveObject(ctx, artifact.Bucket, WorkerArtifactManifestKey(artifact), objectstore.RemoveObjectOptions{}); err != nil {
			failures = append(failures, err)
			continue
		}

		if err := w.Service.Store.DeleteGarbageArtifact(ctx, artifact.ID, w.Replica); err != nil {
			failures = append(failures, err)
			continue
		}
		w.assetMu.Lock()
		delete(w.AssetCache, artifact.ID)
		w.assetMu.Unlock()
	}

	sources, sourceErr := w.Service.Store.GarbageWorkerSourceUploads(ctx, time.Now().UTC().Add(-storage.WorkerUploadRetain), 64)
	if sourceErr != nil {
		failures = append(failures, sourceErr)
	} else {
		for _, source := range sources {
			claimed, claimErr := w.Service.Store.ClaimGarbageWorkerSourceUpload(ctx, source.Key, w.Replica, source.UseRevision)
			if claimErr != nil {
				failures = append(failures, claimErr)
				continue
			}
			if !claimed {
				continue
			}
			if removeErr := w.S3.RemoveObject(ctx, w.Config.ArtifactStorage.Bucket, source.Key, objectstore.RemoveObjectOptions{}); removeErr != nil {
				failures = append(failures, removeErr)
				continue
			}
			if deleteErr := w.Service.Store.DeleteGarbageWorkerSourceUpload(ctx, source.Key, w.Replica); deleteErr != nil {
				failures = append(failures, deleteErr)
			}
		}
	}

	if err := w.RemoveWorkerObjects(ctx, "uploads/", func(key string, modified time.Time) bool {
		return !strings.Contains(key, "/src/") && !modified.IsZero() && modified.Before(time.Now().UTC().Add(-storage.WorkerUploadRetain))
	}); err != nil {
		failures = append(failures, err)
	}

	return errors.Join(failures...)
}

const maxObjectGCRetryQueue = 2000

func (w *Controller) RemoveWorkerObjects(ctx context.Context, prefix string, remove func(string, time.Time) bool) error {
	if w.objectGCAfter == nil {
		w.objectGCAfter = map[string]string{}
	}
	if w.objectGCRetry == nil {
		w.objectGCRetry = map[string][]string{}
	}
	var failures []error
	if pending := w.objectGCRetry[prefix]; len(pending) > 0 {
		failedKeys, err := w.removeObjectKeysWithFailures(ctx, w.Config.ArtifactStorage.Bucket, pending)
		if err != nil {
			failures = append(failures, fmt.Errorf("retry expired artifact objects under %q: %w", prefix, err))
			if len(failedKeys) > 0 {
				w.objectGCRetry[prefix] = failedKeys
			}
		} else {
			delete(w.objectGCRetry, prefix)
		}
	}

	count := 0
	var toDelete []string
	lastKey := ""
	listCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	for object := range w.S3.ListObjects(listCtx, w.Config.ArtifactStorage.Bucket, objectstore.ListObjectsOptions{Prefix: prefix, Recursive: true, StartAfter: w.objectGCAfter[prefix], MaxKeys: 500}) {
		if object.Err != nil {
			failures = append(failures, fmt.Errorf("list artifact objects under %q: %w", prefix, object.Err))
			return errors.Join(failures...)
		}
		if remove(object.Key, object.LastModified) {
			toDelete = append(toDelete, object.Key)
		}
		lastKey = object.Key
		count++
		if count >= 500 {
			break
		}
	}
	if len(toDelete) > 0 {
		failedKeys, err := w.removeObjectKeysWithFailures(ctx, w.Config.ArtifactStorage.Bucket, toDelete)
		if err != nil {
			failures = append(failures, fmt.Errorf("delete expired artifact objects under %q: %w", prefix, err))
			if len(failedKeys) == 0 {
				// Without per-object failure attribution, keep the cursor in place so the batch retries.
				return errors.Join(failures...)
			}
			// Record failed items in the bounded retry queue before advancing the cursor.
			queue := append(w.objectGCRetry[prefix], failedKeys...)
			if len(queue) > maxObjectGCRetryQueue {
				queue = queue[:maxObjectGCRetryQueue]
			}
			w.objectGCRetry[prefix] = queue
		}
	}
	if count >= 500 && lastKey != "" {
		w.objectGCAfter[prefix] = lastKey
	} else {
		delete(w.objectGCAfter, prefix)
	}
	return errors.Join(failures...)
}
