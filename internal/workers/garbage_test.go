package workers

import (
	"context"
	"fmt"
	"testing"
	"time"

	objectstore "github.com/krun-dev/krun/internal/adapters/objectstore"
	appconfig "github.com/krun-dev/krun/internal/config"
	domain "github.com/krun-dev/krun/internal/domain"
	"strings"
)

type cancellingListStore struct {
	objectstore.Client
	done chan struct{}
}

func (s *cancellingListStore) ListObjects(ctx context.Context, _ string, _ objectstore.ListObjectsOptions) <-chan objectstore.ObjectInfo {
	out := make(chan objectstore.ObjectInfo)
	go func() {
		defer close(out)
		defer close(s.done)
		for i := 0; i < 600; i++ {
			select {
			case <-ctx.Done():
				return
			case out <- objectstore.ObjectInfo{Key: fmt.Sprintf("prefix/obj-%04d", i)}:
			}
		}
	}()
	return out
}

func TestRemoveWorkerObjectsCancelsListOnEarlyReturn(t *testing.T) {
	store := &cancellingListStore{done: make(chan struct{})}
	controller := &Controller{
		Config: &appconfig.WorkersConfig{
			ArtifactStorage: appconfig.WorkerArtifactStorageConfig{Bucket: "test-bucket"},
		},
		S3: store,
	}

	if err := controller.RemoveWorkerObjects(context.Background(), "prefix/", func(string, time.Time) bool {
		return false
	}); err != nil {
		t.Fatalf("RemoveWorkerObjects failed: %v", err)
	}

	select {
	case <-store.done:
	case <-time.After(2 * time.Second):
		t.Fatal("ListObjects goroutine remained blocked after RemoveWorkerObjects returned early")
	}
}

func TestValidArtifactCleanupKeys(t *testing.T) {
	digest := strings.Repeat("a", 64)
	otherDigest := strings.Repeat("b", 64)
	art := domain.WorkerArtifact{
		ID:            "art-" + digest,
		Organization:  "ws-1",
		ArchiveDigest: digest,
		ObjectKey:     "v1/ws-1/sha256/" + digest + "/bundle.tar.gz",
	}

	if !validArtifactObjectKey(art) {
		t.Fatal("expected canonical bundle object key to be valid")
	}
	badObj := art
	badObj.ObjectKey = ""
	if validArtifactObjectKey(badObj) {
		t.Fatal("expected empty object_key to be invalid")
	}
	badObj.ObjectKey = "v1/ws-2/sha256/" + digest + "/bundle.tar.gz"
	if validArtifactObjectKey(badObj) {
		t.Fatal("expected cross-org object_key to be invalid")
	}

	// Multiple workers in the same workspace may share one artifact.
	for _, valid := range []string{
		"pub/ws-1/worker-a/" + digest + "/",
		"int/ws-1/worker-a/" + digest + "/",
		"pub/ws-1/worker-b/" + digest + "/",
		"int/ws-1/worker-b/" + digest + "/",
	} {
		if !validArtifactAssetPrefix(art, valid) {
			t.Fatalf("expected valid shared prefix %q", valid)
		}
	}

	for _, invalid := range []string{
		"",
		"/",
		"pub/",
		"pub/ws-1/worker-a/",
		"pub/ws-1/worker-a/" + otherDigest + "/",
		"pub/ws-2/worker-a/" + digest + "/",
		"pub/ws-1/worker-a/" + digest,
		"pub/ws-1/worker-a/" + digest + "/file",
		"pub/ws-1/../" + digest + "/",
		"v1/ws-1/worker-a/" + digest + "/",
	} {
		if validArtifactAssetPrefix(art, invalid) {
			t.Fatalf("expected invalid prefix %q to be rejected", invalid)
		}
	}
}
