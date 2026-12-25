package workers

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"time"

	objectstore "github.com/krun-dev/krun/internal/adapters/objectstore"
	workerartifact "github.com/krun-dev/krun/internal/artifact"
	domain "github.com/krun-dev/krun/internal/domain"
)

// putBytes writes a whole object through the injected storage hook.
func (w *Controller) PutBytes(ctx context.Context, key string, data []byte, opts objectstore.PutObjectOptions) error {
	if w.PutObject == nil {
		return errors.New("object storage unavailable")
	}
	_, e := w.PutObject(ctx, w.Config.ArtifactStorage.Bucket, key, bytes.NewReader(data), int64(len(data)), opts)
	return e
}

var NewWorkerS3Endpoint = objectstore.NewWorkerS3Endpoint

var NewWorkerS3 = objectstore.NewWorkerS3

func (w *Controller) EnsureBucket(ctx context.Context) error {
	if w.Config.ArtifactStorage.BucketMode == "external" {
		return nil
	}
	ok, e := w.S3.BucketExists(ctx, w.Config.ArtifactStorage.Bucket)
	if e != nil {
		return e
	}
	if !ok {
		e = w.S3.MakeBucket(ctx, w.Config.ArtifactStorage.Bucket, objectstore.MakeBucketOptions{Region: w.Config.ArtifactStorage.Region})
		if e != nil {
			ok, check := w.S3.BucketExists(ctx, w.Config.ArtifactStorage.Bucket)
			if check == nil && ok {
				return w.EnsureAssetPolicy(ctx)
			}
		}
	}
	if e != nil {
		return e
	}
	return w.EnsureAssetPolicy(ctx)
}

// A managed bucket is dedicated to krun. Remove any legacy anonymous policy
// before publishing snapshots. External buckets remain under operator control.
func (w *Controller) EnsureAssetPolicy(ctx context.Context) error {
	if w.Config.ArtifactStorage.BucketMode == "external" {
		return nil
	}
	err := w.S3.SetBucketPolicy(ctx, w.Config.ArtifactStorage.Bucket, "")
	if objectstore.ToErrorResponse(err).Code == "NoSuchBucketPolicy" {
		return nil
	}
	return err
}

func (w *Controller) GetObject(ctx context.Context, key string) ([]byte, error) {
	obj, e := w.S3.GetObject(ctx, w.Config.ArtifactStorage.Bucket, key, objectstore.GetObjectOptions{})
	if e != nil {
		return nil, e
	}
	defer obj.Close()
	raw, e := io.ReadAll(io.LimitReader(obj, workerartifact.WorkerArchiveAssetsMax+1))
	if e != nil {
		return nil, e
	}
	if len(raw) > workerartifact.WorkerArchiveAssetsMax {
		return nil, errors.New("artifact too large")
	}
	return raw, nil
}

func (w *Controller) PutImmutable(ctx context.Context, key string, raw []byte) error {
	obj, e := w.S3.StatObject(ctx, w.Config.ArtifactStorage.Bucket, key, objectstore.StatObjectOptions{})
	if e == nil {
		if obj.Size != int64(len(raw)) {
			return errors.New("immutable object size conflict")
		}
		existing, e := w.GetObject(ctx, key)
		if e != nil || workerartifact.BytesDigest(existing) != workerartifact.BytesDigest(raw) {
			return errors.New("immutable object content conflict")
		}
		return nil
	}
	if objectstore.ToErrorResponse(e).Code != "NoSuchKey" {
		return e
	}
	options := objectstore.PutObjectOptions{ContentType: "application/gzip"}
	options.SetMatchETagExcept("*")
	e = w.PutBytes(ctx, key, raw, options)
	if objectstore.ToErrorResponse(e).Code == "PreconditionFailed" {
		existing, readErr := w.GetObject(ctx, key)
		if readErr == nil && workerartifact.BytesDigest(existing) == workerartifact.BytesDigest(raw) {
			return nil
		}
		return errors.New("immutable object conflict")
	}
	return e
}

func (w *Controller) BuilderS3() objectstore.Client {
	if w.Config.BuilderMode == "local" {
		return w.S3
	}
	return w.S3Builder
}

func (w *Controller) UploadURL(ctx context.Context, b domain.WorkerBuild) (string, error) {
	u, e := w.BuilderS3().PresignedPutObject(ctx, w.Config.ArtifactStorage.Bucket, WorkerUploadKey(b), w.BuildURLTTL())
	if e != nil {
		return "", e
	}
	return u.String(), nil
}

func (w *Controller) AssetsUploadURL(ctx context.Context, b domain.WorkerBuild) (string, error) {
	u, e := w.BuilderS3().PresignedPutObject(ctx, w.Config.ArtifactStorage.Bucket, WorkerAssetsUploadKey(b), w.BuildURLTTL())
	if e != nil {
		return "", e
	}
	return u.String(), nil
}

func (w *Controller) BuildURLTTL() time.Duration {
	seconds := w.Config.BuilderTimeoutSeconds
	if seconds == 0 {
		seconds = 600
	}

	return time.Duration(seconds+300) * time.Second
}

func WorkerUploadKey(b domain.WorkerBuild) string {
	return "uploads/" + b.Organization + "/" + b.ID + "/bundle.tar.gz"
}

func WorkerAssetsUploadKey(b domain.WorkerBuild) string {
	return "uploads/" + b.Organization + "/" + b.ID + "/assets.tar"
}

func WorkerAssetObjectKey(prefix, organization, worker, archiveDigest, name string) string {
	return prefix + "/" + organization + "/" + worker + "/" + archiveDigest + "/" + name
}

func WorkerAssetCacheControl(name string) string {
	if workerartifact.WorkerHashedAsset.MatchString(name) {
		return "public, max-age=31536000, immutable"
	}
	return "public, max-age=300"
}

func (w *Controller) ArchiveLimits() workerartifact.ArchiveLimits {
	eff := w.Config.EffectiveLimits()
	return workerartifact.ArchiveLimits{
		AssetFileMaxBytes:   eff.AssetFileMaxBytes,
		AssetsTotalMaxBytes: eff.AssetsTotalMaxBytes,
		AssetsFilesMax:      eff.AssetsFilesMax,
	}
}

// AssetSourceRef points to an already-staged object in ArtifactStorage that can
// be streamed directly into pub/ and int/ without buffering the whole site in RAM.
type AssetSourceRef struct {
	ObjectKey   string
	Size        int64
	Digest      string
	ContentType string
}

func WorkerAssetPrefixKey(prefix, organization, worker, archiveDigest string) string {
	return prefix + "/" + organization + "/" + worker + "/" + archiveDigest + "/"
}

// pub/ is the public static origin, int/ the internal one. Both copies come from
// the same immutable archive; the private v1/ artifact key is never anonymous.
// Only the two prefix markers are registered in worker_asset_objects (O(1) DB rows).
func (w *Controller) PutAssetObjects(ctx context.Context, b domain.WorkerBuild, a domain.WorkerArtifact, code workerartifact.WorkerCode) error {
	if len(code.AssetBytes) == 0 {
		return nil
	}
	prefixes := []string{
		WorkerAssetPrefixKey("pub", b.Organization, b.Worker, a.ArchiveDigest),
		WorkerAssetPrefixKey("int", b.Organization, b.Worker, a.ArchiveDigest),
	}
	if err := w.Service.Store.RegisterAssetObjects(ctx, a.ID, prefixes); err != nil {
		return err
	}
	keys := make([]string, 0, len(code.AssetBytes)*2)
	for name := range code.AssetBytes {
		for _, prefix := range []string{"pub", "int"} {
			keys = append(keys, WorkerAssetObjectKey(prefix, b.Organization, b.Worker, a.ArchiveDigest, name))
		}
	}
	tasks := make(chan string, len(keys))
	for _, key := range keys {
		tasks <- key
	}
	close(tasks)
	var wg sync.WaitGroup
	errs := make(chan error, len(keys))
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for key := range tasks {
				_, tail, _ := strings.Cut(key, "/"+a.ArchiveDigest+"/")
				meta := code.AssetFiles[tail]
				options := objectstore.PutObjectOptions{
					ContentType:  meta.ContentType,
					CacheControl: WorkerAssetCacheControl(tail),
					UserMetadata: map[string]string{"krun-sha256": meta.Digest},
				}
				if err := w.PutBytes(ctx, key, code.AssetBytes[tail], options); err != nil {
					errs <- err
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	var failures []error
	for err := range errs {
		failures = append(failures, err)
	}
	return errors.Join(failures...)
}

// PutAssetObjectsFromSources streams each staged asset directly from object
// storage into pub/ and int/ without holding all asset bytes in memory.
func (w *Controller) PutAssetObjectsFromSources(ctx context.Context, b domain.WorkerBuild, a domain.WorkerArtifact, sources map[string]AssetSourceRef) error {
	if len(sources) == 0 {
		return nil
	}
	if w.PutObject == nil || w.S3 == nil {
		return errors.New("object storage unavailable")
	}
	prefixes := []string{
		WorkerAssetPrefixKey("pub", b.Organization, b.Worker, a.ArchiveDigest),
		WorkerAssetPrefixKey("int", b.Organization, b.Worker, a.ArchiveDigest),
	}
	if err := w.Service.Store.RegisterAssetObjects(ctx, a.ID, prefixes); err != nil {
		return err
	}
	type job struct {
		name   string
		dstKey string
		src    AssetSourceRef
	}
	jobs := make(chan job, len(sources)*2)
	for name, src := range sources {
		for _, prefix := range []string{"pub", "int"} {
			jobs <- job{name: name, dstKey: WorkerAssetObjectKey(prefix, b.Organization, b.Worker, a.ArchiveDigest, name), src: src}
		}
	}
	close(jobs)
	var wg sync.WaitGroup
	errs := make(chan error, len(sources)*2)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for item := range jobs {
				obj, err := w.S3.GetObject(ctx, w.Config.ArtifactStorage.Bucket, item.src.ObjectKey, objectstore.GetObjectOptions{})
				if err != nil {
					errs <- err
					continue
				}
				options := objectstore.PutObjectOptions{
					ContentType:  item.src.ContentType,
					CacheControl: WorkerAssetCacheControl(item.name),
					UserMetadata: map[string]string{"krun-sha256": item.src.Digest},
				}
				_, putErr := w.PutObject(ctx, w.Config.ArtifactStorage.Bucket, item.dstKey, io.LimitReader(obj, item.src.Size), item.src.Size, options)
				_ = obj.Close()
				if putErr != nil {
					errs <- putErr
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	var failures []error
	for err := range errs {
		failures = append(failures, err)
	}
	return errors.Join(failures...)
}

// PutAssetObjectsFromTar streams an uncompressed USTAR assets.tar uploaded by
// the builder one file at a time into pub/ and int/, keeping control-plane RAM
// bounded to a single file instead of the entire site.
func (w *Controller) PutAssetObjectsFromTar(ctx context.Context, b domain.WorkerBuild, a domain.WorkerArtifact, code workerartifact.WorkerCode, tarKey string) error {
	if len(code.AssetFiles) == 0 {
		return nil
	}
	if w.PutObject == nil || w.S3 == nil {
		return errors.New("object storage unavailable")
	}
	prefixes := []string{
		WorkerAssetPrefixKey("pub", b.Organization, b.Worker, a.ArchiveDigest),
		WorkerAssetPrefixKey("int", b.Organization, b.Worker, a.ArchiveDigest),
	}
	if err := w.Service.Store.RegisterAssetObjects(ctx, a.ID, prefixes); err != nil {
		return err
	}
	obj, err := w.S3.GetObject(ctx, w.Config.ArtifactStorage.Bucket, tarKey, objectstore.GetObjectOptions{})
	if err != nil {
		return err
	}
	defer obj.Close()

	tr := tar.NewReader(obj)
	seen := make(map[string]bool, len(code.AssetFiles))
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return errors.New("invalid builder assets tar")
		}
		if h.Format != tar.FormatUSTAR || h.Typeflag != tar.TypeReg || h.Size < 0 {
			return errors.New("unsupported builder asset entry")
		}
		name, ok := strings.CutPrefix(h.Name, "assets/")
		if !ok || seen[name] {
			return errors.New("unexpected or duplicate builder asset entry: " + h.Name)
		}
		meta, declared := code.AssetFiles[name]
		if !declared || h.Size != int64(meta.Size) {
			return errors.New("builder asset metadata mismatch: " + name)
		}
		data, err := io.ReadAll(io.LimitReader(tr, int64(meta.Size)+1))
		if err != nil || len(data) != meta.Size || workerartifact.BytesDigest(data) != meta.Digest {
			return errors.New("builder asset digest mismatch: " + name)
		}
		seen[name] = true
		options := objectstore.PutObjectOptions{
			ContentType:  meta.ContentType,
			CacheControl: WorkerAssetCacheControl(name),
			UserMetadata: map[string]string{"krun-sha256": meta.Digest},
		}
		for _, prefix := range []string{"pub", "int"} {
			key := WorkerAssetObjectKey(prefix, b.Organization, b.Worker, a.ArchiveDigest, name)
			if err := w.PutBytes(ctx, key, data, options); err != nil {
				return err
			}
		}
	}
	if len(seen) != len(code.AssetFiles) {
		return errors.New("builder assets tar missing declared files")
	}
	return nil
}
