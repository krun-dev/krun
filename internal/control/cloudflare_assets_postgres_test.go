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
	pool := postgresTestPool(store)
	var rows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM worker_asset_objects WHERE artifact_id=$1`, a.ID).Scan(&rows); err != nil || rows != 2 {
		t.Fatalf("expected 2 prefix rows in worker_asset_objects, got %d (%v)", rows, err)
	}
	for _, prefix := range []string{"pub", "int"} {
		for _, name := range []string{"index.html", "app.css"} {
			key := workerapp.WorkerAssetObjectKey(prefix, b.Organization, b.Worker, a.ArchiveDigest, name)
			if _, err := s3.StatObject(ctx, "test", key, objectstore.StatObjectOptions{}); err != nil {
				t.Fatalf("expected published asset %s: %v", key, err)
			}
		}
	}
	complete, err := controller.CollectArtifactAssets(ctx, a)
	if err != nil || !complete {
		t.Fatalf("CollectArtifactAssets failed: complete=%v err=%v", complete, err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM worker_asset_objects WHERE artifact_id=$1`, a.ID).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("expected 0 rows after prefix GC, got %d (%v)", rows, err)
	}
	for _, prefix := range []string{"pub", "int"} {
		for _, name := range []string{"index.html", "app.css"} {
			key := workerapp.WorkerAssetObjectKey(prefix, b.Organization, b.Worker, a.ArchiveDigest, name)
			if _, err := s3.StatObject(ctx, "test", key, objectstore.StatObjectOptions{}); err == nil {
				t.Fatalf("expected GC to delete %s", key)
			}
		}
	}
}
