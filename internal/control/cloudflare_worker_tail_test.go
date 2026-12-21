package control

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func configureWorkerTail(s *Server, backendURL string) {
	s.Config.Workers.WorkerLogQueryURL = backendURL
	s.Config.Workers.SecretsActiveKey = "v1"
	s.Config.Workers.SecretsKeys = map[string]string{
		"v1": base64.StdEncoding.EncodeToString([]byte("test-only-worker-tail-key-123456")),
	}
}

func TestCloudflareWorkerTail(t *testing.T) {
	s, _, _ := workerTestServer(t)
	closed := make(chan struct{})
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := `component:="worker-business" AND organization:="` + workerTestWS + `" AND worker:="svc-a" AND environment:="production"`
		if r.Method != http.MethodPost || r.URL.Path != "/select/logsql/tail" || !strings.HasPrefix(r.FormValue("query"), start) {
			t.Errorf("unexpected VictoriaLogs request: %s %s %v", r.Method, r.URL, r.Form)
		}
		fmt.Fprintln(w, `{"_time":"2026-01-01T00:10:00Z","_msg":"boom","level":"error","version":"rel-1","stack":"Error: boom"}`)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		close(closed)
	}))
	defer backend.Close()
	configureWorkerTail(s, backend.URL)
	server := httptest.NewServer(s)
	defer server.Close()
	s.Config.PublicURL = server.URL

	path := cfPrefix + "/accounts/" + workerTestWS + "/workers/scripts/svc-a/tails"
	body := `{"filters":[]}`
	for _, tc := range []struct {
		path, token, body string
		status            int
	}{
		{path, "", body, 401},
		{strings.Replace(path, workerTestWS, "org-b", 1), "krun_cli_viewer", body, 404},
		{path, "krun_cli_viewer", `{"filters":[{"search":"boom"}]}`, 422},
	} {
		response := request(s, http.MethodPost, tc.path, tc.token, tc.body)
		if response.Code != tc.status {
			t.Fatal(response.Code, response.Body.String())
		}
	}

	create := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	create.Header.Set("Authorization", "Bearer krun_cli_viewer")
	create.Header.Set("Content-Type", "text/plain;charset=UTF-8")
	response := httptest.NewRecorder()
	s.ServeHTTP(response, create)
	var tail struct {
		Result struct{ ID, URL string }
	}
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &tail) != nil || tail.Result.ID == "" {
		t.Fatal(response.Code, response.Body.String())
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	invalid := strings.Replace(tail.Result.URL, tail.Result.ID, "other-tail", 1)
	conn, rejected, err := websocket.Dial(ctx, invalid, &websocket.DialOptions{Subprotocols: []string{"trace-v1"}})
	if err == nil || rejected == nil || rejected.StatusCode != 403 {
		if conn != nil {
			conn.CloseNow()
		}
		t.Fatalf("modified tail URL: %v %v", rejected, err)
	}

	conn, upgrade, err := websocket.Dial(ctx, tail.Result.URL, &websocket.DialOptions{Subprotocols: []string{"trace-v1"}})
	if err != nil {
		t.Fatalf("open tail: %v (%v)", err, upgrade)
	}
	defer conn.CloseNow()
	var event struct {
		ScriptName string
		Logs       []struct {
			Level   string
			Message []string
		}
	}
	if err := wsjson.Read(ctx, conn, &event); err != nil {
		t.Fatal(err)
	}
	if event.ScriptName != "svc-a" || len(event.Logs) != 1 || event.Logs[0].Level != "error" ||
		len(event.Logs[0].Message) != 1 || event.Logs[0].Message[0] != "boom\nError: boom" {
		t.Fatalf("unexpected Wrangler event: %+v", event)
	}

	response = request(s, http.MethodDelete, path+"/"+tail.Result.ID, "krun_cli_viewer", "")
	if response.Code != 200 {
		t.Fatal(response.Code, response.Body.String())
	}
	select {
	case <-closed:
	case <-ctx.Done():
		t.Fatal("deleting the tail must stop the VictoriaLogs request")
	}
}
