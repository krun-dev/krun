package storage

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// TestWorkerTablesCoveredByRetentionScope ensures every table with a worker_id
// column in schema.sql is either cleaned in retainWorkerScopes or explicitly
// documented in the exemption list with its own cleanup mechanism.
func TestWorkerTablesCoveredByRetentionScope(t *testing.T) {
	schemaBytes, err := os.ReadFile("schema.sql")
	if err != nil {
		t.Fatalf("read schema.sql: %v", err)
	}
	scopedBytes, err := os.ReadFile("retention_scoped.go")
	if err != nil {
		t.Fatalf("read retention_scoped.go: %v", err)
	}
	scopedSrc := string(scopedBytes)

	exempt := map[string]string{
		"krun_worker_asset_sessions":  "1h TTL cleaned by RetainExpired",
		"krun_worker_secret_versions": "30d unreferenced retention cleaned by RetainExpired",
		"krun_worker_retained_assets": "cleaned by RetainExpired when expired or environment missing",
		"krun_worker_hostname_routes": "managed hostname route configuration owned by hostname lifecycle",
		"worker_retention_scopes":     "retention work queue itself; deleted when scope finishes",
		"krun_worker_cleanup":         "31d K8s cleanup tombstone cleaned by RetainExpired",
		"worker_runtime_route_dirty":  "runtime route dirty queue drained by publisher",
		"worker_runtime_bindings":     "runtime route projection updated by PublishRuntimeBindings",
		"krun_access_handoffs":        "short-TTL auth handoff cleaned by RetainExpired",
	}

	tableRe := regexp.MustCompile(`(?s)CREATE TABLE IF NOT EXISTS (\w+)\s*\((.*?)\);`)
	workerColRe := regexp.MustCompile(`\bworker_id\b`)

	matches := tableRe.FindAllStringSubmatch(string(schemaBytes), -1)
	if len(matches) == 0 {
		t.Fatal("no CREATE TABLE definitions found in schema.sql")
	}

	foundTables := map[string]bool{}
	for _, m := range matches {
		name, body := m[1], m[2]
		if !workerColRe.MatchString(body) {
			continue
		}
		foundTables[name] = true
		if _, ok := exempt[name]; ok {
			continue
		}
		if !strings.Contains(scopedSrc, name) {
			t.Errorf("table %q has a worker_id column in schema.sql but is missing from retention_scoped.go; add it to retainWorkerScopes or document its cleanup in TestWorkerTablesCoveredByRetentionScope", name)
		}
	}

	for name := range exempt {
		if !foundTables[name] {
			t.Errorf("exempt table %q no longer exists with worker_id in schema.sql; remove stale exemption", name)
		}
	}
}

// TestRetentionSQLGuards prevents regressions of two retention SQL hazards:
//  1. Two-column IN predicates (e.g. "version_id IN (a, b)") inside NOT EXISTS
//     that defeat single-column indexes on large tables.
//  2. Subquery-bounded DELETE statements on expiry-based tables that omit an
//     outer predicate recheck (vulnerable to Read Committed EPQ deleting
//     concurrently renewed rows).
func TestRetentionSQLGuards(t *testing.T) {
	files := []string{"retention.go", "retention_scoped.go"}
	twoColInRe := regexp.MustCompile(`version_id\s+IN\s*\([^)]+,[^)]+\)`)
	expiryDeleteRe := regexp.MustCompile(`(?s)DELETE FROM\s+[a-z_]+(?:\s+[a-z]+)?\s+WHERE\s+[^` + "`" + `]+?\bIN\s*\(\s*SELECT\b[^` + "`" + `]+?expires_at[^` + "`" + `]+?\)`)

	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		src := string(raw)

		if loc := twoColInRe.FindString(src); loc != "" {
			t.Errorf("%s contains multi-column version_id IN predicate (%q); split into separate single-column NOT EXISTS checks", file, loc)
		}

		// Inspect every backtick-quoted SQL literal containing an expiry-based
		// subquery DELETE and verify the outer WHERE rechecks a condition after
		// the closing parenthesis of the subquery.
		sqlLiterals := regexp.MustCompile("`([^`]+)`").FindAllStringSubmatch(src, -1)
		for _, lit := range sqlLiterals {
			q := lit[1]
			if !expiryDeleteRe.MatchString(q) {
				continue
			}
			lastParen := strings.LastIndex(q, ")")
			if lastParen < 0 {
				continue
			}
			// Find the outer WHERE clause after the subquery's closing paren.
			// Valid forms: ") AND expires_at<=now()", ") AND (a.expires_at <= now() ...)"
			subIdx := strings.Index(strings.ToUpper(q), "IN (")
			if subIdx < 0 {
				subIdx = strings.Index(strings.ToUpper(q), "IN(")
			}
			if subIdx < 0 {
				continue
			}
			depth := 0
			subEnd := -1
			for i := subIdx; i < len(q); i++ {
				if q[i] == '(' {
					depth++
				} else if q[i] == ')' {
					depth--
					if depth == 0 {
						subEnd = i
						break
					}
				}
			}
			if subEnd < 0 {
				continue
			}
			tail := strings.TrimSpace(q[subEnd+1:])
			if !strings.HasPrefix(strings.ToUpper(tail), "AND ") {
				t.Errorf("%s contains expiry-based subquery DELETE without outer AND recheck: %q", file, q)
			}
		}
	}
}
