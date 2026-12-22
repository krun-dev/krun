package workerlog

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"strconv"
	"time"

	"github.com/krun-dev/krun/internal/adapters/victorialogs"
)

type Query struct {
	Organization string
	Worker       string
	Environment  string
	From         time.Time
	To           time.Time
	Level        string
	Limit        int
}

type Entry struct {
	Timestamp time.Time `json:"_time"`
	Message   string    `json:"_msg"`
	Level     string    `json:"level"`
	Version   string    `json:"version,omitempty"`
	Stack     string    `json:"stack,omitempty"`
}

func Read(ctx context.Context, base string, q Query) ([]Entry, error) {
	query := logFilter(q) + ` | fields _time, _msg, level, version, stack`
	form := url.Values{
		"query": {query},
		"start": {q.From.Format(time.RFC3339Nano)},
		"end":   {q.To.Format(time.RFC3339Nano)},
		"limit": {strconv.Itoa(q.Limit)},
	}
	entries := make([]Entry, 0, q.Limit)
	err := victorialogs.Query(ctx, base, form, 3*time.Second, 0, func(line []byte) error {
		if len(entries) >= q.Limit {
			return io.EOF
		}
		var entry Entry
		if err := json.Unmarshal(line, &entry); err != nil {
			return err
		}
		entries = append(entries, entry)
		if len(entries) >= q.Limit {
			return io.EOF
		}
		return nil
	})
	if errors.Is(err, victorialogs.ErrRejected) {
		return nil, errors.New("VictoriaLogs rejected the Worker log query")
	}
	if err != nil {
		return nil, err
	}
	return entries, nil
}

func logFilter(q Query) string {
	query := `component:="worker-business" AND organization:=` + strconv.Quote(q.Organization) +
		` AND worker:=` + strconv.Quote(q.Worker) + ` AND environment:=` + strconv.Quote(q.Environment)
	if q.Level != "" {
		query += ` AND level:=` + strconv.Quote(q.Level)
	}
	return query
}
