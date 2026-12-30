package workers

import (
	"context"
	"math"

	"github.com/krun-dev/krun/internal/authorization"
	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/storage"
)

type HistoryPageOptions struct {
	Page, Size                int
	Selected, Artifact, State string
}

func (o HistoryPageOptions) offset() int {
	// Very large valid CF page numbers just return an empty page.
	return min(o.Page-1, math.MaxInt/o.Size) * o.Size
}

func (s *Service) BuildPage(ctx context.Context, st *domain.State, p authorization.Principal, ref WorkerRef, options HistoryPageOptions) (storage.BuildHistoryPage, error) {
	var empty storage.BuildHistoryPage
	target, err := s.WorkerCollectionTarget(st, ref, "worker.version.read", p)
	if err != nil {
		return empty, err
	}
	worker := s.WorkerView(st, target)
	if ref.Environment != "" {
		if _, err := s.existingEnvironmentTarget(st, p, ref, "worker.version.read"); err != nil {
			return empty, err
		}
	}
	visible := []string{}
	for name := range worker.Environments {
		target.Environment = name
		decision, err := authorization.Authorize(st, p, "worker.version.read", target)
		if err != nil {
			return empty, err
		}
		if decision.Allowed {
			visible = append(visible, name)
		}
	}
	return s.Store.BuildHistoryPage(ctx, storage.BuildHistoryQuery{
		Account: ref.RuntimeNamespace(), Worker: ref.Worker, Environments: visible,
		Environment: ref.Environment, Artifact: options.Artifact, State: options.State,
		Size: options.Size, Offset: options.offset(),
	})
}

func (s *Service) environmentHistoryQuery(st *domain.State, p authorization.Principal, ref WorkerRef, options HistoryPageOptions) (storage.EnvironmentHistoryQuery, error) {
	if _, err := s.existingEnvironmentTarget(st, p, ref, "worker.version.read"); err != nil {
		return storage.EnvironmentHistoryQuery{}, err
	}
	return storage.EnvironmentHistoryQuery{Account: ref.RuntimeNamespace(), Worker: ref.Worker, Environment: ref.Environment,
		Size: options.Size, Offset: options.offset(), Selected: options.Selected}, nil
}

func (s *Service) ConfigurationPage(ctx context.Context, st *domain.State, p authorization.Principal, ref WorkerRef, options HistoryPageOptions) (storage.ConfigurationPage, error) {
	query, err := s.environmentHistoryQuery(st, p, ref, options)
	if err != nil {
		return storage.ConfigurationPage{}, err
	}
	return s.Store.ConfigurationHistoryPage(ctx, query, st.Workers.Buckets)
}

func (s *Service) ReleasePage(ctx context.Context, st *domain.State, p authorization.Principal, ref WorkerRef, options HistoryPageOptions) (storage.ReleasePage, error) {
	query, err := s.environmentHistoryQuery(st, p, ref, options)
	if err != nil {
		return storage.ReleasePage{}, err
	}
	return s.Store.ReleaseHistoryPage(ctx, query)
}
