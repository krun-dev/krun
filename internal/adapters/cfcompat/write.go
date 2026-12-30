package cfcompat

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/krun-dev/krun/internal/authorization"
	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/securetoken"
	"github.com/krun-dev/krun/internal/storage"
	workerapp "github.com/krun-dev/krun/internal/workers"
)

// Void clears Cron Triggers even for static sites. krun has no scheduler, so
// only an empty set can be read or replaced without dropping requested work.
func (s *Server) cfSchedules(st *domain.State, p authorization.Principal, r *http.Request) (any, int, error) {
	action := "worker.read"
	if r.Method == http.MethodPut {
		action = "worker.publish"
	}
	if _, err := s.WorkerTarget(st, r, "production", action, p); err != nil {
		return nil, 0, err
	}
	if r.Method == http.MethodPut {
		var schedules []json.RawMessage
		if err := s.body(r, &schedules); err != nil {
			return nil, 0, err
		}
		if schedules == nil || len(schedules) != 0 {
			return nil, 0, domain.Problem(422, "SCHEDULES_UNSUPPORTED", "Only an empty Cron Trigger array is supported. This request does not roll back a previous Worker deployment.")
		}
	}
	return map[string]any{"schedules": []any{}}, 200, nil
}

func (s *Server) cfCreateWorker(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name      string `json:"name"`
		Subdomain struct {
			Enabled         *bool `json:"enabled"`
			PreviewsEnabled *bool `json:"previews_enabled"`
		} `json:"subdomain"`
	}
	if err := s.body(r, &in); err != nil {
		s.WriteError(w, r, err)
		return
	}
	_, err := s.cfEnsureScript(r, in.Name)
	if err != nil {
		s.WriteError(w, r, err)
		return
	}
	r.SetPathValue("script", in.Name)
	r, err = s.cfRequest(r)
	if err != nil {
		s.WriteError(w, r, err)
		return
	}
	var out any
	changeSubdomain := in.Subdomain.Enabled != nil || in.Subdomain.PreviewsEnabled != nil
	err = s.cfCall(r, changeSubdomain, func(st *domain.State, p authorization.Principal) error {
		if changeSubdomain {
			target, err := s.WorkerTarget(st, r, "production", "worker.update", p)
			if err != nil {
				return err
			}
			s.Application(r).UpdateWorkerSubdomain(st, p, target, in.Subdomain.Enabled, in.Subdomain.PreviewsEnabled)
		}
		var err error
		out, _, err = s.cfScriptDetails(st, p, r)
		return err
	})
	if err != nil {
		s.WriteError(w, r, err)
		return
	}
	s.JSON(w, 200, Result(out))
}
func (s *Server) cfSubdomainUpdate(st *domain.State, p authorization.Principal, r *http.Request) (any, int, error) {
	target, err := s.WorkerTarget(st, r, "production", "worker.update", p)
	if err != nil {
		return nil, 0, err
	}
	var in struct {
		Enabled         *bool `json:"enabled"`
		PreviewsEnabled *bool `json:"previews_enabled"`
	}
	if err := s.body(r, &in); err != nil {
		return nil, 0, err
	}
	service := s.Application(r).UpdateWorkerSubdomain(st, p, target, in.Enabled, in.PreviewsEnabled)
	return s.cfSubdomain(r, service, service.Environments["production"]), 200, nil
}
func (s *Server) cfDeleteScript(w http.ResponseWriter, r *http.Request) {
	var err error
	r, err = s.cfRequest(r)
	if err != nil {
		s.WriteError(w, r, err)
		return
	}
	c, err := s.ReadCredentials(r)
	if err != nil {
		s.WriteError(w, r, err)
		return
	}
	r, err = s.ScopedRequest(r, c)
	if err != nil {
		s.WriteError(w, r, err)
		return
	}
	err = s.Store.Mutate(r.Context(), storage.PartitionIAM, storage.PartitionIAM, func(st *domain.State) error {
		p, e := s.ProtectedPrincipal(st, c, r, false)
		if e != nil {
			return e
		}
		t, e := s.ResourceTarget(st, r)
		if e != nil {
			return e
		}
		if e = s.Require(st, p, r, "worker.delete", t); e != nil {
			return e
		}
		return s.IAM().DeleteResource(st, t)
	})
	if err != nil {
		s.WriteError(w, r, err)
		return
	}
	s.JSON(w, 200, Result(nil))
}
func (s *Server) cfCreateDeployment(w http.ResponseWriter, r *http.Request) {
	var err error
	r, err = s.cfRequest(r)
	if err != nil {
		s.WriteError(w, r, err)
		return
	}
	var in struct {
		Strategy           string                           `json:"strategy"`
		Versions           []workerapp.DeploymentPercentage `json:"versions"`
		Annotations        map[string]string                `json:"annotations"`
		CodeUpdateStrategy json.RawMessage                  `json:"code_update_strategy"`
	}
	if err = s.body(r, &in); err != nil {
		s.WriteError(w, r, err)
		return
	}
	versions, err := workerapp.DeploymentWeights(in.Versions)
	if err != nil || in.Strategy != "" && in.Strategy != "percentage" {
		if err == nil {
			err = domain.Invalid("UNSUPPORTED_DEPLOYMENT", "Only percentage strategy is supported")
		}
		s.WriteError(w, r, err)
		return
	}
	for key := range in.Annotations {
		if key != "workers/message" {
			s.WriteError(w, r, domain.Invalid("UNSUPPORTED_METADATA", "Unsupported deployment annotation"))
			return
		}
	}
	var op domain.WorkerOperation
	err = s.cfCall(r, true, func(st *domain.State, p authorization.Principal) error {
		ref := workerRef(r)
		kind := "publish"
		t, e := s.WorkerTarget(st, r, ref.Environment, "worker.publish", p)
		if e != nil && len(versions) == 1 {
			// Wrangler sends the same single-version request for promotion and
			// rollback. A rollback-only credential may only use a historical version.
			t, e = s.WorkerTarget(st, r, ref.Environment, "worker.rollback", p)
			if e == nil {
				kind = "rollback"
			}
		}
		if e != nil {
			return e
		}
		service := s.Application(r).Worker(st, t)
		env := service.Environments[ref.Environment]
		out, _, e := s.Application(r).WorkerDeploymentCreate(r.Context(), st, p, ref, t, ref.Environment, kind, workerapp.WorkerDeploymentCreateInput{Versions: versions, Message: in.Annotations["workers/message"], Revision: env.Revision, Key: securetoken.UUID()})
		if e == nil {
			op = out.(domain.WorkerOperation)
		}
		return e
	})
	if err == nil {
		err = s.cfWait(r, op.ID)
	}
	if err != nil {
		s.WriteError(w, r, err)
		return
	}
	var out any
	err = s.cfCall(r, false, func(st *domain.State, p authorization.Principal) error {
		for _, d := range st.Workers.Deployments {
			if d.Operation == op.ID {
				out = cfDeployment(d)
				return nil
			}
		}
		return domain.NotFound()
	})
	if err != nil {
		s.WriteError(w, r, err)
		return
	}
	s.JSON(w, 200, Result(out))
}
func (s *Server) cfSecretChange(w http.ResponseWriter, r *http.Request) {
	var err error
	r, err = s.cfRequest(r)
	if err != nil {
		s.WriteError(w, r, err)
		return
	}
	if r.PathValue("preview") != "" && r.PathValue("deployment") != "latest" {
		s.WriteError(w, r, domain.Problem(422, "UNSUPPORTED_DEPLOYMENT", "Only the latest Preview deployment can be patched"))
		return
	}
	secrets := map[string]*string{}
	if r.Method == http.MethodDelete {
		secrets[r.PathValue("secret")] = nil
	} else if strings.HasSuffix(r.URL.Path, "/secrets") {
		var in Binding
		if err = s.body(r, &in); err == nil {
			if in.Type != "secret_text" {
				err = domain.Problem(422, "UNSUPPORTED_BINDING", "Expected secret_text")
			}
			secrets[in.Name] = &in.Text
		}
	} else {
		var in struct {
			Secrets     map[string]*Binding `json:"secrets"`
			Env         map[string]*Binding `json:"env"`
			Annotations map[string]string   `json:"annotations"`
		}
		err = s.body(r, &in)
		bindings := in.Secrets
		if r.PathValue("preview") != "" {
			bindings = in.Env
		}
		for name, b := range bindings {
			if b == nil {
				secrets[name] = nil
			} else if b.Type != "secret_text" {
				err = domain.Problem(422, "UNSUPPORTED_BINDING", "Expected secret_text")
			} else {
				value := b.Text
				secrets[name] = &value
			}
		}
	}
	if err != nil {
		s.WriteError(w, r, err)
		return
	}
	var result any
	var op domain.WorkerOperation
	err = s.cfCall(r, true, func(st *domain.State, p authorization.Principal) error {
		ref := workerRef(r)
		target, e := s.WorkerTarget(st, r, ref.Environment, "worker.publish", p)
		if e != nil {
			return e
		}
		env, exists := s.Application(r).Worker(st, target).Environments[ref.Environment]
		if !exists || !ref.MatchesEnvironment(env) {
			return domain.NotFound()
		}
		if env.Version == "" {
			return domain.Problem(409, "VERSION_NOT_DEPLOYED", "Deploy a domain.Worker before changing secrets")
		}
		// Ordinary Secret operations must not silently discard an uploaded draft.
		for _, v := range st.Workers.Versions {
			if v.Organization == ref.RuntimeNamespace() && v.Worker == ref.Worker && v.Environment == ref.Environment && v.Created.After(st.Workers.Versions[env.Version].Created) {
				return domain.Problem(409, "VERSION_NOT_DEPLOYED", "Deploy the latest uploaded version before changing secrets")
			}
		}
		result, _, e = s.Application(r).WorkerSecretBatch(r.Context(), st, p, ref, target, ref.Environment, workerapp.WorkerSecretBatchInput{Secrets: secrets, Revision: env.Revision, Key: securetoken.UUID()})
		if e == nil {
			op, _ = result.(domain.WorkerOperation)
		}
		return e
	})
	if err == nil && op.ID != "" {
		err = s.cfWait(r, op.ID)
	}
	if err != nil {
		s.WriteError(w, r, err)
		return
	}
	out := any(nil)
	if r.PathValue("preview") != "" {
		r.SetPathValue("deployment", "latest")
		err = s.cfCall(r, false, func(st *domain.State, p authorization.Principal) error {
			var e error
			out, _, e = s.cfPreviewDeployments(st, p, r)
			return e
		})
	} else if strings.HasSuffix(r.URL.Path, "/secrets-bulk") {
		out = map[string]any{"successful": len(secrets), "failed": 0}
	}
	if err != nil {
		s.WriteError(w, r, err)
		return
	}
	s.JSON(w, 200, Result(out))
}
func (s *Server) cfPreviewBase(st *domain.State, p authorization.Principal, r *http.Request) (any, int, error) {
	var in struct {
		Base struct {
			Env map[string]*Binding `json:"env"`
		} `json:"previews_base_config"`
	}
	if err := s.body(r, &in); err != nil {
		return nil, 0, err
	}
	ref := workerRef(r)
	ref.Environment = domain.PreviewBaseName
	input, err := BindingInput(UploadMetadata{Env: in.Base.Env}, true)
	if err != nil {
		return nil, 0, err
	}
	if err = s.Application(r).StageBindings(r.Context(), st, p, ref, input); err != nil {
		return nil, 0, err
	}
	return s.cfScriptDetails(st, p, r)
}
