package cli

import (
	"errors"
	"net/http"
	"time"

	"github.com/krun-dev/krun/internal/adapters/upstream"
)

func refuseRedirect(message string) func(*http.Request, []*http.Request) error {
	return func(*http.Request, []*http.Request) error { return errors.New(message) }
}

func newRefuseRedirectClient(timeout time.Duration, message string) *http.Client {
	return upstream.NewClient(timeout, nil, refuseRedirect(message))
}

func newNoRedirectClient(timeout time.Duration) *http.Client {
	return upstream.NewNoRedirectClient(timeout)
}

func (c *Client) apiHTTPClient(timeout time.Duration, redirectMessage string) *http.Client {
	base := c.HTTP
	if base == nil {
		return upstream.NewClient(timeout, nil, refuseRedirect(redirectMessage))
	}
	cloned := *base
	if timeout > 0 && (cloned.Timeout == 0 || timeout > cloned.Timeout) {
		cloned.Timeout = timeout
	}
	if redirectMessage != "" {
		cloned.CheckRedirect = refuseRedirect(redirectMessage)
	}
	return &cloned
}

func (c *Client) downloadHTTPClient(timeout time.Duration, redirectMessage string) *http.Client {
	var transport http.RoundTripper
	if c.HTTP != nil {
		transport = c.HTTP.Transport
	}
	return upstream.NewClient(timeout, transport, refuseRedirect(redirectMessage))
}
