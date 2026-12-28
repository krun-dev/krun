package domain

import (
	"time"
)

type User struct {
	ID            string `json:"user_id"`
	Source        string `json:"source_id"`
	Subject       string `json:"subject"`
	ExternalID    string `json:"external_id,omitempty"`
	Name          string `json:"name"`
	Email         string `json:"email,omitempty"`
	EmailVerified bool   `json:"email_verified"`
	Status        string `json:"status"`
	AuthVersion   int    `json:"auth_version"`
}

const OrganizationNameMaxBytes = 512

type Organization struct {
	Admission Admission `json:"admission"`
	ShortName string    `json:"short_name,omitempty"`
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	FullName  string    `json:"full_name,omitempty"`
	Sources   []string  `json:"allowed_sources"`
	Revision  int       `json:"revision"`
}

type Member struct {
	Organization string `json:"organization_id"`
	User         string `json:"user_id"`
}

type Group struct {
	ID        string   `json:"id"`
	ScopeKind string   `json:"scope_kind"`
	ScopeID   string   `json:"scope_id"`
	Name      string   `json:"name"`
	Members   []string `json:"members"`
	Revision  int      `json:"revision"`
}

type Conditions struct {
	ZoneID       string   `json:"zone_id,omitempty"`
	Environments []string `json:"environments,omitempty"`
}

type Assignment struct {
	ID          string     `json:"assignment_id"`
	SubjectKind string     `json:"subject_kind"`
	SubjectID   string     `json:"subject_id"`
	Role        string     `json:"role_id"`
	ScopeKind   string     `json:"scope_kind"`
	ScopeID     string     `json:"scope_id"`
	Conditions  Conditions `json:"conditions"`
	Revision    int        `json:"revision"`
}

type Resource struct {
	Workspace    string    `json:"workspace_id,omitempty"`
	Locator      string    `json:"locator,omitempty"`
	ResourcePath string    `json:"resource_path,omitempty"`
	ID           string    `json:"id"`
	Kind         string    `json:"kind"`
	Organization string    `json:"organization_id"`
	Name         string    `json:"name"`
	Revision     int       `json:"revision"`
	Created      time.Time `json:"created_at"`
}

type Selector struct {
	Workspace    string   `json:"workspace_id,omitempty"`
	AllWorkspace bool     `json:"all_in_workspace,omitempty"`
	Organization string   `json:"organization_id,omitempty"`
	Kind         string   `json:"kind"`
	IDs          []string `json:"ids,omitempty"`
	All          bool     `json:"all_in_organization,omitempty"`
	AllSystem    bool     `json:"all_in_system,omitempty"`
}

type Statement struct {
	Effect     string     `json:"effect"`
	Actions    []string   `json:"actions"`
	Resource   Selector   `json:"resource"`
	Conditions Conditions `json:"conditions"`
}

type Policy struct {
	Version    int         `json:"schema_version"`
	Statements []Statement `json:"statements"`
}

type APIKey struct {
	Created      time.Time  `json:"created_at,omitzero"`
	Workspace    string     `json:"workspace_id,omitempty"`
	CreatedBy    string     `json:"created_by,omitempty"`
	ID           string     `json:"id"`
	Owner        string     `json:"owner_user_id"`
	Organization string     `json:"organization_id,omitempty"`
	ScopeKind    string     `json:"scope_kind"`
	Name         string     `json:"name"`
	Prefix       string     `json:"prefix"`
	Policy       Policy     `json:"policy"`
	Expires      *time.Time `json:"expires_at"`
	Revoked      bool       `json:"revoked"`
	Revision     int        `json:"policy_revision"`
}

// Secret hashes are stored separately from public metadata to prevent accidental disclosure.
type Session struct {
	OAuthGrant, OAuthScope  string
	User                    string
	Hash                    string
	CSRF                    string
	AuthVersion             int
	Created, Seen, Absolute time.Time
	CLI                     bool
}

type Browser struct {
	CSRF       string
	Generation int
	Expires    time.Time
}

type Login struct {
	Provider, Browser, Fingerprint, Verifier, Nonce, ReturnTo string
	Generation                                                int
	Expires                                                   time.Time
	Consumed                                                  bool
}

type EmailLogin struct {
	Provider, Browser, Fingerprint, Email, CodeHash, ReturnTo, IP string
	Generation, Attempts                                          int
	Sent, Expires                                                 time.Time
	Consumed                                                      bool
}

type Audit struct {
	ID           string    `json:"id"`
	Time         time.Time `json:"time"`
	Actor        string    `json:"actor"`
	Credential   string    `json:"credential"`
	KeyID        string    `json:"key_id,omitempty"`
	Action       string    `json:"action"`
	Resource     string    `json:"resource"`
	Organization string    `json:"organization_id,omitempty"`
	Allowed      bool      `json:"allowed"`
	RequestID    string    `json:"request_id"`
	Revision     int       `json:"revision"`
}

type State struct {
	GlobalSiteBar        SiteBarSettings
	WorkspaceTransfers   map[string]WorkspaceTransfer
	DirectoryMappings    map[string]DirectoryMapping
	DirectoryGrants      map[string]DirectoryGrant
	AccessBlocks         map[string]AccessBlock
	Workers              *WorkerState
	Revision             int
	Bootstrapped         bool
	Sources              map[string]string
	Users                map[string]User
	Organizations        map[string]Organization
	Workspaces           map[string]Workspace
	WorkspaceMembers     map[string]WorkspaceMember
	WorkspaceInvitations map[string]WorkspaceInvitation
	Members              map[string]Member
	Groups               map[string]Group
	Assignments          map[string]Assignment
	Resources            map[string]Resource
	Keys                 map[string]APIKey
	KeyHashes            map[string]string
	Invitations          map[string]time.Time
	// PendingAudits belongs to this loaded/mutated snapshot. Keeping it on the
	// request-local State (and out of JSON) prevents concurrent requests from
	// clearing or flushing one another's audit decisions.
	PendingAudits      []Audit              `json:"-"`
	PendingKeyRotation map[string]time.Time `json:"-"`
	// PendingLogin is a request-local command applied by persistIAM in the same
	// transaction as the user/JIT mutation and login audit. It is intentionally
	// absent from JSON snapshots.
	PendingLogin *LoginCommit `json:"-"`
	// PendingWorkerSecrets is a request-local write command. Ciphertext never
	// enters the generic WorkerState snapshot; persistWorkers consumes it in
	// the same transaction as the environment, Version and Operation rows.
	PendingWorkerSecrets map[string]EncryptedWorkerSecret `json:"-"`
	// Expected draft revisions for newly saved configuration snapshots.
	PendingWorkerConfigurationGuards map[string]int `json:"-"`
}

type LoginCommit struct {
	Session            Session
	DeleteSessionHash  string
	BrowserHash        string
	ExpectedGeneration int
	EmailChallengeHash string
}
