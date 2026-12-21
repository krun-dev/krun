package gitrepository

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	appconfig "github.com/krun-dev/krun/internal/config"
	"github.com/krun-dev/krun/internal/domain"
)

func TestGitHubProxyListAndFetch(t *testing.T) {
	var calls atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect || r.Host != "github.com:443" || r.Header.Get("Authorization") != "" {
			t.Error("unexpected Git proxy request")
		}
		calls.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer proxy.Close()
	p := appconfig.WorkerRepositoryProvider{Type: "github", BaseURL: "https://github.com", GitHubProxyURL: proxy.URL}
	c := Client{Config: &appconfig.Config{}}
	src := domain.WorkerRepositorySource{Repository: "team/demo", Ref: "main"}
	_, err := c.ResolveRepositoryCommit(context.Background(), p, src, "fixture")
	if err == nil || calls.Load() != 1 {
		t.Fatalf("list CONNECT count=%d err=%v", calls.Load(), err)
	}
	_, _, err = CloneRepository(context.Background(), p, src.Repository, "fixture", strings.Repeat("a", 40), src.Ref, t.TempDir())
	if err == nil || calls.Load() != 2 {
		t.Fatalf("fetch CONNECT count=%d err=%v", calls.Load(), err)
	}
	if RepositoryCloneURL(p, src.Repository) != "https://github.com/team/demo.git" {
		t.Fatal("public URL changed")
	}
	for _, direct := range []appconfig.WorkerRepositoryProvider{
		{Type: "github", BaseURL: "https://github.com"},
		{Type: "gitlab", BaseURL: "https://gitlab.com"},
	} {
		remote, options := repositoryRemote(direct, src.Repository)
		if options.URL != "" || remote.URLs[0] != RepositoryCloneURL(direct, src.Repository) {
			t.Fatalf("unexpected Git proxy for %s", direct.Type)
		}
	}
}
