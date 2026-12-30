package control

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/krun-dev/krun/internal/adapters/bucketobjects"
	"github.com/krun-dev/krun/internal/adapters/storagecredentials"
)

type objectDeadlineRecorder struct {
	*httptest.ResponseRecorder
	readDeadline time.Time
}

func (r *objectDeadlineRecorder) SetReadDeadline(deadline time.Time) error {
	r.readDeadline = deadline
	return nil
}

func TestCloudflareObjectCommands(t *testing.T) {
	s, _, _ := cfTestServer(t)
	enableTestObjectStorage(t, s)
	var mu sync.Mutex
	var stored string
	var putPeers []string
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if !strings.HasSuffix(r.URL.Path, "/nested/file.txt") || !strings.Contains(r.URL.Path, "/buckets/") {
			t.Error("unexpected storage key")
		}
		if r.Header.Get("Cookie") != "" || strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			t.Error("unexpected credentials")
		}
		switch r.Method {
		case "PUT":
			if r.Header.Get("X-Amz-Meta-Krun-V1") == "" || r.URL.Query().Get("X-Amz-Signature") == "" {
				t.Error("missing signed metadata")
			}
			raw, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
			}
			putPeers = append(putPeers, r.RemoteAddr)
			stored = string(raw)
			_, _ = io.WriteString(w, "ack")
		case "GET":
			_, _ = io.WriteString(w, stored)
		case "DELETE":
			stored = ""
			w.WriteHeader(204)
		}
	}))
	defer backend.Close()
	cfg := s.Config.Workers.ObjectStorage
	cfg.Stores[0].Endpoint = backend.URL
	registry, err := storagecredentials.NewRegistry(cfg)
	if err != nil {
		t.Fatal(err)
	}
	s.bucketObjects = bucketobjects.New(cfg, registry)
	const token = "krun_cli_admin"
	base := cfPrefix + "/accounts/" + workerTestWS + "/r2/buckets"
	if out := request(s, "POST", base, token, `{"name":"images"}`); out.Code != 200 {
		t.Fatal(out.Body.String())
	}
	path := base + "/images/objects/nested/file.txt"
	put := func(actor string) *objectDeadlineRecorder {
		req := httptest.NewRequest(http.MethodPut, path, strings.NewReader("hello"))
		req.Header.Set("Authorization", "Bearer "+actor)
		out := &objectDeadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
		s.ServeHTTP(out, req)
		return out
	}
	if out := put("krun_cli_viewer"); out.Code != 403 || !out.readDeadline.IsZero() {
		t.Fatal(out.Code, out.readDeadline)
	}
	if out := put(token); out.Code != 200 || time.Until(out.readDeadline) < time.Minute || time.Until(out.readDeadline) > 150*time.Second {
		t.Fatal(out.Code, out.readDeadline, out.Body.String())
	}
	if out := put(token); out.Code != 200 {
		t.Fatal(out.Code)
	}
	mu.Lock()
	reused := len(putPeers) == 2 && putPeers[0] == putPeers[1]
	mu.Unlock()
	if !reused {
		t.Error("consecutive uploads did not reuse the storage connection")
	}
	out := request(s, "GET", path, token, "")
	if out.Code != 302 || !strings.HasPrefix(out.Header().Get("Location"), backend.URL+"/") {
		t.Fatal(out.Code)
	}
	for key, want := range map[string]string{"Cache-Control": "no-store", "Referrer-Policy": "no-referrer"} {
		if values := out.Header().Values(key); len(values) != 1 || values[0] != want {
			t.Errorf("%s: %v", key, values)
		}
	}
	if out := request(s, "DELETE", path, token, ""); out.Code != 200 {
		t.Fatal(out.Code, out.Body.String())
	}
	t.Run("original Wrangler", func(t *testing.T) {
		wrangler, err := filepath.Abs("../../workers/builder/node_modules/.bin/wrangler")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = os.Stat(wrangler); err != nil {
			t.Skip("install builder dependencies")
		}
		server := httptest.NewServer(s)
		defer server.Close()
		dir := t.TempDir()
		if err = os.WriteFile(filepath.Join(dir, "in.txt"), []byte("roundtrip"), 0600); err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{{"put", "--file=in.txt", "--content-type=text/plain"}, {"get", "--file=out.txt"}, {"delete"}} {
			ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
			cmd := exec.CommandContext(ctx, wrangler, append([]string{"r2", "object", args[0], "images/nested/file.txt", "--remote"}, args[1:]...)...)
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "CI=true", "WRANGLER_SEND_METRICS=false", "CLOUDFLARE_ACCOUNT_ID="+workerTestWS, "CLOUDFLARE_API_BASE_URL="+server.URL+cfPrefix, "CLOUDFLARE_API_TOKEN="+token)
			output, e := cmd.CombinedOutput()
			cancel()
			if e != nil {
				t.Fatalf("%s: %s", args[0], output)
			}
		}
		raw, err := os.ReadFile(filepath.Join(dir, "out.txt"))
		mu.Lock()
		defer mu.Unlock()
		if err != nil || string(raw) != "roundtrip" || stored != "" {
			t.Fatalf("round trip failed: %v", err)
		}
	})
}
