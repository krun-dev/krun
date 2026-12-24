//go:build accessbrowser

package control

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/krun-dev/krun/internal/securetoken"
	"golang.org/x/oauth2"
)

// Exercise the native form in a browser. An HTTP client that sets Origin itself
// cannot detect a Referrer-Policy that suppresses the browser's Origin.
func TestAccessApprovalBrowser(t *testing.T) {
	if os.Getenv("KRUN_TEST_POSTGRES_URL") == "" {
		t.Fatal("set KRUN_TEST_POSTGRES_URL to a dedicated test database")
	}
	v := newVisitorFixture(t)
	center := httptest.NewTLSServer(v.server)
	defer center.Close()
	v.server.Config.Access.PublicURL = center.URL

	// Keep callback verification in Go so test output never needs the grant.
	type grant struct{ state, code string }
	grants := make(chan grant, 2)
	callback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/callback" || r.URL.Query().Get("code") == "" || r.URL.Query().Get("state") == "" {
			http.Error(w, "missing CLI callback", http.StatusBadRequest)
			return
		}
		select {
		case grants <- grant{r.URL.Query().Get("state"), r.URL.Query().Get("code")}:
			w.WriteHeader(http.StatusOK)
		default:
			t.Error("unexpected extra callback")
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer callback.Close()

	verifiers := make(map[string]string)
	var starts []string
	for range 2 {
		state := securetoken.Random()
		verifiers[state] = securetoken.Random()
		start := v.internal("start", accessRuntimeRequest{
			RedirectPath: "/",
			CLICallback:  callback.URL + "/callback",
			CLIState:     state,
			Challenge:    oauth2.S256ChallengeFromVerifier(verifiers[state]),
		}, http.StatusOK)
		starts = append(starts, start["location"].(string))
	}

	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "../../tests/ui/access-approval.mjs")
	input, err := json.Marshal(starts)
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stdin = bytes.NewReader(input)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("browser approval: %v\n%s", err, out)
	}
	for range starts {
		select {
		case received := <-grants:
			verifier, ok := verifiers[received.state]
			if !ok {
				t.Fatal("unknown or repeated callback state")
			}
			delete(verifiers, received.state)
			v.internal("exchange", accessRuntimeRequest{Code: received.code, Verifier: verifier}, http.StatusOK)
		default:
			t.Fatal("missing CLI callback")
		}
	}
}
