package workers

import (
	"context"
	"errors"
	"sort"
	"sync"
	"testing"
	"time"

	objectstore "github.com/krun-dev/krun/internal/adapters/objectstore"
	appconfig "github.com/krun-dev/krun/internal/config"
	"github.com/minio/minio-go/v7"
)

type retryTestS3Client struct {
	objectstore.Client
	mu         sync.Mutex
	objects    map[string][]byte
	failOnce   map[string]bool
	batchCalls int
}

func (c *retryTestS3Client) ListObjects(_ context.Context, _ string, opts objectstore.ListObjectsOptions) <-chan objectstore.ObjectInfo {
	out := make(chan objectstore.ObjectInfo)
	go func() {
		defer close(out)
		c.mu.Lock()
		keys := make([]string, 0, len(c.objects))
		for k := range c.objects {
			if len(opts.Prefix) > 0 && (len(k) < len(opts.Prefix) || k[:len(opts.Prefix)] != opts.Prefix) {
				continue
			}
			if opts.StartAfter != "" && k <= opts.StartAfter {
				continue
			}
			keys = append(keys, k)
		}
		c.mu.Unlock()
		sort.Strings(keys)
		for _, k := range keys {
			out <- objectstore.ObjectInfo{Key: k, LastModified: time.Now().UTC().Add(-48 * time.Hour)}
		}
	}()
	return out
}

func (c *retryTestS3Client) RemoveObjects(_ context.Context, _ string, objectsCh <-chan objectstore.ObjectInfo, _ objectstore.RemoveObjectsOptions) <-chan minio.RemoveObjectError {
	out := make(chan minio.RemoveObjectError)
	go func() {
		defer close(out)
		c.mu.Lock()
		c.batchCalls++
		c.mu.Unlock()
		for obj := range objectsCh {
			c.mu.Lock()
			if c.failOnce[obj.Key] {
				delete(c.failOnce, obj.Key)
				c.mu.Unlock()
				out <- minio.RemoveObjectError{ObjectName: obj.Key, Err: errors.New("transient S3 error")}
				continue
			}
			delete(c.objects, obj.Key)
			c.mu.Unlock()
		}
	}()
	return out
}

func TestRemoveWorkerObjectsBatchAndRetryQueue(t *testing.T) {
	s3 := &retryTestS3Client{
		objects: map[string][]byte{
			"uploads/a": []byte("1"),
			"uploads/b": []byte("2"),
			"uploads/c": []byte("3"),
		},
		failOnce: map[string]bool{"uploads/b": true},
	}
	cfg := &appconfig.WorkersConfig{}
	cfg.ArtifactStorage.Bucket = "bucket-1"
	ctrl := &Controller{
		Config: cfg,
		S3:     s3,
	}
	err := ctrl.RemoveWorkerObjects(context.Background(), "uploads/", func(string, time.Time) bool { return true })
	if err == nil {
		t.Fatal("expected transient error on first pass for uploads/b")
	}
	if s3.batchCalls != 1 {
		t.Fatalf("expected 1 batch RemoveObjects call, got %d", s3.batchCalls)
	}
	if len(ctrl.objectGCRetry["uploads/"]) != 1 || ctrl.objectGCRetry["uploads/"][0] != "uploads/b" {
		t.Fatalf("expected uploads/b in retry queue, got %v", ctrl.objectGCRetry["uploads/"])
	}
	if _, stillPresent := s3.objects["uploads/a"]; stillPresent {
		t.Fatal("expected uploads/a to be deleted in batch")
	}
	if _, stillPresent := s3.objects["uploads/c"]; stillPresent {
		t.Fatal("expected uploads/c to be deleted in batch")
	}

	// Second pass retries uploads/b, clears retry queue, and succeeds.
	if err := ctrl.RemoveWorkerObjects(context.Background(), "uploads/", func(string, time.Time) bool { return true }); err != nil {
		t.Fatalf("expected second pass to succeed, got %v", err)
	}
	if len(ctrl.objectGCRetry["uploads/"]) != 0 {
		t.Fatalf("expected retry queue to be empty, got %v", ctrl.objectGCRetry["uploads/"])
	}
	if len(s3.objects) != 0 {
		t.Fatalf("expected all objects deleted, remaining: %v", s3.objects)
	}
}
