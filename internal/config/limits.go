package config

import "fmt"

const (
	DefaultAssetFileMaxBytes         int64 = 25 << 20  // 25 MiB (aligned with Cloudflare Pages / Workers Static Assets)
	DefaultAssetsTotalMaxBytes       int64 = 256 << 20 // 256 MiB safe default; 0 means unlimited
	DefaultAssetsFilesMax            int   = 20000     // 20,000 files per version (aligned with Cloudflare Free)
	DefaultAssetUploadBucketMaxBytes int64 = 25 << 20  // 25 MiB raw bytes per upload bucket
	DefaultAssetCacheFileMaxBytes    int64 = 2 << 20   // 2 MiB; larger files stream directly from object storage
	DefaultLocalUploadMaxBytes       int64 = 256 << 20 // 256 MiB for local static project uploads

	maxConfigurableAssetFileBytes  int64 = 1 << 30 // 1 GiB upper bound
	maxConfigurableAssetsFiles     int   = 100000  // 100,000 files (aligned with Cloudflare Paid)
	assetUploadMultipartOverhead   int64 = 4 << 20 // 4 MiB framing headroom for multipart headers/boundaries
)

// WorkerLimitsConfig configures static-asset and upload size limits.
// Every field is optional; omitted fields fall back to Cloudflare-aligned defaults.
// AssetsTotalMaxBytes uses a pointer so an explicit 0 disables the per-version total byte cap.
type WorkerLimitsConfig struct {
	AssetFileMaxBytes         int64  `json:"asset_file_max_bytes,omitempty"`
	AssetsTotalMaxBytes       *int64 `json:"assets_total_max_bytes,omitempty"`
	AssetsFilesMax            int    `json:"assets_files_max,omitempty"`
	AssetUploadBucketMaxBytes int64  `json:"asset_upload_bucket_max_bytes,omitempty"`
	AssetCacheFileMaxBytes    int64  `json:"asset_cache_file_max_bytes,omitempty"`
	LocalUploadMaxBytes       int64  `json:"local_upload_max_bytes,omitempty"`
}

// EffectiveWorkerLimits holds resolved, validated limits with all defaults applied.
// AssetsTotalMaxBytes == 0 means no per-version total byte limit is enforced.
type EffectiveWorkerLimits struct {
	AssetFileMaxBytes         int64
	AssetsTotalMaxBytes       int64
	AssetsFilesMax            int
	AssetUploadBucketMaxBytes int64
	AssetCacheFileMaxBytes    int64
	LocalUploadMaxBytes       int64
}

func DefaultWorkerLimits() EffectiveWorkerLimits {
	return EffectiveWorkerLimits{
		AssetFileMaxBytes:         DefaultAssetFileMaxBytes,
		AssetsTotalMaxBytes:       DefaultAssetsTotalMaxBytes,
		AssetsFilesMax:            DefaultAssetsFilesMax,
		AssetUploadBucketMaxBytes: DefaultAssetUploadBucketMaxBytes,
		AssetCacheFileMaxBytes:    DefaultAssetCacheFileMaxBytes,
		LocalUploadMaxBytes:       DefaultLocalUploadMaxBytes,
	}
}

func (c *WorkersConfig) EffectiveLimits() EffectiveWorkerLimits {
	if c == nil {
		return DefaultWorkerLimits()
	}
	return c.Limits.Effective()
}

func (l WorkerLimitsConfig) Effective() EffectiveWorkerLimits {
	out := DefaultWorkerLimits()
	if l.AssetFileMaxBytes > 0 {
		out.AssetFileMaxBytes = l.AssetFileMaxBytes
	}
	if l.AssetsTotalMaxBytes != nil {
		out.AssetsTotalMaxBytes = *l.AssetsTotalMaxBytes
	}
	if l.AssetsFilesMax > 0 {
		out.AssetsFilesMax = l.AssetsFilesMax
	}
	if l.AssetUploadBucketMaxBytes > 0 {
		out.AssetUploadBucketMaxBytes = l.AssetUploadBucketMaxBytes
	} else if out.AssetUploadBucketMaxBytes < out.AssetFileMaxBytes {
		out.AssetUploadBucketMaxBytes = out.AssetFileMaxBytes
	}
	if l.AssetCacheFileMaxBytes > 0 {
		out.AssetCacheFileMaxBytes = l.AssetCacheFileMaxBytes
	}
	if l.LocalUploadMaxBytes > 0 {
		out.LocalUploadMaxBytes = l.LocalUploadMaxBytes
	} else if out.AssetsTotalMaxBytes > out.LocalUploadMaxBytes {
		out.LocalUploadMaxBytes = out.AssetsTotalMaxBytes
	}
	return out
}

// AssetUploadRequestMaxBytes returns the HTTP body limit for one Wrangler
// asset-upload bucket request, accounting for base64 expansion (4/3) and
// multipart framing overhead.
func (l EffectiveWorkerLimits) AssetUploadRequestMaxBytes() int64 {
	rawMax := l.AssetUploadBucketMaxBytes
	if l.AssetFileMaxBytes > rawMax {
		rawMax = l.AssetFileMaxBytes
	}
	encoded := ((rawMax + 2) / 3) * 4
	return encoded + assetUploadMultipartOverhead
}

// LocalUploadRequestMaxBytes returns the HTTP body limit for one local-build
// upload request, accounting for multipart framing overhead.
func (l EffectiveWorkerLimits) LocalUploadRequestMaxBytes() int64 {
	return l.LocalUploadMaxBytes + assetUploadMultipartOverhead
}

func (l *WorkerLimitsConfig) validate() error {
	if l.AssetFileMaxBytes < 0 || l.AssetFileMaxBytes > maxConfigurableAssetFileBytes {
		return fmt.Errorf("workers.limits.asset_file_max_bytes must be between 0 and %d", maxConfigurableAssetFileBytes)
	}
	if l.AssetsTotalMaxBytes != nil && *l.AssetsTotalMaxBytes < 0 {
		return fmt.Errorf("workers.limits.assets_total_max_bytes must be non-negative")
	}
	if l.AssetsFilesMax < 0 || l.AssetsFilesMax > maxConfigurableAssetsFiles {
		return fmt.Errorf("workers.limits.assets_files_max must be between 0 and %d", maxConfigurableAssetsFiles)
	}
	if l.AssetUploadBucketMaxBytes < 0 || l.AssetUploadBucketMaxBytes > maxConfigurableAssetFileBytes {
		return fmt.Errorf("workers.limits.asset_upload_bucket_max_bytes must be between 0 and %d", maxConfigurableAssetFileBytes)
	}
	if l.AssetCacheFileMaxBytes < 0 || l.AssetCacheFileMaxBytes > maxConfigurableAssetFileBytes {
		return fmt.Errorf("workers.limits.asset_cache_file_max_bytes must be between 0 and %d", maxConfigurableAssetFileBytes)
	}
	if l.LocalUploadMaxBytes < 0 {
		return fmt.Errorf("workers.limits.local_upload_max_bytes must be non-negative")
	}
	eff := l.Effective()
	if l.AssetUploadBucketMaxBytes > 0 && eff.AssetUploadBucketMaxBytes < eff.AssetFileMaxBytes {
		return fmt.Errorf("workers.limits.asset_upload_bucket_max_bytes must be at least asset_file_max_bytes")
	}
	if eff.AssetsTotalMaxBytes > 0 && eff.AssetsTotalMaxBytes < eff.AssetFileMaxBytes {
		return fmt.Errorf("workers.limits.assets_total_max_bytes must be 0 or at least asset_file_max_bytes")
	}
	return nil
}
