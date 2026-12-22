---
title: CLI 常用操作与回滚
description: 在指定环境上传 ZIP、连接 Git、发布配置、绑定 R2、分配流量，最后清理临时资源。
---

各节独立选用，无需从头到尾执行。使用 Bash、jq、curl 和已经登录的 krun CLI。每个终端先执行 `set -euo pipefail`，任一断言失败就停止后续操作。先按[首次发布](/docs/guides/agent/cli-quickstart.html)定义 `krun_agent`，再按[核对已有 Worker](/docs/guides/agent/resource-model.html)设置 `SCOPE`、`TARGET` 和 `ENV_NAME`。写入前确认有权修改目标环境。以下命令中 JSON 写到 stdout，进度写到 stderr。

## 目录、ZIP 或已有构建

三选一。设置 `PROJECT` 为已检查的项目目录，或 `ZIP_FILE` 和 `PROJECT_ROOT` 为 ZIP 路径及包内项目根目录，或 `BUILD_ID` 为同一 Worker 的成功构建。上传前排除凭据和依赖缓存。[上传限制与界面](/docs/guides/deploy-local-project.html)

```bash
set -euo pipefail
: "${SOURCE_KIND:?选择 directory、zip 或 build}"
case "$SOURCE_KIND" in
  directory) source_args=(--path "${PROJECT:?}") ;;
  zip) source_args=(--path "${ZIP_FILE:?}" --project-root "${PROJECT_ROOT:?}") ;;
  build) source_args=(--build "${BUILD_ID:?}") ;;
  *) exit 1 ;;
esac
operation=$(krun_agent deploy "${TARGET[@]}" --env "$ENV_NAME" "${source_args[@]}" --wait=false)
OPERATION_ID=$(jq -er .id <<<"$operation")
printf '%s\n' "$OPERATION_ID"
krun_agent deployments wait "${TARGET[@]}" --operation "$OPERATION_ID" --timeout 3m |
  jq -e 'select(.state=="available" or .state=="succeeded") | {id,version_id,build_id}'
```

## 绑定 Git 并保存候选版本

本例将**替换**测试 Worker 的仓库绑定。先运行 `krun_agent workers repository providers --org "$ORG_ID"`，确认返回的 GitHub provider ID，设为 `PROVIDER_ID`。例子使用公开仓库。私库需先完成[账号授权](/docs/guides/krun-cli.html)，使用获准的仓库路径并加 `--private`。CI 无授权时可在已有的检出目录走上一节的目录上传。

```bash
: "${PROVIDER_ID:?GitHub provider ID}"
krun_agent workers repository get "${TARGET[@]}"
krun_agent workers repository set "${TARGET[@]}" --provider "$PROVIDER_ID" \
  --repository krun-dev/krun-examples --ref main --directory examples/hono
candidate=$(krun_agent versions upload "${TARGET[@]}" --env "$ENV_NAME" --tag hono)
CANDIDATE=$(jq -er .id <<<"$candidate")
krun_agent versions view "$CANDIDATE" "${TARGET[@]}" | jq '{id,tag}'
```

`versions upload` 只保存版本。构建失败时从 stderr 的 `Build ID` 取值，设为 `BUILD_ID`，再运行 `krun_agent build logs "${TARGET[@]}" --build "$BUILD_ID" --follow`。只有确定要直接发布仓库当前 ref 时才用不带 `--path` 和 `--build` 的 `deploy`。

## 灰度、晋级和回滚

仅在原来是单版本 100% 时记录稳定版。已在分流时先核对现有方案。保留 `STABLE` 和 `CANDIDATE` 到本次发布记录，不能在晋级后重新把候选版记成稳定版。

```bash
: "${CANDIDATE:?候选版本 ID}"
current=$(krun_agent deployments status "${TARGET[@]}" --env "$ENV_NAME")
STABLE=$(jq -er 'select((.versions|length)==1 and .versions[0].percentage==100
  and .versions[0].version_id==.confirmed_version_id) | .confirmed_version_id' <<<"$current")
test "$STABLE" != "$CANDIDATE"
printf 'stable=%s candidate=%s\n' "$STABLE" "$CANDIDATE"
function krun_traffic() {
  krun_agent "$@" "${TARGET[@]}" --env "$ENV_NAME" --yes
  krun_agent deployments propagation "${TARGET[@]}" --env "$ENV_NAME" --wait --timeout 2m |
    jq -e '.state=="current"'
  krun_agent deployments status "${TARGET[@]}" --env "$ENV_NAME" | jq '.versions'
}
krun_traffic versions deploy "$STABLE@100%" "$CANDIDATE@0%"
```

先按[定向验证](/docs/guides/workers-gradual-deployments.html)检查授权请求的 `X-Krun-Version` 等于 `CANDIDATE`。以下每次只执行获准的一行，按返回的版本 ID 和百分比核对，再检查业务响应与错误日志。

| 目的 | 单独执行 | 预期 |
| --- | --- | --- |
| 放量 | `krun_traffic versions deploy "$STABLE@95%" "$CANDIDATE@5%"` | 两个版本分别为 95% 和 5% |
| 晋级 | `krun_traffic versions deploy "$CANDIDATE@100%"` | 仅候选版承流 |
| 回滚 | `krun_traffic rollback "$STABLE"` | 仅原稳定版承流，回滚不会撤销数据库写入 |

## 暂存 Secret

仅在已有部署的环境执行。由密钥管理系统把应用凭据写到项目目录外的受限文件，将路径设为 `SECRET_FILE`。下例更新应用的 `API_TOKEN`，与 CLI 登录凭据分开。`--stage` 保存版本，避免直接切换流量。

```bash
: "${SECRET_FILE:?应用 Secret 文件路径}"
before=$(krun_agent deployments status "${TARGET[@]}" --env "$ENV_NAME")
staged=$(krun_agent secret put API_TOKEN "${TARGET[@]}" --env "$ENV_NAME" \
  --file "$SECRET_FILE" --stage)
CANDIDATE=$(jq -er .id <<<"$staged")
krun_agent deployments status "${TARGET[@]}" --env "$ENV_NAME" |
  jq -e --argjson previous "$before" '.versions == $previous.versions'
printf '待验证版本 %s\n' "$CANDIDATE"
```

确认原流量不变后，可按上节灰度步骤部署该候选版本。通过业务行为验证凭据是否生效，不要让 Worker 返回凭据值。

## R2 与配置快照

按 [R2 文件读写](/docs/guides/krun-cli.html#对象存储)在同一工作空间创建并验证桶，沿用 `BUCKET_NAME` 与 `BUCKET_ID`。如果选择了独立 profile，文件读写示例中的 `krun` 也要换成 `krun_agent`，避免切回默认控制台。选择已使用 `env.FILES` 的代码版本，把 ID 设为 `CODE_VERSION`。以下示例会替换快照内的整组 R2 绑定，适用于只需 FILES 的独立测试环境。需要保留其他绑定时先将它们加入映射。

```bash
: "${BUCKET_NAME:?}" "${CODE_VERSION:?}"
krun_agent workers environments get "${TARGET[@]}" --env "$ENV_NAME" | jq '.r2_buckets'
bindings=$(mktemp -d)/bindings.json
jq -n --arg bucket "$BUCKET_NAME" '{FILES:$bucket}' >"$bindings"
snapshot=$(krun_agent workers configurations create "${TARGET[@]}" --env "$ENV_NAME" \
  --name "files-$BUCKET_NAME" --r2-bindings-file "$bindings")
CONFIG_ID=$(jq -er --arg bucket "$BUCKET_NAME" \
  'select(.r2_buckets.FILES.bucket_name==$bucket) | .id' <<<"$snapshot")
printf 'Configuration %s\n' "$CONFIG_ID"
```

保存快照不会切换流量。确认代码和快照后才发布。

```bash
operation=$(krun_agent workers configurations deploy "${TARGET[@]}" --env "$ENV_NAME" \
  --configuration "$CONFIG_ID" --code-version "$CODE_VERSION")
OPERATION_ID=$(jq -er .id <<<"$operation")
krun_agent deployments wait "${TARGET[@]}" --operation "$OPERATION_ID" --timeout 3m
krun_agent deployments propagation "${TARGET[@]}" --env "$ENV_NAME" --wait --timeout 2m |
  jq -e '.state=="current"'
```

按 [Object Studio 验收](/docs/guides/examples-r2-workers.html)上传文件，重新列举并比对下载内容，删除后应不可读取。PostgreSQL 走[独立的 Hyperdrive 绑定流程](/docs/guides/workers-hyperdrive.html)，使用 [TODO 验收](/docs/guides/examples-postgres-todo.html)检查读写。

## 清理临时资源

仅对本次创建、已获准销毁的测试资源执行。确认路由、服务绑定和调用方都不再依赖该 Worker。回查名称和 ID 后再单独执行删除，CLI 不会二次确认。

```bash
: "${WORKER_NAME:?本次测试名称}" "${WORKER_ID:?本次创建返回的 ID}"
krun_agent workers get "${SCOPE[@]}" --id "$WORKER_ID" |
  jq -e --arg n "$WORKER_NAME" --arg id "$WORKER_ID" 'select(.name==$n and .id==$id) | .resource_path'
```

执行 `krun_agent workers delete "${SCOPE[@]}" --id "$WORKER_ID"` 后，用上面的 get 复查，应返回 `RESOURCE_NOT_FOUND`。删除 Worker 不会删除桶。若仅运行了 R2 文件示例，删除本次上传的对象，再检查剩余对象和目录前缀。

```bash
: "${BUCKET_ID:?本次测试桶 ID}"
krun_agent r2 object delete "$BUCKET_ID/images/logo.svg" "${SCOPE[@]}"
krun_agent r2 object list "${SCOPE[@]}" --bucket "$BUCKET_ID" |
  jq -e '(.objects|length)==0 and (.delimited_prefixes|length)==0 and .truncated==false'
```

空桶且已解除依赖时才执行 `krun_agent r2 bucket update "$BUCKET_ID" "${SCOPE[@]}" --enabled=false`。用 `krun_agent r2 bucket info "$BUCKET_ID" "${SCOPE[@]}"` 核对 `enabled=false`。停用仍保留桶记录，`domains retire` 仍保留域名占用。本次专用 Key 用管理员会话执行 `krun_agent workspace-keys revoke "${SCOPE[@]}" --id "$KEY_ID"`，再用 `krun_agent workspace-keys get "${SCOPE[@]}" --id "$KEY_ID"` 核对 `revoked=true`。
