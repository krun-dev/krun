package domain

import "time"

type VisitorClaims struct {
	Groups   []string
	AuthTime int64
}

type ExternalIdentity struct {
	Visitor                          *VisitorClaims `json:"-"`
	Subject, ExternalID, Name, Email string
	EmailVerified                    bool
	Directory                        *DirectoryClaims
}

type DirectoryClaims struct {
	OrganizationID, OrganizationName, OrganizationFullName string
	WorkspaceID, WorkspaceName                             string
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
