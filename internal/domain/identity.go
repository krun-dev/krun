package domain

import (
	"encoding/json"
	"time"
)

type ExternalIdentity struct {
	Subject, ExternalID, Name, Email string
	EmailVerified                    bool
	Directory                        *DirectoryClaims
}

type DirectoryClaims struct {
	OrganizationID, OrganizationName, WorkspaceID, WorkspaceName string
}

type DirectoryMapping struct {
	Namespace  string `json:"namespace"`
	Kind       string `json:"kind"`
	ExternalID string `json:"external_id"`
	TargetID   string `json:"target_id"`
	Active     bool   `json:"active"`
	Revision   int    `json:"revision"`
}

type DirectoryGrant struct {
	Namespace, Kind, TargetID, UserID, Role string
	Expires                                 time.Time
	MappingExternalID                       string
}

type AccessBlock struct {
	Kind, TargetID, UserID string
}

func DirectoryKey(parts ...string) string {
	var key string
	for _, part := range parts {
		key += part + "\x00"
	}
	return key
}

// OIDCDirectoryRevision identifies the directory settings observed by a login.
type OIDCDirectoryRevision struct {
	ProviderID string
	SourceID   string
	Revision   int
}

type OIDCDirectorySettings struct {
	OIDCDirectoryRevision
	Enabled     bool
	UserIDClaim *string
	Settings    json.RawMessage
}
