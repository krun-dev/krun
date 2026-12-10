package workerlog

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type TailEntry struct {
	Entry
	Method  string `json:"request_method"`
	URL     string `json:"request_url"`
	Outcome string `json:"invocation_outcome"`
}

var tailClient = &http.Client{
	Transport: &http.Transport{
		DialContext:           (&net.Dialer{Timeout: 3 * time.Second}).DialContext,
		ResponseHeaderTimeout: 10 * time.Second,
	},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// Follow uses VictoriaLogs' streaming query. The caller owns the stream lifetime.
func Follow(ctx context.Context, base string, q Query, send func(TailEntry) error) error {
	endpoint, err := url.JoinPath(base, "select/logsql/tail")
	if err != nil {
		return err
	}
	form := url.Values{"query": {logFilter(q) +
		" | fields _stream_id, _time, _msg, level, version, stack, request_method, request_url, invocation_outcome"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := tailClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errors.New("VictoriaLogs rejected the Worker log tail")
	}

	scanner := bufio.NewScanner(resp.Body)
	for scanner.Scan() {
		if len(scanner.Bytes()) == 0 {
			continue
		}
		var entry TailEntry
		if err := json.Unmarshal(scanner.Bytes(), &entry); err != nil {
			return err
		}
		if err := send(entry); err != nil {
			return err
		}
	}
	return scanner.Err()
}
