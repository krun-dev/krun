package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkerLimitsDefaultsAndValidation(t *testing.T) {
	def := DefaultWorkerLimits()
	if def.AssetFileMaxBytes != 25<<20 || def.AssetsTotalMaxBytes != 256<<20 || def.AssetsFilesMax != 20000 || def.AssetUploadBucketMaxBytes != 25<<20 || def.AssetCacheFileMaxBytes != 2<<20 || def.LocalUploadMaxBytes != 256<<20 {
		t.Fatalf("unexpected default worker limits: %+v", def)
	}

	var zero int64 = 0
	unlimited := WorkerLimitsConfig{AssetsTotalMaxBytes: &zero}
	if err := unlimited.validate(); err != nil {
		t.Fatalf("unlimited total bytes should validate: %v", err)
	}
	if got := unlimited.Effective().AssetsTotalMaxBytes; got != 0 {
		t.Fatalf("expected 0 (unlimited), got %d", got)
	}

	custom := WorkerLimitsConfig{AssetFileMaxBytes: 50 << 20}
	if err := custom.validate(); err != nil {
		t.Fatalf("custom 50 MiB single file should validate: %v", err)
	}
	if got := custom.Effective().AssetUploadBucketMaxBytes; got != 50<<20 {
		t.Fatalf("bucket max should auto-scale to single file max (50 MiB), got %d", got)
	}
	if got := custom.Effective().AssetUploadRequestMaxBytes(); got <= 66<<20 {
		t.Fatalf("request max should cover base64 expansion of 50 MiB, got %d", got)
	}

	var small int64 = 10 << 20
	for _, tc := range []struct {
		name string
		cfg  WorkerLimitsConfig
	}{
		{"negative file max", WorkerLimitsConfig{AssetFileMaxBytes: -1}},
		{"negative total max", WorkerLimitsConfig{AssetsTotalMaxBytes: &[]int64{-1}[0]}},
		{"total smaller than file", WorkerLimitsConfig{AssetFileMaxBytes: 25 << 20, AssetsTotalMaxBytes: &small}},
		{"bucket smaller than file", WorkerLimitsConfig{AssetFileMaxBytes: 25 << 20, AssetUploadBucketMaxBytes: 10 << 20}},
		{"excess files max", WorkerLimitsConfig{AssetsFilesMax: 100001}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.cfg.validate(); err == nil {
				t.Fatalf("expected validation error for %s", tc.name)
			}
		})
	}
}

func TestExampleConfigUncommentedLimits(t *testing.T) {
	setExampleCredentials(t)
	t.Setenv("KRUN_DATABASE_URL", "postgres://fixture/krun_test")
	raw, err := os.ReadFile(filepath.Join("..", "..", "config", "example.yaml"))
	if err != nil {
		t.Fatalf("read example.yaml: %v", err)
	}
	text := string(raw)
	for _, line := range []string{
		"  # limits:",
		"  #   asset_file_max_bytes: 26214400          # 单静态文件上限（25 MiB）",
		"  #   assets_total_max_bytes: 268435456       # 单版本静态资产总上限（256 MiB；0 为不限）",
		"  #   assets_files_max: 20000                 # 单版本静态文件总数上限（最高 100000）",
		"  #   asset_upload_bucket_max_bytes: 26214400 # Wrangler 单次分桶原始字节上限（25 MiB）",
		"  #   asset_cache_file_max_bytes: 2097152     # Runtime 进内存 LRU 的单文件阈值（2 MiB；超过流式透传）",
		"  #   local_upload_max_bytes: 268435456       # 本地上传总上限（256 MiB）",
	} {
		uncommented := strings.Replace(line, "  # ", "  ", 1)
		if !strings.Contains(text, line) {
			t.Fatalf("missing expected commented limit line in config/example.yaml: %q", line)
		}
		text = strings.Replace(text, line, uncommented, 1)
	}
	tmp := filepath.Join(t.TempDir(), "example-limits.yaml")
	if err := os.WriteFile(tmp, []byte(text), 0o600); err != nil {
		t.Fatalf("write temp config: %v", err)
	}
	cfg, err := LoadConfig(tmp)
	if err != nil {
		t.Fatalf("LoadConfig with uncommented workers.limits failed: %v", err)
	}
	eff := cfg.Workers.EffectiveLimits()
	if eff.AssetFileMaxBytes != 25<<20 || eff.AssetsTotalMaxBytes != 256<<20 || eff.AssetsFilesMax != 20000 {
		t.Fatalf("unexpected loaded limits: %+v", eff)
	}
}
