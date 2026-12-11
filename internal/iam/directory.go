package iam

import (
	"strings"

	"github.com/krun-dev/krun/internal/domain"
)

// SetOIDCDirectorySettings stages validated settings for the IAM transaction.
func (s Service) SetOIDCDirectorySettings(st *domain.State, settings domain.OIDCDirectorySettings) int {
	settings.Revision++
	st.PendingOIDCDirectorySettings = &settings
	st.Revision++
	return settings.Revision
}

func (s Service) BindDirectoryEntity(st *domain.State, m domain.DirectoryMapping) (domain.DirectoryMapping, error) {
	if len(m.Namespace) == 0 || len(m.Namespace) > 128 || len(m.ExternalID) == 0 || len(m.ExternalID) > 512 ||
		strings.TrimSpace(m.ExternalID) == "" || strings.ContainsRune(m.Namespace, 0) || strings.ContainsRune(m.ExternalID, 0) {
		return m, domain.Invalid("INVALID_REQUEST", "Invalid directory namespace or external ID")
	}
	switch m.Kind {
	case "organization":
		if st.Organizations[m.TargetID].ID == "" {
			return m, domain.NotFound()
		}
	case "workspace":
		if st.Workspaces[m.TargetID].ID == "" {
			return m, domain.NotFound()
		}
	default:
		return m, domain.Invalid("INVALID_REQUEST", "Invalid directory entity kind")
	}
	key := domain.DirectoryKey(m.Namespace, m.Kind, m.ExternalID)
	if existing, ok := st.DirectoryMappings[key]; ok {
		if existing.TargetID != m.TargetID || existing.Revision != m.Revision {
			return m, domain.Conflict("REVISION_CONFLICT", "Directory keys cannot be reassigned and revision must match")
		}
		if !m.Active {
			for key, g := range st.DirectoryGrants {
				if g.Namespace == m.Namespace && g.Kind == m.Kind && g.TargetID == m.TargetID {
					delete(st.DirectoryGrants, key)
				}
			}
		}
	} else if !m.Active || m.Revision != 0 {
		return m, domain.Invalid("INVALID_REQUEST", "New directory mapping must be active at revision zero")
	}
	m.Revision++
	st.DirectoryMappings[key] = m
	if m.Kind == "workspace" {
		touchWorkspace(st, m.TargetID)
	}
	st.Revision++
	return m, nil
}

func (s Service) SetAccessBlock(st *domain.State, kind, target, user string, blocked bool) error {
	if _, ok := st.Users[user]; !ok {
		return domain.NotFound()
	}
	key := domain.DirectoryKey(kind, target, user)
	if !blocked {
		delete(st.AccessBlocks, key)
		st.Revision++
		return nil
	}
	st.AccessBlocks[key] = domain.AccessBlock{Kind: kind, TargetID: target, UserID: user}
	for key, g := range st.DirectoryGrants {
		if g.UserID != user {
			continue
		}
		if g.Kind == kind && g.TargetID == target ||
			kind == "organization" && g.Kind == "workspace" && st.Workspaces[g.TargetID].Organization == target {
			delete(st.DirectoryGrants, key)
		}
	}
	if kind == "workspace" {
		touchWorkspace(st, target)
	}
	st.Revision++
	return nil
}
