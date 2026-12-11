package domain

import (
	"sort"
	"time"
)

func (k APIKey) Active() bool {
	return !k.Revoked && (k.Expires == nil || time.Now().UTC().Before(*k.Expires))
}

func (s *State) RecordAudit(a Audit) {
	s.PendingAudits = append(s.PendingAudits, a)
}

func NewState() *State {
	return &State{
		WorkspaceTransfers:   map[string]WorkspaceTransfer{},
		DirectoryMappings:    map[string]DirectoryMapping{},
		DirectoryGrants:      map[string]DirectoryGrant{},
		AccessBlocks:         map[string]AccessBlock{},
		Workers:              NewWorkerState(),
		Sources:              map[string]string{},
		Users:                map[string]User{},
		Organizations:        map[string]Organization{},
		Workspaces:           map[string]Workspace{},
		WorkspaceMembers:     map[string]WorkspaceMember{},
		WorkspaceInvitations: map[string]WorkspaceInvitation{},
		Members:              map[string]Member{},
		Groups:               map[string]Group{},
		Assignments:          map[string]Assignment{},
		Resources:            map[string]Resource{},
		Keys:                 map[string]APIKey{},
		KeyHashes:            map[string]string{},
		Invitations:          map[string]time.Time{},
	}
}

func MemberKey(org, user string) string { return org + "/" + user }

func WorkerPlacementKey(worker, pool string) string { return worker + "\x00" + pool }

func ActiveWorkerPlacement(state *WorkerState, worker string) (WorkerPlacement, bool) {
	if state == nil {
		return WorkerPlacement{}, false
	}
	for _, placement := range state.Placements {
		if placement.Worker == worker && placement.Role == "primary" && placement.State == "active" {
			return placement, true
		}
	}
	return WorkerPlacement{}, false
}

func NewWorkerState() *WorkerState {
	return &WorkerState{
		Configurations:   map[string]WorkerConfiguration{},
		Buckets:          map[string]WorkerBucket{},
		Revision:         1,
		Workers:          map[string]Worker{},
		Placements:       map[string]WorkerPlacement{},
		Builds:           map[string]WorkerBuild{},
		BuildPrivate:     map[string]WorkerBuildPrivate{},
		Artifacts:        map[string]WorkerArtifact{},
		Deployments:      map[string]WorkerDeployment{},
		Versions:         map[string]WorkerVersion{},
		Operations:       map[string]WorkerOperation{},
		OperationPrivate: map[string]WorkerOperationPrivate{},
		Histories:        map[string][]WorkerHistory{},
		Idempotency:      map[string]WorkerIdempotency{},
		SecretVersions:   map[string]WorkerSecretVersion{},
	}
}

func (e *APIError) Error() string { return e.Code }

func Forbidden() error { return ForbiddenCode("PERMISSION_DENIED", "Permission denied") }

func NotFound() error { return NotFoundCode("RESOURCE_NOT_FOUND", "Resource not found") }

func CloneStringsMap(source map[string]string) map[string]string {
	if source == nil {
		return map[string]string{}
	}
	out := make(map[string]string, len(source))
	for key, value := range source {
		out[key] = value
	}
	return out
}

func WorkerSecretNames(versions map[string]string) []string {
	names := make([]string, 0, len(versions))
	for name := range versions {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func SameWorkerSecretVersion(a, b WorkerSecretVersion) bool {
	return a.ID == b.ID && a.Organization == b.Organization && a.Worker == b.Worker &&
		a.Environment == b.Environment && a.Name == b.Name && a.ValueDigest == b.ValueDigest &&
		a.KeyVersion == b.KeyVersion && a.CreatedBy == b.CreatedBy && a.Created.Equal(b.Created)
}

// PreviewBaseName is an internal configuration scope, never a routable environment.
const PreviewBaseName = "@previews-base"

func StorageWorkerEnvironments(worker Worker) map[string]WorkerEnvironment {
	out := make(map[string]WorkerEnvironment, len(worker.Environments)+1)
	for name, env := range worker.Environments {
		out[name] = env
	}
	if worker.PreviewBase != nil {
		out[PreviewBaseName] = *worker.PreviewBase
	}
	return out
}
