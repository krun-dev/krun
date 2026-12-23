package control

import (
	"crypto/subtle"
	"net/http"

	"github.com/krun-dev/krun/internal/adapters/runtimeclient"
	appconfig "github.com/krun-dev/krun/internal/config"
)

func (s *Server) workerRuntimePool(r *http.Request) (appconfig.WorkerRuntimePool, bool) {
	if s.Config.Workers == nil {
		return appconfig.WorkerRuntimePool{}, false
	}
	pool, ok := s.Config.Workers.RuntimePool(r.Header.Get("X-Runtime-Pool"))
	serving := subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+pool.RuntimeToken))
	validator := 0
	if pool.ValidatorToken != "" {
		validator = subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+pool.ValidatorToken))
	}
	if !ok || serving|validator != 1 {
		return appconfig.WorkerRuntimePool{}, false
	}
	return pool, true
}

func (s *Server) workerRuntimeArtifact(w http.ResponseWriter, r *http.Request) {
	pool, allowed := s.workerRuntimeServingPool(r)
	if !allowed {
		s.writeError(w, r, forbidden())
		return
	}
	out, err := s.runtimeApplication().Artifact(r.Context(), r.PathValue("artifact"), pool.ID)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	s.json(w, 200, map[string]any{
		"artifact_id":    out.ID,
		"object_key":     out.ObjectKey,
		"archive_sha256": out.ArchiveDigest,
		"module_sha256":  out.ModuleDigest,
		"size":           out.Size,
		"storage":        runtimeclient.ReadGrantPayload(out.Storage),
	})
}

// workerRuntimeVersionSecrets delivers one immutable Version's secrets to
// the serving runtime. Candidate validation receives its secrets with the
// validation request.
func (s *Server) workerRuntimeVersionSecrets(w http.ResponseWriter, r *http.Request) {
	pool, allowed := s.workerRuntimeServingPool(r)
	if !allowed {
		s.writeError(w, r, forbidden())
		return
	}
	out, err := s.runtimeApplication().Secrets(r.Context(), r.PathValue("version"), pool.ID)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	s.json(w, 200, out)
}

func (s *Server) workerRuntimeVersionAssets(w http.ResponseWriter, r *http.Request) {
	pool, allowed := s.workerRuntimeServingPool(r)
	if !allowed {
		s.writeError(w, r, forbidden())
		return
	}
	out, err := s.runtimeApplication().Assets(r.Context(), r.PathValue("version"), pool.ID)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	var grant any
	if out.Storage != nil {
		grant = runtimeclient.ReadGrantPayload(*out.Storage)
	}
	w.Header().Set("Cache-Control", "no-store")
	s.json(w, 200, map[string]any{
		"version_id": out.Version,
		"config":     out.Config,
		"files":      out.Files,
		"storage":    grant,
	})
}

func (s *Server) workerRuntimeAssetCredentials(w http.ResponseWriter, r *http.Request) {
	pool, allowed := s.workerRuntimeServingPool(r)
	if !allowed {
		s.writeError(w, r, forbidden())
		return
	}
	grant, err := s.runtimeApplication().AssetCredentials(r.Context(), r.PathValue("version"), pool.ID)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	s.json(w, 200, runtimeclient.ReadGrantPayload(grant))
}

func (s *Server) workerRuntimeStaticAssetCredentials(w http.ResponseWriter, r *http.Request) {
	pool, allowed := s.workerRuntimeServingPool(r)
	if !allowed {
		s.writeError(w, r, forbidden())
		return
	}
	if s.Config.Access.Enabled {
		ok, err := s.Store.StaticAccessAllowed(r.Context(), r.PathValue("organization"), r.PathValue("worker"))
		if err != nil {
			s.writeError(w, r, err)
			return
		}
		if !ok {
			s.writeError(w, r, forbidden())
			return
		}
	}
	grant, err := s.runtimeApplication().StaticAssetCredentials(
		r.Context(), r.PathValue("organization"), r.PathValue("worker"),
		r.PathValue("digest"), r.PathValue("prefix"), pool,
	)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	s.json(w, 200, runtimeclient.ReadGrantPayload(grant))
}

func (s *Server) workerRuntimeServingPool(r *http.Request) (appconfig.WorkerRuntimePool, bool) {
	pool, allowed := s.workerRuntimePool(r)
	serving := subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+pool.RuntimeToken))
	return pool, allowed && serving == 1
}
