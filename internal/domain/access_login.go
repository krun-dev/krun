package domain

import "time"

// AccessTarget is the exact worker route observed by the serving Supervisor.
type AccessTarget struct {
	Host            string `json:"host"`
	WorkerID        string `json:"worker_id"`
	Environment     string `json:"environment"`
	Aud             string `json:"aud"`
	PolicyVersion   int64  `json:"policy_version"`
	RouteGeneration int64  `json:"route_generation"`
}

// An unguessable browser credential is separate from the public correlation ID.
type AccessSession struct {
	ID                string
	ProviderID        string
	Subject           string
	Sub               string
	UserID            string
	Email             string
	EmailVerified     bool
	Name              string
	Groups            []string
	AuthenticatedAtMS int64
	ExpiresAt         time.Time
}

type AccessLoginContext struct {
	State          string
	CLICallback    string
	CLIState       string
	Challenge      string
	RequestID      string
	Provider       string
	Fingerprint    string
	Verifier       string
	Nonce          string
	StartedAtMS    int64
	Reauth         bool
	ConsentSession string
}

// Only unredeemed login transactions have Login set. Exchange codes carry
// neither upstream PKCE material nor a raw browser or SSO credential.
type AccessHandoff struct {
	AccessTarget
	RedirectPath string
	SessionID    string
	Login        *AccessLoginContext
	ExpiresAt    time.Time
}
