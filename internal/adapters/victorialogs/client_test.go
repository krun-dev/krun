package victorialogs

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"
)

func TestQueryParsesNDJSONAndStopsOnEOF(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/select/logsql/query" || r.Method != http.MethodPost {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		if err := r.ParseForm(); err != nil {
			t.Fatal(err)
		}
		if r.FormValue("query") != "level:error" {
			t.Errorf("unexpected query %q", r.FormValue("query"))
		}
		_, _ = io.WriteString(w, "{\"_msg\":\"a\"}\n\n{\"_msg\":\"b\"}\n{\"_msg\":\"c\"}\n")
	}))
	defer server.Close()

	var got []string
	err := Query(context.Background(), server.URL, url.Values{"query": {"level:error"}}, time.Second, 4096, func(line []byte) error {
		got = append(got, string(line))
		if len(got) == 2 {
			return io.EOF
		}
		return nil
	})
	if err != nil {
		t.Fatalf("Query returned error: %v", err)
	}
	if len(got) != 2 || got[0] != `{"_msg":"a"}` || got[1] != `{"_msg":"b"}` {
		t.Fatalf("unexpected lines: %v", got)
	}
}

func TestQueryRejectsNon200(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer server.Close()

	err := Query(context.Background(), server.URL, url.Values{"query": {"x"}}, time.Second, 0, func([]byte) error {
		return nil
	})
	if err != ErrRejected {
		t.Fatalf("expected ErrRejected, got %v", err)
	}
}
