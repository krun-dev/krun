package workers

import (
	"context"
	"fmt"
	"testing"
	"time"

	objectstore "github.com/krun-dev/krun/internal/adapters/objectstore"
	appconfig "github.com/krun-dev/krun/internal/config"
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
