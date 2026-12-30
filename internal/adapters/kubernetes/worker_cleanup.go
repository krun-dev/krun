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

// CleanupLabeledBuildResources removes Worker-owned builder Jobs, Pods, and
// Secrets once per cleanup task using ownership labels, never shared serving
// resources or routes. It returns the number observed, so callers wait for
// Kubernetes garbage collection and retry until a subsequent scan is empty.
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
				if err := k.deleteOwnedBuildObject(ctx, base, item.ObjectMeta, org, worker); err != nil {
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

func (k *Client) deleteOwnedBuildObject(ctx context.Context, base string, metadata metav1.ObjectMeta, org, worker string) error {
	labels := metadata.Labels
	if metadata.Name == "" || metadata.UID == "" || labels["app"] != "krun-builder" {
		return fmt.Errorf("refusing to delete unverified builder resource")
	}
	if labels["krun.dev/organization-id"] != org || labels["krun.dev/worker-id"] != worker {
		return fmt.Errorf("builder resource ownership does not match")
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
