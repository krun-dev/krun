---
title: 用 krun CLI 首次发布
description: 在指定工作空间创建一个测试 Worker，上传本地目录，用发布记录、版本头和健康检查确认结果。
---

这条路径使用 krun 的原生构建服务，无需配置 Cloudflare 账号。控制台对应入口为 **Workers → 创建 Worker → 构建 → 部署项目 → 上传部署**。[界面与截图](/docs/guides/deploy-local-project.html)

以下命令在同一 Bash 会话执行。先确认控制台根地址、工作空间和新 Worker 名称。示例只向**新建测试 Worker 的 production** 发布。没有创建和发布授权时停在本地预演。已有 Worker 请先按[资源对照](/docs/guides/agent/resource-model.html)核对 ID 和当前版本，禁止根据空列表推断可以新建。

只需展示当前访客资料时，可以用[静态页面](/docs/guides/examples-static-site.html)配合 [Krun Access](/docs/guides/workers-access.html)。先确认目标控制台支持 Access。首次发布前选择网络、配置登录策略，最后分别验证匿名请求和登录后的资料。下文的公开 `/api/health` 示例只适用于未开启登录保护的测试 Worker。

## 准备项目和身份

按 [CLI 安装说明](/docs/guides/krun-cli.html#安装)安装 krun，准备 curl、jq。可选的本地预演还需 Node.js 和 npm。由调用方设置 `KRUN_ORIGIN`（HTTPS 根地址，不含路径和末尾斜杠）与 `WORKER_NAME`（已确认的全局唯一小写 DNS 标签）。本地使用独立临时目录，避免上传凭据。

```bash
set -euo pipefail
: "${KRUN_ORIGIN:?缺少已确认的控制台地址}" "${WORKER_NAME:?缺少新 Worker 名称}"
krun --version
PROJECT=$(mktemp -d)
mkdir "$PROJECT/src"
cat >"$PROJECT/src/index.js" <<'JS'
export default {
  async fetch(request) {
    if (new URL(request.url).pathname === "/api/health") return new Response("ok");
    return new Response("Hello from krun!");
  },
};
JS
jq -n --arg name "$WORKER_NAME" \
  '{name:$name,main:"src/index.js",compatibility_date:"2026-09-28"}' >"$PROJECT/wrangler.jsonc"
```

可选预演只在本地打包。成功时能看到上传大小和 dry-run 结束提示。

```bash
(cd "$PROJECT" && krun deploy --dry-run --outdir "$(mktemp -d)")
```

首次交互登录用独立的命名配置。已登录时将 `PROFILE` 设为对应名称，跳过登录命令。确认没有其他任务注入的 `KRUN_TOKEN`。切换控制台前先执行 `krun --profile krun-agent config show`，若已有其他控制台的凭据，请改用新名称。设备登录时把链接和确认码只交给发起人，保持命令运行，等待批准。

```bash
PROFILE=${PROFILE:-krun-agent}
function krun_agent() {
  krun --profile "$PROFILE" --endpoint "$KRUN_ORIGIN" "$@"
}
krun_agent login --device --browser=false
```

CI 已注入工作空间 Key 时，改用下面的定义，跳过设备登录。密钥从环境变量读取。先核实密钥属于该控制台，并已授权创建、构建和发布。原生构建需要 `build.start`。管理员可按[CI 授权示例](/docs/guides/agent/resource-model.html)准备 Key。

```bash
: "${KRUN_TOKEN:?由 CI 注入工作空间 Key}"
export KRUN_TOKEN
function krun_agent() {
  krun --endpoint "$KRUN_ORIGIN" "$@"
}
```

## 确定目标

```bash
identity=$(krun_agent whoami)
jq '{credential_kind,scope_kind,workspace_id}' <<<"$identity"
if [[ $(jq -r .credential_kind <<<"$identity") == cli_session ]]; then
  krun_agent org list | jq '.items[] | {id,short_name}'
  krun_agent workspace list | jq '.items[] | {organization_id,workspace_id,name}'
fi
```

从目标工作空间**同一条记录**取 `organization_id` 和 `workspace_id`，分别设为 `ORG_ID` 和 `WORKSPACE_ID`。CI 从已确认的目标配置注入两者。有多个选项时按用户确认的目标匹配。列表为空先查权限，不默认选择第一条。

```bash
: "${ORG_ID:?缺少组织 ID}" "${WORKSPACE_ID:?缺少工作空间 ID}"
if [[ $(jq -r .scope_kind <<<"$identity") == workspace ]]; then
  jq -e --arg ws "$WORKSPACE_ID" '.workspace_id == $ws' <<<"$identity"
else
  krun_agent workspace list | jq -e --arg org "$ORG_ID" --arg ws "$WORKSPACE_ID" \
    'any(.items[]; .organization_id == $org and .workspace_id == $ws)'
fi
SCOPE=(--org "$ORG_ID" --workspace "$WORKSPACE_ID")
krun_agent workers list "${SCOPE[@]}" | jq '.items[] | {name,id,resource_path}'
```

## 创建 Worker

确认这是获准创建的新资源。遇到 `LOCATOR_CONFLICT` 先停下核对同名资源。不要自动改为覆盖发布。

```bash
worker=$(krun_agent workers create "${SCOPE[@]}" --name "$WORKER_NAME")
WORKER_ID=$(jq -er --arg ws "$WORKSPACE_ID" --arg n "$WORKER_NAME" \
  'select(.workspace_id == $ws and .name == $n) | .id' <<<"$worker")
TARGET=("${SCOPE[@]}" --worker "$WORKER_ID")
ENV_NAME=production
printf 'Worker %s\n' "$WORKER_ID"
```

### 首次发布前确认网络和访问方式

先看可选网络和域名后缀。根据访客所在网络和平台提供的 HTTPS 入口选择，`default: true` 只表示默认选项。已发布后切换网络可能需要平台管理员迁移运行实例。

```bash
krun_agent workers network list "${SCOPE[@]}" | jq '.items[] | {id,name,description,default,approval_required}'
krun_agent workers domains list "${SCOPE[@]}" | jq '.items[] | {id,domain,types}'
```

如需指定网络或在发布前启用 Access，将 `PROFILE_ID` 设为上一步确认的网络 ID。它与 CLI 登录配置 `PROFILE` 用途不同。仅在新 Worker 上执行以下设置。

```bash
: "${PROFILE_ID:?请选择网络 ID}"
krun_agent workers network set "${TARGET[@]}" --network-profile "$PROFILE_ID"
krun_agent workers domains get "${TARGET[@]}" | jq '{network_profile,selected,catalog}'
```

需要登录保护时，先按[访客访问控制](/docs/guides/workers-access.html)保存策略。用同一控制台、工作空间和 Worker 核对 `production` 的模式、身份源和放行路径。确认策略生效后再上传。

## 上传并发布

```bash
operation=$(krun_agent deploy "${TARGET[@]}" --env "$ENV_NAME" --path "$PROJECT" --wait=false)
OPERATION_ID=$(jq -er .id <<<"$operation")
printf 'Operation %s\n' "$OPERATION_ID"
```

`--wait=false` 仍等待构建完成，提交发布后返回操作对象，例如 `{"id":"op-…","state":"queued"}`。进度写到 stderr，保留 stdout 给 jq。中断时保存已打印的 ID，按[排障指南](/docs/guides/agent/troubleshooting.html)查询，避免重复提交。

## 核对版本与业务响应

```bash
result=$(krun_agent deployments wait "${TARGET[@]}" --operation "$OPERATION_ID" --timeout 3m)
VERSION_ID=$(jq -er 'select(.state == "available" or .state == "succeeded") | .version_id' <<<"$result")
krun_agent deployments propagation "${TARGET[@]}" --env "$ENV_NAME" --wait --timeout 2m |
  jq -e '.state == "current"'
krun_agent deployments status "${TARGET[@]}" --env "$ENV_NAME" |
  jq -e --arg v "$VERSION_ID" '.confirmed_version_id == $v and
    (.versions | length) == 1 and .versions[0] == {version_id:$v,percentage:100}'
krun_agent workers environments get "${TARGET[@]}" --env "$ENV_NAME" | jq '.hosts'
```

`current` 表示运行实例已同步版本。仍需从访客所在网络验证 HTTPS 请求。启用了 Access 的站点请改用[受保护页面验收步骤](/docs/guides/workers-access.html#验证与排错)，不要为通过健康检查而关闭登录保护。遇到 HTTPS 404 时，先[核对网关和路由](/docs/guides/agent/troubleshooting.html#已发布但-https-返回-404)。

对于上面的公开示例，从 `hosts` 中选一个当前网络可达的主机名，设为 `WORKER_HOST`，不含协议或路径。检查域名属于目标环境，验证 HTTP 200、响应体和版本头。

```bash
: "${WORKER_HOST:?选择目标环境中的可达主机名}"
krun_agent workers environments get "${TARGET[@]}" --env "$ENV_NAME" |
  jq -e --arg host "$WORKER_HOST" '.hosts | index($host) != null'
headers=$(mktemp)
body=$(mktemp)
http_status=$(curl -sS --max-time 10 -D "$headers" -o "$body" -w '%{http_code}' "https://$WORKER_HOST/api/health")
test "$http_status" = 200
test "$(cat "$body")" = ok
actual=$(awk 'tolower($1)=="x-krun-version:" {sub(/\r$/,"",$2); print $2}' "$headers")
test "$actual" = "$VERSION_ID"
printf '验收通过 %s %s %s\n' "$WORKER_HOST" "$OPERATION_ID" "$VERSION_ID"
rm -f "$headers" "$body"
```

需记录部署 ID 时，按[操作与部署关联](/docs/guides/agent/resource-model.html)查询。需要继续验证 Git、存储、灰度或清理本次测试资源时，使用[常用操作](/docs/guides/agent/cli-recipes.html)。
