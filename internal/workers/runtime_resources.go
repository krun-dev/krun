package workers

import (
	"context"
)

// PublishRuntimeResources materializes only stable hostname bindings. Version
// switches read the deployment row directly and never rewrite hostname rows.
func (w *Controller) PublishRuntimeResources(ctx context.Context) (int64, error) {
	dirty, err := w.Service.Store.RuntimeRouteDirty(ctx, 128)
	if err != nil {
		return 0, err
	}
	for _, item := range dirty {
		state, err := w.Service.Store.EdgeConfigState(ctx, []string{item.ID})
		if err != nil {
			return 0, err
		}
		bindings := RuntimeBindingsFromState(state, w.Config)
		if _, err := w.Service.Store.PublishRuntimeBindings(ctx, item, bindings); err != nil {
			return 0, err
		}
	}
	if err := w.Service.Store.DispatchRuntimeNotifications(ctx, w.Replica); err != nil {
		return 0, err
	}
	return int64(len(dirty)), w.Service.Store.CleanupRuntimeResources(ctx)
}
