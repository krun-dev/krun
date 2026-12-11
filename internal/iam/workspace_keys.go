package iam

import (
	"slices"
	"time"

	"github.com/krun-dev/krun/internal/authorization"
	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/securetoken"
)

type ScopedKeyInput struct {
	Name      string         `json:"name"`
	ExpiresIn int            `json:"expires_in"`
	Policy    *domain.Policy `json:"policy,omitempty"`
}

func (s Service) CreateScopedKey(st *domain.State, p authorization.Principal, workspace string, in ScopedKeyInput) (CreatedKey, error) {
	if workspace == "" && in.Policy == nil {
		return s.CreatePersonalKey(st, p.User, in.Name, in.ExpiresIn)
	}
	if in.Policy == nil {
		return CreatedKey{}, domain.Invalid("POLICY_INVALID", "Workspace Key requires an explicit policy")
	}
	if err := authorization.ValidateWorkspacePolicy(st, p, workspace, in.Policy); err != nil {
		return CreatedKey{}, err
	}
	out, err := s.CreatePersonalKey(st, p.User, in.Name, in.ExpiresIn)
	if err != nil {
		return CreatedKey{}, err
	}
	key := st.Keys[out.ID]
	key.Policy = *in.Policy
	if workspace != "" {
		key.ScopeKind = "workspace"
		key.CreatedBy = p.User.ID
		key.Owner = ""
		key.Workspace = workspace
		touchWorkspace(st, workspace)
	}
	st.Keys[key.ID] = key
	out.Metadata = key
	return out, nil
}

func (s Service) RotateScopedKey(st *domain.State, p authorization.Principal, key domain.APIKey, revision int, replacement *domain.Policy, overlap time.Duration) (CreatedKey, error) {
	if overlap < 0 || overlap > 15*time.Minute || overlap > 0 && replacement != nil {
		return CreatedKey{}, domain.Invalid("INVALID_REQUEST", "Rotation overlap is limited to 15 minutes and unavailable when replacing policy")
	}
	if !key.Active() {
		return CreatedKey{}, domain.NotFound()
	}
	if key.Revision != revision {
		return CreatedKey{}, domain.Conflict("REVISION_CONFLICT", "Key changed")
	}
	policy := key.Policy
	if replacement != nil {
		if key.ScopeKind != "workspace" {
			return CreatedKey{}, domain.Invalid("POLICY_INVALID", "Only Workspace Key policies can be replaced")
		}
		policy = *replacement
	}
	if len(policy.Statements) > 0 {
		if err := authorization.ValidateWorkspacePolicy(st, p, key.Workspace, &policy); err != nil {
			return CreatedKey{}, err
		}
	}
	secret := "krun_key_" + securetoken.Random()
	key.Prefix = secret[:17]
	key.Policy = policy
	key.Revision++
	st.Keys[key.ID] = key
	st.KeyHashes[key.ID] = securetoken.Digest(secret)
	if st.PendingKeyRotation == nil {
		st.PendingKeyRotation = make(map[string]time.Time)
	}
	until := time.Time{}
	if overlap > 0 {
		until = time.Now().UTC().Add(overlap)
	}
	st.PendingKeyRotation[key.ID] = until
	touchWorkspace(st, key.Workspace)
	st.Revision++
	return CreatedKey{ID: key.ID, Key: secret, Metadata: key, PolicyRevision: key.Revision, Expires: key.Expires}, nil
}

func (s Service) NarrowScopedKey(st *domain.State, p authorization.Principal, key domain.APIKey, name string, revision int, policy *domain.Policy) (domain.APIKey, error) {
	if !key.Active() {
		return domain.APIKey{}, domain.NotFound()
	}
	if key.Revision != revision {
		return domain.APIKey{}, domain.Conflict("REVISION_CONFLICT", "Key changed")
	}
	if name != "" {
		if !nameValid(name) {
			return domain.APIKey{}, domain.Invalid("INVALID_REQUEST", "Invalid Key name")
		}
		key.Name = name
	}
	if policy != nil {
		if len(key.Policy.Statements) == 0 {
			return domain.APIKey{}, domain.Invalid("POLICY_INVALID", "Key mode is fixed")
		}
		if err := authorization.ValidateWorkspacePolicy(st, p, key.Workspace, policy); err != nil {
			return domain.APIKey{}, err
		}
		for _, proposed := range policy.Statements {
			if !slices.ContainsFunc(key.Policy.Statements, func(old domain.Statement) bool { return coversKeyStatement(old, proposed) }) {
				return domain.APIKey{}, domain.Invalid("POLICY_INVALID", "Use policy replacement to expand a Workspace Key")
			}
		}
		key.Policy = *policy
	}
	key.Revision++
	st.Keys[key.ID] = key
	touchWorkspace(st, key.Workspace)
	st.Revision++
	return key, nil
}

func coversKeyStatement(old, next domain.Statement) bool {
	if old.Resource.Workspace != next.Resource.Workspace || old.Resource.Kind != next.Resource.Kind {
		return false
	}
	if !old.Resource.AllWorkspace && (next.Resource.AllWorkspace || !subset(next.Resource.IDs, old.Resource.IDs)) {
		return false
	}
	return subset(next.Actions, old.Actions) &&
		(len(old.Conditions.Environments) == 0 ||
			len(next.Conditions.Environments) != 0 && subset(next.Conditions.Environments, old.Conditions.Environments))
}

func subset(needles, haystack []string) bool {
	for _, value := range needles {
		if !slices.Contains(haystack, value) {
			return false
		}
	}
	return true
}
