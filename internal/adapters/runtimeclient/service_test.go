package runtimeclient

import (
	"net/http"
	"testing"

	"github.com/krun-dev/krun/internal/config"
)

type serviceCheck func(*http.Request) (*http.Response, error)

func (check serviceCheck) Do(r *http.Request) (*http.Response, error) { return check(r) }

func TestServiceCallRemovesAccessCredentials(t *testing.T) {
	headers := http.Header{}
	for _, name := range []string{"Cf-Access-Client-Id", "Cf-Access-Client-Secret", "Cf-Access-Other", "X-Krun-Access-Sub", "X-Krun-Access-Private"} {
		headers.Set(name, "spoof")
	}
	headers.Add("Cookie", "theme=dark; CF_Authorization=credential")
	headers.Add("Cookie", "__Host-krun_access_state=state; lang=en")
	check := serviceCheck(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/service-invoke-named" || r.Header.Get("X-Krun-Service-Entrypoint") != "Named" {
			t.Fatal("named entrypoint missing")
		}
		for k := range headers {
			if k != "Cookie" && r.Header.Get(k) != "" {
				t.Errorf("leaked %s", k)
			}
		}
		if r.Header.Get("Cookie") != "theme=dark; lang=en" {
			t.Error("wrong cookie filtering")
		}
		return &http.Response{StatusCode: 200}, nil
	})
	_, err := CallService(t.Context(), check, config.WorkerRuntimePool{}, "127.0.0.1", "app.test", "", "Named", "https://app.test/", "GET", headers, nil)
	if err != nil {
		t.Fatal(err)
	}
}
