// Package buildlog signs Builder log scopes and reads already authorized
// build output from the configured VictoriaLogs instance.
package buildlog

import (
	"bufio"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/krun-dev/krun/internal/domain"
)

const (
	JobPrefix       = "krun-build-push-"
	DirectJobPrefix = "krun-build-vl-"
)

func Pushed(job string) bool { return strings.HasPrefix(job, JobPrefix) || direct(job) }

func direct(job string) bool { return strings.HasPrefix(job, DirectJobPrefix) }

// RowKey scopes the signing key to a single build phase before it leaves the control plane.
func RowKey(secret string, build domain.WorkerBuild, phase string) string {
	return hex.EncodeToString(signature([]byte(secret),
		strings.Join([]string{"krun-builder-log-v1", build.Organization, build.Worker, build.ID, phase}, "\x00")))
}

func signature(key []byte, text string) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = io.WriteString(mac, text)
	return mac.Sum(nil)
}

func Token(key string, build domain.WorkerBuild, phase string, expires time.Time) string {
	scope, _ := json.Marshal(struct {
		Organization string `json:"organization"`
		Worker       string `json:"worker"`
		Build        string `json:"build"`
		Phase        string `json:"phase"`
		Expires      int64  `json:"exp"`
	}{build.Organization, build.Worker, build.ID, phase, expires.Unix()})
	body := base64.RawURLEncoding.EncodeToString(scope)
	mac := hmac.New(sha256.New, []byte(key))
	_, _ = io.WriteString(mac, body)
	return body + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

type Line struct {
	Message   string    `json:"_msg"`
	Timestamp time.Time `json:"_time"`
	Phase     string    `json:"phase"`
	Sequence  string    `json:"sequence"`
}

func validRow(key []byte, line Line, stream, proof string) bool {
	if stream != "stdout" && stream != "stderr" {
		return false
	}
	if _, err := ParsePosition(line.Cursor()); err != nil {
		return false
	}
	digest, err := hex.DecodeString(proof)
	if err != nil {
		return false
	}
	text := strings.Join([]string{strconv.FormatInt(line.Timestamp.UnixMilli(), 10), line.Sequence, stream, line.Message}, "\n")
	return hmac.Equal(digest, signature(key, text))
}

var queryClient = &http.Client{
	Timeout:       1500 * time.Millisecond,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

type Position struct {
	Phase    string
	Sequence uint64
}

func ParsePosition(cursor string) (Position, error) {
	phase, seq, found := strings.Cut(cursor, ".")
	sequence, err := strconv.ParseUint(seq, 10, 53)
	if !found || err != nil || phase != "0" && phase != "1" {
		return Position{}, errors.New("invalid build log cursor")
	}
	return Position{Phase: phase, Sequence: sequence}, nil
}

func (line Line) Cursor() string { return line.Phase + "." + line.Sequence }

func Read(ctx context.Context, base, key string, build domain.WorkerBuild) ([]Line, error) {
	return read(ctx, base, key, build, "", "desc", 512)
}

func ReadPage(ctx context.Context, base, key string, build domain.WorkerBuild, after *Position, limit int) ([]Line, error) {
	filter := ""
	if after != nil {
		filter = ` AND (phase:="` + after.Phase + `" AND sequence:>` + strconv.FormatUint(after.Sequence, 10)
		if after.Phase == "0" {
			filter += ` OR phase:="1"`
		}
		filter += ")"
	}
	return read(ctx, base, key, build, filter, "asc", limit)
}

func read(ctx context.Context, base, key string, build domain.WorkerBuild, filter, order string, limit int) ([]Line, error) {
	endpoint, err := url.JoinPath(base, "select/logsql/query")
	if err != nil {
		return nil, err
	}
	// Quote every identifier. Auth comes from krun, never from the log data.
	query := `_time:8d AND component:="worker-build" AND organization:=` + strconv.Quote(build.Organization) +
		` AND worker:=` + strconv.Quote(build.Worker) + ` AND build_id:=` + strconv.Quote(build.ID) +
		filter + ` | sort by (phase ` + order + `, sequence ` + order + `) | limit ` +
		strconv.Itoa(limit) + ` | fields _msg, _time, phase, sequence, stream, log_proof`
	form := url.Values{"query": {query}}.Encode()
	req, err := http.NewRequestWithContext(ctx, "POST", endpoint, strings.NewReader(form))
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
		return nil, errors.New("VictoriaLogs rejected the build log query")
	}
	scanner := bufio.NewScanner(io.LimitReader(resp.Body, 4<<20))
	lines := []Line{}
	seen := map[[2]string]bool{}
	rowKeys := map[string][]byte{}
	for _, phase := range []string{"0", "1"} {
		rowKeys[phase], _ = hex.DecodeString(RowKey(key, build, phase))
	}
	for scanner.Scan() {
		var row struct {
			Line
			Stream string `json:"stream"`
			Proof  string `json:"log_proof"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &row); err != nil {
			return nil, err
		}
		line := row.Line
		if direct(build.Job) || row.Proof != "" {
			if len(key) < 32 || !validRow(rowKeys[line.Phase], line, row.Stream, row.Proof) {
				continue
			}
		}
		k := [2]string{line.Phase, line.Sequence}
		if !seen[k] {
			lines = append(lines, line)
			seen[k] = true
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	sort.Slice(lines, func(i, j int) bool {
		if lines[i].Phase != lines[j].Phase {
			return lines[i].Phase < lines[j].Phase
		}
		return lines[i].Sequence < lines[j].Sequence
	})
	return lines, nil
}
