package control

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	appconfig "github.com/krun-dev/krun/internal/config"
)

func TestConsoleDocsOrigin(t *testing.T) {
	const public = "https://console.example.com:8443"
	const internal = "https://internal.example.com"
	const guide = "{{KRUN_ORIGIN}}/docs/agent/start.md.txt"
	const markdown = "\uFEFF# Example\n" + guide + "\n" + "${KRUN_ORIGIN}\n"
	const html = `<pre>` + guide + `</pre><button data-code="` + guide + `"></button>`
	root := t.TempDir()
	for name, body := range map[string]string{
		"docs/index.html":      html,
		"docs/example.html":    html,
		"docs/example":         html,
		"docs/example.md":      markdown,
		"docs/example.md.txt":  markdown,
		"docs/llms-full.txt":   markdown,
		"docs/docs-enhance.js": guide,
		"docs/robots.txt":      guide,
		"other.md.txt":         guide,
	} {
		filename := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(filename), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filename, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	s := &Server{Config: appconfig.Config{
		StaticDir: root, PublicURL: public,
		DomainRedirect: &appconfig.DomainRedirect{TargetURL: internal + "/"},
	}}
	s.routes()
	s.initRedirectServer()

	for _, tc := range []struct{ host, path, template, origin string }{
		{public, "/docs/", html, public},
		{public, "/docs/example.html", html, public},
		{internal, "/docs/example", html, internal},
		{internal, "/docs/example.md", markdown, internal},
		{internal, "/docs/example.md.txt", markdown, internal},
		{public, "/docs/llms-full.txt", markdown, public},
		{"https://untrusted.example.com", "/docs/example.md.txt", markdown, public},
		{public, "/docs/docs-enhance.js", guide, "{{KRUN_ORIGIN}}"},
		{public, "/docs/robots.txt", guide, "{{KRUN_ORIGIN}}"},
		{public, "/other.md.txt", guide, "{{KRUN_ORIGIN}}"},
	} {
		t.Run(tc.host+tc.path, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, tc.host+tc.path, nil)
			r.Header.Set("X-Forwarded-Host", "untrusted.example.com")
			w := httptest.NewRecorder()
			s.ServeHTTP(w, r)
			want := strings.ReplaceAll(tc.template, "{{KRUN_ORIGIN}}", tc.origin)
			if w.Code != http.StatusOK || w.Body.String() != want || w.Header().Get("Content-Length") != strconv.Itoa(len(want)) {
				t.Fatalf("got %d %q (length %s), want %q", w.Code, w.Body.String(), w.Header().Get("Content-Length"), want)
			}
		})
	}

	t.Run("range uses rendered offsets", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodGet, public+"/docs/example.md.txt", nil)
		offset := len("\uFEFF# Example\n" + public)
		r.Header.Set("Range", "bytes="+strconv.Itoa(offset)+"-")
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != http.StatusPartialContent || w.Body.String() != "/docs/agent/start.md.txt\n${KRUN_ORIGIN}\n" {
			t.Fatalf("got %d %q", w.Code, w.Body.String())
		}
	})
}

func TestCommunityImageOnlyOnDocs(t *testing.T) {
	const image = "https://images.example.org/embed/group.jpg"
	root := t.TempDir()
	dir := filepath.Join(root, "docs", "internal-docs")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{
		"docs/internal-docs/community.json": `{"image":"` + image + `"}`,
		"docs/index.html":                   "documentation",
		"index.html":                        "console",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	s := &Server{Config: appconfig.Config{StaticDir: root, PublicURL: "https://example.org"}}
	s.routes()
	for _, path := range []string{"/docs/", "/", "/api/missing"} {
		w := httptest.NewRecorder()
		s.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		want := s.consoleContentSecurityPolicy()
		if path == "/docs/" {
			want = strings.Replace(want, "img-src 'self' data:;", "img-src 'self' data: "+image+";", 1)
		}
		if got := w.Header().Get("Content-Security-Policy"); got != want {
			t.Errorf("%s policy = %q, want %q", path, got, want)
		}
	}
	for _, bad := range []string{"http://example.org/q.png", "https://*.example.org/q.png", image + "; script-src *", "https://example.org/"} {
		if docsImageURL.MatchString(bad) {
			t.Errorf("accepted invalid source %q", bad)
		}
	}
}
