// Package victorialogs provides a shared HTTP/NDJSON client for VictoriaLogs
// LogsQL query and live tail endpoints.
package victorialogs

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/krun-dev/krun/internal/adapters/upstream"
)

var (
	ErrRejected = errors.New("VictoriaLogs rejected the log query")

	queryClient = upstream.NewNoRedirectClient(0)
	tailClient  = upstream.NewClient(0, &http.Transport{
		DialContext:           (&net.Dialer{Timeout: 3 * time.Second}).DialContext,
		ResponseHeaderTimeout: 10 * time.Second,
	}, upstream.NoRedirect)
)

// Query executes a bounded LogsQL query against <base>/select/logsql/query and
// invokes handle for each non-empty NDJSON line. If handle returns io.EOF,
// iteration stops cleanly without error.
func Query(ctx context.Context, base string, form url.Values, timeout time.Duration, maxBytes int64, handle func([]byte) error) error {
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	return postNDJSON(ctx, queryClient, base, "select/logsql/query", form, maxBytes, handle)
}

// Tail opens a streaming LogsQL tail against <base>/select/logsql/tail and
// invokes handle for each non-empty NDJSON line until ctx is cancelled or the
// stream closes.
func Tail(ctx context.Context, base string, form url.Values, handle func([]byte) error) error {
	return postNDJSON(ctx, tailClient, base, "select/logsql/tail", form, 0, handle)
}

func postNDJSON(ctx context.Context, client *http.Client, base, path string, form url.Values, maxBytes int64, handle func([]byte) error) error {
	endpoint, err := url.JoinPath(base, path)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ErrRejected
	}
	var reader io.Reader = resp.Body
	if maxBytes > 0 {
		reader = io.LimitReader(resp.Body, maxBytes)
	}
	scanner := bufio.NewScanner(reader)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		if err := handle(line); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
	}
	return scanner.Err()
}
