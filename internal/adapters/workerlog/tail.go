package workerlog

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"

	"github.com/krun-dev/krun/internal/adapters/victorialogs"
)

type TailEntry struct {
	Entry
	Method   string            `json:"request_method"`
	URL      string            `json:"request_url"`
	Outcome  string            `json:"invocation_outcome"`
	ClientIP string            `json:"client_ip"`
	Headers  map[string]string `json:"request_headers"`
}

// Follow uses VictoriaLogs' streaming query. The caller owns the stream lifetime.
func Follow(ctx context.Context, base string, q Query, send func(TailEntry) error) error {
	form := url.Values{"query": {logFilter(q) +
		" | fields _stream_id, _time, _msg, level, version, stack, request_method, request_url, invocation_outcome, client_ip, request_headers"}}
	err := victorialogs.Tail(ctx, base, form, func(line []byte) error {
		var entry TailEntry
		if err := json.Unmarshal(line, &entry); err != nil {
			return err
		}
		return send(entry)
	})
	if errors.Is(err, victorialogs.ErrRejected) {
		return errors.New("VictoriaLogs rejected the Worker log tail")
	}
	return err
}
