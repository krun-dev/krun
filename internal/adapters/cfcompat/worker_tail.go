package cfcompat

import (
	"bufio"
	"context"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/krun-dev/krun/internal/adapters/workerlog"
	"github.com/krun-dev/krun/internal/authorization"
	"github.com/krun-dev/krun/internal/config"
	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/securetoken"
	"github.com/krun-dev/krun/internal/storage"
	workerapp "github.com/krun-dev/krun/internal/workers"
)

const (
	tailLifetime     = 15 * time.Minute
	tailOpenTime     = 45 * time.Second
	tailPingInterval = 10 * time.Second
	tailPingTimeout  = 5 * time.Second
	tailProtocol     = "trace-v1"
	maxActiveTail    = 32
)

type tailHeaderFilter struct {
	Key   string `json:"key"`
	Query string `json:"query,omitempty"`
}

type tailFilter struct {
	SamplingRate *float64          `json:"sampling_rate,omitempty"`
	Outcome      []string          `json:"outcome,omitempty"`
	Method       []string          `json:"method,omitempty"`
	Query        string            `json:"query,omitempty"`
	Header       *tailHeaderFilter `json:"header,omitempty"`
	ClientIP     []string          `json:"client_ip,omitempty"`
}

type tailTicket struct {
	ID           string
	Actor        domain.WorkerActor
	Organization string
	Workspace    string
	Worker       string
	Script       string
	Filters      []tailFilter `json:"filters,omitempty"`
	Expires      int64
}

type workerTail struct {
	ticket    tailTicket
	expiresAt time.Time
	cancel    context.CancelFunc
}

type activeWorkerTails struct {
	mu       sync.Mutex
	sessions map[string]workerTail
}

func (t *activeWorkerTails) open(ticket tailTicket, expiresAt time.Time, cancel context.CancelFunc) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, exists := t.sessions[ticket.ID]; exists || len(t.sessions) >= maxActiveTail {
		return false
	}
	if t.sessions == nil {
		t.sessions = make(map[string]workerTail)
	}
	t.sessions[ticket.ID] = workerTail{ticket: ticket, expiresAt: expiresAt, cancel: cancel}
	return true
}

func (t *activeWorkerTails) list(target authorization.Target, user string) []map[string]any {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := []map[string]any{}
	for _, tail := range t.sessions {
		if tail.ticket.Actor.User == user &&
			tail.ticket.Worker == target.ID && tail.ticket.Organization == target.Organization {
			out = append(out, map[string]any{
				"id":         tail.ticket.ID,
				"expires_at": tail.expiresAt,
			})
		}
	}
	return out
}

func (t *activeWorkerTails) release(id string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.sessions, id)
}

func (t *activeWorkerTails) stop(id string, target authorization.Target, user string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	tail, exists := t.sessions[id]
	if exists && tail.ticket.Actor.User == user &&
		tail.ticket.Worker == target.ID && tail.ticket.Organization == target.Organization {
		tail.cancel()
	}
}

func signTailTicket(key []byte, data string) []byte {
	derived, _ := hkdf.Key(sha256.New, key, nil, "krun-wrangler-tail-v1", sha256.Size)
	mac := hmac.New(sha256.New, derived)
	mac.Write([]byte(data))
	return mac.Sum(nil)
}

func (s *Server) createWorkerTail(w http.ResponseWriter, r *http.Request) {
	r, err := s.cfRequest(r)
	if err != nil {
		s.WriteError(w, r, err)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	// Wrangler sends the JSON string without an application/json header.
	if contentType := r.Header.Get("Content-Type"); contentType == "" || strings.HasPrefix(contentType, "text/plain") {
		r.Header.Set("Content-Type", "application/json")
	}
	var in struct {
		Filters []json.RawMessage `json:"filters"`
	}
	if err := s.body(r, &in); err != nil {
		s.WriteError(w, r, err)
		return
	}
	filters, err := parseTailFilters(in.Filters)
	if err != nil {
		s.WriteError(w, r, err)
		return
	}

	var ticket tailTicket
	err = s.cfCall(r, false, func(st *domain.State, p authorization.Principal) error {
		target, err := s.WorkerTarget(st, r, config.WorkerBaseline, "worker.read", p)
		if err != nil {
			return err
		}
		if _, exists := st.Workers.Workers[target.ID].Environments[target.Environment]; !exists {
			return domain.NotFound()
		}
		ticket = tailTicket{
			ID: securetoken.UUID(), Actor: workerapp.WorkerActor(p),
			Organization: target.Organization, Workspace: target.Workspace, Worker: target.ID, Script: r.PathValue("script"),
			Filters: filters,
			Expires: time.Now().Add(tailOpenTime).Unix(),
		}
		return nil
	})
	if err != nil {
		s.WriteError(w, r, err)
		return
	}
	cfg := s.Config.Workers
	keyVersion := cfg.SecretsActiveKey
	key, keyErr := cfg.WorkerSecretKey(keyVersion)
	link, urlErr := url.Parse(s.Config.PublicURL)
	if keyErr != nil || urlErr != nil || cfg.WorkerLogQueryURL == "" {
		s.WriteError(w, r, domain.Unavailable("LOG_UNAVAILABLE", "Worker Tail is not configured"))
		return
	}
	raw, _ := json.Marshal(ticket)
	payload := keyVersion + "." + base64.RawURLEncoding.EncodeToString(raw)
	signed := payload + "." + base64.RawURLEncoding.EncodeToString(signTailTicket(key, payload))
	if link.Scheme == "https" {
		link.Scheme = "wss"
	} else {
		link.Scheme = "ws"
	}
	link.Path = Prefix + "/tails/" + ticket.ID + "/connect"
	link.RawQuery = url.Values{"ticket": {signed}}.Encode()
	s.JSON(w, http.StatusOK, Result(map[string]any{
		"id": ticket.ID, "url": link.String(), "expires_at": time.Now().UTC().Add(tailLifetime),
	}))
}

func (s *Server) listWorkerTails(w http.ResponseWriter, r *http.Request) {
	r, err := s.cfRequest(r)
	if err != nil {
		s.WriteError(w, r, err)
		return
	}
	var out []map[string]any
	err = s.cfCall(r, false, func(st *domain.State, p authorization.Principal) error {
		target, err := s.WorkerTarget(st, r, config.WorkerBaseline, "worker.read", p)
		if err != nil {
			return err
		}
		if _, exists := st.Workers.Workers[target.ID].Environments[target.Environment]; !exists {
			return domain.NotFound()
		}
		out = s.tails.list(target, p.User.ID)
		return nil
	})
	if err != nil {
		s.WriteError(w, r, err)
		return
	}
	s.JSON(w, http.StatusOK, Result(out))
}

func (s *Server) deleteWorkerTail(w http.ResponseWriter, r *http.Request) {
	r, err := s.cfRequest(r)
	if err != nil {
		s.WriteError(w, r, err)
		return
	}
	err = s.cfCall(r, false, func(st *domain.State, p authorization.Principal) error {
		target, err := s.WorkerTarget(st, r, config.WorkerBaseline, "worker.read", p)
		if err == nil {
			s.tails.stop(r.PathValue("tailID"), target, p.User.ID)
		}
		return err
	})
	if err != nil {
		s.WriteError(w, r, err)
		return
	}
	s.JSON(w, http.StatusOK, Result(nil))
}

func (s *Server) verifyTailTicket(value, id string) (tailTicket, bool) {
	var ticket tailTicket
	if len(value) > 2048 || s.Config.Workers == nil {
		return ticket, false
	}
	keyVersion, tail, ok := strings.Cut(value, ".")
	if !ok {
		return ticket, false
	}
	encoded, signature, ok := strings.Cut(tail, ".")
	payload := keyVersion + "." + encoded
	if !ok {
		return ticket, false
	}
	key, err := s.Config.Workers.WorkerSecretKey(keyVersion)
	if err != nil {
		return ticket, false
	}
	actual, err := base64.RawURLEncoding.DecodeString(signature)
	if err != nil || !hmac.Equal(actual, signTailTicket(key, payload)) {
		return ticket, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil || json.Unmarshal(raw, &ticket) != nil {
		return ticket, false
	}
	return ticket, ticket.ID == id && time.Now().Unix() < ticket.Expires
}

func (s *Server) connectWorkerTail(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Sec-WebSocket-Protocol") != tailProtocol {
		http.Error(w, "trace-v1 WebSocket required", http.StatusBadRequest)
		return
	}
	ticket, ok := s.verifyTailTicket(r.URL.Query().Get("ticket"), r.PathValue("tailID"))
	if !ok {
		s.WriteError(w, r, domain.Forbidden())
		return
	}
	base := s.Config.Workers.WorkerLogQueryURL
	if base == "" {
		s.WriteError(w, r, domain.Unavailable("LOG_UNAVAILABLE", "Worker Tail is not configured"))
		return
	}

	scope, err := s.Store.ActorScope(r.Context(), ticket.Actor, ticket.Worker)
	if err == nil {
		err = s.Store.View(scope, storage.PartitionIAM, func(st *domain.State) error {
			resource := st.Resources[ticket.Worker]
			if resource.Organization != ticket.Organization || resource.Workspace != ticket.Workspace {
				return domain.NotFound()
			}
			return s.Application(r).WorkerAuthorizeActor(st, ticket.Actor, ticket.Worker, config.WorkerBaseline, "worker.read")
		})
	}
	if err != nil {
		s.WriteError(w, r, err)
		return
	}

	expiresAt := time.Now().UTC().Add(tailLifetime)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), tailLifetime)
	defer cancel()
	if !s.tails.open(ticket, expiresAt, cancel) {
		s.WriteError(w, r, domain.Problem(429, "RATE_LIMITED", "Tail connection limit reached"))
		return
	}
	defer s.tails.release(ticket.ID)

	conn, err := websocket.Accept(tailUpgrade{w}, r, &websocket.AcceptOptions{Subprotocols: []string{tailProtocol}})
	if err != nil {
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(128)
	go func() {
		defer cancel()
		for {
			kind, data, err := conn.Read(ctx)
			if err != nil || kind != websocket.MessageText || !isWranglerDebug(string(data)) {
				return
			}
		}
	}()
	go func() {
		ticker := time.NewTicker(tailPingInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				pingCtx, stop := context.WithTimeout(ctx, tailPingTimeout)
				err := conn.Ping(pingCtx)
				stop()
				if err != nil {
					cancel()
					return
				}
			}
		}
	}()

	query := workerlog.Query{Organization: domain.WorkerNamespace(ticket.Organization, ticket.Workspace), Worker: ticket.Worker, Environment: config.WorkerBaseline}
	for {
		err = workerlog.Follow(ctx, base, query, func(entry workerlog.TailEntry) error {
			if !matchesTailFilters(ticket.Filters, entry) {
				return nil
			}
			writeCtx, stop := context.WithTimeout(ctx, 2*time.Second)
			defer stop()
			if ticket.Workspace != "" {
				parent, err := s.Store.WorkspaceOrganization(writeCtx, ticket.Workspace)
				if err != nil || parent != ticket.Organization {
					return domain.Forbidden()
				}
			}
			return wsjson.Write(writeCtx, conn, tailLogEvent(ticket.Script, entry))
		})
		if err != nil || ctx.Err() != nil {
			break
		}
		select {
		case <-ctx.Done():
		case <-time.After(250 * time.Millisecond):
		}
		if ctx.Err() != nil {
			break
		}
	}
	if ctx.Err() != nil {
		_ = conn.Close(websocket.StatusNormalClosure, "")
	} else {
		if err != nil && !errors.Is(err, context.Canceled) {
			_ = conn.Close(websocket.StatusGoingAway, "Worker log stream unavailable")
		} else {
			_ = conn.Close(websocket.StatusGoingAway, "Worker log stream ended")
		}
	}
}

func tailLogEvent(script string, entry workerlog.TailEntry) map[string]any {
	when := entry.Timestamp.UnixMilli()
	var event any
	if entry.URL != "" && entry.Method != "" {
		req := map[string]any{"url": entry.URL, "method": entry.Method}
		if len(entry.Headers) > 0 {
			req["headers"] = entry.Headers
		}
		event = map[string]any{"request": req}
	}
	logMessage := entry.Message
	if entry.Stack != "" {
		logMessage += "\n" + entry.Stack
	}
	logs := []any{map[string]any{
		"timestamp": when,
		"level":     entry.Level,
		"message":   []string{logMessage},
	}}
	exceptions := []any{}
	if entry.Stack != "" || entry.Outcome == "exception" {
		name := "Error"
		msg := entry.Message
		if left, right, ok := strings.Cut(entry.Message, ": "); ok && left != "" && !strings.ContainsAny(left, " \t\r\n") {
			name = left
			msg = right
		}
		if entry.Stack != "" {
			if msg != "" {
				msg += "\n" + entry.Stack
			} else {
				msg = entry.Stack
			}
		}
		exceptions = append(exceptions, map[string]any{
			"name":      name,
			"message":   msg,
			"timestamp": when,
		})
	}
	return map[string]any{
		"scriptName": script, "scriptVersion": map[string]string{"id": entry.Version},
		"eventTimestamp": when, "event": event, "outcome": entry.Outcome,
		"logs":       logs,
		"exceptions": exceptions,
	}
}

func isWranglerDebug(data string) bool {
	return data == `{"debug":true}` || data == `{"debug":false}`
}

// Wrangler sends a single unmasked debug text frame after upgrading.
// Discard only that exact first frame. The WebSocket library validates every
// other frame and handles keep-alive and close frames.
type tailUpgrade struct{ http.ResponseWriter }

func (w tailUpgrade) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, rw, err := http.NewResponseController(w.ResponseWriter).Hijack()
	if err != nil {
		return nil, nil, err
	}
	_ = conn.SetDeadline(time.Time{})
	wrapped := tailInput{Conn: conn, reader: rw.Reader}
	return &wrapped, bufio.NewReadWriter(bufio.NewReader(&wrapped), rw.Writer), nil
}

type tailInput struct {
	net.Conn
	reader *bufio.Reader
	first  bool
}

func (c *tailInput) Read(p []byte) (int, error) {
	if !c.first {
		c.first = true
		header, err := c.reader.Peek(2)
		if err == nil && header[0] == 0x81 && (header[1] == 14 || header[1] == 15) {
			length := int(header[1])
			frame, err := c.reader.Peek(2 + length)
			if err == nil && isWranglerDebug(string(frame[2:])) {
				_, _ = c.reader.Discard(len(frame))
			}
		}
	}
	return c.reader.Read(p)
}

func parseTailFilters(raw []json.RawMessage) ([]tailFilter, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	if len(raw) > 16 {
		return nil, domain.Invalid("TAIL_FILTER_INVALID", "At most 16 tail filters are supported")
	}
	out := make([]tailFilter, 0, len(raw))
	for _, item := range raw {
		var keys map[string]json.RawMessage
		if err := json.Unmarshal(item, &keys); err != nil || len(keys) == 0 {
			return nil, domain.Invalid("TAIL_FILTER_INVALID", "Invalid tail filter object")
		}
		for key := range keys {
			switch key {
			case "sampling_rate", "outcome", "method", "query", "header", "client_ip":
			default:
				return nil, domain.Invalid("TAIL_FILTER_UNSUPPORTED", "Unsupported tail filter: "+key)
			}
		}
		var f tailFilter
		if err := json.Unmarshal(item, &f); err != nil {
			return nil, domain.Invalid("TAIL_FILTER_INVALID", "Invalid tail filter value")
		}
		if f.SamplingRate != nil && (*f.SamplingRate < 0 || *f.SamplingRate > 1) {
			return nil, domain.Invalid("TAIL_FILTER_INVALID", "sampling_rate must be between 0 and 1")
		}
		if len(f.Outcome) > 16 || len(f.Method) > 16 || len(f.Query) > 256 || len(f.ClientIP) > 16 {
			return nil, domain.Invalid("TAIL_FILTER_INVALID", "Tail filter value exceeds limit")
		}
		if f.Header != nil {
			f.Header.Key = strings.ToLower(strings.TrimSpace(f.Header.Key))
			if f.Header.Key == "" || len(f.Header.Key) > 128 || len(f.Header.Query) > 256 {
				return nil, domain.Invalid("TAIL_FILTER_INVALID", "Invalid header tail filter")
			}
		}
		for i, ip := range f.ClientIP {
			f.ClientIP[i] = strings.TrimSpace(ip)
			if f.ClientIP[i] == "" || len(f.ClientIP[i]) > 64 {
				return nil, domain.Invalid("TAIL_FILTER_INVALID", "Invalid client_ip tail filter")
			}
		}
		for i, method := range f.Method {
			f.Method[i] = strings.ToUpper(strings.TrimSpace(method))
		}
		for i, outcome := range f.Outcome {
			f.Outcome[i] = strings.TrimSpace(outcome)
		}
		out = append(out, f)
	}
	return out, nil
}

func matchesTailFilters(filters []tailFilter, entry workerlog.TailEntry) bool {
	for _, f := range filters {
		if f.SamplingRate != nil && rand.Float64() >= *f.SamplingRate {
			return false
		}
		if len(f.Outcome) > 0 && !slices.Contains(f.Outcome, entry.Outcome) {
			return false
		}
		if len(f.Method) > 0 && !slices.Contains(f.Method, strings.ToUpper(entry.Method)) {
			return false
		}
		if f.Query != "" {
			if !strings.Contains(entry.Message, f.Query) &&
				!strings.Contains(entry.Stack, f.Query) &&
				!strings.Contains(entry.URL, f.Query) {
				return false
			}
		}
		if f.Header != nil {
			matched := false
			for k, v := range entry.Headers {
				if strings.EqualFold(k, f.Header.Key) {
					if f.Header.Query == "" || v == f.Header.Query {
						matched = true
						break
					}
				}
			}
			if !matched {
				return false
			}
		}
		if len(f.ClientIP) > 0 && !slices.Contains(f.ClientIP, entry.ClientIP) {
			return false
		}
	}
	return true
}
