"""Platform-owned resources shared by kind and pre-provisioned E2E clusters."""
import json

NS = 'workers-mvp'
GATEWAY_NS = 'kgateway-system'
GATEWAYS = {'workers-mvp': 'private', 'workers-public': 'public'}
LABEL = {'lab': 'krun-workers-mvp'}
RBAC = 'rbac.authorization.k8s.io/v1'


def obj(kind, name, namespace=NS, apiVersion='v1', **fields):
    metadata = {'name': name}
    if namespace:
        metadata['namespace'] = namespace
    return dict(apiVersion=apiVersion, kind=kind, metadata=metadata, **fields)


def rule(group, resources, verbs, names=None):
    entry = dict(apiGroups=[group], resources=resources.split(), verbs=verbs.split())
    if names:
        entry['resourceNames'] = list(names)
    return entry


def grant(namespace, name, rules, account, source=NS):
    return [
        obj('Role', name, namespace, RBAC, rules=rules),
        obj('RoleBinding', name, namespace, RBAC,
            roleRef=dict(apiGroup='rbac.authorization.k8s.io', kind='Role', name=name),
            subjects=[dict(kind='ServiceAccount', name=account, namespace=source)]),
    ]


def platform(external=False):
    namespace = obj('Namespace', NS, None)
    namespace['metadata']['labels'] = dict(LABEL)
    items = [namespace, obj('ServiceAccount', 'workers-control')]
    items += grant(NS, 'workers-control', [
        rule('', 'pods', 'get list delete'),
        rule('', 'secrets', 'get list create patch delete'),
        rule('batch', 'jobs', 'get list create patch delete'),
        rule('discovery.k8s.io', 'endpointslices', 'get list'),
        rule('gateway.networking.k8s.io', 'httproutes', 'get list create patch delete'),
        rule('gateway.kgateway.dev', 'directresponses', 'get create patch'),
    ], 'workers-control')
    items += grant(GATEWAY_NS, 'workers-mvp-reader', [
        rule('gateway.networking.k8s.io', 'gateways', 'get', GATEWAYS),
    ], 'workers-control')
    if external:
        namespace['metadata']['labels']['pod-security.kubernetes.io/enforce'] = 'baseline'
        marker = obj('ServiceAccount', 'krun-e2e-target', automountServiceAccountToken=False)
        marker['metadata']['labels'] = LABEL
        items.append(marker)
        items.append(obj('GatewayParameters', 'krun-e2e', GATEWAY_NS, 'gateway.kgateway.dev/v1alpha1',
                         spec={'kube': {'service': {'type': 'ClusterIP'}}}))
    for name, scope in GATEWAYS.items():
        listener = dict(name=scope, port=8080, protocol='HTTP', allowedRoutes={
            'namespaces': {'from': 'Selector', 'selector': {'matchLabels': LABEL}},
        })
        spec = dict(gatewayClassName='kgateway', listeners=[listener])
        if external:
            spec['infrastructure'] = {'parametersRef': dict(
                group='gateway.kgateway.dev', kind='GatewayParameters', name='krun-e2e')}
        items.append(obj('Gateway', name, GATEWAY_NS, 'gateway.networking.k8s.io/v1', spec=spec))
        items.append(obj('ListenerPolicy', name+'-stream-upgrade', GATEWAY_NS,
                         'gateway.kgateway.dev/v1alpha1', spec={
                             'targetRefs': [dict(group='gateway.networking.k8s.io', kind='Gateway', name=name)],
                             'default': {'httpSettings': {'upgradeConfig': {'enabledUpgrades': ['websocket']}}},
                         }))
    return items


if __name__ == '__main__':
    print(json.dumps(dict(apiVersion='v1', kind='List', items=platform(external=True)), indent=2))
