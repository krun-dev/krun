package workerlog

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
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

var queryClient = &http.Client{
	Timeout:       3 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func Read(ctx context.Context, base string, q Query) ([]Entry, error) {
	endpoint, err := url.JoinPath(base, "select/logsql/query")
	if err != nil {
		return nil, err
	}
	query := logFilter(q)
	query += ` | fields _time, _msg, level, version, stack`
	form := url.Values{
		"query": {query},
		"start": {q.From.Format(time.RFC3339Nano)},
		"end":   {q.To.Format(time.RFC3339Nano)},
		"limit": {strconv.Itoa(q.Limit)},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := queryClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New("VictoriaLogs rejected the Worker log query")
	}
	entries := make([]Entry, 0, q.Limit)
	// The Scanner caps each row at 64 KiB and the request caps the number of rows.
	scanner := bufio.NewScanner(resp.Body)
	for len(entries) < q.Limit && scanner.Scan() {
		var entry Entry
		if err := json.Unmarshal(scanner.Bytes(), &entry); err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}
	if err := scanner.Err(); err != nil {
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
