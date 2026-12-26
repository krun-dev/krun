package artifact

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// TestCompatibilityDateBoundsStayInSyncAcrossLanguages verifies that Go,
// workers/builder, and workers/runtime enforce identical minimum and maximum
// Cloudflare Workers compatibility dates so upgrading workerd cannot drift.
func TestCompatibilityDateBoundsStayInSyncAcrossLanguages(t *testing.T) {
	root := filepath.Join("..", "..")

	checkConstPair := func(relPath string, minRe, maxRe *regexp.Regexp) {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(root, relPath))
		if err != nil {
			t.Fatalf("read %s: %v", relPath, err)
		}
		src := string(raw)
		minMatch := minRe.FindStringSubmatch(src)
		maxMatch := maxRe.FindStringSubmatch(src)
		if len(minMatch) < 2 || len(maxMatch) < 2 {
			t.Fatalf("%s is missing expected compatibility date bounds", relPath)
		}
		if minMatch[1] != WorkerMinimumCompatibilityDate {
			t.Errorf("%s min compatibility date = %q, want %q (Go WorkerMinimumCompatibilityDate)", relPath, minMatch[1], WorkerMinimumCompatibilityDate)
		}
		if maxMatch[1] != WorkerDefaultCompatibilityDate {
			t.Errorf("%s max compatibility date = %q, want %q (Go WorkerDefaultCompatibilityDate)", relPath, maxMatch[1], WorkerDefaultCompatibilityDate)
		}
	}

	// Builder shared module
	checkConstPair(
		filepath.Join("workers", "builder", "compatibility.mjs"),
		regexp.MustCompile(`COMPATIBILITY_DATE_MIN\s*=\s*["'](\d{4}-\d{2}-\d{2})["']`),
		regexp.MustCompile(`COMPATIBILITY_DATE_MAX\s*=\s*["'](\d{4}-\d{2}-\d{2})["']`),
	)

	// Runtime manifest validator (supports both extracted manifest.js and entry.js)
	manifestPath := filepath.Join(root, "workers", "runtime", "manifest.js")
	if _, err := os.Stat(manifestPath); err == nil {
		checkConstPair(
			filepath.Join("workers", "runtime", "manifest.js"),
			regexp.MustCompile(`COMPATIBILITY_DATE_MIN\s*=\s*["'](\d{4}-\d{2}-\d{2})["']`),
			regexp.MustCompile(`COMPATIBILITY_DATE_MAX\s*=\s*["'](\d{4}-\d{2}-\d{2})["']`),
		)
	} else {
		checkConstPair(
			filepath.Join("workers", "runtime", "entry.js"),
			regexp.MustCompile(`manifest\.compatibility_date\s*<\s*["'](\d{4}-\d{2}-\d{2})["']`),
			regexp.MustCompile(`manifest\.compatibility_date\s*>\s*["'](\d{4}-\d{2}-\d{2})["']`),
		)
	}

	// Boundary checks on NormalizeWorkerCompatibility
	for _, valid := range []string{WorkerMinimumCompatibilityDate, WorkerDefaultCompatibilityDate} {
		got, _, err := NormalizeWorkerCompatibility(valid, nil)
		if err != nil || got != valid {
			t.Errorf("NormalizeWorkerCompatibility(%q) = %q, %v; want valid", valid, got, err)
		}
	}
	for _, invalid := range []string{"2021-11-01", "2026-09-29", "2025-02-29", "not-a-date"} {
		if _, _, err := NormalizeWorkerCompatibility(invalid, nil); err == nil {
			t.Errorf("NormalizeWorkerCompatibility(%q) succeeded, want error", invalid)
		}
	}
}
