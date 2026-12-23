import http from 'node:http';
import {execFileSync,spawn} from 'node:child_process';
import {once} from 'node:events';
import {mkdirSync,writeFileSync,openSync,closeSync,chmodSync,readFileSync} from 'node:fs';
import assert from 'node:assert/strict';
import {randomUUID} from 'node:crypto';
import path from 'node:path';
import {fileURLToPath} from 'node:url';
import {gzipSync} from 'node:zlib';
const scriptDirectory=path.dirname(fileURLToPath(import.meta.url));
const evidenceDirectory=path.join(scriptDirectory,'evidence');
const generatedDirectory=path.join(scriptDirectory,'generated');
const evidencePath=name=>path.join(evidenceDirectory,name);
const generatedPath=name=>path.join(generatedDirectory,name);
const kubeconfig=process.env.KUBECONFIG;assert(kubeconfig,'KUBECONFIG must identify the intended kind cluster');
const kubectl=(...args)=>execFileSync('kubectl',['--kubeconfig',kubeconfig,...args],{encoding:'utf8',timeout:180000});
const clusterName=process.env.KIND_CLUSTER_NAME;assert(clusterName,'KIND_CLUSTER_NAME must identify the intended kind cluster');
const expectedContext='kind-'+clusterName;assert.equal(kubectl('config','current-context').trim(),expectedContext,'Verification requires the intended kind context');
const sql=query=>kubectl('exec','-n','workers-mvp','deploy/postgres','--','psql','-U','postgres','-d',process.env.KRUN_E2E_DATABASE||'krun_e2e','-tAc',query).trim();
const bucket=process.env.KRUN_E2E_BUCKET||'krun-e2e';
const storage='http://minio:9000/'+bucket;
const configuredOrigin = process.env.KRUN_E2E_ORIGIN || 'http://127.0.0.1:4380';
assert(/^http:\/\/127\.0\.0\.1(?::[1-9][0-9]{0,4})?\/?$/.test(configuredOrigin),
 'KRUN_E2E_ORIGIN must be a loopback HTTP origin at 127.0.0.1');
const consoleURL = new URL(configuredOrigin);
const origin = consoleURL.origin;
const cookies=new Map();let csrf='',key='';const evidence=[];const transportRetries=[];
const sleep=ms=>new Promise(r=>setTimeout(r,ms));
function request(route,method='GET',input,options={}){return new Promise((resolve,reject)=>{
 const data=input===undefined?undefined:options.form?input:JSON.stringify(input);
 const headers={accept:'application/json',...(data?{'content-type':options.form?'application/x-www-form-urlencoded':'application/json','content-length':Buffer.byteLength(data)}:{}),...options.headers};
 if(options.session){headers.cookie=[...cookies].map(([k,v])=>k+'='+v).join('; ');headers.origin=origin;if(csrf)headers['x-csrf-token']=csrf;}else if(options.token!==null&&key){headers.authorization='Bearer '+(options.token||key);}
 const r=http.request(origin+route,{method,headers,agent:false,signal:AbortSignal.timeout(12000)},res=>{for(const c of res.headers['set-cookie']||[]){const [name,value]=c.split(';')[0].split('=');cookies.set(name,value)}let raw='';res.setEncoding('utf8');res.on('data',x=>raw+=x);res.on('end',()=>{let body;try{body=JSON.parse(raw)}catch{body=raw}resolve({status:res.statusCode,body,headers:res.headers});});});r.on('error',e=>reject(new Error(method+' '+route+': '+e.message,{cause:e})));r.end(data);
});}
async function api(route,method='GET',body,expected=200,options={}){
 const idempotentMutation=method!=='GET'&&body&&typeof body==='object'&&typeof body.idempotency_key==='string';
 const retryable=method==='GET'||idempotentMutation;
 let r,attempt=0;
 for(;;attempt++){
  if (forward && (forward.exitCode !== null || forward.signalCode !== null)) {
   await startForward();
  }
  try{
   r=await request(route,method,body,options);
   const unavailableGET=method==='GET'&&expected===200&&r.status===503&&r.body==='';
   const unavailableMutation=idempotentMutation&&[502,503,504].includes(r.status);
   if(!unavailableGET&&!unavailableMutation)break;
   if(attempt>=3)break;
   transportRetries.push({route,method,status:r.status,attempt:attempt+1});writeFileSync(evidencePath('transport-retries.json'),JSON.stringify(transportRetries,null,2));await sleep(1000);
  }catch(error){
   const disconnected = error.cause?.code === 'ECONNREFUSED';
   if ((!retryable && !disconnected) || attempt >= 3) throw error;
   transportRetries.push({route,method,error:error.message,attempt:attempt+1});writeFileSync(evidencePath('transport-retries.json'),JSON.stringify(transportRetries,null,2));
   if (disconnected || forward.exitCode !== null || forward.signalCode !== null) {
    await startForward();
   } else {
    await sleep(1000);
   }
  }
 }
 // A retried idempotent create may observe the already-committed operation.
 if(idempotentMutation&&attempt>0&&expected===202&&r.status===200)return r.body;
 assert.equal(r.status,expected,method+' '+route+' '+JSON.stringify(r.body));return r.body;
}
async function check(name,run){const detail=await run();const result={name,state:'pass',detail};evidence.push(result);writeFileSync(evidencePath('e2e.json'),JSON.stringify(evidence,null,2));console.log(JSON.stringify(result));}
async function poll(route,states,timeout=150000){const until=Date.now()+timeout;let last;while(Date.now()<until){last=await api(route);if(states.includes(last.state))return last;if(last.state==='failed')throw new Error('Unexpected failed operation: '+JSON.stringify(last));await sleep(500);}throw new Error('Timeout '+JSON.stringify(last));}
let forward;
process.on('exit',()=>forward?.kill());
async function startForward(){
 const deadline = Date.now() + 30000;
 const port = consoleURL.port || '80';
 while (Date.now() < deadline) {
  if (forward && forward.exitCode === null && forward.signalCode === null) {
   const stopped = once(forward, 'exit');
   forward.ref();
   forward.kill();
   await stopped;
  }
  const log = openSync(evidencePath('port-forward.log'), 'w');
  forward = spawn('kubectl', [
   '--kubeconfig', kubeconfig, '-n', 'workers-mvp', 'port-forward',
   'deployment/backend', port + ':9000', '--address=127.0.0.1',
  ], {
   stdio: ['ignore', log, log],
   env: { ...process.env, KUBECTL_PORT_FORWARD_WEBSOCKETS: 'false' },
  });
  closeSync(log);
  forward.unref();
  while (Date.now() < deadline && forward.exitCode === null && forward.signalCode === null) {
   if (readFileSync(evidencePath('port-forward.log'), 'utf8').includes('Forwarding from 127.0.0.1:' + port + ' -> 9000')) {
    try {
     if ((await request('/api/healthz')).status === 200) return;
    } catch {}
   }
   await sleep(500);
  }
  await sleep(500);
 }
 throw new Error('Backend port-forward did not become healthy; see evidence/port-forward.log');
}
mkdirSync(evidenceDirectory,{recursive:true});
mkdirSync(generatedDirectory,{recursive:true});
writeFileSync(evidencePath('transport-retries.json'),'[]');
await startForward();
await check('kind keeps console login off the Runtime API Service', async () => {
 const service = JSON.parse(kubectl('-n', 'workers-mvp', 'get', 'service', 'backend', '-o', 'json'));
 const ports = service.spec.ports.map(port => port.port);
 assert.deepEqual(ports, [9001]);

 const runtimeStatus = route => kubectl('-n', 'workers-mvp', 'exec', 'deployment/backend', '-c', 'backend', '--',
  'curl', '-sS', '--max-time', '5', '-o', '/dev/null', '-w', '%{http_code}', 'http://127.0.0.1:9001' + route);
 assert.equal(runtimeStatus('/api/auth/providers'), '404');
 assert.equal(runtimeStatus('/api/internal/workers/config/watch'), '403');
 return {servicePorts: ports};
});
const auth=await api('/api/auth/csrf','POST',undefined,200,{session:true});csrf=auth.csrf_token;
const login=await api('/api/auth/local/login','POST',new URLSearchParams({return_to:'/'}).toString(),200,{session:true,form:true});
const callback=new URL(login.redirect_url,origin);await api(callback.pathname+callback.search,'GET',undefined,303,{session:true});
let me=await api('/api/auth/me','GET',undefined,200,{session:true});if(!me.system_admin)kubectl('exec','-n','workers-mvp','deploy/backend','-c','backend','--','/app/krun-server','bootstrap','--config','/config/control.yaml','--user',me.user.user_id);
csrf=(await api('/api/auth/csrf','POST',undefined,200,{session:true})).csrf_token;
const run = randomUUID().slice(0, 8);
const org = await api('/api/v1/orgs', 'POST', {name: 'Workers ' + run}, 201, {session: true});
const {workspace_id: workspace} = await api('/api/v1/orgs/' + org.id + '/workspaces', 'POST', {name: 'Workers ' + run}, 201, {session: true});
const scope = '/api/v1/orgs/' + org.id + '/workspaces/' + workspace;
const credential = await api('/api/v1/me/api-keys', 'POST', {name: 'Workers kind verification', expires_in: 86400}, 201, {session: true});
key = credential.key;
writeFileSync(generatedPath('api-key.json'), JSON.stringify({key, expires_at: credential.expires_at}), {mode: 0o600});
chmodSync(generatedPath('api-key.json'), 0o600);
const service = await api(scope + '/workers', 'POST', {name: 'orders-' + run}, 201);
assert.equal(service.organization_id, org.id);
assert.equal(service.workspace_id, workspace);
const base = scope + '/workers/' + service.id;
const previewsPath = '/api/v1/cloudflare/client/v4/accounts/' + workspace + '/workers/workers/' + service.id + '/previews';
async function createPreview(name){return (await api(previewsPath,'POST',{name},200)).result;}
const initialPods=JSON.parse(kubectl('get','pods','-n','workers-mvp','-l','role=krun-runtime,pool=default','-o','json')).items.filter(p=>!p.metadata.deletionTimestamp).map(p=>({name:p.metadata.name,uid:p.metadata.uid,restarts:p.status.containerStatuses[0].restartCount}));
await check('candidate validator is isolated from the serving Service',async()=>{
 const validators=JSON.parse(kubectl('get','pods','-n','workers-mvp','-l','role=krun-validator,pool=default','-o','json')).items.filter(p=>!p.metadata.deletionTimestamp);
 assert.equal(validators.length,1);
 const validatorUID=validators[0].metadata.uid;
 const servingSlices=JSON.parse(kubectl('get','endpointslices','-n','workers-mvp','-l','kubernetes.io/service-name=runtime-default','-o','json')).items;
 const validatorSlices=JSON.parse(kubectl('get','endpointslices','-n','workers-mvp','-l','kubernetes.io/service-name=runtime-validator-default','-o','json')).items;
 const endpointUIDs=slices=>slices.flatMap(slice=>slice.endpoints||[]).map(endpoint=>endpoint.targetRef?.uid).filter(Boolean);
 assert(!endpointUIDs(servingSlices).includes(validatorUID));
 assert(endpointUIDs(validatorSlices).includes(validatorUID));
 const validatorService=JSON.parse(kubectl('get','service','runtime-validator-default','-n','workers-mvp','-o','json'));
 assert.deepEqual(validatorService.spec.ports.map(port=>port.port),[8083]);
 return {validator:validators[0].metadata.name,validatorUID,servingUIDs:endpointUIDs(servingSlices)};
});
// Private and public scopes are separate Gateway instances. Requests are aimed
// at a specific instance so cross-scope Host forgery can be asserted.
const gateway=JSON.parse(kubectl('get','service','workers-mvp','-n','kgateway-system','-o','json')).spec.clusterIP;
const publicGateway=JSON.parse(kubectl('get','service','workers-public','-n','kgateway-system','-o','json')).spec.clusterIP;
async function invokeAt(address,host,pathname='/',headers={},method='GET',body=''){
 const script=`const http=require('http');http.request('http://${address}:8080'+process.argv[1],{method:process.argv[4],headers:{...JSON.parse(process.argv[3]||'{}'),host:process.argv[2]}},r=>{let s='';r.on('data',x=>s+=x);r.on('end',()=>{let body;try{body=JSON.parse(s)}catch{body=s};console.log(JSON.stringify({status:r.statusCode,body,headers:r.headers}));});}).on('error',e=>{console.error(e.message);process.exitCode=1;}).end(process.argv[5]);`;
 return JSON.parse(kubectl('exec','-n','workers-mvp','deploy/tester','--','node','-e',script,pathname,host,JSON.stringify(headers),method,body));
}
async function invoke(host,pathname='/',headers={}){return invokeAt(gateway,host,pathname,headers)}
// The Gateway ring hashes :authority. Vary only the port for replica probes:
// Krun routes the same hostname while Envoy samples different ring keys.
function probeReplica(host, attempt, pathname = '/') {
 return invoke(host + ':' + (10000 + attempt), pathname);
}
function environmentHost(environment,domain='internal'){
 const direct=environment.display_hosts&&environment.display_hosts[domain];
 if(direct)return direct;
 const index=(environment.domains||[]).indexOf(domain);
 return index>=0?(environment.hosts||[])[index]:undefined;
}
function testerPut(url,base64){
 const script=`const http=require('http');const u=new URL(process.argv[1]);const d=Buffer.from(process.argv[2],'base64');const r=http.request({hostname:u.hostname,port:u.port,path:u.pathname+u.search,method:'PUT',headers:{'content-length':d.length}},res=>{res.resume();res.on('end',()=>console.log(JSON.stringify({status:res.statusCode})));});r.on('error',e=>{console.error(e.message);process.exitCode=1;});r.end(d);`;
 return JSON.parse(kubectl('exec','-n','workers-mvp','deploy/tester','--','node','-e',script,url,base64));
}
function testerGet(url){
 const script=`const http=require('http');const u=new URL(process.argv[1]);http.get({hostname:u.hostname,port:u.port,path:u.pathname+u.search},res=>{let s='';res.on('data',x=>s+=x);res.on('end',()=>{let body;try{body=JSON.parse(s)}catch{body=s.slice(0,4096)};console.log(JSON.stringify({status:res.statusCode,body}))});}).on('error',e=>{console.error(e.message);process.exitCode=1;});`;
 return JSON.parse(kubectl('exec','-n','workers-mvp','deploy/tester','--','node','-e',script,url));
}
// Config and artifact objects are private. Read the exact object with the control-plane
// fixture identity, while testerGet continues to exercise anonymous access.
function controlStorageGet(url){
 const script=`curl --silent --show-error --max-time 10 --aws-sigv4 'aws:amz:us-east-1:s3' --config - --write-out '\n%{http_code}' "$1" <<EOF
user = "\${KRUN_S3_ACCESS}:\${KRUN_S3_SECRET}"
EOF`;
 const raw=kubectl('exec','-n','workers-mvp','deploy/backend','-c','backend','--','sh','-ec',script,'sh',url);
 const split=raw.lastIndexOf('\n');
 assert(split>=0,'signed storage response is missing its status');
 const status=Number(raw.slice(split+1));
 let body;
 try{body=JSON.parse(raw.slice(0,split));}catch{body=undefined;}
 return {status,body};
}
function sourceBundle(code,assets){
 const tarFile=(name,bytes)=>{const h=Buffer.alloc(512);h.write(name,0,100,'utf8');const o=(off,len,n)=>h.write(n.toString(8).padStart(len-1,'0')+'\0',off,len,'ascii');o(100,8,0o644);o(108,8,0);o(116,8,0);o(124,12,bytes.length);o(136,12,0);h.fill(32,148,156);h[156]=48;h.write('ustar\0',257,6,'ascii');h.write('00',263,2,'ascii');const sum=h.reduce((n,b)=>n+b,0);h.write(sum.toString(8).padStart(6,'0')+'\0 ',148,8,'ascii');return Buffer.concat([h,bytes,Buffer.alloc((512-bytes.length%512)%512)]);};
 const parts=[];for(const [name,text] of Object.entries(code))parts.push(tarFile('src/'+name,Buffer.from(text)));for(const [name,text] of Object.entries(assets||{}))parts.push(tarFile('assets/'+name,Buffer.from(text)));parts.push(Buffer.alloc(1024));
 return gzipSync(Buffer.concat(parts),{level:6});
}
const npmMetadataScript=`const https=require('https'),fs=require('fs');https.get({hostname:'127.0.0.1',port:8443,path:'/npm/hono',servername:'git-mock',ca:fs.readFileSync('/tls/ca.crt')},res=>{let body='';res.on('data',chunk=>body+=chunk);res.on('end',()=>{if(res.statusCode!==200)process.exit(1);console.log(body)});}).on('error',error=>{console.error(error.message);process.exit(1)});`;
const npmMetadata=JSON.parse(kubectl('exec','-n','workers-mvp','deploy/git-mock','--','node','-e',npmMetadataScript));
const honoDistribution=npmMetadata.versions?.['4.13.27']?.dist;
assert(honoDistribution?.tarball&&honoDistribution?.integrity,'kind npm fixture metadata is incomplete');
const fullstackFile=name=>readFileSync(new URL('../../examples/workers-fullstack/'+name,import.meta.url));
const fullstackLock=JSON.parse(fullstackFile('package-lock.json').toString('utf8'));
fullstackLock.packages['node_modules/hono'].resolved=honoDistribution.tarball;
fullstackLock.packages['node_modules/hono'].integrity=honoDistribution.integrity;
const fullstackCode={
 'index.js':fullstackFile('src/index.js'),
 'http.js':fullstackFile('src/http.js'),
 'package.json':fullstackFile('package.json'),
 'package-lock.json':JSON.stringify(fullstackLock),
};
const fullstackAssets={
 'index.html':fullstackFile('frontend/public/index.html'),
 'about.html':fullstackFile('frontend/public/about.html'),
 'assets/app-a1b2c3d4.js':fullstackFile('frontend/public/assets/app-a1b2c3d4.js'),
 'assets/styles-a1b2c3d4.css':fullstackFile('frontend/public/assets/styles-a1b2c3d4.css'),
 'assets/krun-a1b2c3d4.svg':fullstackFile('frontend/public/assets/krun-a1b2c3d4.svg'),
};
const source=version=>({entrypoint:'src/index.ts',files:{'src/lib.ts':`export const version = ${JSON.stringify(version)};`,'src/index.ts':`import {version} from './lib'; import {connect} from 'cloudflare:sockets'; export default {async fetch(request: Request, env: Record<string,string>) {if(new URL(request.url).pathname==='/probe'){let blocked=false;try{await fetch('http://backend:9001/api/internal/workers/config/watch')}catch{blocked=true};let tcpBlocked=false;try{const socket=connect({hostname:'postgres',port:5432});await socket.opened;await socket.close()}catch{tcpBlocked=true};return Response.json({blocked,tcpBlocked,bindings:Object.keys(env)})};return Response.json({version,environment:env.KRUN_ENVIRONMENT,greeting:env.GREETING||'default',url:request.url})}}`}});
async function buildAt(workerBase,input,expected='succeeded',options={}){const b=await api(workerBase+'/builds','POST',{environment:'production',...input,idempotency_key:randomUUID()},202,options);return poll(workerBase+'/builds/'+b.id,[expected],150000);}
async function publishAt(workerBase,buildId,environment,revision){const op=await api(workerBase+'/environments/'+environment+'/deployments','POST',{build_id:buildId,expected_revision:revision,idempotency_key:randomUUID()},202);return poll(workerBase+'/operations/'+op.id,['available'],150000);}
async function build(input,expected='succeeded',options={}){return buildAt(base,input,expected,options);}
async function publish(buildId,environment,revision){return publishAt(base,buildId,environment,revision);}
async function readBuildLog(buildID) {
  const result = await api(base + '/builds/' + buildID + '/logs?inline=true');
  assert.equal(typeof result.log, 'string');
  return result.log;
}
let b1,b2,prodFirst,prodSecond,hostTest,hostProd,repositoryBuild,repositoryVersion,repositoryHost;
await check('authenticated real Kubernetes build finalizes S3 archive', async () => {
  b1 = await build(source('v1-' + run));
  const artifact = await api(base + '/artifacts/' + b1.artifact_id);
  assert.equal(artifact.state, 'finalized');
  assert.equal(artifact.storage_location_id, 'primary');
  assert.equal(artifact.bucket, bucket);
  assert.equal(artifact.object_key, 'v1/' + workspace + '/sha256/' + artifact.archive_sha256 + '/bundle.tar.gz');
  assert(artifact.archive_size_bytes > 0);

  const log = await readBuildLog(b1.id);
  assert(log.includes('Archive SHA-256'));
  assert(!log.includes('X-Amz-'));
  return { build_id: b1.id, artifact, job: b1.job };
});
await check('preview version waits for actual runtime and Gateway adoption',async()=>{await createPreview('fix-auth');const op=await publish(b1.id,'fix-auth',0);assert(op.steps.every(s=>s.state==='done'));const envs=(await api(base+'/environments')).items;hostTest=environmentHost(envs.find(e=>e.name==='fix-auth'));hostProd=environmentHost(envs.find(e=>e.name==='production'));assert(hostTest&&hostProd);const r=await invoke(hostTest,'/orders?id=1');assert.equal(r.status,200);assert.equal(r.body.version,'v1-'+run);assert.equal(r.body.environment,'fix-auth');assert(r.body.url.includes('/orders?id=1'));assert.equal(envs.find(e=>e.name==='production').deployment_revision,0);return {operation:op.id,response:r.body};});
await check('repository build uses TLS Git and the Wrangler build-pack Job',async()=>{
 const providers=await api(scope+'/workers/repository-providers');assert(providers.items.some(provider=>provider.id==='kind-git'));
 const binding=await api(base+'/repository','PUT',{source:{provider_id:'kind-git',repository:'fixture/worker',ref:'main',root_directory:'.'},expected_revision:0});assert.equal(binding.revision,1);
 repositoryBuild=await build({source_type:'repository',repository_revision:binding.revision,ref:'main'});assert(repositoryBuild.artifact_id);assert.match(repositoryBuild.repository_source.commit,/^[0-9a-f]{40}$/);
 const job=JSON.parse(kubectl('get','job',repositoryBuild.job,'-n','workers-mvp','-o','json'));assert.deepEqual(job.spec.template.spec.initContainers.map(container=>container.name),['builder-build']);assert.deepEqual(job.spec.template.spec.containers.map(container=>container.name),['builder-pack']);
 const log = await readBuildLog(repositoryBuild.id);
 assert(log.includes('Wrangler build complete'));
 assert(log.includes('Uploaded; awaiting platform finalize'));
 await createPreview('repository-e2e');repositoryVersion=await publish(repositoryBuild.id,'repository-e2e',0);
 const environment=(await api(base+'/environments')).items.find(item=>item.name==='repository-e2e');repositoryHost=environmentHost(environment);assert(repositoryHost);
 const response=await invoke(repositoryHost,'/from-repository?run='+run);assert.equal(response.status,200);assert.equal(response.body.source,'repository-wrangler');assert.equal(response.body.environment,'repository-e2e');assert(response.body.url.includes('/from-repository?run='+run));
 return {provider:'kind-git',build:repositoryBuild.id,commit:repositoryBuild.repository_source.commit,artifact:repositoryBuild.artifact_id,version:repositoryVersion.version_id,response:response.body};
});
await check('same Artifact publishes with production configuration',async()=>{await api(base+'/environments/production','PATCH',{expected_revision:1,variables:{GREETING:'production-value'}});prodFirst=await publish(b1.id,'production',0);const r=await invoke(hostProd);assert.equal(r.body.greeting,'production-value');assert.equal(r.body.environment,'production');return {version:prodFirst.version_id,response:r.body};});
await check('v2 build and publish changes production without changing test',async()=>{b2=await build(source('v2-'+run));prodSecond=await publish(b2.id,'production',1);assert.equal((await invoke(hostProd)).body.version,'v2-'+run);assert.equal((await invoke(hostTest)).body.version,'v1-'+run);return {build_id:b2.id};});
await check('stale Version revision rejected',async()=>{const r=await request(base+'/environments/production/deployments','POST',{build_id:b1.id,expected_revision:1,idempotency_key:randomUUID()});assert.equal(r.status,409);return r.body.error.code;});
await check('historical version rollback restores code and immutable configuration',async()=>{await api(base+'/environments/production','PATCH',{expected_revision:2,variables:{GREETING:'future-config'}});const op=await api(base+'/environments/production/rollbacks','POST',{version_id:prodFirst.version_id,expected_revision:2,idempotency_key:randomUUID()},202);await poll(base+'/operations/'+op.id,['available']);const r=await invoke(hostProd);assert.equal(r.body.version,'v1-'+run);assert.equal(r.body.greeting,'production-value');assert.equal((await api(base+'/environments/production/history')).items.length,3);return r.body;});
await check('syntax error fails build and retains production', async () => {
  const b = await build({
    entrypoint: 'index.ts',
    files: { 'index.ts': 'export default {fetch(' },
  }, 'failed');
  assert(!b.artifact_id);
  const log = await readBuildLog(b.id);
  assert(log.includes('Build failed'));
  assert.equal((await invoke(hostProd)).body.version, 'v1-' + run);
  return { build_id: b.id, error: b.error };
});
await check('compiler cannot read files outside project', async () => {
  const b = await build({
    entrypoint: 'index.ts',
    files: {
      'index.ts': `
        import input from '/input/input.json';

        export default {
          fetch() {
            return Response.json(input);
          },
        };
      `,
    },
  }, 'failed');
  const log = await readBuildLog(b.id);
  assert.match(log, /source-boundary.*outside project is forbidden/is);
  return { build_id: b.id };
});
await check('candidate module initialization failure leaves current Version',async()=>{const bad=await build({entrypoint:'index.ts',files:{'index.ts':`throw new Error('candidate-init-failed'); export default {fetch(){return new Response('bad')}}`}});const op=await api(base+'/environments/production/deployments','POST',{build_id:bad.id,expected_revision:3,idempotency_key:randomUUID()},202);const result=await poll(base+'/operations/'+op.id,['failed']);assert(result.error.includes('Candidate'));assert.equal((await invoke(hostProd)).body.version,'v1-'+run);assert.equal((await api(base+'/environments')).items.find(e=>e.name==='production').deployment_revision,3);return {operation:op.id,error:result.error};});
await check('API Key is scoped to environment and cannot publish production', async () => {
 const limited = await api(scope + '/api-keys', 'POST', {
  name: 'test only', expires_in: 3600,
  policy: {schema_version: 1, statements: [{
   effect: 'allow', actions: ['worker.publish', 'worker.version.read'],
   resource: {kind: 'worker', ids: [service.id]}, conditions: {environments: ['fix-auth']}
  }]}
 }, 201, {session: true});
 const auth = {token: limited.key};
 const r = await request(base + '/environments/production/deployments', 'POST', {
  build_id: b1.id, expected_revision: 3, idempotency_key: randomUUID()
 }, auth);
 assert.equal(r.status, 403);
 const versions = await api(base + '/versions', 'GET', undefined, 200, auth);
 assert.deepEqual([...new Set(versions.items.map(v => v.environment))], ['fix-auth']);
 assert.equal((await api(base + '/builds', 'GET', undefined, 200, auth)).items.length, 0);
 return {denied: r.status, visible: ['fix-auth']};
});
await check('preview lifecycle: create, publish with own variables, then delete',async()=>{await createPreview('demo-preview');await api(base+'/environments/demo-preview','PATCH',{expected_revision:1,variables:{GREETING:'preview-value'}});await publish(b1.id,'demo-preview',0);const envs=(await api(base+'/environments')).items;const stage=envs.find(e=>e.name==='demo-preview');assert.equal((await invoke(environmentHost(stage))).body.greeting,'preview-value');await api(previewsPath+'/demo-preview','DELETE',undefined,200);assert.equal((await api(base+'/environments')).items.some(e=>e.name==='demo-preview'),false);const recreated=await createPreview('demo-preview');await api(previewsPath+'/demo-preview','DELETE',undefined,200);return {deleted:'demo-preview',recreated:recreated.name,baseline:envs.find(e=>e.name==='production').name};});
await check('business network and platform credentials are absent',async()=>{const r=await invoke(hostTest,'/probe');assert.equal(r.status,200);assert.equal(r.body.blocked,true);assert.equal(r.body.tcpBlocked,true);assert(!r.body.bindings.some(n=>['PLATFORM','LOADER','RUNTIME_TOKEN','MANAGEMENT_TOKEN'].includes(n)));return r.body;});
await check('build idempotency and content addressed Artifact deduplication',async()=>{const data={environment:'fix-auth',...source('v1-'+run),idempotency_key:randomUUID()};const a=await api(base+'/builds','POST',data,202);const b=await api(base+'/builds','POST',data);assert.equal(a.id,b.id);const done=await poll(base+'/builds/'+a.id,['succeeded']);assert.equal(done.artifact_id,b1.artifact_id);const conflict=await request(base+'/builds','POST',{...data,...source('different')});assert.equal(conflict.status,409);return {same_build:a.id,artifact:done.artifact_id};});
await check('invalid paths and cross-service Artifact access rejected',async()=>{const r=await request(base+'/builds','POST',{environment:'fix-auth',entrypoint:'../bad.ts',files:{'../bad.ts':'x'},idempotency_key:randomUUID()});assert.equal(r.status,422);const other=await api(scope+'/workers','POST',{name:'unrelated-'+run},201);const x=await request(scope+'/workers/'+other.id+'/artifacts/'+b1.artifact_id);assert.equal(x.status,404);return {path:r.status,other_service:x.status};});
await check('publishing never restarted the runtime Pods',async()=>{const now=JSON.parse(kubectl('get','pods','-n','workers-mvp','-l','role=krun-runtime,pool=default','-o','json')).items.filter(p=>!p.metadata.deletionTimestamp);assert.deepEqual(now.map(p=>p.metadata.uid).sort(),initialPods.map(p=>p.uid).sort());assert(now.every(p=>p.status.containerStatuses[0].restartCount===initialPods.find(x=>x.uid===p.metadata.uid).restarts));return initialPods;});
writeFileSync(generatedPath('test-service.json'),JSON.stringify({org:org.id,workspace,service:service.id,base,hostTest,hostProd,b1:b1.id,prodFirst:prodFirst.version_id},null,2));
await check('control restart recovers durable state and object-backed code',async()=>{kubectl('rollout','restart','deployment/backend','-n','workers-mvp');kubectl('rollout','status','deployment/backend','-n','workers-mvp','--timeout=120s');await startForward();const history=await api(base+'/environments/production/history');assert.equal(history.items.length,3);assert.equal((await invoke(hostProd)).body.version,'v1-'+run);return {history:history.items.length};});
let recoveryBuild;
await check('control interruption during build resumes the durable Job',async()=>{
 const queued=await api(base+'/builds','POST',{environment:'fix-auth',...source('v3-'+run),idempotency_key:randomUUID()},202);
 await poll(base+'/builds/'+queued.id,['building','succeeded']);
 kubectl('rollout','restart','deployment/backend','-n','workers-mvp');kubectl('rollout','status','deployment/backend','-n','workers-mvp','--timeout=120s');await startForward();
 recoveryBuild=await poll(base+'/builds/'+queued.id,['succeeded']);assert.equal((await invoke(hostProd)).body.version,'v1-'+run);
 return {build:recoveryBuild.id,job:recoveryBuild.job};
});
await check('control interruption during publish resumes the Operation',async()=>{
 const queued=await api(base+'/environments/production/deployments','POST',{build_id:recoveryBuild.id,expected_revision:3,idempotency_key:randomUUID()},202);
 kubectl('rollout','restart','deployment/backend','-n','workers-mvp');kubectl('rollout','status','deployment/backend','-n','workers-mvp','--timeout=120s');await startForward();
 const done=await poll(base+'/operations/'+queued.id,['available']);assert.equal((await invoke(hostProd)).body.version,'v3-'+run);
 const rollback=await api(base+'/environments/production/rollbacks','POST',{version_id:prodFirst.version_id,expected_revision:4,idempotency_key:randomUUID()},202);await poll(base+'/operations/'+rollback.id,['available']);
 assert.equal((await invoke(hostProd)).body.version,'v1-'+run);assert.equal((await api(base+'/environments/production/history')).items.length,5);
 return {operation:done.id,state:done.state,rollback:rollback.id};
});
await check('rollback recovers a committed version with stalled runtime adoption',async()=>{
 const node=clusterName+'-control-plane';
 const docker=(...args)=>execFileSync('docker',args,{encoding:'utf8',timeout:20000});
 const pod=JSON.parse(kubectl('get','pods','-n','workers-mvp','-l','app=backend','-o','json')).items.find(p=>!p.metadata.deletionTimestamp);
 const container=pod.status.containerStatuses.find(c=>c.name==='backend').containerID.replace('containerd://','');
 const pid=JSON.parse(docker('exec',node,'crictl','inspect',container)).info.pid;
 assert(Number.isInteger(pid)&&pid>1);
 const rule=verb=>docker('exec',node,'nsenter','-t',String(pid),'-n','iptables',verb,'INPUT','-p','tcp','--dport','9001','-j','REJECT');
 const prodEnv=()=>api(base+'/environments').then(e=>e.items.find(x=>x.name==='production'));
 const beforeVersion=await prodEnv();
 let queued,rollback;
 // Block the runtime's config feed and ack path before publishing, so the
 // Operation commits but cannot converge while the rule is active.
 rule('-I');
 try {
  queued=await api(base+'/environments/production/deployments','POST',{build_id:b2.id,expected_revision:beforeVersion.deployment_revision,idempotency_key:randomUUID()},202);
  let committed;for(let i=0;i<1500;i++){committed=await api(base+'/operations/'+queued.id);if(['committed','available','failed'].includes(committed.state))break;await sleep(100);}
  assert.equal(committed.state,'committed');
  await sleep(1500);assert.equal((await api(base+'/operations/'+queued.id)).state,'committed');
  rollback=await api(base+'/environments/production/rollbacks','POST',{version_id:prodFirst.version_id,expected_revision:beforeVersion.deployment_revision+1,idempotency_key:randomUUID()},202);
	  // Enqueue itself does not supersede the stalled commit, but the controller
	  // may validate and commit the rollback before this next HTTP round trip.
	  // Both observations are valid; failure/availability here would not be.
	  assert(['committed','superseded'].includes((await api(base+'/operations/'+queued.id)).state));
 }finally{rule('-D');}
 await poll(base+'/operations/'+rollback.id,['available']);
 const previous=await api(base+'/operations/'+queued.id);assert(['superseded','available'].includes(previous.state));assert.equal((await invoke(hostProd)).body.version,'v1-'+run);
 return {previous:queued.id,previous_state:previous.state,recovery:rollback.id};
});
await check('replacement runtime Pod cold-loads the current object-backed Version',async()=>{const old=initialPods[0];kubectl('delete','pod',old.name,'-n','workers-mvp');kubectl('rollout','status','deployment/runtime-default','-n','workers-mvp','--timeout=120s');const pods=JSON.parse(kubectl('get','pods','-n','workers-mvp','-l','role=krun-runtime,pool=default','-o','json')).items.filter(p=>!p.metadata.deletionTimestamp);const replacement=pods.find(p=>!initialPods.some(x=>x.uid===p.metadata.uid));assert(replacement);let r;for(let i=0;i<16;i++){r=await probeReplica(hostProd,i);if(r.headers['x-krun-pod']===replacement.metadata.uid)break;}assert.equal(r.headers['x-krun-pod'],replacement.metadata.uid);assert.equal(r.body.version,'v1-'+run);return {replaced:old.uid,replacement:replacement.metadata.uid,response:r.body};});
let assetBuild,assetVersion,assetArtifact;
await check('full-stack example source and static assets build as one Artifact',async()=>{
 const upload=await api(base+'/source-uploads','POST',{},201);
 assert(upload.upload_url.includes('/uploads/'));
 const bundle=sourceBundle(fullstackCode,fullstackAssets);
 const put=testerPut(upload.upload_url,bundle.toString('base64'));
 assert.equal(put.status,200);
 assetBuild=await build({source_type:'upload',source_upload:upload.source_upload,entrypoint:'index.js',compatibility_date:'2026-09-28',compatibility_flags:['nodejs_compat'],assets:{directory:'frontend/public',binding:'ASSETS',run_worker_first:['/api/*'],not_found_handling:'single-page-application',html_handling:'auto-trailing-slash'}});
 assert(assetBuild.artifact_id);
 const artifact=await api(base+'/artifacts/'+assetBuild.artifact_id);assert(artifact.archive_size_bytes>0);
 const source=await api(base+'/builds/'+assetBuild.id+'/source');assert(source.download_url.includes('source.tar.gz'));
 return {build:assetBuild.id,artifact:artifact.id,size:artifact.archive_size_bytes,code_files:Object.keys(fullstackCode).length,asset_files:Object.keys(fullstackAssets).length};
});
await check('full-stack page, API, SPA, HTML, and cache behavior work through runtime',async()=>{
 const envs=(await api(base+'/environments')).items;const prod=envs.find(e=>e.name==='production');
 assetVersion=await publish(assetBuild.id,'production',prod.deployment_revision);
 assetArtifact=await api(base+'/artifacts/'+assetBuild.artifact_id);
 const root=await invoke(hostProd,'/');
 assert.equal(root.status,200);assert(String(root.body).includes('data-app="krun-workers-fullstack"'));assert((root.headers['content-type']||'').startsWith('text/html'));
 const about=await invoke(hostProd,'/about');
 assert.equal(about.status,200);assert(String(about.body).includes('STATIC HTML'));
 const redirect=await invoke(hostProd,'/about.html');
 assert.equal(redirect.status,307);assert.equal(redirect.headers.location,'/about');
 const script=await invoke(hostProd,'/assets/app-a1b2c3d4.js');
 assert.equal(script.status,200);assert(String(script.body).includes('/api/health'));assert((script.headers['cache-control']||'').includes('immutable'));
 const styles=await invoke(hostProd,'/assets/styles-a1b2c3d4.css');
 assert.equal(styles.status,200);assert((styles.headers['content-type']||'').startsWith('text/css'));assert((styles.headers['cache-control']||'').includes('immutable'));
 const health=await invoke(hostProd,'/api/health');
 assert.equal(health.status,200);assert.equal(health.body.ok,true);assert.equal(health.body.service,'krun-workers-fullstack');assert.equal(health.body.environment,'production');assert.equal(health.body.version_id,assetVersion.version_id);
 const assetBinding=await invoke(hostProd,'/api/asset-check');
 assert.equal(assetBinding.status,200);assert.deepEqual(assetBinding.body,{status:200,about_page:true});
 const echoResult=await invokeAt(gateway,hostProd,'/api/echo',{'content-type':'application/json'},'POST',JSON.stringify({message:'browser to Worker round trip'}));
 assert.equal(echoResult.status,200);const echo=echoResult.body;assert.equal(echo.echo,'browser to Worker round trip');assert.equal(echo.environment,'production');
 const missing=await invoke(hostProd,'/api/missing');assert.equal(missing.status,404);assert.equal(missing.body.error,'not_found');
 const navigate=await invoke(hostProd,'/dashboard',{'sec-fetch-mode':'navigate'});
 assert.equal(navigate.status,200);assert(String(navigate.body).includes('data-app="krun-workers-fullstack"'));
 const fallthrough=await invoke(hostProd,'/dashboard');
 assert.equal(fallthrough.status,404);assert.equal(fallthrough.body.error,'not_found');
 const etag=root.headers.etag;assert(etag);
 const cached=await invoke(hostProd,'/',{'if-none-match':etag});
 assert.equal(cached.status,304);
 return {version:assetVersion.version_id,etag,root:root.status,api:health.status,assets_binding:assetBinding.status,echo:echoResult.status,spa:navigate.status,redirect:redirect.status,missing:missing.status};
});
await check('Secret put and delete create configuration-only Versions and deploy immediately',async()=>{
 const before=(await api(base+'/environments')).items.find(e=>e.name==='production');
 const secretValue='kind-secret-'+randomUUID();
 const queued=await api(base+'/environments/production/secrets/VERIFICATION_SECRET','PUT',{value:secretValue,expected_revision:before.deployment_revision,idempotency_key:randomUUID()},202);
 const deployed=await poll(base+'/operations/'+queued.id,['available']);
 const secretVersion=await api(base+'/versions/'+deployed.version_id);
 assert.equal(secretVersion.artifact_id,assetBuild.artifact_id);
 const withSecret=await invoke(hostProd,'/api/health');
 assert.equal(withSecret.status,200);assert.equal(withSecret.body.secret_configured,true);assert.equal(withSecret.body.version_id,deployed.version_id);
 const listed=await api(base+'/environments/production/secrets');
 assert.deepEqual(listed.items.map(item=>item.name),['VERIFICATION_SECRET']);
 assert(!JSON.stringify(listed).includes(secretValue));
 const current=(await api(base+'/environments')).items.find(e=>e.name==='production');
 const removing=await api(base+'/environments/production/secrets/VERIFICATION_SECRET','DELETE',{expected_revision:current.deployment_revision,idempotency_key:randomUUID()},202);
 const removed=await poll(base+'/operations/'+removing.id,['available']);
 const withoutSecret=await invoke(hostProd,'/api/health');
 assert.equal(withoutSecret.body.secret_configured,false);assert.equal(withoutSecret.body.version_id,removed.version_id);
 const deleteVersion=await api(base+'/versions/'+removed.version_id);assert.equal(deleteVersion.artifact_id,assetBuild.artifact_id);
 return {put_version:deployed.version_id,delete_version:removed.version_id,artifact:assetBuild.artifact_id,value_exposed:false};
});
await check('static domains authorize reads while the artifact bucket stays private', async () => {
  const path = '/' + workspace + '/' + service.id + '/' + assetArtifact.archive_sha256 + '/index.html';
  let staticResponse;
  for (let attempt = 0; attempt < 20; attempt++) {
    staticResponse = await invoke('static.workers.test', path);
    if (staticResponse.status === 200) {
      break;
    }
    await sleep(500);
  }
  assert.equal(staticResponse.status, 200);
  assert(String(staticResponse.body).includes('<!doctype html>'));
  assert.equal(staticResponse.headers['access-control-allow-origin'], '*');

  const privateObjects = [
    '/pub' + path,
    '/int' + path,
    '/v1/' + workspace + '/sha256/' + assetArtifact.archive_sha256 + '/bundle.tar.gz',
  ];
  for (const object of privateObjects) {
    assert.equal(testerGet(storage + object).status, 403, object);
  }
  return { static: staticResponse.status, anonymousReadsDenied: privateObjects.length };
});
// The security invariant: each Gateway instance only knows the hostnames of
// the domains bound to it. A forged Host aimed at the other instance must not
// resolve to any route.
await check('gateway instances are isolated per domain binding',async()=>{
 const privateHost=hostProd;
 // One product profile cannot mix internal and external domain scopes.
 const mixed=await request(base+'/domains','PUT',{domains:['internal','external'],expected_revision:0});
 assert.equal(mixed.status,422);
 // Publish a separate external-profile service so both Gateway instances have
 // a real route, then prove neither accepts the other service's Host header.
 const publicService=await api(scope+'/workers','POST',{name:'public-'+run},201);
 const publicBase=scope+'/workers/'+publicService.id;
 const profile=await api(publicBase+'/network-profile','PUT',{network_profile:'external-service',expected_revision:0});
 assert.equal(profile.network_profile.id,'external-service');assert.deepEqual(profile.selected,['external']);
 const publicBuild=await buildAt(publicBase,source('public-'+run));
 const publicVersion=await publishAt(publicBase,publicBuild.id,'production',0);
 let publicHost;
 for(let i=0;i<20;i++){
  const envs=(await api(publicBase+'/environments','GET')).items;
  const prod=envs.find(e=>e.name==='production');
  publicHost=environmentHost(prod,'external');
  if(publicHost){const probe=await invokeAt(publicGateway,publicHost);if(probe.status!==404)break;}
  await sleep(500);
 }
 assert(publicHost,'second domain host missing after binding');
 const viaPublicPrivateHost=await invokeAt(publicGateway,privateHost);
 assert.equal(viaPublicPrivateHost.status,404);
 const viaPrivatePublicHost=await invokeAt(gateway,publicHost);
 assert.equal(viaPrivatePublicHost.status,404);
 const viaPublicOwn=await invokeAt(publicGateway,publicHost);
 assert.equal(viaPublicOwn.status,200);
 const viaPrivateOwn=await invokeAt(gateway,privateHost);
 assert.equal(viaPrivateOwn.status,200);
 return {publicService:publicService.id,publicBuild:publicBuild.id,publicVersion:publicVersion.version_id,publicHost,privateHost,mixed:mixed.status,forgedPublic:viaPublicPrivateHost.status,forgedPrivate:viaPrivatePublicHost.status,public:viaPublicOwn.status,private:viaPrivateOwn.status};
});
await check('exported console and API share the same origin',async()=>{
 const root=await request('/','GET',undefined,{token:null,headers:{host:new URL(origin).host}});assert.equal(root.status,200);assert(String(root.body).includes('<div id="root">'));
 const unknown=await request('/api/unknown-scale-route');assert.equal(unknown.status,404);assert.equal(unknown.body.error.code,'RESOURCE_NOT_FOUND');
 return {static_console:root.status,unknown_api:unknown.status};
});
await check('site pagination is complete and shared Gateway routes stay bounded',async()=>{
 const routeCount=()=>JSON.parse(kubectl('get','httproutes','-n','workers-mvp','-o','json')).items.filter(r=>r.metadata.name.startsWith('workers-')).length;
 const before=routeCount();const expected=new Set((await api(scope+'/workers')).items.map(r=>r.id));
 const profiles=await api(scope+'/workers/network-profiles');const profile=profiles.items.find(p=>p.default)?.id||profiles.items[0].id;
 for(let i=0;i<105;i++){const r=await api(scope+'/workers','POST',{name:'cursor-'+run+'-'+i},201);await api(scope+'/workers/'+r.id+'/network-profile','PUT',{network_profile:profile,expected_revision:0});expected.add(r.id)}
 const seen=new Set();let after='',pages=0;
 do{
  const page=await api(scope+'/workers?limit=37&after='+encodeURIComponent(after));assert(page.items.length<=37);
  for(const item of page.items){assert(!seen.has(item.id));seen.add(item.id)}
  after=page.next_after||'';pages++;assert(pages<10);
 }while(after);
 assert.deepEqual([...seen].sort(),[...expected].sort());assert.equal(routeCount(),before);
 return {sites:seen.size,pages,gateway_routes:before};
});
await check('resource configuration separates deployment targets and reports current Ready membership',async()=>{
 const epoch=sql("SELECT value FROM krun_meta WHERE key='worker_config_epoch'");assert.match(epoch,/^[0-9a-f]{32}$/);
 // Routes are subscribed on demand. Idle subscriptions may have expired while
 // creating the pagination fixtures, and an empty subscriber set is current.
 const probe = await invoke(hostProd, '/api/health');
 assert.equal(probe.status, 200);
 assert.equal(probe.body.service, 'krun-workers-fullstack');
 assert.equal(probe.body.environment, 'production');
 let propagation;
 for(let attempt=0;attempt<40;attempt++){
  propagation=await api(base+'/environments/production/propagation');
  if(propagation.state==='current' && propagation.applied > 0)break;
  await sleep(500);
 }
 assert.equal(propagation.config_epoch,epoch);
 assert.equal(propagation.membership_confirmed,true);
 assert.equal(propagation.state,'current');
 assert(propagation.total>0);assert(propagation.applied>0);
 assert.equal(propagation.applied+propagation.unsubscribed,propagation.total);
 assert(propagation.target_generation>0);
 assert(Number(sql(`SELECT count(*) FROM worker_runtime_bindings WHERE host='${hostProd}' AND fixed_version_id=''`))>0);
 const target = JSON.parse(sql(`SELECT json_build_object('generation', generation, 'incarnation', incarnation)
   FROM worker_runtime_generations WHERE kind='deployment' AND resource_id='${service.id}/production' AND deleted_at IS NULL`));
 const stored = target.generation;
 assert.equal(propagation.target_generation,stored);
 assert.equal(propagation.incarnation, target.incarnation);
 return {protocol:2,target_generation:stored,applied:propagation.applied,unsubscribed:propagation.unsubscribed,ready_members:propagation.total};
});
await check('background GC removes indexed artifact files and preserves live assets',async()=>{
 const doomed=await api(scope+'/workers','POST',{name:'gc-'+run},201);
 const target=scope+'/workers/'+doomed.id;
 const input=sourceBundle({'index.ts':'export default {fetch(){return new Response("gc")}}'},{'index.html':'GC fixture'});
 const upload=await api(target+'/source-uploads','POST',{},201);testerPut(upload.upload_url,input.toString('base64'));
 const b=await buildAt(target,{source_type:'upload',entrypoint:'index.ts',source_upload:upload.source_upload,assets:{directory:'public',run_worker_first:[],not_found_handling:'none',html_handling:'none'}});
 const artifact=await api(target+'/artifacts/'+b.artifact_id);
 const objectURL=storage+'/pub/'+workspace+'/'+doomed.id+'/'+artifact.archive_sha256+'/index.html';assert.equal(controlStorageGet(objectURL).status,200);
 assert.equal(Number(sql(`SELECT count(*) FROM worker_asset_objects WHERE artifact_id='${artifact.id}'`)),2);
 sql(`WITH private AS(DELETE FROM krun_worker_build_private WHERE build_id='${b.id}') DELETE FROM krun_worker_builds WHERE build_id='${b.id}'`);
 sql(`UPDATE krun_worker_artifacts SET created_at=now()-interval '31 days' WHERE artifact_id='${artifact.id}'`);
 let removed=false;
 for(let i=0;i<60;i++){
  if(Number(sql(`SELECT count(*) FROM krun_worker_artifacts WHERE artifact_id='${artifact.id}'`))===0){removed=true;break}await sleep(1000);
 }
 assert(removed,'artifact GC did not converge');assert.equal(Number(sql(`SELECT count(*) FROM worker_asset_objects WHERE artifact_id='${artifact.id}'`)),0);assert.equal(controlStorageGet(objectURL).status,404);
 const live=await invoke('static.workers.test','/'+workspace+'/'+service.id+'/'+assetArtifact.archive_sha256+'/index.html');assert.equal(live.status,200);
 return {removed_artifact:artifact.id,removed_files:2,live_assets:live.status};
});
let savedVersion,previewDeployment,pinnedHost;
await check('Previews Base config and secrets seed a new unpublished Preview',async()=>{
 await api(base+'/previews-base','PATCH',{expected_revision:0,variables:{GREETING:'base-preview'}});
 await api(base+'/previews-base/secrets','PATCH',{secrets:{apiToken:'preview-only-fixture'},expected_revision:0,idempotency_key:randomUUID()},201);
 await createPreview('cf-model-preview');
 const preview=(await api(base+'/environments')).items.find(e=>e.name==='cf-model-preview');
 assert.equal(preview.variables.GREETING,'base-preview');assert(preview.secret_names.includes('apiToken'));assert(!preview.version_id);
 const production=(await api(base+'/environments')).items.find(e=>e.name==='production');assert(!production.secret_names.includes('apiToken'));
 return {preview:preview.name,production_secret_isolated:true};
});
await check('saving a Version freezes bindings without deploying traffic',async()=>{
 savedVersion=await api(base+'/environments/cf-model-preview/versions','POST',{build_id:b1.id,idempotency_key:randomUUID()},201);
 let preview=(await api(base+'/environments')).items.find(e=>e.name==='cf-model-preview');assert(!preview.version_id);
 await api(base+'/environments/cf-model-preview','PATCH',{expected_revision:preview.configuration_revision,variables:{GREETING:'changed-after-version'}});
 previewDeployment=await api(base+'/environments/cf-model-preview/deployments','POST',{version_id:savedVersion.id,expected_revision:0,idempotency_key:randomUUID()},202);
 await poll(base+'/operations/'+previewDeployment.id,['available'],150000);
 preview=(await api(base+'/environments')).items.find(e=>e.name==='cf-model-preview');assert.equal((await invoke(environmentHost(preview))).body.greeting,'base-preview');
 const deployments=(await api(base+'/deployments')).items;const deployed=deployments.find(d=>d.operation_id===previewDeployment.id);assert(deployed&&deployed.hosts.length);pinnedHost=deployed.hosts[0];assert.equal((await invoke(pinnedHost)).body.greeting,'base-preview');
 return {version_id:savedVersion.id,deployment_id:deployed.id,pinned_host:pinnedHost};
});
await check('pinned deployment URL retains its version after another deployment',async()=>{
 const next=await api(base+'/environments/cf-model-preview/versions','POST',{build_id:b1.id,idempotency_key:randomUUID()},201);
 const op=await api(base+'/environments/cf-model-preview/deployments','POST',{version_id:next.id,expected_revision:1,idempotency_key:randomUUID()},202);await poll(base+'/operations/'+op.id,['available'],150000);
 const preview=(await api(base+'/environments')).items.find(e=>e.name==='cf-model-preview');assert.equal((await invoke(environmentHost(preview))).body.greeting,'changed-after-version');assert.equal((await invoke(pinnedHost)).body.greeting,'base-preview');
 return {previous_version:savedVersion.id,current_version:next.id,pinned_target_unchanged:true};
});
await check('deleting a Preview revokes its pinned deployment URLs',async()=>{
 await api(previewsPath+'/cf-model-preview','DELETE',undefined,200);
 let revoked=false;for(let i=0;i<40;i++){const response=await invoke(pinnedHost);if([404,410].includes(response.status)){revoked=true;break}await sleep(1000)}assert(revoked);return {revoked:true};
});

const runtimePods = () => JSON.parse(kubectl(
 '-n', 'workers-mvp', 'get', 'pods', '-l', 'role=krun-runtime,pool=default', '-o', 'json',
)).items.filter(pod => !pod.metadata.deletionTimestamp);
const servingRoutes = () => JSON.parse(kubectl(
 '-n', 'workers-mvp', 'get', 'httproutes', '-o', 'json',
)).items.map(route => ({ uid: route.metadata.uid, spec: route.spec }))
 .sort((a, b) => a.uid.localeCompare(b.uid));
const production = () => api(base + '/environments')
 .then(({ items }) => items.find(environment => environment.name === 'production'));
const publishPair = (revision, percentage) => api(base + '/environments/production/deployments', 'POST', {
 versions: [
  { version_id: prodFirst.version_id, percentage: 100 - percentage },
  { version_id: prodSecond.version_id, percentage },
 ],
 expected_revision: revision,
 idempotency_key: randomUUID(),
}, 202);

const readPropagation = () => api(base + '/environments/production/propagation');
async function waitForServingPool(size) {
 for (let attempt = 0; attempt < 120; attempt++) {
  const status = await readPropagation();
  if (status.state === 'current' && status.membership_confirmed &&
      status.total === size && status.applied > 0 &&
      status.applied + status.unsubscribed === size) return status;
  await sleep(500);
 }
 assert.fail('serving pool did not converge');
}

await check('available publish reports incomplete propagation while one serving Pod lags', async () => {
 const before = await production();
 const routes = servingRoutes();
 const pods = runtimePods();
 assert.equal(pods.length, 2);
 const slow = pods[0];
 let warm = false;
 for (let attempt = 0; attempt < 16 && !warm; attempt++) {
  const response = await probeReplica(hostProd, attempt, '/api/health');
  warm = response.headers['x-krun-pod'] === slow.metadata.uid &&
   response.body?.service === 'krun-workers-fullstack';
 }
 assert(warm, 'old version must be loaded on the delayed Pod before blocking its config connection');
 const container = slow.status.containerStatuses.find(status => status.name === 'workerd')
  .containerID.replace('containerd://', '');
 const docker = (...args) => execFileSync('docker', ['exec', clusterName + '-control-plane', ...args], {
  encoding: 'utf8',
  timeout: 20000,
 });
 const pid = JSON.parse(docker('crictl', 'inspect', container)).info.pid;
 assert(Number.isInteger(pid) && pid > 1);
 const firewall = (verb, direction, port) => docker('nsenter', '-t', String(pid), '-n', 'iptables', verb,
  direction, '-p', 'tcp', port, '9001', '-j', 'DROP');
 let operation;
 firewall('-I', 'OUTPUT', '--dport');
 let inboundBlocked = false;
 try {
  firewall('-I', 'INPUT', '--sport');
  inboundBlocked = true;
  operation = await publishPair(before.deployment_revision, 0);
  // Availability requires one prepared Pod. Propagation tracks all Ready members.
  await poll(base + '/operations/' + operation.id, ['available']);
  let oldResponse;
  let newResponse;
  for (let attempt = 0; attempt < 20 && (!oldResponse || !newResponse); attempt++) {
   const response = await probeReplica(hostProd, attempt, '/api/health');
   if (response.headers['x-krun-pod'] === slow.metadata.uid && response.body?.service === 'krun-workers-fullstack') {
    oldResponse = response;
   }
   if (response.headers['x-krun-pod'] !== slow.metadata.uid && response.body?.version === 'v1-' + run) {
    newResponse = response;
   }
   if (!oldResponse || !newResponse) await sleep(300);
  }
  assert(oldResponse, 'lagging Pod should still serve its previous version');
  assert(newResponse, 'healthy Pod should adopt the new release');
  const partial = await readPropagation();
  assert.equal(partial.membership_confirmed, true);
  assert.equal(partial.total, pods.length);
  assert.notEqual(partial.state, 'current');
  assert.equal(partial.applied, 1);
  assert.equal(partial.lagging + partial.unknown, 1);
 } finally {
  try {
   if (inboundBlocked) firewall('-D', 'INPUT', '--sport');
  } finally {
   firewall('-D', 'OUTPUT', '--dport');
  }
 }
 await poll(base + '/operations/' + operation.id, ['available']);
 const recovered = await waitForServingPool(pods.length);
 assert.equal(recovered.applied, pods.length);
 const after = await production();
 assert.equal(environmentHost(after), hostProd);
 assert.deepEqual(servingRoutes(), routes);
 assert.deepEqual(runtimePods().map(pod => pod.metadata.uid).sort(), pods.map(pod => pod.metadata.uid).sort());
 assert.equal((await invoke(hostProd)).body.version, 'v1-' + run);
 return { operation: operation.id, delayed_pod: slow.metadata.uid };
});

await check('scaling a serving pool keeps the split and weight changes reuse the Gateway route', async () => {
 const routes = servingRoutes();
 const initial = runtimePods().map(pod => pod.metadata.uid);
 const scale = replicas => {
  kubectl('-n', 'workers-mvp', 'scale', 'deployment/runtime-default', '--replicas=' + replicas);
  kubectl('-n', 'workers-mvp', 'rollout', 'status', 'deployment/runtime-default', '--timeout=120s');
 };
 const observed = new Set();
 try {
  scale(initial.length + 1);
  const added = runtimePods().find(pod => !initial.includes(pod.metadata.uid));
  assert(added, 'scale-up must add a runtime Pod');
  const current = await production();
  const weighted = await publishPair(current.deployment_revision, 100);
  await poll(base + '/operations/' + weighted.id, ['available']);
  await waitForServingPool(initial.length + 1);
  for (let attempt = 0; attempt < 24 && observed.size < initial.length + 1; attempt++) {
   const response = await probeReplica(hostProd, attempt);
   assert.equal(response.status, 200);
   assert.equal(response.body.version, 'v2-' + run);
   observed.add(response.headers['x-krun-pod']);
  }
  assert(observed.has(added.metadata.uid), 'Gateway must send traffic to the added Pod');
  assert.equal(observed.size, initial.length + 1);
 } finally {
  scale(initial.length);
 }
 const remaining = new Set(runtimePods().map(pod => pod.metadata.uid));
 assert.equal(remaining.size, initial.length);
 const environment = await production();
 const weighted = await publishPair(environment.deployment_revision, 0);
 await poll(base + '/operations/' + weighted.id, ['available']);
 await waitForServingPool(remaining.size);
 for (let attempt = 0; attempt < 8; attempt++) {
  const response = await probeReplica(hostProd, attempt);
  assert.equal(response.body.version, 'v1-' + run);
  assert(remaining.has(response.headers['x-krun-pod']), 'removed Pod must receive no new requests');
 }
 assert.deepEqual(servingRoutes(), routes);
 assert.equal(environmentHost(await production()), hostProd);
 return { scaled_up: observed.size, scaled_down: remaining.size };
});

console.log('PASS '+evidence.length+' kind backend end-to-end checks');
