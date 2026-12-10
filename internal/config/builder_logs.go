package config

import (
	"errors"
	"net/url"
	"strings"
)

// BuilderLogsConfig enables log pushes for newly queued Kubernetes builds.
type BuilderLogsConfig struct {
	IngestURL  string `json:"ingest_url"`
	QueryURL   string `json:"query_url"`
	SigningKey string `json:"signing_key"`
}

func (c *BuilderLogsConfig) validate() error {
	if c == nil {
		return nil
	}
	if !validLogServiceURL(c.IngestURL) || !validLogServiceURL(c.QueryURL) {
		return errors.New("workers.builder_logs URLs must be absolute HTTP(S) URLs without credentials, query or fragment")
	}
	if len(c.SigningKey) < 32 {
		return errors.New("workers.builder_logs.signing_key must be at least 32 bytes")
	}
	return nil
}

// Direct selects the native VictoriaLogs JSON Lines ingestion endpoint.
func (c *BuilderLogsConfig) Direct() bool {
	if c == nil {
		return false
	}
	u, err := url.Parse(c.IngestURL)
	return err == nil && strings.HasSuffix(u.Path, "/insert/jsonline")
}

func validLogServiceURL(value string) bool {
	u, err := url.Parse(value)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" &&
		u.User == nil && u.RawQuery == "" && !u.ForceQuery && u.Fragment == ""
}
