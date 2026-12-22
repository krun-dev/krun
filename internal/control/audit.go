package control

import (
	"net/http"
	"net/url"
	"strconv"
	"time"

	auditlog "github.com/krun-dev/krun/internal/audit"
	"github.com/krun-dev/krun/internal/authorization"
	"github.com/krun-dev/krun/internal/storage"
)

type auditCursor = auditlog.Cursor
type auditPage = auditlog.Page

func (s *Server) auditTarget(st *State, p Principal, r *http.Request) (authorization.Target, error) {
	t := systemTarget()
	if r.PathValue("org") != "" {
		var e error
		t, e = s.orgTarget(st, r)
		if e != nil {
			return authorization.Target{}, e
		}
	}
	if e := s.require(st, p, r, "audit.read", t); e != nil {
		return authorization.Target{}, e
	}
	return t, nil
}

func (s *Server) auditList(st *State, p Principal, r *http.Request) (any, int, error) {
	target, err := s.auditTarget(st, p, r)
	if err != nil {
		return nil, 0, err
	}
	query := r.URL.Query()
	limit := 50
	if values, ok := query["limit"]; ok {
		var err error
		if len(values) != 1 {
			return nil, 0, problem(400, "INVALID_REQUEST", "Use one limit")
		}
		limit, err = strconv.Atoi(values[0])
		if err != nil || limit < 1 || limit > 500 {
			return nil, 0, problem(400, "INVALID_REQUEST", "Audit limit must be between 1 and 500")
		}
	}
	if len(query["cursor"]) > 1 {
		return nil, 0, problem(400, "INVALID_REQUEST", "Use one cursor")
	}
	f, err := auditFilter(query)
	if err != nil {
		return nil, 0, err
	}
	out, err := auditlog.List(r.Context(), s.Store.FilterAudits(f), target, limit, query.Get("cursor"), now())
	return out, 200, err
}

type auditCSVResponse []byte

func (s *Server) auditExport(st *State, p Principal, r *http.Request) (any, int, error) {
	target, err := s.auditTarget(st, p, r)
	if err != nil {
		return nil, 0, err
	}

	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return nil, 0, problem(400, "INVALID_REQUEST", "Invalid audit export query")
	}
	if len(query["cursor"]) > 1 {
		return nil, 0, problem(400, "INVALID_REQUEST", "Use one cursor")
	}
	redact := true
	if values, ok := query["redact"]; ok {
		if len(values) != 1 || (values[0] != "true" && values[0] != "false") {
			return nil, 0, problem(400, "INVALID_REQUEST", "Audit redact must be true or false")
		}
		redact = values[0] == "true"
	}

	f, err := auditFilter(query)
	if err != nil {
		return nil, 0, err
	}
	data, err := auditlog.ExportCSV(r.Context(), s.Store.FilterAudits(f), target, query.Get("cursor"), now(), redact)
	return auditCSVResponse(data), http.StatusOK, err
}

func auditFilter(q url.Values) (storage.AuditFilter, error) {
	f := storage.AuditFilter{Actor: q.Get("actor"), Resource: q.Get("resource"), Action: q.Get("action"), Organization: q.Get("organization"), RequestID: q.Get("request_id"), Decision: q.Get("decision"), Sensitive: q.Get("sensitive") == "true"}
	for key, out := range map[string]*time.Time{"from": &f.From, "to": &f.To} {
		if raw := q.Get(key); raw != "" {
			v, err := time.Parse(time.RFC3339, raw)
			if err != nil {
				return f, problem(400, "INVALID_REQUEST", "Use RFC3339 timestamps")
			}
			*out = v
		}
	}
	if (f.Decision != "" && f.Decision != "allow" && f.Decision != "deny") || (!f.To.IsZero() && f.From.After(f.To)) {
		return f, problem(400, "INVALID_REQUEST", "Invalid audit filter")
	}
	return f, nil
}
