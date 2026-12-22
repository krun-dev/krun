package kubernetes

import (
	"context"
	"errors"
	"net/url"
	"sort"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
)

type WorkerPod struct {
	Name string
	UID  string
	IP   string
}

func (k *Client) Members(ctx context.Context, role, pool, service string) ([]WorkerPod, error) {
	var pods corev1.PodList
	if e := k.Call(ctx, "GET", k.Core("pods")+"?labelSelector="+url.QueryEscape("role="+role+",pool="+pool), nil, &pods); e != nil {
		return nil, e
	}
	var slices discoveryv1.EndpointSliceList
	if e := k.Call(ctx, "GET", "/apis/discovery.k8s.io/v1/namespaces/"+k.Namespace+"/endpointslices?labelSelector="+url.QueryEscape("kubernetes.io/service-name="+service), nil, &slices); e != nil {
		return nil, e
	}
	ready := map[string]bool{}
	for _, sl := range slices.Items {
		for _, ep := range sl.Endpoints {
			if ep.TargetRef != nil && ep.Conditions.Ready != nil && *ep.Conditions.Ready {
				ready[string(ep.TargetRef.UID)] = true
			}
		}
	}
	out := []WorkerPod{}
	for _, p := range pods.Items {
		if p.DeletionTimestamp != nil || !ready[string(p.UID)] || p.Status.PodIP == "" {
			continue
		}
		healthy := false
		for _, c := range p.Status.Conditions {
			if c.Type == corev1.PodReady && c.Status == corev1.ConditionTrue {
				healthy = true
			}
		}
		if healthy {
			out = append(out, WorkerPod{p.Name, string(p.UID), p.Status.PodIP})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UID < out[j].UID })
	return out, nil
}

func (k *Client) RuntimeMembers(ctx context.Context, pool, service string) ([]WorkerPod, error) {
	return k.Members(ctx, "krun-runtime", pool, service)
}

func (k *Client) ValidatorMembers(ctx context.Context, pool, service string) ([]WorkerPod, error) {
	return k.Members(ctx, "krun-validator", pool, service)
}

// RuntimePod resolves identity from the API, including Pods still bootstrapping.
// Requiring readiness here would prevent a new Pod from opening its config stream.
func (k *Client) RuntimePod(ctx context.Context, pool, uid string) (WorkerPod, error) {
	var pods corev1.PodList
	if err := k.Call(ctx, "GET", k.Core("pods")+"?labelSelector="+url.QueryEscape("role=krun-runtime,pool="+pool), nil, &pods); err != nil {
		return WorkerPod{}, err
	}
	for _, pod := range pods.Items {
		if string(pod.UID) == uid && pod.DeletionTimestamp == nil && pod.Status.PodIP != "" {
			return WorkerPod{Name: pod.Name, UID: string(pod.UID), IP: pod.Status.PodIP}, nil
		}
	}
	return WorkerPod{}, errors.New("runtime Pod identity not found")
}
