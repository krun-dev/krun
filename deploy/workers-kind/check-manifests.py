"""Check the pre-provisioned profile without connecting to a cluster."""
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile

from cluster import NS, platform

root = Path(__file__).resolve().parent
with tempfile.TemporaryDirectory() as tmp:
    work = Path(tmp)
    for file in ['manifests.py', 'cluster.py']:
        shutil.copy(root / file, work)
    output = work / 'generated'
    output.mkdir()
    for file in ['git-mock.crt', 'git-mock.key', 'git-mock-ca.crt']:
        (output / file).write_text('fixture')

    images = {name: 'example.invalid/' + name.lower() + ':build-1'
              for name in ('GIT', 'BACKEND', 'RUNTIME', 'BUILDER', 'POSTGRES', 'MINIO', 'LOGS')}
    env = {'PATH': os.environ['PATH'], 'KRUN_E2E_CONTEXT': 'test'}
    env.update({'KRUN_E2E_' + name + '_IMAGE': image for name, image in images.items()})
    subprocess.run([sys.executable, 'manifests.py'], cwd=work, env=env, check=True)
    items = json.loads((output / 'manifests.json').read_text())['items']
    assert all(i['metadata']['namespace'] == NS for i in items)
    assert {i['kind'] for i in items} == {'Secret', 'ConfigMap', 'Deployment', 'Service', 'BackendConfigPolicy'}
    assert 'persistentVolumeClaim' not in json.dumps(items)
    pods = [i['spec']['template']['spec'] for i in items if i['kind'] == 'Deployment']
    containers = [c for pod in pods for c in pod['containers']]
    assert {c['image'] for c in containers} == set(images.values())
    assert all(c['imagePullPolicy'] == 'IfNotPresent' for c in containers)
    control = next(i['data']['control.yaml'] for i in items if i['metadata']['name'] == 'control-config')
    assert images['BUILDER'] in control and 'builder_pull_policy: IfNotPresent' in control
    resources = platform(external=True)
    gateways = [i for i in resources if i['kind'] == 'Gateway']
    assert len(gateways) == 2
    assert all(i['spec']['infrastructure']['parametersRef']['name'] == 'krun-e2e' for i in gateways)
    params = next(i for i in resources if i['kind'] == 'GatewayParameters')
    assert params['spec']['kube']['service']['type'] == 'ClusterIP'
