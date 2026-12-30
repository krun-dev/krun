package control

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/xml"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/krun-dev/krun/internal/adapters/objectstore"
	workerartifact "github.com/krun-dev/krun/internal/artifact"
	appconfig "github.com/krun-dev/krun/internal/config"
	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/securetoken"
	workerapp "github.com/krun-dev/krun/internal/workers"
)

func newTestAssetS3(t *testing.T) (*appconfig.WorkersConfig, objectstore.Client) {
	t.Helper()
	type storedObj struct {
		data        []byte
		contentType string
		meta        map[string]string
		modified    time.Time
	}
	var mu sync.Mutex
	objects := map[string]storedObj{}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimPrefix(r.URL.Path, "/test/")
		if r.URL.Path == "/test" || r.URL.Path == "/test/" {
			key = ""
		}
		switch {
		case r.Method == http.MethodHead && key == "":
			w.WriteHeader(http.StatusOK)
			return
		case r.Method == http.MethodGet && key == "" && r.URL.Query().Has("list-type"):
			prefix := r.URL.Query().Get("prefix")
			mu.Lock()
			var keys []string
			for k := range objects {
				if strings.HasPrefix(k, prefix) {
					keys = append(keys, k)
				}
			}
			sort.Strings(keys)
			type contentItem struct {
				Key          string `xml:"Key"`
				LastModified string `xml:"LastModified"`
				Size         int    `xml:"Size"`
			}
			type listResult struct {
				XMLName     xml.Name      `xml:"ListBucketResult"`
				Name        string        `xml:"Name"`
				Prefix      string        `xml:"Prefix"`
				IsTruncated bool          `xml:"IsTruncated"`
				Contents    []contentItem `xml:"Contents"`
			}
			res := listResult{Name: "test", Prefix: prefix}
			for _, k := range keys {
				obj := objects[k]
				res.Contents = append(res.Contents, contentItem{
					Key:          k,
					LastModified: obj.modified.UTC().Format(time.RFC3339),
					Size:         len(obj.data),
				})
			}
			mu.Unlock()
			w.Header().Set("Content-Type", "application/xml")
			_ = xml.NewEncoder(w).Encode(res)
			return
		case r.Method == http.MethodPost && key == "" && r.URL.Query().Has("delete"):
			var req struct {
				Objects []struct {
					Key string `xml:"Key"`
				} `xml:"Object"`
			}
			_ = xml.NewDecoder(r.Body).Decode(&req)
			mu.Lock()
			for _, item := range req.Objects {
				delete(objects, item.Key)
			}
			mu.Unlock()
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write([]byte(`<DeleteResult></DeleteResult>`))
			return
		case r.Method == http.MethodPut && key != "":
			raw, err := io.ReadAll(r.Body)
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if strings.HasPrefix(r.Header.Get("X-Amz-Content-Sha256"), "STREAMING-") {
				var decoded bytes.Buffer
				rest := raw
				for len(rest) > 0 {
					lineEnd := bytes.Index(rest, []byte("\r\n"))
					if lineEnd < 0 {
						break
					}
					sizeHex := string(rest[:lineEnd])
					if semi := strings.IndexByte(sizeHex, ';'); semi >= 0 {
						sizeHex = sizeHex[:semi]
					}
					n, parseErr := strconv.ParseInt(strings.TrimSpace(sizeHex), 16, 64)
					if parseErr != nil || n == 0 {
						break
					}
					rest = rest[lineEnd+2:]
					if int64(len(rest)) < n+2 {
						break
					}
					decoded.Write(rest[:n])
					rest = rest[n+2:]
				}
				raw = decoded.Bytes()
			}
			meta := map[string]string{}
			for hk, hv := range r.Header {
				if strings.HasPrefix(strings.ToLower(hk), "x-amz-meta-") && len(hv) > 0 {
					meta[strings.ToLower(hk)] = hv[0]
				}
			}
			mu.Lock()
			objects[key] = storedObj{
				data:        raw,
				contentType: r.Header.Get("Content-Type"),
				meta:        meta,
				modified:    time.Now().UTC(),
			}
			mu.Unlock()
			w.Header().Set("ETag", `"etag"`)
			w.WriteHeader(http.StatusOK)
			return
		case (r.Method == http.MethodGet || r.Method == http.MethodHead) && key != "":
			mu.Lock()
			obj, ok := objects[key]
			mu.Unlock()
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`<Error><Code>NoSuchKey</Code></Error>`))
				return
			}
			if obj.contentType != "" {
				w.Header().Set("Content-Type", obj.contentType)
			}
			for mk, mv := range obj.meta {
				w.Header().Set(mk, mv)
			}
			w.Header().Set("Content-Length", strconv.Itoa(len(obj.data)))
			w.Header().Set("Last-Modified", obj.modified.UTC().Format(http.TimeFormat))
			w.Header().Set("ETag", `"etag"`)
			w.WriteHeader(http.StatusOK)
			if r.Method == http.MethodGet {
				_, _ = w.Write(obj.data)
			}
			return
		case r.Method == http.MethodDelete && key != "":
			mu.Lock()
			delete(objects, key)
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
			return
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	cfg := &appconfig.WorkersConfig{
		ArtifactStorage: appconfig.WorkerArtifactStorageConfig{
			Endpoint:        srv.URL,
			Bucket:          "test",
			BucketMode:      "external",
			Region:          "us-east-1",
			AddressingStyle: "path",
			LocationID:      "primary",
			Credentials: appconfig.ArtifactStorageCredentials{
				Mode:            "ak_sk",
				AccessKeyID:     "test-access",
				SecretAccessKey: "test-secret",
			},
		},
	}
	client, err := objectstore.NewWorkerS3(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return cfg, client
}

func TestPostgresAssetUploadCapabilityAndRetention(t *testing.T) {
	store := postgresTestStore(t)
	ctx := context.Background()
	cfg, s3 := newTestAssetS3(t)
	controller := &workerapp.Controller{
		Service:   &workerapp.Service{Store: store},
		Config:    cfg,
		S3:        s3,
		PutObject: s3.PutObject,
	}
	raw := []byte("fixture")
	hash := workerapp.AssetUploadHash("fixture.txt", raw)
	out, err := controller.StartAssetUpload(ctx, workerapp.WorkerRef{Organization: "tenant", Worker: "worker"}, map[string]workerapp.AssetUploadFile{"/fixture.txt": {Hash: hash, Size: len(raw)}, "/copy.txt": {Hash: hash, Size: len(raw)}})
	if err != nil {
		t.Fatal(err)
	}
	a, err := store.WorkerAssetSession(ctx, "tenant", securetoken.Digest(out.Token), false)
	if err != nil || a.ID == "" {
		t.Fatal(a, err)
	}
	// Per-file rows must stay at 0 (O(1) DB: manifest lives in S3).
	pool := postgresTestPool(store)
	var fileRows int
	if err = pool.QueryRow(ctx, "SELECT count(*) FROM krun_worker_asset_session_files").Scan(&fileRows); err != nil || fileRows != 0 {
		t.Fatalf("expected 0 per-file DB rows, got %d (%v)", fileRows, err)
	}
	if err = controller.UploadAssetFile(ctx, a, hash, raw); err != nil {
		t.Fatal(err)
	}
	complete, err := controller.CompleteAssetUpload(ctx, "tenant", out.Token)
	if err != nil || complete == "" {
		t.Fatal("upload did not complete", err)
	}
	if _, err = store.WorkerAssetSession(ctx, "tenant", securetoken.Digest(complete), true); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `UPDATE krun_worker_asset_sessions SET created_at=now()-interval '2 hours',expires_at=now()-interval '1 hour'`); err != nil {
		t.Fatal(err)
	}
	if _, err = store.WorkerAssetSession(ctx, "tenant", securetoken.Digest(out.Token), false); err == nil {
		t.Fatal("expired session accepted")
	}
	if err = store.RetainExpired(ctx); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"krun_worker_asset_sessions", "krun_worker_asset_session_files"} {
		var n int
		if err = pool.QueryRow(ctx, "SELECT count(*) FROM "+table).Scan(&n); err != nil || n != 0 {
			t.Fatal(table, n, err)
		}
	}
}

func TestPostgresBuilderExternalizedAssetsTarAndPrefixGC(t *testing.T) {
	store := postgresTestStore(t)
	ctx := context.Background()
	cfg, s3 := newTestAssetS3(t)
	controller := &workerapp.Controller{
		Service:   &workerapp.Service{Store: store},
		Config:    cfg,
		S3:        s3,
		PutObject: s3.PutObject,
	}
	html := []byte("<h1>builder unified</h1>")
	css := []byte("body{margin:0}")
	var tarBuf bytes.Buffer
	tw := tar.NewWriter(&tarBuf)
	for name, data := range map[string][]byte{"assets/index.html": html, "assets/app.css": css} {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: int64(len(data)), Typeflag: tar.TypeReg, Format: tar.FormatUSTAR}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	b := domain.WorkerBuild{ID: "bld-tar-1", Organization: "org-a", Worker: "svc-a"}
	a := domain.WorkerArtifact{ID: "art-tar-1", Organization: "org-a", Bucket: "test", ArchiveDigest: strings.Repeat("a", 64)}
	tarKey := workerapp.WorkerAssetsUploadKey(b)
	if _, err := s3.PutObject(ctx, "test", tarKey, bytes.NewReader(tarBuf.Bytes()), int64(tarBuf.Len()), objectstore.PutObjectOptions{}); err != nil {
		t.Fatal(err)
	}
	code := workerartifact.WorkerCode{
		AssetFiles: map[string]workerartifact.WorkerAsset{
			"index.html": {Digest: workerartifact.BytesDigest(html), Size: len(html), ContentType: "text/html; charset=utf-8"},
			"app.css":    {Digest: workerartifact.BytesDigest(css), Size: len(css), ContentType: "text/css; charset=utf-8"},
		},
	}
	if err := controller.PutAssetObjectsFromTar(ctx, b, a, code, tarKey); err != nil {
		t.Fatalf("PutAssetObjectsFromTar failed: %v", err)
	}
	checkSingleAssetDirectory(t, controller, a, map[string][]byte{"index.html": html, "app.css": css})
}

func TestPostgresSingleAssetDirectoryForMemoryAndStagedUploads(t *testing.T) {
	store := postgresTestStore(t)
	ctx := t.Context()
	cfg, s3 := newTestAssetS3(t)
	controller := &workerapp.Controller{
		Service:   &workerapp.Service{Store: store},
		Config:    cfg,
		S3:        s3,
		PutObject: s3.PutObject,
	}
	const name = "nested/index.html"
	data := []byte("<p>single copy</p>")
	meta := workerartifact.WorkerAsset{Digest: workerartifact.BytesDigest(data), Size: len(data), ContentType: "text/html"}
	files := map[string][]byte{name: data}
	b := domain.WorkerBuild{Organization: "org-a", Worker: "svc-a"}
	a := domain.WorkerArtifact{ID: "art-1", Organization: b.Organization, Bucket: "test", ArchiveDigest: strings.Repeat("b", 64)}

	t.Run("memory", func(t *testing.T) {
		code := workerartifact.WorkerCode{
			AssetFiles: map[string]workerartifact.WorkerAsset{name: meta},
			AssetBytes: files,
		}
		if err := controller.PutAssetObjects(ctx, b, a, code); err != nil {
			t.Fatal(err)
		}
		checkSingleAssetDirectory(t, controller, a, files)
	})
	t.Run("staged", func(t *testing.T) {
		const key = "uploads/staged/index.html"
		if err := controller.PutBytes(ctx, key, data, objectstore.PutObjectOptions{}); err != nil {
			t.Fatal(err)
		}
		sources := map[string]workerapp.AssetSourceRef{
			name: {ObjectKey: key, Size: int64(len(data)), Digest: meta.Digest, ContentType: meta.ContentType},
		}
		if err := controller.PutAssetObjectsFromSources(ctx, b, a, sources); err != nil {
			t.Fatal(err)
		}
		checkSingleAssetDirectory(t, controller, a, files)
	})
}

func checkSingleAssetDirectory(t *testing.T, controller *workerapp.Controller, a domain.WorkerArtifact, files map[string][]byte) {
	t.Helper()
	ctx := t.Context()
	store := controller.Service.Store
	prefix := "int/org-a/svc-a/" + a.ArchiveDigest + "/"
	keys, err := store.ArtifactAssetObjects(ctx, a.ID, 2)
	if err != nil || len(keys) != 1 || keys[0] != prefix {
		t.Fatalf("expected only %s in inventory, got %v (%v)", prefix, keys, err)
	}
	for name, want := range files {
		raw, err := controller.GetObject(ctx, prefix+name)
		if err != nil || !bytes.Equal(raw, want) {
			t.Fatalf("published asset %s = %q, want %q (%v)", name, raw, want, err)
		}
		legacy := "pub/org-a/svc-a/" + a.ArchiveDigest + "/" + name
		assertAssetMissing(t, controller, a.Bucket, legacy)
	}
	complete, err := controller.CollectArtifactAssets(ctx, a)
	if err != nil || !complete {
		t.Fatalf("CollectArtifactAssets failed: complete=%v err=%v", complete, err)
	}
	if keys, err := store.ArtifactAssetObjects(ctx, a.ID, 1); err != nil || len(keys) != 0 {
		t.Fatalf("inventory after GC: %v (%v)", keys, err)
	}
	for name := range files {
		assertAssetMissing(t, controller, a.Bucket, prefix+name)
	}
}

func assertAssetMissing(t *testing.T, controller *workerapp.Controller, bucket, key string) {
	t.Helper()
	_, err := controller.S3.StatObject(t.Context(), bucket, key, objectstore.StatObjectOptions{})
	if err == nil || objectstore.ToErrorResponse(err).Code != "NoSuchKey" {
		t.Fatalf("expected NoSuchKey for %s, got %v", key, err)
	}
}

func TestPostgresCollectWorkerObjectsBlocksAbnormalPrefixesAndAllowsSharedArtifact(t *testing.T) {
	store := postgresTestStore(t)
	pool := postgresTestPool(store)
	ctx := context.Background()
	cfg, s3 := newTestAssetS3(t)
	cfg.ArtifactStorage.LocationID = "loc-test"
	controller := &workerapp.Controller{
		Service:    &workerapp.Service{Store: store},
		Config:     cfg,
		S3:         s3,
		PutObject:  s3.PutObject,
		Replica:    "gc-test-1",
		AssetCache: map[string]workerapp.WorkerCachedAssets{},
	}

	oldTime := time.Now().UTC().Add(-40 * 24 * time.Hour)
	liveDigest := strings.Repeat("1", 64)
	liveBundleKey := "v1/org-a/sha256/" + liveDigest + "/bundle.tar.gz"
	liveAssetKey := "pub/org-a/svc-live/" + liveDigest + "/index.html"
	put := func(key string) {
		t.Helper()
		if _, err := s3.PutObject(ctx, "test", key, strings.NewReader("data"), 4, objectstore.PutObjectOptions{}); err != nil {
			t.Fatalf("put %s: %v", key, err)
		}
	}
	put(liveBundleKey)
	put(liveAssetKey)

	// Insert a live artifact referenced by a version so GC never targets it.
	if _, err := pool.Exec(ctx, `INSERT INTO krun_worker_artifacts
		(artifact_id, org_id, state, profile, archive_digest, manifest_digest, module_digest, compatibility_date, compatibility_flags, size_bytes, object_key, storage_location, bucket, created_at)
		VALUES ('art-live','org-a','finalized','workerd-bundle-v2',$1,'m','mod','2026-01-01','[]'::jsonb,4,$2,'loc-test','test',$3)`,
		liveDigest, liveBundleKey, oldTime); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO krun_worker_versions
		(version_id, org_id, worker_id, env_name, artifact_id, profile, archive_digest, module_digest, compatibility_date, compatibility_flags, created_at)
		VALUES ('rel-live','org-a','svc-live','production','art-live','workerd-bundle-v2',$1,'mod','2026-01-01','[]'::jsonb,now())`,
		liveDigest); err != nil {
		t.Fatal(err)
	}

	// Test abnormal prefixes: empty, worker-only, wrong-owner digest, legacy per-file key.
	badCases := []struct {
		name   string
		digest string
		prefix string
	}{
		{"empty", strings.Repeat("2", 64), ""},
		{"worker_only", strings.Repeat("3", 64), "pub/org-a/svc-live/"},
		{"wrong_digest", strings.Repeat("4", 64), "pub/org-a/svc-live/" + liveDigest + "/"},
		{"legacy_file", strings.Repeat("5", 64), "pub/org-a/svc-live/" + strings.Repeat("5", 64) + "/file"},
	}
	for _, tc := range badCases {
		artID := "art-bad-" + tc.name
		bundleKey := "v1/org-a/sha256/" + tc.digest + "/bundle.tar.gz"
		put(bundleKey)
		if _, err := pool.Exec(ctx, `INSERT INTO krun_worker_artifacts
			(artifact_id, org_id, state, profile, archive_digest, manifest_digest, module_digest, compatibility_date, compatibility_flags, size_bytes, object_key, storage_location, bucket, created_at)
			VALUES ($1,'org-a','finalized','workerd-bundle-v2',$2,'m','mod','2026-01-01','[]'::jsonb,4,$3,'loc-test','test',$4)`,
			artID, tc.digest, bundleKey, oldTime); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO worker_asset_objects (object_key, artifact_id) VALUES ($1,$2)`, tc.prefix, artID); err != nil {
			t.Fatal(err)
		}
	}

	// Also insert a valid garbage artifact shared by two workers in org-a.
	sharedDigest := strings.Repeat("6", 64)
	sharedID := "art-shared"
	sharedBundleKey := "v1/org-a/sha256/" + sharedDigest + "/bundle.tar.gz"
	sharedManifestKey := "v1/org-a/sha256/" + sharedDigest + "/manifest.json"
	put(sharedBundleKey)
	put(sharedManifestKey)
	// Pre-upgrade builds registered both directories. GC still owns both.
	sharedPrefixes := []string{
		"pub/org-a/svc-1/" + sharedDigest + "/",
		"int/org-a/svc-1/" + sharedDigest + "/",
		"pub/org-a/svc-2/" + sharedDigest + "/",
		"int/org-a/svc-2/" + sharedDigest + "/",
	}
	var sharedAssetKeys []string
	for _, prefix := range sharedPrefixes {
		key := prefix + "a.js"
		sharedAssetKeys = append(sharedAssetKeys, key)
		put(key)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO krun_worker_artifacts
		(artifact_id, org_id, state, profile, archive_digest, manifest_digest, module_digest, compatibility_date, compatibility_flags, size_bytes, object_key, storage_location, bucket, created_at)
		VALUES ($1,'org-a','finalized','workerd-bundle-v2',$2,'m','mod','2026-01-01','[]'::jsonb,4,$3,'loc-test','test',$4)`,
		sharedID, sharedDigest, sharedBundleKey, oldTime); err != nil {
		t.Fatal(err)
	}
	if err := store.RegisterAssetObjects(ctx, sharedID, sharedPrefixes); err != nil {
		t.Fatal(err)
	}

	err := controller.CollectWorkerObjects(ctx)
	if err == nil {
		t.Fatal("expected CollectWorkerObjects to return errors for abnormal inventory prefixes")
	}

	// Live objects must be untouched.
	for _, key := range []string{liveBundleKey, liveAssetKey} {
		if _, statErr := s3.StatObject(ctx, "test", key, objectstore.StatObjectOptions{}); statErr != nil {
			t.Fatalf("live object %s was unexpectedly removed: %v", key, statErr)
		}
	}

	// Every abnormal artifact must be marked cleanup_blocked and its bundle must remain intact.
	for _, tc := range badCases {
		artID := "art-bad-" + tc.name
		var state string
		if qErr := pool.QueryRow(ctx, `SELECT state FROM krun_worker_artifacts WHERE artifact_id=$1`, artID).Scan(&state); qErr != nil {
			t.Fatalf("query %s: %v", artID, qErr)
		}
		if state != "cleanup_blocked" {
			t.Fatalf("expected %s state=cleanup_blocked, got %q", artID, state)
		}
		bundleKey := "v1/org-a/sha256/" + tc.digest + "/bundle.tar.gz"
		if _, statErr := s3.StatObject(ctx, "test", bundleKey, objectstore.StatObjectOptions{}); statErr != nil {
			t.Fatalf("blocked artifact %s bundle was unexpectedly deleted: %v", artID, statErr)
		}
	}

	// Valid shared artifact must be completely collected across both workers.
	var sharedCount int
	if qErr := pool.QueryRow(ctx, `SELECT count(*) FROM krun_worker_artifacts WHERE artifact_id=$1`, sharedID).Scan(&sharedCount); qErr != nil || sharedCount != 0 {
		t.Fatalf("expected shared artifact deleted, count=%d err=%v", sharedCount, qErr)
	}
	for _, k := range append(sharedAssetKeys, sharedBundleKey, sharedManifestKey) {
		if _, statErr := s3.StatObject(ctx, "test", k, objectstore.StatObjectOptions{}); statErr == nil {
			t.Fatalf("expected shared artifact object %s to be deleted", k)
		}
	}
}
