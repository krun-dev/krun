package artifact_test

import (
	"strings"
	"testing"

	"github.com/krun-dev/krun/internal/artifact"
)

func TestValidateWranglerPackageConfig(t *testing.T) {
	cases := []struct {
		name    string
		files   map[string]string
		wantErr string
	}{
		{
			name:  "no package json",
			files: map[string]string{"wrangler.jsonc": `{}`},
		},
		{
			name: "dependencies without lockfile allowed for fallback",
			files: map[string]string{
				"package.json": `{"name":"demo","dependencies":{"hono":"^4.0.0"}}`,
			},
		},
		{
			name: "build script without lockfile with supported packageManager",
			files: map[string]string{
				"package.json": `{"name":"demo","packageManager":"pnpm@10.0.0","scripts":{"build":"vite build"}}`,
			},
		},
		{
			name: "valid npm v3 lockfile",
			files: map[string]string{
				"package.json":      `{"name":"demo","packageManager":"npm@11.0.0"}`,
				"package-lock.json": `{"lockfileVersion":3,"packages":{}}`,
			},
		},
		{
			name: "invalid package json",
			files: map[string]string{
				"package.json": `{invalid`,
			},
			wantErr: "package.json is not valid JSON",
		},
		{
			name: "multiple lockfiles rejected",
			files: map[string]string{
				"package.json":      `{"name":"demo"}`,
				"package-lock.json": `{"lockfileVersion":3}`,
				"pnpm-lock.yaml":    `lockfileVersion: 9`,
			},
			wantErr: "Exactly one package-manager lockfile is allowed",
		},
		{
			name: "both bun lockfiles rejected",
			files: map[string]string{
				"package.json": `{"name":"demo"}`,
				"bun.lock":     `{}`,
				"bun.lockb":    `binary`,
			},
			wantErr: "Only one Bun lockfile is allowed",
		},
		{
			name: "mismatched packageManager rejected",
			files: map[string]string{
				"package.json":      `{"name":"demo","packageManager":"pnpm@10.0.0"}`,
				"package-lock.json": `{"lockfileVersion":3}`,
			},
			wantErr: "packageManager does not match package-lock.json",
		},
		{
			name: "unsupported packageManager rejected",
			files: map[string]string{
				"package.json": `{"name":"demo","packageManager":"deno@2.0.0"}`,
			},
			wantErr: "Unsupported packageManager: deno",
		},
		{
			name: "npm v1 lockfile rejected",
			files: map[string]string{
				"package.json":      `{"name":"demo"}`,
				"package-lock.json": `{"lockfileVersion":1}`,
			},
			wantErr: "Cloudflare Worker projects require package-lock.json v2 or v3",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := artifact.ValidateWranglerPackageConfig(tc.files)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected error containing %q, got %v", tc.wantErr, err)
			}
		})
	}
}
