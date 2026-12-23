---
title: 资源 ID 与命令返回值
description: 从组织和工作空间定位 Worker，区分构建、版本、操作与部署，并把 JSON 输出传给下一条命令。
---

## 先固定资源范围

控制台在 **我的组织 → 工作空间** 显示工作空间 ID。原生 CLI 从 `krun workspace list` 的同一条记录读取组织和工作空间。切换用户或 endpoint 后需重新核对。默认组织只影响 `--org`，不会自动选中工作空间。不要将桶或发布操作中的兼容字段 `organization_id` 当成父组织 ID，部分返回值使用工作空间 ID。

| 目标 | 从哪里取值 | 传给谁 |
| --- | --- | --- |
| 组织 `org-…` | `org list` 的 `.items[].id`，对应 `workspace list` 的 `.items[].organization_id` | `--org` |
| 工作空间 `ws-…` | `workspace list` 的 `.items[].workspace_id` | `--workspace` 和 Wrangler 的 `CLOUDFLARE_ACCOUNT_ID` |
| Worker `worker-…` | 原生 `workers create/get` 的 `.id` 或 `workers list` 的 `.items[].id` | 管理命令的 `--id`，构建和部署的 `--worker` |
| 完整定位路径 | `workers get` 的 `.resource_path` | `workers get --id` 或 `check --kind worker --id` |
| 桶 `bkt-…` | `r2 bucket create` 返回 `.name`，再用 `r2 bucket info` 取 `.id` | 对象路径的第一段。环境绑定使用桶名 |
| 构建 `bld-…` | `build list` 的 `.items[].id` 或目录发布成功后的 `.build_id` | `build logs --build`、`deploy --build` |
| 版本 | `versions upload` 的 `.id` 或发布结果的 `.version_id`，可为 UUID 或 `rel-…` | `versions deploy`、`rollback`、`X-Krun-Version` |
| 发布操作 `op-…` | `deploy`、`workers configurations deploy` 等返回的 `.id` | `deployments wait --operation` |
| 部署 `dep-…` | `deployments list` 中按 `.operation_id` 匹配后的 `.id` | `deployments view` 的第一个位置参数 |
| 配置快照 `cfg-…` | `workers configurations create` 的 `.id` | `workers configurations deploy --configuration` |
| 邀请 | `org invitations create` 的 `.invitation.id` | `org invitations revoke --id`，不要记录 `.invite_url` |
| API Key | 创建响应的 `.id` 是管理 ID，`.key` 是仅显示一次的凭据 | 用 ID 查询或撤销，明文只交给密钥管理系统 |

兼容 API 的 `/accounts/{workspace_id}/workers/scripts` 列表以 `.id` 表示 **Worker 名称**，`.tag` 才是 Worker ID。先用 `/accounts/{workspace_id}/organizations` 确认父组织。[兼容 API 核对步骤](/docs/guides/cloudflare-workers.html)

## 核对已有 Worker

使用 Bash、jq 和[首次发布](/docs/guides/agent/cli-quickstart.html)中定义的 `krun_agent`。输入已确认的组织、工作空间、Worker ID 和环境名。缺少 Worker ID 时先用 `krun_agent workers list --org "$ORG_ID" --workspace "$WORKSPACE_ID"` 按名称核对资源路径。有 `next_after` 时用 `--after` 继续查询。

```bash
set -euo pipefail
: "${ORG_ID:?}" "${WORKSPACE_ID:?}" "${WORKER_ID:?}" "${ENV_NAME:?}"
SCOPE=(--org "$ORG_ID" --workspace "$WORKSPACE_ID")
TARGET=("${SCOPE[@]}" --worker "$WORKER_ID")
krun_agent workers get "${SCOPE[@]}" --id "$WORKER_ID" |
  jq -e --arg path "$ORG_ID/workspaces/$WORKSPACE_ID/workers/$WORKER_ID" \
    'select(.resource_path == $path) | {id,name,resource_path}'
krun_agent deployments status "${TARGET[@]}" --env "$ENV_NAME" |
  jq '{confirmed_version_id,versions,deployment_revision}'
```

## 从操作找到部署

以下是同一次发布的两种返回结构，字段已精简。

```json
{
  "operation": {"id":"op-123","state":"available","version_id":"rel-789"},
  "deployment": {"id":"dep-456","operation_id":"op-123","version_id":"rel-789"}
}
```

从发布返回值读取 `OPERATION_ID`。沿用上面的 `TARGET` 和 `ENV_NAME`。完成等待后按操作 ID 逐页查询。找不到时停止写操作，检查环境、时间和权限，不能用最新一条代替。

```bash
: "${OPERATION_ID:?缺少发布操作 ID}"
krun_agent deployments wait "${TARGET[@]}" --operation "$OPERATION_ID" --timeout 3m |
  jq -e 'select(.state=="available" or .state=="succeeded") | {id,version_id}'
after=""
while true; do
  page=$(krun_agent deployments list "${TARGET[@]}" --env "$ENV_NAME" --after "$after")
  DEPLOYMENT_ID=$(jq -r --arg op "$OPERATION_ID" '.items[] | select(.operation_id == $op) | .id' <<<"$page")
  if [[ -n $DEPLOYMENT_ID ]]; then break; fi
  after=$(jq -er '.next_after | select(length > 0)' <<<"$page") || {
    echo "当前环境找不到操作 $OPERATION_ID 对应的部署" >&2
    exit 1
  }
done
krun_agent deployments view "$DEPLOYMENT_ID" "${TARGET[@]}" |
  jq -e --arg op "$OPERATION_ID" 'select(.operation_id == $op) | {id,operation_id,versions}'
```

最终结果应包含本次操作 ID、对应的部署 ID 和版本流量。要确认真实请求，再核对响应头和业务内容。

## 原生目录上传的 CI 授权

只在管理员已确认授权范围时创建。优先使用已有登录会话或已有的受限 Key。以下是首次创建测试 Worker 的示例，在独立测试工作空间使用。`WORKSPACE_ID` 取自已确认的 `workspace list` 记录。仅更新已有 Worker 时移除 `worker.create`，并将 `all_in_workspace: true` 换成 `ids: [WORKER_ID]`。工作空间 Key 显式列举动作，组织 Key 的 `actions: ['*']` 无法替代工作空间授权。

```yaml
name: cli-test-build
expires_in: 3600
policy:
  schema_version: 1
  statements:
    - effect: allow
      resource: {kind: workspace, ids: [WORKSPACE_ID]}
      actions: [workspace.read, worker.list, worker.create]
    - effect: allow
      resource: {kind: worker, all_in_workspace: true}
      actions: [worker.read, build.start, worker.version.read, worker.publish]
```

将替换后的内容保存到项目目录外的 `cli-test-build.yaml`。在私有终端用管理员会话运行 `krun_agent workspace-keys create "${SCOPE[@]}" --file cli-test-build.yaml`，只将 `.key` 注入 CI 的 `KRUN_TOKEN`，保留 `.id` 供管理员撤销。禁止把返回值写入共享日志。该示例不授予删除、回滚或存储权限，执行其他操作前按需单独授权。
