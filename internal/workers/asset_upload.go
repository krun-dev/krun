package workers

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/krun-dev/krun/internal/adapters/objectstore"
	artifact "github.com/krun-dev/krun/internal/artifact"
	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/securetoken"
	"github.com/zeebo/blake3"
)

type AssetUploadFile struct {
	Hash string `json:"hash"`
	Size int    `json:"size"`
}
type AssetUploadSession struct {
	Token   string     `json:"jwt"`
	Buckets [][]string `json:"buckets"`
}

var assetHashPattern = regexp.MustCompile(`^[a-f0-9]{32}$`)

func assetSessionPrefix(org, sessionID string) string {
	return "uploads/" + org + "/cf-assets/" + sessionID + "/"
}

func assetSessionManifestKey(org, sessionID string) string {
	return assetSessionPrefix(org, sessionID) + "manifest.json"
}

// The client reads exp from the token envelope. Authentication always compares
// the hash of the entire opaque capability with the stored session; decoded
// claims never grant authority.
func assetUploadToken(expires time.Time, nonce string) string {
	payload, _ := json.Marshal(map[string]any{"exp": expires.Unix()})
	return base64.RawURLEncoding.EncodeToString([]byte(`{"typ":"JWT"}`)) + "." + base64.RawURLEncoding.EncodeToString(payload) + "." + nonce
}
func assetCompletionToken(token string, expires time.Time) string {
	return assetUploadToken(expires, securetoken.Digest("assets-complete/"+token))
}

func (w *Controller) StartAssetUpload(ctx context.Context, ref WorkerRef, manifest map[string]AssetUploadFile) (AssetUploadSession, error) {
	limits := w.Config.EffectiveLimits()
	if len(manifest) > limits.AssetsFilesMax {
		return AssetUploadSession{}, domain.Problem(413, "WORKER_ASSETS_INVALID", "Too many asset files")
	}
	at := time.Now().UTC()
	a := domain.WorkerAssetSession{ID: securetoken.UUID(), Organization: ref.RuntimeNamespace(), Worker: ref.Worker, Created: at, Expires: at.Add(time.Hour)}
	token := assetUploadToken(a.Expires, securetoken.Random())
	a.UploadHash = securetoken.Digest(token)
	a.CompletionHash = securetoken.Digest(assetCompletionToken(token, a.Expires))
	names := make([]string, 0, len(manifest))
	for name := range manifest {
		names = append(names, name)
	}
	sort.Strings(names)
	var total int64
	type hashEntry struct {
		hash string
		size int64
	}
	unique := []hashEntry{}
	seen := map[string]bool{}
	for _, name := range names {
		f := manifest[name]
		clean, valid := artifact.WorkerAssetPath(strings.TrimPrefix(name, "/"))
		if !strings.HasPrefix(name, "/") || !valid || !assetHashPattern.MatchString(f.Hash) || f.Size < 0 || int64(f.Size) > limits.AssetFileMaxBytes {
			return AssetUploadSession{}, domain.Invalid("WORKER_ASSETS_INVALID", "Invalid asset path, hash or size")
		}
		total += int64(f.Size)
		if limits.AssetsTotalMaxBytes > 0 && total > limits.AssetsTotalMaxBytes {
			return AssetUploadSession{}, domain.Problem(413, "WORKER_ASSETS_INVALID", "Assets exceed size limit")
		}
		kind, _ := artifact.WorkerAssetType(clean)
		a.Files = append(a.Files, domain.WorkerAssetSessionFile{
			Path:        clean,
			Hash:        f.Hash,
			Size:        f.Size,
			ObjectKey:   assetSessionPrefix(ref.RuntimeNamespace(), a.ID) + f.Hash,
			ContentType: kind,
		})
		if !seen[f.Hash] {
			unique = append(unique, hashEntry{hash: f.Hash, size: int64(f.Size)})
			seen[f.Hash] = true
		}
	}

	// Store the per-file manifest as one S3 object so Postgres stays O(1) rows
	// per upload session regardless of whether the site has 10 or 20,000 files.
	if w.PutObject != nil && len(a.Files) > 0 {
		if err := w.EnsureBucket(ctx); err != nil {
			return AssetUploadSession{}, err
		}
		rawManifest, err := json.Marshal(a.Files)
		if err != nil {
			return AssetUploadSession{}, err
		}
		if err := w.PutBytes(ctx, assetSessionManifestKey(a.Organization, a.ID), rawManifest, objectstore.PutObjectOptions{ContentType: "application/json"}); err != nil {
			return AssetUploadSession{}, err
		}
		sessionRow := a
		sessionRow.Files = nil
		if err := w.Service.Store.InsertWorkerAssetSession(ctx, sessionRow); err != nil {
			return AssetUploadSession{}, err
		}
	} else {
		if err := w.Service.Store.InsertWorkerAssetSession(ctx, a); err != nil {
			return AssetUploadSession{}, err
		}
	}

	buckets := [][]string{}
	if len(unique) > 0 {
		bucketMax := limits.AssetUploadBucketMaxBytes
		var current []string
		var currentBytes int64
		for _, item := range unique {
			if len(current) > 0 && currentBytes+item.size > bucketMax {
				buckets = append(buckets, current)
				current = nil
				currentBytes = 0
			}
			current = append(current, item.hash)
			currentBytes += item.size
		}
		if len(current) > 0 {
			buckets = append(buckets, current)
		}
	} else {
		token = assetCompletionToken(token, a.Expires)
	}
	return AssetUploadSession{Token: token, Buckets: buckets}, nil
}

func (w *Controller) loadAssetSessionFiles(ctx context.Context, a domain.WorkerAssetSession) ([]domain.WorkerAssetSessionFile, bool, error) {
	if len(a.Files) > 0 {
		return a.Files, true, nil
	}
	if w.S3 == nil {
		return nil, false, nil
	}
	raw, err := w.GetObject(ctx, assetSessionManifestKey(a.Organization, a.ID))
	if err != nil {
		if objectstore.ToErrorResponse(err).Code == "NoSuchKey" {
			return nil, false, nil
		}
		return nil, false, err
	}
	var files []domain.WorkerAssetSessionFile
	if err := json.Unmarshal(raw, &files); err != nil {
		return nil, false, err
	}
	return files, false, nil
}

func AssetUploadHash(name string, raw []byte) string {
	extension := path.Ext(name)
	// Node's path.extname treats a single leading dot as part of the basename.
	if extension == path.Base(name) {
		extension = ""
	}
	sum := blake3.Sum256([]byte(base64.StdEncoding.EncodeToString(raw) + strings.TrimPrefix(extension, ".")))
	return hex.EncodeToString(sum[:16])
}

func (w *Controller) UploadAssetFile(ctx context.Context, a domain.WorkerAssetSession, hash string, raw []byte) error {
	files, legacyDB, err := w.loadAssetSessionFiles(ctx, a)
	if err != nil {
		return err
	}
	var selected *domain.WorkerAssetSessionFile
	for _, f := range files {
		if f.Hash == hash {
			if len(raw) != f.Size || AssetUploadHash(f.Path, raw) != f.Hash {
				return domain.Invalid("WORKER_ASSETS_INVALID", "Asset size or hash does not match manifest")
			}
			item := f
			selected = &item
		}
	}
	if selected == nil {
		return domain.Invalid("WORKER_ASSETS_INVALID", "Asset was not declared in this upload")
	}
	if err := w.EnsureBucket(ctx); err != nil {
		return err
	}
	digest := artifact.BytesDigest(raw)
	if err := w.PutBytes(ctx, selected.ObjectKey, raw, objectstore.PutObjectOptions{
		ContentType:  selected.ContentType,
		UserMetadata: map[string]string{"krun-sha256": digest},
	}); err != nil {
		return err
	}
	if legacyDB {
		return w.Service.Store.MarkWorkerAssetUploaded(ctx, a.ID, hash, selected.ContentType)
	}
	return nil
}

func (w *Controller) CompleteAssetUpload(ctx context.Context, org, token string) (string, error) {
	a, err := w.Service.Store.WorkerAssetSession(ctx, org, securetoken.Digest(token), false)
	if err != nil {
		return "", err
	}
	files, legacyDB, err := w.loadAssetSessionFiles(ctx, a)
	if err != nil {
		return "", err
	}
	if legacyDB {
		for _, f := range files {
			if !f.Uploaded {
				return "", nil
			}
		}
		return assetCompletionToken(token, a.Expires), nil
	}
	if len(files) == 0 {
		return assetCompletionToken(token, a.Expires), nil
	}
	uploaded := map[string]bool{}
	prefix := assetSessionPrefix(a.Organization, a.ID)
	for obj := range w.S3.ListObjects(ctx, w.Config.ArtifactStorage.Bucket, objectstore.ListObjectsOptions{Prefix: prefix, Recursive: true}) {
		if obj.Err != nil {
			return "", obj.Err
		}
		uploaded[obj.Key] = true
	}
	for _, f := range files {
		if !uploaded[f.ObjectKey] {
			return "", nil
		}
	}
	return assetCompletionToken(token, a.Expires), nil
}

func metadataSHA256(meta map[string]string) string {
	for k, v := range meta {
		if strings.EqualFold(k, "krun-sha256") || strings.EqualFold(k, "x-amz-meta-krun-sha256") {
			return strings.ToLower(strings.TrimSpace(v))
		}
	}
	return ""
}

// UploadedAssetSources resolves a completed upload session into streaming S3
// references without reading all asset bytes into control-plane memory.
func (w *Controller) UploadedAssetSources(ctx context.Context, ref WorkerRef, token string, config domain.WorkerAssetsConfig) (*artifact.WorkerManifestAssets, map[string]AssetSourceRef, error) {
	a, err := w.Service.Store.WorkerAssetSession(ctx, ref.RuntimeNamespace(), securetoken.Digest(token), true)
	if err != nil {
		return nil, nil, err
	}
	if a.Worker != ref.Worker {
		return nil, nil, domain.Forbidden()
	}
	files, legacyDB, err := w.loadAssetSessionFiles(ctx, a)
	if err != nil {
		return nil, nil, err
	}
	sources := make(map[string]AssetSourceRef, len(files))
	manifest := &artifact.WorkerManifestAssets{
		Directory:        "public",
		BasePath:         config.BasePath,
		Headers:          config.Headers,
		Redirects:        config.Redirects,
		Binding:          config.Binding,
		HTMLHandling:     config.HTMLHandling,
		NotFoundHandling: config.NotFoundHandling,
		RunWorkerFirst:   config.RunWorkerFirst,
		Files:            make([]artifact.WorkerManifestFile, 0, len(files)),
	}
	statCache := map[string]AssetSourceRef{}
	for _, f := range files {
		if legacyDB && !f.Uploaded {
			return nil, nil, domain.Conflict("ASSETS_NOT_READY", "Asset upload is incomplete")
		}
		cached, ok := statCache[f.ObjectKey]
		if !ok {
			info, statErr := w.S3.StatObject(ctx, w.Config.ArtifactStorage.Bucket, f.ObjectKey, objectstore.StatObjectOptions{})
			if statErr != nil {
				if objectstore.ToErrorResponse(statErr).Code == "NoSuchKey" {
					return nil, nil, domain.Conflict("ASSETS_NOT_READY", "Asset upload is incomplete")
				}
				return nil, nil, statErr
			}
			if info.Size != int64(f.Size) {
				return nil, nil, domain.Invalid("WORKER_ASSETS_INVALID", "Uploaded asset integrity check failed")
			}
			digest := metadataSHA256(info.UserMetadata)
			if len(digest) != 64 {
				obj, getErr := w.S3.GetObject(ctx, w.Config.ArtifactStorage.Bucket, f.ObjectKey, objectstore.GetObjectOptions{})
				if getErr != nil {
					return nil, nil, getErr
				}
				h := sha256.New()
				n, copyErr := io.Copy(h, io.LimitReader(obj, int64(f.Size)+1))
				_ = obj.Close()
				if copyErr != nil || n != int64(f.Size) {
					return nil, nil, domain.Invalid("WORKER_ASSETS_INVALID", "Uploaded asset integrity check failed")
				}
				digest = hex.EncodeToString(h.Sum(nil))
			}
			cached = AssetSourceRef{ObjectKey: f.ObjectKey, Size: int64(f.Size), Digest: digest}
			statCache[f.ObjectKey] = cached
		}
		kind, _ := artifact.WorkerAssetType(f.Path)
		src := cached
		src.ContentType = kind
		sources[f.Path] = src
		manifest.Files = append(manifest.Files, artifact.WorkerManifestFile{
			Path:        f.Path,
			Digest:      src.Digest,
			Size:        f.Size,
			ContentType: kind,
		})
	}
	return manifest, sources, nil
}

// UploadedAssets resolves only a completed capability for this exact Worker.
// Kept for callers/tests that materialize bytes directly; Wrangler upload uses
// UploadedAssetSources to avoid buffering all assets in memory.
func (w *Controller) UploadedAssets(ctx context.Context, ref WorkerRef, token string, config domain.WorkerAssetsConfig) (*artifact.WorkerManifestAssets, map[string][]byte, error) {
	manifest, sources, err := w.UploadedAssetSources(ctx, ref, token, config)
	if err != nil {
		return nil, nil, err
	}
	files := make(map[string][]byte, len(sources))
	for name, src := range sources {
		raw, e := w.GetObject(ctx, src.ObjectKey)
		if e != nil {
			return nil, nil, e
		}
		files[name] = raw
	}
	return manifest, files, nil
}
