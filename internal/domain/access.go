package domain

import "time"

type AccessRule struct {
	Type     string `json:"type"`
	Provider string `json:"provider,omitempty"`
	Value    string `json:"value"`
}

// AccessSettings contains only fields a policy editor may submit.
type AccessSettings struct {
	Mode             string       `json:"mode"`
	Providers        []string     `json:"providers"`
	SessionDuration  string       `json:"session_duration"`
	Allow            []AccessRule `json:"allow"`
	Exclude          []AccessRule `json:"exclude"`
	BypassPaths      []string     `json:"bypass_paths"`
	IdentityDelivery string       `json:"identity_delivery"`
	IdentityFields   []string     `json:"identity_fields"`
	PolicyVersion    int64        `json:"policy_version"`
}

type AccessPolicy struct {
	AccessSettings
	WorkerID        string               `json:"worker_id"`
	Environment     string               `json:"environment"`
	RuntimePool     string               `json:"-"`
	Aud             string               `json:"aud"`
	RevokedBeforeMS int64                `json:"revoked_before_ms"`
	ReauthAfterMS   int64                `json:"reauth_after_ms"`
	ServiceTokens   []AccessServiceToken `json:"service_tokens"`
}

type AccessServiceToken struct {
	ClientID   string     `json:"client_id"`
	SecretHash string     `json:"-"`
	Name       string     `json:"name"`
	ExpiresAt  time.Time  `json:"expires_at"`
	RevokedAt  *time.Time `json:"revoked_at,omitempty"`
}

type AccessEvent struct {
	At            time.Time `json:"at"`
	Actor         string    `json:"actor"`
	Action        string    `json:"action"`
	PolicyVersion int64     `json:"policy_version"`
}
