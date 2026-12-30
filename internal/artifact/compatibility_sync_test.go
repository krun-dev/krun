package artifact

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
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
		if maxMatch[1] != WorkerMaximumCompatibilityDate {
			t.Errorf("%s max compatibility date = %q, want %q (Go WorkerMaximumCompatibilityDate)", relPath, maxMatch[1], WorkerMaximumCompatibilityDate)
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

	// Pin the ceiling to the engine version without moving the fallback date.
	raw, err := os.ReadFile(filepath.Join(root, "workers", "runtime", "package.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Dependencies map[string]string `json:"dependencies"`
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	version := manifest.Dependencies["workerd"]
	wantPrefix := "1." + strings.ReplaceAll(WorkerMaximumCompatibilityDate, "-", "") + "."
	if !strings.HasPrefix(version, wantPrefix) {
		t.Fatalf("runtime workerd %q does not match compatibility ceiling %s", version, WorkerMaximumCompatibilityDate)
	}

	// Boundary checks on NormalizeWorkerCompatibility
	for _, valid := range []string{WorkerMinimumCompatibilityDate, WorkerDefaultCompatibilityDate, "2026-12-22", WorkerMaximumCompatibilityDate} {
		got, _, err := NormalizeWorkerCompatibility(valid, nil)
		if err != nil || got != valid {
			t.Errorf("NormalizeWorkerCompatibility(%q) = %q, %v; want valid", valid, got, err)
		}
	}
	for _, invalid := range []string{"2021-11-01", "2026-12-26", "2025-02-29", "not-a-date"} {
		if _, _, err := NormalizeWorkerCompatibility(invalid, nil); err == nil {
			t.Errorf("NormalizeWorkerCompatibility(%q) succeeded, want error", invalid)
		}
	}
}

func TestWranglerNavigationFlagsConflict(t *testing.T) {
	if _, _, err := NormalizeWorkerCompatibility(WorkerDefaultCompatibilityDate, []string{"assets_navigation_prefers_asset_serving", "assets_navigation_has_no_effect"}); err == nil {
		t.Fatal("conflicting navigation flags accepted")
	}
}
