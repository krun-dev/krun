#!/usr/bin/env python3
import base64,json,pathlib,secrets,os,ipaddress,socket,re,hmac,hashlib
root=pathlib.Path(__file__).resolve().parent
build_dir=root/'generated'
dev_config=os.environ.get('KRUN_DEV_KIND_CONFIG')
out=pathlib.Path(os.environ['KRUN_DEV_KIND_STATE']) if dev_config else build_dir
out.mkdir(parents=True,exist_ok=True,mode=0o700)
credential_file=out/'credentials.json'
if credential_file.exists():
 credential_file.chmod(0o600)
 credentials=json.loads(credential_file.read_text())
else:
 credentials={k:secrets.token_hex(24) for k in ['db_password','s3_secret','runtime_token','management_token']};credentials['s3_access']='krun-workers';credentials['worker_secrets_key']=base64.b64encode(secrets.token_bytes(32)).decode();credential_file.write_text(json.dumps(credentials));credential_file.chmod(0o600)
if 'worker_secrets_key' not in credentials:
 credentials['worker_secrets_key']=base64.b64encode(secrets.token_bytes(32)).decode();credential_file.write_text(json.dumps(credentials));credential_file.chmod(0o600)
git_mock_certificate=(build_dir/'git-mock.crt').read_text()
git_mock_private_key=(build_dir/'git-mock.key').read_text()
git_mock_ca=(build_dir/'git-mock-ca.crt').read_text()
api_ips=[str(ipaddress.ip_address(x)) for x in os.environ['KRUN_KUBE_API_IPS'].split(',')]
ns='workers-mvp';tag='20261013';items=[]
database=os.environ.get('KRUN_E2E_DATABASE','krun_e2e')
if not re.fullmatch(r'[a-z][a-z0-9_]{0,62}',database): raise SystemExit('Invalid KRUN_E2E_DATABASE')
bucket=os.environ.get('KRUN_E2E_BUCKET','krun-e2e')
if not re.fullmatch(r'[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]',bucket): raise SystemExit('Invalid KRUN_E2E_BUCKET')
def resource(kind,name,**fields):
 return {'apiVersion':fields.pop('apiVersion','v1'),'kind':kind,'metadata':{'name':name,'namespace':ns},**fields}
items.append({'apiVersion':'v1','kind':'Namespace','metadata':{'name':ns,'labels':{'lab':'krun-workers-mvp'}}})
def derive_token(key, label):
 return base64.urlsafe_b64encode(hmac.new(credentials[key].encode(),label.encode(),hashlib.sha256).digest()).decode().rstrip('=')

validator_token=derive_token('runtime_token','krun/validator/default')
isolated_runtime_token=derive_token('runtime_token','krun/kind/runtime/isolated')
isolated_management_token=derive_token('management_token','krun/kind/management/isolated')
items.append(resource('Secret','workers-credentials',stringData={'KRUN_DATABASE_URL':f'postgres://postgres:{credentials["db_password"]}@postgres:5432/{database}?sslmode=disable','POSTGRES_PASSWORD':credentials['db_password'],'KRUN_S3_ACCESS':credentials['s3_access'],'KRUN_S3_SECRET':credentials['s3_secret'],'KRUN_RUNTIME_TOKEN':credentials['runtime_token'],'KRUN_VALIDATOR_TOKEN':validator_token,'KRUN_ISOLATED_RUNTIME_TOKEN':isolated_runtime_token,'KRUN_ISOLATED_MANAGEMENT_TOKEN':isolated_management_token,'KRUN_MANAGEMENT_TOKEN':credentials['management_token'],'KRUN_WORKERS_SECRETS_KEY':credentials['worker_secrets_key'],'MINIO_ROOT_USER':credentials['s3_access'],'MINIO_ROOT_PASSWORD':credentials['s3_secret']}))
items.append(resource('Secret','git-mock-tls',type='kubernetes.io/tls',stringData={'tls.crt':git_mock_certificate,'tls.key':git_mock_private_key,'ca.crt':git_mock_ca}))
def claim(name,size):items.append(resource('PersistentVolumeClaim',name,spec={'accessModes':['ReadWriteOnce'],'resources':{'requests':{'storage':size}}}))
claim('postgres-data','1Gi');claim('minio-data','1Gi')
def service(name,ports,selector=None):items.append(resource('Service',name,spec={'selector':selector or {'app':name},'ports':[{'name':f'p{p}','port':p,'targetPort':p} for p in ports]}))
def deployment(name,containers,replicas=1,labels=None,**spec):items.append(resource('Deployment',name,apiVersion='apps/v1',spec={'replicas':replicas,'selector':{'matchLabels':{'app':name}},'template':{'metadata':{'labels':{'app':name,**(labels or {})}},'spec':{'automountServiceAccountToken':False,'containers':containers,**spec}}}))
def env(name):return {'name':name,'valueFrom':{'secretKeyRef':{'name':'workers-credentials','key':name}}}
def limits(memory='256Mi',request='64Mi'):return {'requests':{'cpu':'50m','memory':request},'limits':{'cpu':'1','memory':memory}}
def secure():return {'allowPrivilegeEscalation':False,'readOnlyRootFilesystem':True,'runAsNonRoot':True,'runAsUser':1000,'capabilities':{'drop':['ALL']},'seccompProfile':{'type':'RuntimeDefault'}}
deployment('postgres',[{'name':'postgres','image':'postgres:18-alpine','imagePullPolicy':'Never','env':[env('POSTGRES_PASSWORD')],'volumeMounts':[{'name':'data','mountPath':'/var/lib/postgresql'}],'readinessProbe':{'exec':{'command':['pg_isready','-U','postgres']},'periodSeconds':2},'resources':limits('1Gi','256Mi')}],volumes=[{'name':'data','persistentVolumeClaim':{'claimName':'postgres-data'}}]);service('postgres',[5432])
deployment('minio',[{'name':'minio','image':'krun-e2e-minio:20250907','imagePullPolicy':'Never','args':['server','/data','--console-address',':9001'],'env':[env('MINIO_ROOT_USER'),env('MINIO_ROOT_PASSWORD')],'volumeMounts':[{'name':'data','mountPath':'/data'}],'readinessProbe':{'httpGet':{'path':'/minio/health/ready','port':9000},'periodSeconds':2},'resources':limits('512Mi')}],volumes=[{'name':'data','persistentVolumeClaim':{'claimName':'minio-data'}}]);service('minio',[9000])
deployment('victoria-logs',[{'name':'victoria-logs','image':'victoriametrics/victoria-logs:v1.55.0','imagePullPolicy':'Never','args':['-storageDataPath=/data','-retentionPeriod=3d'],'volumeMounts':[{'name':'data','mountPath':'/data'}],'readinessProbe':{'httpGet':{'path':'/health','port':9428},'periodSeconds':2},'resources':limits('512Mi')}],volumes=[{'name':'data','emptyDir':{}}]);service('victoria-logs',[9428])
deployment('git-mock',[{'name':'git-mock','image':f'krun-e2e-git-mock:{tag}','imagePullPolicy':'Never','securityContext':secure(),'volumeMounts':[{'name':'tls','mountPath':'/tls','readOnly':True}],'readinessProbe':{'httpGet':{'scheme':'HTTPS','path':'/healthz','port':8443},'periodSeconds':2},'resources':limits('256Mi')}],volumes=[{'name':'tls','secret':{'secretName':'git-mock-tls'}}]);items.append(resource('Service','git-mock',spec={'selector':{'app':'git-mock'},'ports':[{'name':'https','port':443,'targetPort':8443}]}))
config='''listen: 127.0.0.1:9000
internal_listen: 127.0.0.1:9002
public_url: http://127.0.0.1:4380
development: true
static_dir: /app/dist
db: ${KRUN_DATABASE_URL}
providers:
  - id: local
    source_id: workers-kind-development
    type: dev
    name: kind 开发登录
workers:
  reconcile_concurrency: 8
  namespace: workers-mvp
  builder_image: krun-worker-builder:20261013
  builder_pull_policy: Never
  builder_logs:
    ingest_url: http://victoria-logs:9428/insert/jsonline
    query_url: http://victoria-logs:9428
    signing_key: ${KRUN_WORKERS_SECRETS_KEY}
  builder_timeout_seconds: 600
  npm_registry: https://git-mock/npm/
  clone_directory: /workdir
  validator_pool: default
  runtime_pools:
    - id: default
      access: [public, private]
      private_egress: direct
      public_egress: direct
      runtime_service: runtime-default
      execution:
        streams:
          sse_paths: [/sse]
      validator_service: runtime-validator-default
      runtime_token: ${KRUN_RUNTIME_TOKEN}
      management_token: ${KRUN_MANAGEMENT_TOKEN}
      labels:
        placement: default
      default: true
    - id: isolated
      access: [private]
      private_egress: direct
      public_egress: direct
      runtime_service: runtime-isolated
      runtime_token: ${KRUN_ISOLATED_RUNTIME_TOKEN}
      management_token: ${KRUN_ISOLATED_MANAGEMENT_TOKEN}
      labels:
        placement: isolated
  gateways:
    - id: internal
      name: workers-mvp
      namespace: kgateway-system
      section: private
    - id: external
      name: workers-public
      namespace: kgateway-system
      section: public
  domains:
    - id: internal
      types: [worker_default]
      domain: workers.test
      label: 内网
      access: private
      labels:
        exposure: internal
      gateway: internal
      default: true
      static_domain: static.workers.test
    - id: external
      types: [worker_default]
      # A sibling suffix keeps the private Gateway wildcard from matching public hosts.
      domain: public-workers.test
      label: 公网
      access: public
      labels:
        exposure: external
      gateway: external
      static_domain: static.public-workers.test
    - id: isolated
      types: [worker_default]
      domain: isolated-workers.test
      label: 隔离池内网
      access: private
      labels:
        exposure: isolated
      gateway: internal
  network_profiles:
    - id: internal-service
      name: 内网服务
      description: kind 环境的内部入口。
      pool_selector:
        placement: default
      domain_selector:
        exposure: internal
      requirements:
        ingress: [private]
        private_egress: direct
        public_egress: direct
      approval: none
      visibility: public
      default: true
    - id: external-service
      name: 公网服务
      description: kind 环境的外部入口。
      pool_selector:
        placement: default
      domain_selector:
        exposure: external
      requirements:
        ingress: [public]
        private_egress: direct
        public_egress: direct
      approval: none
      visibility: public
    - id: isolated-service
      name: 隔离池服务
      description: kind 环境跨池调用的内部入口。
      pool_selector:
        placement: isolated
      domain_selector:
        exposure: isolated
      requirements:
        ingress: [private]
        private_egress: direct
        public_egress: direct
      approval: none
      visibility: public
  secrets_active_key: v1
  secrets_keys:
    v1: ${KRUN_WORKERS_SECRETS_KEY}
  artifact_storage:
    endpoint: http://minio:9000
    bucket: krun-artifacts
    location_id: primary
    credentials:
      mode: ak_sk
      access_key_id: ${KRUN_S3_ACCESS}
      secret_access_key: ${KRUN_S3_SECRET}
  repository_providers:
    - id: kind-git
      type: gitlab
      name: kind Git fixture
      enabled: true
      priority: 1
      base_url: https://git-mock
      allow_private_network: true
    - id: company-gitlab
      type: gitlab
      name: 公司 GitLab
      enabled: true
      priority: 10
      base_url: https://gitlab.example.internal
    - id: github
      type: github
      name: GitHub
      enabled: true
      priority: 20
      base_url: https://github.com
    - id: gitlab
      type: gitlab
      name: GitLab.com
      enabled: true
      priority: 30
      base_url: https://gitlab.com
'''
config=config.replace('krun-artifacts',bucket)
console_origin = os.environ.get('KRUN_E2E_ORIGIN', 'http://127.0.0.1:4380').removesuffix('/')
origin_match = re.fullmatch(r'http://127\.0\.0\.1(?::([1-9][0-9]{0,4}))?', console_origin)
if not origin_match or int(origin_match[1] or '80') > 65535:
 raise SystemExit('KRUN_E2E_ORIGIN must be a loopback HTTP origin at 127.0.0.1')
console_origin = console_origin.removesuffix(':80')
config=config.replace('public_url: http://127.0.0.1:4380', 'public_url: '+json.dumps(console_origin))

if dev_config:
 overrides=json.loads(pathlib.Path(dev_config).read_text())
 _, _, worker_config=config.partition('\nworkers:\n')
 local_config={
  'listen':'127.0.0.1:9000','internal_listen':'127.0.0.1:9002',
  'public_url':console_origin,'development':True,'static_dir':'/app/dist',
  'db':'${KRUN_DATABASE_URL}',
  'organization_self_service':True,
  'providers':[{'id':'local','source_id':'local-development','type':'dev','name':'本地开发登录'}],
  **overrides,
 }
 # JSON values are also YAML scalars/mappings; keep expansion inside the
 # application's loader, and never publish identity credentials in a ConfigMap.
 config=''.join(key+': '+json.dumps(value,ensure_ascii=False)+'\n' for key,value in local_config.items())
 worker_config=worker_config.replace('npm_registry: https://git-mock/npm/','npm_registry: https://registry.npmjs.org/')
 config+='workers:\n'+worker_config
 items.append(resource('Secret','control-config',stringData={'control.yaml':config}))
else:
 items.append(resource('ConfigMap','control-config',data={'control.yaml':config}))
items.append(resource('ServiceAccount','workers-control'))
items.append(resource('Role','workers-control',apiVersion='rbac.authorization.k8s.io/v1',rules=[{'apiGroups':[''],'resources':['pods'],'verbs':['get','list','delete']},{'apiGroups':[''],'resources':['secrets'],'verbs':['get','list','create','patch','delete']},{'apiGroups':['batch'],'resources':['jobs'],'verbs':['get','list','create','patch','delete']},{'apiGroups':['discovery.k8s.io'],'resources':['endpointslices'],'verbs':['get','list']},{'apiGroups':['gateway.networking.k8s.io'],'resources':['httproutes'],'verbs':['get','list','create','patch','delete'] },{'apiGroups':['gateway.kgateway.dev'],'resources':['directresponses'],'verbs':['get','create','patch']}]))
items.append(resource('RoleBinding','workers-control',apiVersion='rbac.authorization.k8s.io/v1',roleRef={'apiGroup':'rbac.authorization.k8s.io','kind':'Role','name':'workers-control'},subjects=[{'kind':'ServiceAccount','name':'workers-control','namespace':ns}]))
items.append({'apiVersion':'rbac.authorization.k8s.io/v1','kind':'Role','metadata':{'name':'workers-mvp-reader','namespace':'kgateway-system'},'rules':[{'apiGroups':['gateway.networking.k8s.io'],'resources':['gateways'],'resourceNames':['workers-mvp','workers-public'],'verbs':['get']}]})
items.append({'apiVersion':'rbac.authorization.k8s.io/v1','kind':'RoleBinding','metadata':{'name':'workers-mvp-reader','namespace':'kgateway-system'},'roleRef':{'apiGroup':'rbac.authorization.k8s.io','kind':'Role','name':'workers-mvp-reader'},'subjects':[{'kind':'ServiceAccount','name':'workers-control','namespace':ns}]})
backend_image = f'krun-workers-backend:{tag}'
deployment('backend', [
 {'name': 'backend', 'image': backend_image, 'imagePullPolicy': 'Never',
  'env': [env(n) for n in ['KRUN_DATABASE_URL', 'KRUN_S3_ACCESS', 'KRUN_S3_SECRET',
                          'KRUN_RUNTIME_TOKEN', 'KRUN_MANAGEMENT_TOKEN', 'KRUN_ISOLATED_RUNTIME_TOKEN',
                          'KRUN_ISOLATED_MANAGEMENT_TOKEN', 'KRUN_WORKERS_SECRETS_KEY']],
  'securityContext': secure(),
  'volumeMounts': [{'name': 'config', 'mountPath': '/config', 'readOnly': True},
                   {'name': 'workdir', 'mountPath': '/workdir'}],
  'resources': limits('1Gi', '128Mi'),
  'readinessProbe': {'exec': {'command': ['curl', '-fsS', 'http://127.0.0.1:9000/api/healthz']},
                     'periodSeconds': 5}},
 # The control plane is reached through kubectl port-forward. Only the
 # authenticated Runtime API is forwarded onto the Pod network.
 {'name': 'runtime-api-forwarder', 'image': backend_image, 'imagePullPolicy': 'Never',
  'command': ['socat', 'TCP4-LISTEN:9001,reuseaddr,fork', 'TCP4:127.0.0.1:9002'],
  'securityContext': secure(),
  'resources': limits('64Mi', '16Mi'),
  'readinessProbe': {'tcpSocket': {'port': 9001}, 'periodSeconds': 5}},
], serviceAccountName='workers-control', automountServiceAccountToken=True,
 volumes=[{'name': 'config', **({'secret': {'secretName': 'control-config'}} if dev_config else {'configMap': {'name': 'control-config'}})},
          {'name': 'workdir', 'emptyDir': {}}],
 terminationGracePeriodSeconds=10)
service('backend', [9001])
# The trusted runtime signs configuration reads against the fixture MinIO.
# User Workers have no access to its storage bindings. workerd's network
# allow-list takes CIDR blocks only (host:port is rejected at startup), so it
# must cover the object-storage Service ClusterIP; NetworkPolicy still pins the
# real destination to the minio Pods on :9000.
def serving_config(pool):
 static_domains={"static.workers.test": "int", "static.public-workers.test": "pub"} if pool == 'default' else {}
 agent={
  'control_url':'http://backend:9001/api/internal/workers/config/v2/watch',
  'pool':pool,
  'token_file':'/secrets/KRUN_RUNTIME_TOKEN',
  'pod_file':'/pod/uid',
  'static_hosts':sorted(static_domains),
  'limits':{
   'frame_bytes':262144,
   'resource_bytes':4194304,
   'pod_cache_bytes':67108864,
   'pod_cache_entries':65536,
   'pod_cold_concurrency':4,
  },
 }
 return f'''# krun-config-agent {json.dumps(agent)}
using W = import "/workerd/workerd.capnp";
const config :W.Config = (
 services = [
  (name="entry",worker=(modules=[
   (name="entry.js",esModule=embed "/app/entry.js"),
   (name="assets.js",esModule=embed "/app/assets.js"),
   (name="service.js",esModule=embed "/app/service.js"),
   (name="cache.js",esModule=embed "/app/cache.js"),
   (name="storage.js",esModule=embed "/app/storage.js"),
   (name="storage/signature.js",esModule=embed "/app/storage/signature.js"),
   (name="storage/signer.js",esModule=embed "/app/storage/signer.js"),
   (name="storage/metadata.js",esModule=embed "/app/storage/metadata.js"),
   (name="storage/xml.js",esModule=embed "/app/storage/xml.js"),
   (name="storage/binding.js",esModule=embed "/app/storage/binding.js")
  ],compatibilityDate="2026-09-28",compatibilityFlags=["experimental", "enable_ctx_exports", "enable_request_signal"],bindings=[
   (name="CACHE_SOURCE",text=embed "/app/cache.js"),
   (name="R2_BINDING_SOURCE",text=embed "/app/storage/binding.js"),
   (name="R2_METADATA_SOURCE",text=embed "/app/storage/metadata.js"),
   (name="R2_XML_SOURCE",text=embed "/app/storage/xml.js"),
   (name="LOADER",workerLoader=(id="workers-mvp-{pool}")),
   (name="PLATFORM",service="platform"),
   (name="POOL_SLOT",text="krun-unassigned-slot"),
   (name="POOL_COORDINATOR",service="pool-coordinator"),
   (name="POD_NAME",text=embed "/pod/name"),
   (name="POD_UID",text=embed "/pod/uid"),
   (name="RUNTIME_TOKEN",text=embed "/secrets/KRUN_RUNTIME_TOKEN"),
   (name="MANAGEMENT_TOKEN",text=embed "/secrets/KRUN_MANAGEMENT_TOKEN"),
   (name="RUNTIME_POOL",text="{pool}"),
   (name="CONFIG_PROTOCOL",text="2"),
   (name="CONFIG_BASE",text="http://minio:9000/{bucket}/config/pools/{pool}"),
   (name="STORAGE_ACCESS_KEY",text=embed "/secrets/KRUN_S3_ACCESS"),
   (name="STORAGE_SECRET_KEY",text=embed "/secrets/KRUN_S3_SECRET"),
   (name="STORAGE_REGION",text="us-east-1"),
   (name="STATIC_DOMAINS",text={json.dumps(json.dumps(static_domains))}),
   (name="ASSETS_CACHE_MAX",text="67108864")
  ],globalOutbound="storage")),
  (name="platform",external=(address="backend:9001",http=())),
  (name="pool-coordinator",external=(address="127.0.0.1:8085",http=())),
  (name="storage",network=(allow=["10.96.0.0/12","192.168.0.0/16"])),
  (name="deny",network=(allow=[]))
 ], sockets=[
  (name="private",address="*:8081",http=(),service=(name="entry",entrypoint="Private")),
  (name="management",address="*:8083",http=(),service=(name="entry",entrypoint="Management")),
  (name="metrics",address="*:8084",http=(),service=(name="entry",entrypoint="Metrics"))
 ]
);'''
validator_capnp='''using W = import "/workerd/workerd.capnp";
const config :W.Config = (
 services = [
  (name="entry",worker=(modules=[
   (name="entry.js",esModule=embed "/app/entry.js"),
   (name="assets.js",esModule=embed "/app/assets.js"),
   (name="service.js",esModule=embed "/app/service.js"),
   (name="cache.js",esModule=embed "/app/cache.js"),
   (name="storage.js",esModule=embed "/app/storage.js"),
   (name="storage/signature.js",esModule=embed "/app/storage/signature.js"),
   (name="storage/signer.js",esModule=embed "/app/storage/signer.js"),
   (name="storage/metadata.js",esModule=embed "/app/storage/metadata.js"),
   (name="storage/xml.js",esModule=embed "/app/storage/xml.js"),
   (name="storage/binding.js",esModule=embed "/app/storage/binding.js")
  ],compatibilityDate="2026-09-28",compatibilityFlags=["experimental", "enable_ctx_exports", "enable_request_signal"],bindings=[
   (name="CACHE_SOURCE",text=embed "/app/cache.js"),
   (name="R2_BINDING_SOURCE",text=embed "/app/storage/binding.js"),
   (name="R2_METADATA_SOURCE",text=embed "/app/storage/metadata.js"),
   (name="R2_XML_SOURCE",text=embed "/app/storage/xml.js"),
   (name="LOADER",workerLoader=(id="workers-mvp-validator-default")),
   (name="PLATFORM",service="platform"),
   (name="POD_NAME",text=embed "/pod/name"),
   (name="POD_UID",text=embed "/pod/uid"),
   (name="RUNTIME_TOKEN",text=embed "/secrets/KRUN_RUNTIME_TOKEN"),
   (name="MANAGEMENT_TOKEN",text=embed "/secrets/KRUN_MANAGEMENT_TOKEN"),
   (name="RUNTIME_POOL",text="default"),
   (name="VALIDATOR_ONLY",text="true"),
   (name="ASSETS_CACHE_MAX",text="16777216")
  ],globalOutbound="storage")),
  (name="platform",external=(address="backend:9001",http=())),
  (name="storage",network=(allow=["10.96.0.0/12","192.168.0.0/16"]))
 ], sockets=[
  (name="management",address="*:8083",http=(),service=(name="entry",entrypoint="Management"))
 ]
);'''
def serving_runtime(pool, replicas, runtime_token, management_token):
 name=f'runtime-{pool}'
 digest=hashlib.sha256(pool.encode()).hexdigest()[:20]
 peer_name='krun-execution-'+digest
 stream_name='krun-stream-'+digest
 stream_env=[
  {'name':'POOL_STREAMS_ENABLED','value':'1'},
  {'name':'POOL_SSE_PATHS','value':'/sse'},
 ] if pool=='default' else []
 config_name='runtime-config' if pool == 'default' else f'{name}-config'
 items.append(resource('ConfigMap',config_name,data={'runtime.capnp':serving_config(pool)}))
 secrets=[{'key':runtime_token,'path':'KRUN_RUNTIME_TOKEN'},
          {'key':management_token,'path':'KRUN_MANAGEMENT_TOKEN'}]
 secrets.extend({'key':name,'path':name} for name in ['KRUN_S3_ACCESS','KRUN_S3_SECRET'])
 deployment(name,[{
  'name':'workerd',
  'image':f'krun-worker-runtime:{tag}',
  'imagePullPolicy':'Never',
  'command':['/usr/local/bin/krun-runtime-supervisor','--serving','/app/node_modules/.bin/workerd','/config/runtime.capnp'],
  'env':[
   {'name':'POOL_PEER_DNS','value':peer_name},
   {'name':'POOL_POD_IP','valueFrom':{'fieldRef':{'fieldPath':'status.podIP'}}},
   {'name':'POOL_CPU_RESERVE_MCPU','value':'100'},
   {'name':'POOL_MEMORY_RESERVE_MIB','value':'200'},
   {'name':'POOL_MAX_LOADED','value':'650'},
   {'name':'POOL_CPU_HIGH_MCPU','value':'750'},
   {'name':'POOL_ORDINARY_IN_FLIGHT','value':'16'},
   {'name':'POOL_COMPUTE_IN_FLIGHT','value':'2'},
   {'name':'POOL_PEER_ORDINARY_IN_FLIGHT','value':'16'},
   {'name':'POOL_PEER_COMPUTE_IN_FLIGHT','value':'4'},
   {'name':'POOL_PEER_COOLDOWN_MS','value':'15'},
   {'name':'POOL_PEER_SELECTION','value':'capacity'},
  ]+stream_env,
  'securityContext':secure(),
  'volumeMounts':[{'name':'tmp','mountPath':'/tmp'},
                  {'name':'config','mountPath':'/config','readOnly':True},
                  {'name':'pod','mountPath':'/pod','readOnly':True},
                  {'name':'secrets','mountPath':'/secrets','readOnly':True}],
  'readinessProbe':{'httpGet':{'path':'/healthz','port':8083},'periodSeconds':1,'timeoutSeconds':5,'failureThreshold':2},
  'resources':limits('1Gi'),
 }],replicas=replicas,labels={'role':'krun-runtime','pool':pool},volumes=[
  {'name':'config','configMap':{'name':config_name}},
  {'name':'pod','downwardAPI':{'items':[{'path':'name','fieldRef':{'fieldPath':'metadata.name'}},
                                      {'path':'uid','fieldRef':{'fieldPath':'metadata.uid'}}]}},
  {'name':'secrets','secret':{'secretName':'workers-credentials','items':secrets}},
  {'name':'tmp','emptyDir':{'sizeLimit':'128Mi'}},
 ],terminationGracePeriodSeconds=10,securityContext={'fsGroup':1000})
 service(name,[8081,8083])
 items.append(resource('Service',peer_name,spec={
  'clusterIP':'None','selector':{'app':name},'ports':[{'name':'execution','port':8082,'targetPort':8082}],
 }))
 items.append(resource('BackendConfigPolicy',name,apiVersion='gateway.kgateway.dev/v1alpha1',spec={
  'targetRefs':[{'group':'','kind':'Service','name':name}],
  'loadBalancer':{'healthyPanicThreshold':0,'ringHash':{'hashPolicies':[{'header':{'name':':authority'}}]}},
 }))

 if stream_env:
  service(stream_name,[8081],selector={'app':name})
  items.append(resource('BackendConfigPolicy',stream_name,apiVersion='gateway.kgateway.dev/v1alpha1',spec={
   'targetRefs':[{'group':'','kind':'Service','name':stream_name}],
   'loadBalancer':{'healthyPanicThreshold':0,'leastRequest':{'choiceCount':2}},
  }))

serving_runtime('default',2,'KRUN_RUNTIME_TOKEN','KRUN_MANAGEMENT_TOKEN')
serving_runtime('isolated',1,'KRUN_ISOLATED_RUNTIME_TOKEN','KRUN_ISOLATED_MANAGEMENT_TOKEN')
items.append(resource('ConfigMap','validator-config',data={'runtime.capnp':validator_capnp}))
deployment('runtime-validator-default',[{'name':'workerd','image':f'krun-worker-runtime:{tag}','imagePullPolicy':'Never','securityContext':secure(),'volumeMounts':[{'name':'config','mountPath':'/config','readOnly':True},{'name':'pod','mountPath':'/pod','readOnly':True},{'name':'secrets','mountPath':'/secrets','readOnly':True}],'readinessProbe':{'httpGet':{'path':'/ready','port':8083},'periodSeconds':1,'timeoutSeconds':5,'failureThreshold':2},'livenessProbe':{'httpGet':{'path':'/ready','port':8083},'periodSeconds':2,'timeoutSeconds':1,'failureThreshold':3},'resources':limits('512Mi')}],labels={'role':'krun-validator','pool':'default'},volumes=[{'name':'config','configMap':{'name':'validator-config'}},{'name':'pod','downwardAPI':{'items':[{'path':'name','fieldRef':{'fieldPath':'metadata.name'}},{'path':'uid','fieldRef':{'fieldPath':'metadata.uid'}}]}},{'name':'secrets','secret':{'secretName':'workers-credentials','items':[{'key':'KRUN_VALIDATOR_TOKEN','path':'KRUN_RUNTIME_TOKEN'},{'key':'KRUN_MANAGEMENT_TOKEN','path':'KRUN_MANAGEMENT_TOKEN'}]}}],terminationGracePeriodSeconds=5);service('runtime-validator-default',[8083])
deployment('tester',[{'name':'tester','image':f'krun-worker-builder:{tag}','imagePullPolicy':'Never','command':['node','-e','setInterval(()=>{},100000)'],'resources':limits('128Mi')}])
def selector(app):return {'podSelector':{'matchLabels':{'app':app}}}
def tcp(port):return {'protocol':'TCP','port':port}
def policy(name,labels,ingress=None,egress=None):
 if os.environ.get('KRUN_MANAGE_NETWORK_POLICIES', 'false') == 'true':
  items.append(resource('NetworkPolicy',name,apiVersion='networking.k8s.io/v1',spec={'podSelector':{'matchLabels':labels},'policyTypes':['Ingress','Egress'],'ingress':ingress or [],'egress':egress or []}))
policy('deny',{})
policy('dns',{},egress=[{'to':[{'namespaceSelector':{'matchLabels':{'kubernetes.io/metadata.name':'kube-system'}},'podSelector':{'matchLabels':{'k8s-app':'kube-dns'}}}],'ports':[{'protocol':'UDP','port':53},tcp(53)]}])
policy('backend',{'app':'backend'},ingress=[{'from':[{'podSelector':{'matchExpressions':[{'key':'role','operator':'In','values':['krun-runtime','krun-validator']}]}}],'ports':[tcp(9001)]}],egress=[{'to':[selector('victoria-logs')],'ports':[tcp(9428)]},{'to':[selector('postgres')],'ports':[tcp(5432)]},{'to':[selector('minio')],'ports':[tcp(9000)]},{'to':[{'namespaceSelector':{'matchLabels':{'kubernetes.io/metadata.name':'kgateway-system'}},'podSelector':{'matchLabels':{'gateway.networking.k8s.io/gateway-name':'workers-mvp'}}}],'ports':[tcp(8080)]},{'to':[{'podSelector':{'matchExpressions':[{'key':'role','operator':'In','values':['krun-runtime','krun-validator']}]}}],'ports':[tcp(8083)]},{'to':[{'ipBlock':{'cidr':ip+('/32' if ':' not in ip else '/128')}} for ip in api_ips],'ports':[tcp(443),tcp(6443)]}])
# Only the control plane fetches repositories. A builder with package-lock
# dependencies may additionally reach the single configured npm registry.
repository_ips=set()
if os.environ.get('KRUN_REPOSITORY_EGRESS_IPS'):
 repository_ips.update(str(ipaddress.ip_address(v)) for v in os.environ['KRUN_REPOSITORY_EGRESS_IPS'].split(','))
else:
 # Repository checkout uses Git smart HTTP against the configured origin
 # itself. api.github.com is also needed by the optional GitHub identity flow.
 for host in ['github.com','api.github.com','gitlab.com','gitlab.example.internal']:
  try:
   repository_ips.update(item[4][0] for item in socket.getaddrinfo(host,443,type=socket.SOCK_STREAM))
  except OSError:
   print('Repository DNS not available while generating:',host)
if repository_ips:
 policy('repository-egress',{'app':'backend'},egress=[{'to':[{'ipBlock':{'cidr':ip+('/32' if ':' not in ip else '/128')}} for ip in sorted(repository_ips)],'ports':[tcp(443)]}])
# CNI implementations may evaluate Service traffic before or after targetPort
# translation, so keep both ports scoped to the git-mock Pod selector.
policy('repository-mock-egress',{'app':'backend'},egress=[{'to':[selector('git-mock')],'ports':[tcp(443),tcp(8443)]}])
policy('postgres',{'app':'postgres'},ingress=[{'from':[selector('backend')],'ports':[tcp(5432)]}])
policy('npm-mock-egress',{'app':'krun-builder'},egress=[{'to':[selector('git-mock')],'ports':[tcp(443),tcp(8443)]}])
policy('git-mock',{'app':'git-mock'},ingress=[{'from':[selector('backend'),selector('krun-builder')],'ports':[tcp(8443)]}])
# Both network scopes are separate Gateway instances. The gateway-name label
# selector keeps each instance's traffic distinct at the NetworkPolicy layer.
gw_selector=[{'namespaceSelector':{'matchLabels':{'kubernetes.io/metadata.name':'kgateway-system'}},'podSelector':{'matchLabels':{'gateway.networking.k8s.io/gateway-name':g}}} for g in ['workers-mvp','workers-public']]
policy('minio',{'app':'minio'},ingress=[{'from':[selector('backend'),selector('krun-builder'),selector('runtime-default'),selector('runtime-isolated'),selector('runtime-validator-default'),selector('tester')],'ports':[tcp(9000)]},{'from':gw_selector,'ports':[tcp(9000)]}])
policy('builder',{'app':'krun-builder'},egress=[{'to':[selector('minio')],'ports':[tcp(9000)]},{'to':[selector('victoria-logs')],'ports':[tcp(9428)]}])
policy('victoria-logs',{'app':'victoria-logs'},ingress=[{'from':[selector('backend'),selector('krun-builder')],'ports':[tcp(9428)]}])
policy('runtime',{'role':'krun-runtime'},ingress=[{'from':gw_selector,'ports':[tcp(8081)]},{'from':[selector('backend')],'ports':[tcp(8083)]}],egress=[{'to':[selector('backend')],'ports':[tcp(9001)]},{'to':[selector('minio')],'ports':[tcp(9000)]}])
for pool in ['default','isolated']:
 runtime=f'runtime-{pool}'
 policy(f'{runtime}-execution',{'app':runtime},ingress=[{'from':[selector(runtime)],'ports':[tcp(8082)]}],egress=[{'to':[selector(runtime)],'ports':[tcp(8082)]}])
policy('validator',{'role':'krun-validator'},ingress=[{'from':[selector('backend')],'ports':[tcp(8083)]}],egress=[{'to':[selector('backend')],'ports':[tcp(9001)]},{'to':[selector('minio')],'ports':[tcp(9000)]}])
policy('tester',{'app':'tester'},egress=[{'to':[selector('minio')],'ports':[tcp(9000)]},{'to':[{'namespaceSelector':{'matchLabels':{'kubernetes.io/metadata.name':'kgateway-system'}}}],'ports':[tcp(8080)]}])
# Private instance: the only Gateway any private host may attach to.
items.append({'apiVersion':'gateway.networking.k8s.io/v1','kind':'Gateway','metadata':{'name':'workers-mvp','namespace':'kgateway-system'},'spec':{'gatewayClassName':'kgateway','listeners':[{'name':'private','port':8080,'protocol':'HTTP','allowedRoutes':{'namespaces':{'from':'Selector','selector':{'matchLabels':{'lab':'krun-workers-mvp'}}}}}]}})
# Public instance: a distinct proxy deployment. Isolation lives on this
# instance boundary, so no private hostname ever exists in its route table.
items.append({'apiVersion':'gateway.networking.k8s.io/v1','kind':'Gateway','metadata':{'name':'workers-public','namespace':'kgateway-system'},'spec':{'gatewayClassName':'kgateway','listeners':[{'name':'public','port':8080,'protocol':'HTTP','allowedRoutes':{'namespaces':{'from':'Selector','selector':{'matchLabels':{'lab':'krun-workers-mvp'}}}}}]}})
for name in ['workers-mvp','workers-public']:
 items.append({
  'apiVersion':'gateway.kgateway.dev/v1alpha1','kind':'ListenerPolicy',
  'metadata':{'name':f'{name}-stream-upgrade','namespace':'kgateway-system'},
  'spec':{'targetRefs':[{'group':'gateway.networking.k8s.io','kind':'Gateway','name':name}],
          'default':{'httpSettings':{'upgradeConfig':{'enabledUpgrades':['websocket']}}}},
 })
if dev_config:
 data_resources=[item for item in items if item['kind']=='Namespace' or item['metadata']['name'] in ('workers-credentials','control-config','postgres-data','postgres')]
 backend=next(item for item in items if item['kind']=='Deployment' and item['metadata']['name']=='backend')['spec']['template']['spec']
 migration_container=dict(backend['containers'][0])
 del migration_container['readinessProbe']
 migration_container['command']=['/app/krun-server','migrate','--config','/config/control.yaml']
 migration=resource('Job','database-migration',apiVersion='batch/v1',spec={
  'backoffLimit':0,'ttlSecondsAfterFinished':600,
  'template':{'spec':{'restartPolicy':'Never','automountServiceAccountToken':False,'containers':[migration_container],'volumes':backend['volumes']}},
 })
 del migration['metadata']['name']
 migration['metadata']['generateName']='database-migration-'
 (out/'migration.json').write_text(json.dumps(migration))
 (out/'migration.json').chmod(0o600)
 (out/'database.json').write_text(json.dumps({'apiVersion':'v1','kind':'List','items':data_resources}))
 (out/'database.json').chmod(0o600)
(out/'manifests.json').write_text(json.dumps({'apiVersion':'v1','kind':'List','items':items},indent=2))
(out/'manifests.json').chmod(0o600)
print('Generated isolated workers-mvp manifests; credentials retained locally')
