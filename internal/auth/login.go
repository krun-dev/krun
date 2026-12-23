package auth

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/krun-dev/krun/internal/audit"
	"github.com/krun-dev/krun/internal/authorization"
	appconfig "github.com/krun-dev/krun/internal/config"
	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/iam"
	"github.com/krun-dev/krun/internal/resourcename"
	"github.com/krun-dev/krun/internal/securetoken"
	"github.com/krun-dev/krun/internal/storage"
)

type Service struct {
	Store         *storage.Store
	SourceEnabled func(string) bool
}
type LoginInput struct {
	Provider                                               appconfig.ProviderConfig
	PersonalOrganization                                   bool
	Identity                                               domain.ExternalIdentity
	BrowserHash                                            string
	ExpectedGeneration                                     int
	SessionToken, OldSessionHash, ChallengeHash, RequestID string
}

func (s *Service) CommitLogin(ctx context.Context, in LoginInput) error {
	id := in.Identity

	scope := storage.LoginScope{Source: in.Provider.Source, Subject: id.Subject, PersonalOrganization: in.PersonalOrganization}
	if c := in.Provider.Directory; c != nil && id.Directory != nil {
		scope.Directory, scope.OrganizationID, scope.WorkspaceID = c.Namespace, c.Organization.FixedID, c.Workspace.FixedID
	}
	ctx = context.WithValue(ctx, storage.LoginScopeKey{}, scope)

	at := time.Now().UTC()
	session := domain.Session{Hash: securetoken.Digest(in.SessionToken), CSRF: securetoken.Random(), Created: at, Seen: at, Absolute: at.Add(8 * time.Hour)}
	revisionRetries := 0
	locatorRetries := 0
	personalOrgSuffix := ""
	for {
		err := s.Store.Update(ctx, storage.PartitionIAM, func(st *domain.State) error {

			var user domain.User
			for _, u := range st.Users {
				if u.Source == in.Provider.Source && u.Subject == id.Subject {
					user = u
					break
				}
			}
			wasNewUser := user.ID == ""
			if wasNewUser {
				invite := in.Provider.Source + "\x00" + id.Subject
				if in.Provider.Registration != "jit" && !at.Before(st.Invitations[invite]) {
					return domain.Problem(403, "REGISTRATION_DENIED", "Invitation required")
				}
				delete(st.Invitations, invite)
				user = domain.User{ID: securetoken.NewID("usr"), Source: in.Provider.Source, Subject: id.Subject, Status: "active", AuthVersion: 1}
			}
			if user.Status != "active" {
				return domain.Problem(403, "USER_DISABLED", "User disabled")
			}
			user.Name = id.Name
			user.ExternalID = id.ExternalID
			user.Email = id.Email
			user.EmailVerified = id.EmailVerified
			st.Users[user.ID] = user
			if in.PersonalOrganization && (wasNewUser || !userHasOrganizationMembership(st, user.ID)) {
				if err := ensurePersonalOrganization(st, user, personalOrgSuffix); err != nil {
					return err
				}
			}
			if c := in.Provider.Directory; c != nil {
				if id.Directory == nil {
					if c.Required {
						return domain.Invalid("DIRECTORY_CLAIM_REQUIRED", "Directory claims are required")
					}
				} else {
					staged, err := domain.CloneState(st)
					if err != nil {
						return err
					}
					if err = syncDirectory(staged, user, *c, *id.Directory, at); err == nil {
						*st = *staged
					} else if c.Required {
						return err
					}
				}
			}
			st.Revision++
			session.User = user.ID
			session.AuthVersion = user.AuthVersion
			oldSessionHash := in.OldSessionHash
			st.PendingLogin = &domain.LoginCommit{Session: session, DeleteSessionHash: oldSessionHash, BrowserHash: in.BrowserHash, ExpectedGeneration: in.ExpectedGeneration, EmailChallengeHash: in.ChallengeHash}
			audit.Record(st, authorization.Principal{User: user, Kind: "session"}, in.RequestID, "auth.login", user.ID, true)
			return nil
		})
		if err == nil {
			break
		}
		var conflict *domain.APIError
		if errors.As(err, &conflict) {
			if conflict.Code == "REVISION_CONFLICT" && revisionRetries == 0 {
				revisionRetries++
				continue
			}
			if in.PersonalOrganization && conflict.Code == "LOCATOR_CONFLICT" && locatorRetries < 3 {
				locatorRetries++
				suffixID := securetoken.NewID("p")
				personalOrgSuffix = suffixID[len(suffixID)-6:]
				continue
			}
		}
		return err
	}
	return nil

}

func userHasOrganizationMembership(st *domain.State, userID string) bool {
	for _, member := range st.Members {
		if member.User == userID {
			return true
		}
	}
	return false
}

func personalOrganizationName(user domain.User) string {
	for _, candidate := range []string{user.ExternalID, user.Name} {
		if name := strings.TrimSpace(candidate); name != "" {
			return name
		}
	}
	if email := strings.TrimSpace(user.Email); email != "" {
		if local, _, ok := strings.Cut(email, "@"); ok && strings.TrimSpace(local) != "" {
			return strings.TrimSpace(local)
		}
		return email
	}
	if subject := strings.TrimSpace(user.Subject); subject != "" {
		return subject
	}
	return user.ID
}

func truncateUTF8(value string, maxBytes int) string {
	if len(value) <= maxBytes {
		return value
	}
	end := maxBytes
	for end > 0 && !utf8.RuneStart(value[end]) {
		end--
	}
	return value[:end]
}

func ensurePersonalOrganization(st *domain.State, user domain.User, suffix string) error {
	// Generated personal names stay compact, independently of the display name limit.
	const personalNameMaxBytes = 128
	name := strings.TrimSpace(truncateUTF8(personalOrganizationName(user), personalNameMaxBytes))
	if iam.ValidateOrganizationName(name) != nil {
		name = user.ID
	}
	shortName := ""
	if suffix != "" {
		base, err := resourcename.Make(name, 1, resourcename.OrganizationMax)
		if err != nil || securetoken.IsID(base, "org") {
			base, err = resourcename.Make(user.ID, 1, resourcename.OrganizationMax)
			if err != nil {
				return err
			}
		}
		maxBase := max(resourcename.OrganizationMax-len(suffix)-1, 1)
		if len(base) > maxBase {
			base = strings.TrimRight(base[:maxBase], "-")
		}
		if base == "" {
			base = "org"
		}
		shortName = base + "-" + suffix
	}
	principal := authorization.Principal{User: user, Kind: "session"}
	_, err := (iam.Service{}).CreateOrganization(st, principal, iam.OrganizationCreateInput{Name: name, ShortName: shortName})
	if err != nil && shortName == "" {
		var apiErr *domain.APIError
		if errors.As(err, &apiErr) && apiErr.Code == "LOCATOR_INVALID" {
			_, err = (iam.Service{}).CreateOrganization(st, principal, iam.OrganizationCreateInput{Name: name, ShortName: user.ID})
		}
	}
	return err
}

type LoginChallenge struct{ State, Verifier, Nonce string }

func (s *Service) BeginLogin(ctx context.Context, provider appconfig.ProviderConfig, browserHash string, browser domain.Browser, returnTo string) (LoginChallenge, error) {
	out := LoginChallenge{State: securetoken.Random(), Verifier: securetoken.Random(), Nonce: securetoken.Random()}
	login := domain.Login{Provider: provider.ID, Browser: browserHash, Fingerprint: appconfig.LoginFingerprint(provider), Verifier: out.Verifier, Nonce: out.Nonce, ReturnTo: returnTo, Expires: time.Now().UTC().Add(5 * time.Minute)}
	_, err := s.Store.BeginLoginState(ctx, browserHash, browser, securetoken.Digest(out.State), login)
	return out, err
}
func (s *Service) ConsumeLogin(ctx context.Context, state, browserHash string, provider appconfig.ProviderConfig) (domain.Login, error) {
	invalid := func() (domain.Login, error) {
		return domain.Login{}, domain.Problem(403, "AUTH_STATE_INVALID", "Login state changed")
	}
	stateHash := securetoken.Digest(state)
	login, ok, err := s.Store.LoginState(ctx, stateHash)
	if err != nil {
		return invalid()
	}
	browser, hasBrowser, err := s.Store.BrowserFor(ctx, login.Browser)
	if err != nil {
		return invalid()
	}
	if !ok || !hasBrowser || login.Consumed || login.Provider != provider.ID || login.Browser != browserHash || login.Generation != browser.Generation || !time.Now().UTC().Before(login.Expires) || login.Fingerprint != appconfig.LoginFingerprint(provider) {
		return invalid()
	}
	consumed, err := s.Store.ConsumeLoginState(ctx, stateHash)
	if err != nil || !consumed {
		return invalid()
	}
	return login, nil
}
func (s *Service) LoginCurrent(ctx context.Context, tx domain.Login) bool {
	browser, ok, err := s.Store.BrowserFor(ctx, tx.Browser)
	return err == nil && ok && browser.Generation == tx.Generation && time.Now().UTC().Before(tx.Expires)
}
