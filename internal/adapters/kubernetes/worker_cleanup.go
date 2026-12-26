package kubernetes

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

var cleanupLabelValue = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9_.-]{0,61}[A-Za-z0-9])?$`)

// CleanupBuildResources removes Worker-owned builder resources, but never shared
// serving resources or routes. It returns the number observed, so callers wait
// for Kubernetes garbage collection and retry until a subsequent scan is empty.
func (k *Client) CleanupBuildResources(ctx context.Context, org, worker string, legacyJobs []string) (int, error) {
	count, err := k.CleanupLabeledBuildResources(ctx, org, worker)
	if err != nil {
		return count, err
	}
	legacyCount, err := k.CleanupLegacyBuildResources(ctx, org, worker, legacyJobs)
	return count + legacyCount, err
}

// CleanupLabeledBuildResources scans Jobs, Pods, and Secrets once per cleanup
// task using Worker ownership labels.
func (k *Client) CleanupLabeledBuildResources(ctx context.Context, org, worker string) (int, error) {
	if !cleanupLabelValue.MatchString(org) || !cleanupLabelValue.MatchString(worker) {
		return 0, fmt.Errorf("invalid Worker ownership labels")
	}
	selector := url.Values{"labelSelector": {"app=krun-builder,krun.dev/organization-id=" + org + ",krun.dev/worker-id=" + worker}, "limit": {"100"}}
	count := 0
	for _, base := range []string{k.Jobs(), k.Core("pods"), k.Core("secrets")} {
		continuation := ""
		for {
			if continuation != "" {
				selector.Set("continue", continuation)
			} else {
				selector.Del("continue")
			}
			var list metav1.PartialObjectMetadataList
			if err := k.Call(ctx, http.MethodGet, base+"?"+selector.Encode(), nil, &list); err != nil {
				return count, err
			}
			for _, item := range list.Items {
				count++
				if err := k.deleteOwnedBuildObject(ctx, base, item.ObjectMeta, org, worker, false); err != nil {
					return count, err
				}
			}
			if list.Continue == "" {
				break
			}
			if list.Continue == continuation {
				return count, fmt.Errorf("Kubernetes resource pagination did not advance")
			}
			continuation = list.Continue
		}
	}
	return count, nil
}

// CleanupLegacyBuildResources removes older builder Jobs and Secrets that
// predate ownership labels by checking each recorded Job name directly.
func (k *Client) CleanupLegacyBuildResources(ctx context.Context, org, worker string, legacyJobs []string) (int, error) {
	if !cleanupLabelValue.MatchString(org) || !cleanupLabelValue.MatchString(worker) {
		return 0, fmt.Errorf("invalid Worker ownership labels")
	}
	count := 0
	for _, name := range legacyJobs {
		for _, base := range []string{k.Jobs(), k.Core("secrets")} {
			var object metav1.PartialObjectMetadata
			err := k.Call(ctx, http.MethodGet, base+"/"+url.PathEscape(name), nil, &object)
			if KubeMissing(err) {
				continue
			}
			if err != nil {
				return count, err
			}
			count++
			if err := k.deleteOwnedBuildObject(ctx, base, object.ObjectMeta, org, worker, true); err != nil {
				return count, err
			}
		}
	}
	return count, nil
}

func (k *Client) deleteOwnedBuildObject(ctx context.Context, base string, metadata metav1.ObjectMeta, org, worker string, legacy bool) error {
	labels := metadata.Labels
	if metadata.Name == "" || metadata.UID == "" || labels["app"] != "krun-builder" {
		return fmt.Errorf("refusing to delete unverified builder resource")
	}
	if labels["krun.dev/organization-id"] != "" && labels["krun.dev/organization-id"] != org || labels["krun.dev/worker-id"] != "" && labels["krun.dev/worker-id"] != worker {
		return fmt.Errorf("builder resource ownership does not match")
	}
	if !legacy && (labels["krun.dev/organization-id"] != org || labels["krun.dev/worker-id"] != worker) {
		return fmt.Errorf("builder resource ownership labels are missing")
	}
	policy := metav1.DeletePropagationBackground
	uid := metadata.UID
	options := metav1.DeleteOptions{
		TypeMeta:          metav1.TypeMeta{APIVersion: "v1", Kind: "DeleteOptions"},
		PropagationPolicy: &policy,
		Preconditions:     &metav1.Preconditions{UID: &uid},
	}
	if err := k.Call(ctx, http.MethodDelete, base+"/"+url.PathEscape(metadata.Name), options, nil); err != nil && !KubeMissing(err) {
		return err
	}
	return nil
}
