package control

import (
	"errors"
	"net/http"

	"github.com/krun-dev/krun/internal/adapters/cfcompat"
	"github.com/krun-dev/krun/internal/domain"
)

const cfPrefix = cfcompat.Prefix

func isProblem(err error, code string) bool {
	var problem *domain.APIError
	return errors.As(err, &problem) && problem.Code == code
}

func cfCredentials(c authCredentials) cfcompat.Credentials {
	return cfcompat.Credentials{Value: c, KeyID: c.keyID, HasSession: c.hasSession}
}

func controlCredentials(c cfcompat.Credentials) authCredentials {
	credentials, _ := c.Value.(authCredentials)
	return credentials
}

func (s *Server) cloudflareRoutes(m *recordingMux) {
	objects := func(st *State, p Principal, r *http.Request) (any, int, error) {
		return s.workerObjects(st, p, r)
	}
	for _, route := range s.cf.Routes(objects) {
		if route.Pattern == "POST "+cfPrefix+"/accounts/{account}/move" {
			m.useScope(scopeNone)
		} else if route.Pattern == "GET "+cfPrefix+"/accounts/{account}/members" ||
			route.Pattern == "GET "+cfPrefix+"/accounts/{account}/members/{member}" {
			m.useScope(scopeWorkspaceDirectory)
		} else if route.AccountScope {
			m.useScope(scopeCloudflareAccounts)
		} else {
			m.useScope(scopeCloudflareOrganization)
		}
		m.HandleFunc(route.Pattern, route.Handler)
	}
}
