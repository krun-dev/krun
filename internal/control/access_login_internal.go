package control

import (
	"context"
	"net/http"
	"time"

	"github.com/krun-dev/krun/internal/access"
	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/securetoken"
)

type accessRuntimeRequest struct {
	domain.AccessTarget
	State        string `json:"state"`
	RedirectPath string `json:"redirect_path"`
	CLICallback  string `json:"cli_callback"`
	CLIState     string `json:"cli_state"`
	Challenge    string `json:"code_challenge"`
	Code         string `json:"code"`
	Verifier     string `json:"code_verifier"`
	Token        string `json:"token"`
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
}

func (s *Server) accessInternal(operation string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		pool, ok := s.workerRuntimeServingPool(r)
		if !ok {
			s.writeError(w, r, forbidden())
			return
		}
		var input accessRuntimeRequest
		if err := bodyWithLimit(r, &input, 32<<10); err != nil {
			s.writeError(w, r, err)
			return
		}
		result, err := s.accessOperation(r.Context(), pool.ID, operation, input)
		if err != nil {
			s.writeError(w, r, err)
			return
		}
		s.json(w, http.StatusOK, result)
	}
}

func (s *Server) accessOperation(ctx context.Context, pool, operation string, input accessRuntimeRequest) (any, error) {
	if operation == "exchange" {
		return s.exchangeAccessCode(ctx, pool, input)
	}
	p, generation, err := s.Store.AccessPolicyByHost(ctx, input.Host)
	if err != nil {
		return nil, err
	}
	if err := access.CheckTarget(input.AccessTarget, p, generation, pool); err != nil {
		return nil, err
	}
	switch operation {
	case "start":
		return s.startAccess(ctx, input)
	case "identity", "assertion":
		return s.accessIdentity(ctx, p, input, operation == "assertion")
	}
	return nil, notFound()
}

func (s *Server) startAccess(ctx context.Context, input accessRuntimeRequest) (any, error) {
	h := domain.AccessHandoff{
		AccessTarget: input.AccessTarget,
		RedirectPath: input.RedirectPath,
		ExpiresAt:    now().Add(10 * time.Minute),
		Login: &domain.AccessLoginContext{
			State: input.State, CLICallback: input.CLICallback, CLIState: input.CLIState, Challenge: input.Challenge,
		},
	}
	if err := access.ValidateStart(h); err != nil {
		return nil, err
	}
	requestID := securetoken.Random()
	if err := s.Store.PutAccessHandoff(ctx, digest("start:"+requestID), "", h); err != nil {
		return nil, err
	}
	return map[string]string{"location": s.Config.Access.PublicURL + accessPrefix + "login?request=" + requestID}, nil
}

func (s *Server) exchangeAccessCode(ctx context.Context, pool string, input accessRuntimeRequest) (any, error) {
	binding, err := access.ExchangeBinding(input.State, input.Verifier)
	if err != nil {
		return nil, err
	}
	var token string
	var expiry int64
	path, err := s.Store.RedeemAccessHandoff(ctx, digest("exchange:"+input.Code), binding, input.AccessTarget,
		func(p domain.AccessPolicy, generation int64, session domain.AccessSession) error {
			if err := access.CheckTarget(input.AccessTarget, p, generation, pool); err != nil {
				return err
			}
			var signErr error
			token, expiry, signErr = access.IssueSession(s.Config.Access, p, session, input.Host, now())
			return signErr
		})
	if err != nil {
		return nil, err
	}
	return map[string]any{"token": token, "expires_at": expiry, "redirect_path": path}, nil
}

func (s *Server) accessIdentity(ctx context.Context, p domain.AccessPolicy, input accessRuntimeRequest, assertion bool) (any, error) {
	if p.IdentityDelivery == "none" || assertion && p.IdentityDelivery != "signed_jwt" {
		return nil, forbidden()
	}
	var claims access.Claims
	var err error
	if input.ClientID != "" || input.ClientSecret != "" {
		if !assertion || input.Token != "" {
			return nil, forbidden()
		}
		claims, err = access.ServiceClaims(p, input.ClientID, input.ClientSecret, now())
		if err != nil {
			return nil, err
		}
	} else {
		claims, err = access.VerifySession(s.Config.Access, p, input.Host, input.Token, now())
		if err != nil {
			return nil, err
		}
		session, ok, err := s.Store.AccessSessionByID(ctx, claims.Session)
		if err != nil {
			return nil, err
		}
		if !ok || session.Sub != claims.Subject || session.ProviderID != claims.Provider || !access.Eligible(s.Config.Access, p, session) {
			return nil, forbidden()
		}
		if !assertion {
			return access.Identity(p, session), nil
		}
		claims.Expiry = min(claims.Expiry, session.ExpiresAt.Unix())
	}
	token, expiry, err := access.IssueAssertion(s.Config.Access, claims, now())
	if err != nil {
		return nil, err
	}
	return map[string]any{"assertion": token, "expires_at": expiry}, nil
}
