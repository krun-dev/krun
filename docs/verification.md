# 验证说明

项目使用 Go 自动化测试、前端权限与国际化测试，以及浏览器联调验证认证和授权流程。测试数据使用独立 PostgreSQL 数据库，不使用生产数据。

Workers 后端另有独立 kind 端到端验收，覆盖真实构建 Job、S3 制品、workerd 加载、发布与回滚。运行入口见 [kind E2E](../deploy/workers-kind/README.md)，规模验证见 [性能验证](performance-scaling.md)。

## 运行检查

在仓库根目录运行：

```sh
KRUN_TEST_POSTGRES_URL="$TEST_DATABASE_URL" make test
npm run build
make check-static-build
```

通过 `KRUN_TEST_POSTGRES_URL` 提供专用 PostgreSQL 18 测试库。控制面和存储集成测试为每个用例创建独立 schema，并在结束后删除。测试账号须有创建 schema 的权限。`make test` 和只运行 Go 测试的 `make test-go` 在未提供连接串时立即报错，CI 使用专用 PostgreSQL service 运行 `make test-go`。如果只想快速运行纯逻辑测试，可以直接运行 `go test ./...`，此时数据库集成测试会跳过。

### 本地协议验证

在仓库根目录使用与 [CI](../.github/workflows/check.yml) 一致的 Go 1.26、Node.js 24（至少 24.22.0）和 npm。将 `KRUN_TEST_POSTGRES_URL` 设为专用 PostgreSQL 18 测试库的连接串。下列命令使用 builder 锁定的 Wrangler 和临时安装的官方 cf，客户端只访问测试进程启动的本地 HTTP 服务。

```sh
(
  set -eu
  : "${KRUN_TEST_POSTGRES_URL:?请先导出专用测试库连接串}"
  cf_dir=$(mktemp -d)
  trap 'rm -rf "$cf_dir"' EXIT
  npm ci --prefix workers/builder
  npm ci --prefix workers/runtime
  npm install --prefix "$cf_dir" --ignore-scripts --no-save cf@1.1.0
  export KRUN_TEST_CF="$cf_dir/node_modules/.bin/cf"
  export KRUN_TEST_WRANGLER="$PWD/workers/builder/node_modules/.bin/wrangler"
  export KRUN_TEST_WRANGLER_JS="$PWD/workers/builder/node_modules/wrangler/bin/wrangler.js"
  test -x "$KRUN_TEST_CF"
  test -x "$KRUN_TEST_WRANGLER"
  test -r "$KRUN_TEST_WRANGLER_JS"
  log="$cf_dir/test-go.log"
  if ! GOFLAGS='-count=1 -v' make test-go >"$log" 2>&1; then
    cat "$log"
    exit 1
  fi
  for name in TestOfficialCloudflareVersionReads TestOfficialWranglerHostnameTriggers \
              TestWorkspaceCloudflareAccountAndMachineCredential TestOriginalWranglerHyperdrive; do
    grep -F -- "--- PASS: $name (" "$log" || {
      echo "未确认通过 $name" >&2
      exit 1
    }
  done
)
```

命令会逐项输出四个目标用例的通过记录。缺少工具、测试失败、跳过目标用例或未匹配到用例时，命令以非零状态退出。

## 资源配置协议

Go/PostgreSQL 测试覆盖稳定绑定、源代次、漏通知修复、最低代次、删除重建、旧会话 ACK 拒绝、
传播成员分类、固定版本地址以及双版本 serving 准备确认。Rust 测试覆盖真实二进制 WebSocket、
分块安装、固定版本、迟到配置、断连保留和回收。JS 测试执行实际入口代码，验证热 handle 无额外 RPC。

```sh
cargo test --manifest-path workers/runtime/supervisor/Cargo.toml --locked
node workers/runtime/test/resource-config.test.mjs
npx playwright test tests/ui/navigation.spec.mjs
```

配置传播测试默认将浅色、深色和移动端截图写到 Playwright 测试产物目录。需要更新用户文档中的三张截图时，在仓库根目录构建控制台后显式执行以下命令，并检查图片差异。

```sh
KRUN_UPDATE_PROPAGATION_SCREENSHOTS=1 npx playwright test tests/ui/navigation.spec.mjs -g 'configuration propagation'
git diff --stat -- user-docs/public/images
```

真实 supervisor + 多 workerd + 资源 WebSocket 的集成测试需要 Linux cgroup。
下面容器测试使用独立端口和临时目录，不访问业务数据库或对象存储；依赖先运行
`npm ci --prefix workers/runtime` 安装测试用 WebSocket fixture。容器测试通过只读挂载加载 `ws` 测试依赖。

```sh
docker build -t krun-runtime-resources:test workers/runtime
docker run --rm --cpus=4 --memory=2g \
  --read-only --tmpfs /tmp:rw,mode=1777 \
  --mount "type=bind,source=$PWD/workers/runtime/test,target=/app/test,readonly" \
  --mount "type=bind,source=$PWD/workers/runtime/node_modules/ws,target=/app/node_modules/ws,readonly" \
  --env KRUN_TEST_SUPERVISOR=/usr/local/bin/krun-runtime-supervisor \
  krun-runtime-resources:test \
  node /app/test/r2-workerd-smoke.mjs
```

该用例验证 R2、流式响应、实际 serving 准备探测以及配置连接中断后的热请求。
100,000 站点 / 10,000 活跃 Version 的真实 PostgreSQL 压测入口见[规模验证](performance-scaling.md#真实活跃版本负载)。

## 端到端与 UI

独立 kind 栈的部署、重启恢复和多副本发布验证步骤见 [kind E2E](../deploy/workers-kind/README.md)。
沿用独立集群的 `KUBECONFIG` 和 `KIND_CLUSTER_NAME`，使用与测试控制面 `public_url` 一致的同源入口运行：

```sh
KRUN_UI_ORIGIN="$TEST_ORIGIN" \
  KRUN_CF_E2E_GATEWAY_ORIGIN="$TEST_GATEWAY_ORIGIN" \
  KRUN_CF_E2E_PUBLIC_GATEWAY_ORIGIN="$TEST_PUBLIC_GATEWAY_ORIGIN" \
  node deploy/workers-kind/cloudflare.e2e.mjs
KRUN_UI_ORIGIN="$TEST_ORIGIN" npx playwright test tests/ui/worker-gradual.e2e.spec.mjs
KRUN_UI_ORIGIN="$TEST_ORIGIN" npm run test:ui
```

原生 krun CLI 的完整灰度链路见 [kind CLI E2E](../deploy/workers-kind/README.md#krun-cli-e2e)。用例从源码编译 CLI，通过同源 API 发布，并通过真实 Gateway 验证路由。

local-first 私有对象存储验收使用 `deploy/workers-dev/storage.e2e.mjs`；设置
`KRUN_UI_ORIGIN`、`KRUN_DEV_GATEWAY_ORIGIN` 和 `KRUN_DEV_STATIC_HOST`，有存储前缀时
同时设置 `KRUN_STORAGE_PREFIX`。它覆盖真实上传、构建、发布、静态资产、浏览器调用
和业务 Worker 的出站隔离。

原生 CLI 的私有仓库与 R2 验收见[授权并绑定私有仓库](../user-docs/src/content/docs/guides/krun-cli.md#授权并绑定私有仓库)。local-first 验收从同源入口调用 CLI，控制面需运行 Workers reconciler，且应通过 `workers.validator_pool` 选中已启动的独立 validator。确认 validator 的 `/ready` 返回 `role: validator` 和 `validation_protocol: 1`，再提交发布。

验收时先确认私库拒绝匿名 Git 读取，并通过已授权的 provider 绑定仓库。受控 HTTPS Git 仓库可以验证 krun 的 OAuth、私有 checkout、构建、发布和 R2 链路。实际 GitHub App 或 GitLab 的仓库访问权限需使用目标 provider 验证。记录构建的提交 SHA 和制品 ID，发布后核对操作进入 `available`，且目标环境的确认版本与发布版本一致。最后分别执行 CLI 上传后由 Worker 读取、Worker 写入后由 CLI 下载，两次比较对象内容。验收报告仅记录资源 ID、提交 SHA、构建和操作状态、HTTP 状态及比较结果。

权限、组织自助创建与对象浏览器可在独立 schema 和临时 MinIO 上验收：

```sh
bash scripts/test-object-browser.sh .data/dev.yaml
```

脚本读取主配置连接 PostgreSQL，仅在新建的测试 schema 中初始化数据，并在退出时
删除本次 schema 和临时 MinIO。真实浏览器覆盖普通用户创建组织、只读成员菜单、
直接 URL/API 越权、用户组授权与撤销、定向邀请创建、匿名预览、登录回跳、明确加入、
已有成员不改角色、邀请撤销与名额竞争、对象上传下载、R2 配置、Worker 和桶的跨页搜索与详情刷新，以及 CLI 的浏览器
授权、设备码、取消和失效流程；不使用浏览器 API mock。Wrangler 发布与实际
workerd 构建发布仍由上述完整 kind 验收覆盖。

需要使用独立测试实例时，可在上述命令前设置 `KRUN_TEST_POSTGRES_URL="$TEST_DATABASE_URL"`；
它仅覆盖测试工具的数据库连接，不写主配置，测试仍创建并校验隔离 schema。

每次运行的结果、日志和截图保存在 gitignored 的 `.data/`、`test-results/` 或
`evidence/`，不把带日期的验收快照作为接口或部署文档。

## Cloudflare 上游兼容性检查

[面向开发者的兼容性差异清单](../user-docs/src/content/docs/guides/cloudflare-compatibility-gaps.md) 列出全部已知差异和未执行用例。更新快照、基线或排除项时，同步更新清单中的版本链接、统计表、用例编号与迁移建议。`cf-compat` 会对照当次报告核验版本、各组件计数、合计和两类编号。

CI 的 `cf-compat` 作业在分支推送或 MR 流水线中独立运行。用例固定在 [Cloudflare workers-sdk 的 caea5dc4a70d](https://github.com/cloudflare/workers-sdk/tree/caea5dc4a70d190546f15e0365df70dbe43340b2)，不需要 Cloudflare 账号、生产凭据或 Docker。这个检查衡量选定的上游行为，不能推算整个 Cloudflare 平台的兼容率。

在 Linux 或 macOS 的 x64、arm64 环境准备 Node.js 24（建议 24.22.0 以上）、npm、Bash 和 Python 3。在仓库根目录执行下面的命令。第一次运行从 GitHub Releases 下载 MinIO，缓存到 `.data/cf-compat/`，每次启动前校验 SHA-256。使用本地回环地址、随机凭据和临时目录，结束时删除测试数据。

```sh
npm ci
bash scripts/ci/check.sh cf-compat
cat test-results/cf-compat/summary.md
node -e 'for (const r of require("./test-results/cf-compat/report.json").results) if (r.status !== "pass") console.log(r.id, r.status, r.title, r.difference ?? r.excluded)'
```

[基线](../tests/cf-compat/baseline.json)从首次引入的 50 条差异收敛至 10 条。256 条执行用例中，246 条通过，另有 16 条未执行。一次用例包含多个断言时，报告只记录首次失败，后续断言可能尚未执行。重复输入保留上游计数。

| 来源 | 执行 / 上游条目 | 基线通过 | 基线差异及代表行为 |
|---|---:|---:|---|
| [Assets 路径和编码](https://github.com/cloudflare/workers-sdk/tree/caea5dc4a70d190546f15e0365df70dbe43340b2/fixtures/workers-shared-asset-config) | 196 / 196 | 196 | 规范化编码路径，保留查询参数。 |
| [R2](https://github.com/cloudflare/workers-sdk/blob/caea5dc4a70d190546f15e0365df70dbe43340b2/packages/miniflare/test/plugins/r2/index.spec.ts) | 42 / 53 | 32 | 10 条，详见下表。`r2/815` 已保留 MinIO 列表返回的毫秒。 |
| [Cache](https://github.com/cloudflare/workers-sdk/blob/caea5dc4a70d190546f15e0365df70dbe43340b2/packages/miniflare/test/plugins/cache/index.spec.ts) | 18 / 23 | 18 | 命中响应头、自定义键、日期校验和多段 Range 均通过。 |

### R2 保留差异

| 用例 ID | 判定 | 原因与处理 |
|---|---|---|
| `r2/116`、`192`、`372` | 后端时间精度 | 新 PUT 的版本格式已对齐，下一条失败断言要求上传时间不早于毫秒级起点。HEAD、GET、PUT 保留后端 Last-Modified 的秒级时间。区分同秒内的版本请使用 version。 |
| `r2/502` | 条件写保护 | 当前仅开放单个 If-Match 或 If-None-Match `*`。已测 TOS 和 MinIO 可处理具体 If-None-Match，但通用 S3 接口不保证支持。两者都可能忽略写入日期条件，先读后写有并发覆盖风险。 |
| `r2/545`、`1165` | 存储预算 | 普通和分片写入共用 1800 个 Base64 字符的元数据头，无法存下用例要求的 8192 字节自定义字段。扩容需要兼容现有对象格式和原生读取端。 |
| `r2/743` | 游标校验 | 无效游标报错，避免把失效、篡改或范围不匹配当成正常末页。保留签名和作用域检查。 |
| `r2/806` | 物理键长度 | 用例在写入 1024 字节的逻辑键时已失败。租户与桶隔离前缀占用同一物理键预算，需缩短逻辑键。 |
| `r2/1029` | 键空间约束 | 空键指向桶前缀本身，平台统一要求非空对象键。 |
| `r2/1181` | 后端分片语义 | MinIO 对同内容重复上传可能返回相同 ETag。续传和完成操作依赖真实分片 ETag，调用方不能把它当作每次上传唯一的 ID。 |

### 测试边界

- Assets 按上游 `html-handling.test.ts` 的判定方式调用 krun 的 `assetDecision`，检查文件、推导的最终状态、URL 和是否发生跳转。无应用回退时未命中记为 404。检查不经过网关和文件传输。
- R2 使用 krun 的 `createR2Bucket` 和真实签名逻辑读写专用 MinIO 桶。每条用例分配独立的物理前缀。Cache 通过 `createCacheStorage` 和 `cacheRequest` 运行，按用例隔离命名空间，模拟上游时钟。两者都在 Node 中运行，用仓库已有的 Playwright expect 执行上游断言。
- [适配器](../tests/cf-compat/upstream.mjs)保留上游原文件和行号，替换测试初始化，去掉 5 个混合用例中的内部 SQL、Blob 回收检查。R2 另有 11 条、Cache 另有 5 条依赖 Miniflare 专用实例、代理、内部存储、50 字节分片或管理接口。报告逐条标为 `excluded`，不计入执行或通过。此检查不访问线上 Cloudflare。
- 以上数字仅覆盖固定快照。实际支持范围参见[对象存储](../user-docs/src/content/docs/guides/component-object-storage.md)和[运行时契约](workers-r2.md)。

### 阅读和维护结果

CI 作业日志和 `cf-compat` 产物包含汇总，产物中的 `report.json` 保留逐条结果，保存 30 天。Assets ID 为数据组、HTML 模式、组内从零开始的索引，R2 和 Cache ID 为组件和上游测试起始行。断言失败行可在对应的 `upstream/*.spec.ts` 中查找。

- `known` 表示输入和已记录差异匹配。通过的用例出现差异，或同一用例的实际结果、失败位置、错误类别或消息发生变化，均标为 `changed`，CI 退出非零。比较时去掉堆栈及颜色，并将版本字段中的 UUID 归一化。R2 用例避开整秒切换点启动，保留真实时钟。只有实际时间恰好等于起点向下取整到秒的时间差异才统一记录，跨秒偏差仍触发失败。先检查报告的 `previous` 和 `difference`，逐项确认变化。
- `fixed` 表示已知差异消失，计入通过。确认修复后在同一变更删除对应基线项并复跑，防止日后回退时仍被豁免。运行器不自动覆盖基线。
- `MinIO checksum mismatch` 表示二进制与固定摘要不同。移走提示路径中的缓存文件并重新执行检查。`Unexpected upstream input` 表示用例摘要改变，请核对本地快照与固定提交。启动失败、摘要或用例数量不符、基线用例缺失都导致检查失败。
- 升级时从目标提交的 `fixtures/workers-shared-asset-config/test-cases/` 和 `packages/miniflare/test/plugins/{r2,cache}/index.spec.ts` 同步到 [upstream](../tests/cf-compat/upstream/)，后两份分别命名为 `r2.spec.ts`、`cache.spec.ts`。保留许可证，评审源码和上游判定逻辑，更新适配器的提交、摘要、行号及用例总数，再逐条评审基线变化。CI 只执行仓库内固定快照。

## Workers bindings 兼容测试

`bash scripts/ci/check.sh workers` 验证具名服务入口的构建清单、运行时分发、保留名拦截与缺失导出。`go test ./internal/workers -run Preflight` 覆盖默认入口、具名入口和旧清单。浏览器回归见 `tests/ui/worker-versions.spec.mjs`。

`bash scripts/ci/docker-smoke.sh runtime` 会比对镜像实际引擎与清单解析器的日期上限。x64 和自定义引擎还必须返回正值的逐版本 CPU 与 V8 内存指标。标准 arm64 引擎没有这两项扩展，仍执行真实 supervisor、WebSocket、存储和 Access 测试。


Wrangler 端到端用例使用仓库固定的 Wrangler 4.173.1，将 Worker 发布到 krun。下表按 binding 列出用例覆盖的行为和复现入口。

| Binding 或 API | 测试覆盖 | 测试与环境 |
| --- | --- | --- |
| 环境变量（`plain_text`、`json`） | 部署后读取字符串、嵌套 JSON 和 `null`。`--keep-vars` 保留省略的变量，同名新值覆盖。普通上传替换旧变量。 | [Wrangler kind E2E](../deploy/workers-kind/cloudflare.e2e.mjs) · [控制面测试](../internal/control/cloudflare_bindings_test.go) |
| Secret（`secret_text`） | `secret put` 后运行中的 Worker 读取新值，`secret list` 隐藏值。生产、Previews Base 和 Preview 的 Secret 隔离。存在未部署的新版本时拒绝普通 Secret 修改。 | [Wrangler kind E2E](../deploy/workers-kind/cloudflare.e2e.mjs) |
| 版本元数据（`version_metadata`） | 部署后读取 `id`、`tag` 和 `timestamp`，只上传版本时生产流量保持在旧版本。控制面拒绝重复 binding 名称和多个版本元数据 binding。 | [Wrangler kind E2E](../deploy/workers-kind/cloudflare.e2e.mjs) · [控制面测试](../internal/control/cloudflare_bindings_test.go) |
| 静态资产（`assets`） | `env.ASSETS.fetch()`、纯静态 Worker、SPA 回退、挂载路径、编码规范化、重定向和响应头规则。回滚恢复旧版本的资产规则。 | [Wrangler kind E2E](../deploy/workers-kind/cloudflare.e2e.mjs) · [运行时资产测试](../workers/runtime/test/assets.test.mjs) |
| R2（`r2_bucket`） | 控制面解析桶名、隔离组织并冻结版本绑定。运行时覆盖对象读写、Range 流转存的长度、批量删除 1000 个 key 的边界、带毫秒的日期条件按秒读取、组合条件、带 `startAfter` 续页、列表时间精度、条件写入保护、元数据和分片续传。真实 TOS 上还覆盖五个固定 commit 的开源 Worker 项目。 | [控制面测试](../internal/control/workers_buckets_test.go) · [R2 API 契约测试](../workers/runtime/test/r2-contract.test.mjs) · [workerd 流转存](../workers/runtime/test/r2-workerd-smoke.mjs) · [分片测试](../workers/runtime/test/multipart.test.mjs) · [TOS 与开源项目验收](workers-r2.md#运行与验证) |
| Hyperdrive（`hyperdrive`） | 原版 Wrangler 创建、列出、读取、更新和删除配置，创建时写入项目 binding。[原生 CLI 集成测试](../internal/control/cli_hyperdrive_test.go)覆盖环境、预览默认配置和快照中的绑定替换、继承与清空。控制面验证组织隔离、版本绑定、直连连接串、密码轮换、凭据读取权限和配置删除后的拒绝行为。 | [PostgreSQL 集成测试](../internal/control/hyperdrive_postgres_test.go) |
| 版本灰度 | krun CLI 和原版 Wrangler 验证双版本比例、0% 候选定向验证、调权、发布历史和回滚。真实 Gateway 验证两个分桶 Header 的等价性与优先级、旧资产访问、环境级保留窗口覆盖、缓存隔离和鉴权绕过。 | [krun CLI kind E2E](../deploy/workers-kind/cli.e2e.mjs) · [Wrangler kind E2E](../deploy/workers-kind/cloudflare.e2e.mjs) |
| 服务绑定（`service`） | 同池及跨池的固定版本与跟随发布、并行调用、HTTP 请求透传、分桶键传递、授权撤销与目标删除。 | [Wrangler kind E2E](../deploy/workers-kind/cloudflare.e2e.mjs) · [运行时传输测试](../workers/runtime/test/service.test.mjs) |
| Cache API（`caches`） | 运行时覆盖 `put`、`match`、`delete`、缓存策略、`cf.cacheKey`、`Vary`、条件和多段 Range 请求，以及不同组织和命名缓存之间的隔离。 | [运行时缓存测试](../workers/runtime/test/cache.test.mjs) |

[构建预检](../internal/workers/preflight_test.go)覆盖已匹配、缺失、暂不支持、人工核对和旧清单。[原版 Wrangler 产物](../workers/runtime/test/wrangler-artifact-smoke.mjs)验证同一 Worker 的 RPC、具名 HTTP 入口和 WebSocket 空闲回显。kind 测试通过实际 Gateway 检查握手、回显与关闭，需先安装 runtime 依赖。运行时套件还验证导航日期与开关、重定向的日期边界和显式启用。

[脚本设置](../internal/control/cloudflare_test.go)检查 PATCH、读回和拒绝不支持的设置。[单对象操作](../internal/control/cloudflare_objects_test.go)用签名存储替身验证对象授权、流式上传及原版 Wrangler 往返。Hyperdrive 覆盖 [MySQL 默认端口](../internal/cli/hyperdrive_test.go)和[控制台创建](../tests/ui/navigation.spec.mjs)，实际数据库连通性仍取决于运行池出网与源库证书。

补充回归覆盖版本地址未部署时的 Hyperdrive、R2 和服务调用权限，路由过期、跨池及禁用拒绝，以及未声明服务绑定的上传保留原授权。见 [Hyperdrive](../internal/control/hyperdrive_postgres_test.go)、[运行时授权](../internal/storage/worker_storage_test.go) 和 [Wrangler 上传](../internal/control/cloudflare_bindings_test.go)。[真实 workerd 测试](../workers/runtime/test/wrangler-artifact-smoke.mjs)在同一实例上模拟首次获取 Hyperdrive 连接信息返回 404，断言请求先返回 503，依赖恢复后同版本重试返回 200。

Wrangler 部署用例按上方[端到端步骤](#端到端与-ui)运行。运行时用例使用 `npm ci --prefix workers/runtime` 安装依赖，再执行 `npm test --prefix workers/runtime`。Hyperdrive 集成测试需要专用 PostgreSQL 测试库，原版 Wrangler 用例还需要 `npm ci --prefix workers/builder`。

## 已覆盖的行为

| 范围 | 验证内容 |
| --- | --- |
| 认证 | 开发登录、OAuth2 授权码与 PKCE、OIDC 签名及 issuer / audience / nonce / expiry 校验、Session 与 CSRF、受信任跳转 |
| 来源隔离 | 身份来源命名空间不可替换；相同邮箱不自动合并不同来源身份；禁用来源后现有凭据失效 |
| 邮箱登录 | SMTP 协议、中文与英文邮件、验证码过期、错误次数、单次消费、浏览器绑定、发送限流、数据库重启与并发消费 |
| 组织邀请 | 用户 ID / 已验证邮箱定向、人数上限、管理员角色拒绝、会话/CSRF、来源和创建者撤权、并发创建/接受/撤销、重复/跨链接竞争、事务回滚、游标分页、到期与孤儿清理；见[组织邀请](org-invitation-links.md) |
| 授权 | 管理员 / 成员 / 只读三种组织角色、用户组、来源白名单、Cedar allow / deny、权限撤销及时生效；成员可开发和发布，不能管理组织与成员 |
| API Key | 用户权限与 Key 范围取交集、普通用户通配符、跨组织隔离、永久有效与到期 / 撤销、可视化权限选择 |
| CLI | 浏览器确认、确认码与凭据隔离、组织及资源操作、英文输出、YAML profile / 输入 |
| 审计 | 最近 7 天保留、后台清理、稳定游标分页、排序、每页权限检查、非法与跨范围游标拒绝 |
| 配置 | YAML 严格解析、未知字段与重复键拒绝、字符串环境变量引用、禁用来源校验、统一示例加载 |
| 存储 | PostgreSQL 持久化、并发 bootstrap、事务回滚、授权与审计同事务提交 |
| 国际化 | 前端中文默认与英文切换、语言持久化、翻译键及占位符完整性、后端错误语言 |
| 部署 | 合并静态部署、API-only 路由、独立静态前端通过代理完成登录 / 读取身份 / 退出 |

## 验证边界

OIDC 使用受控服务与真实签名 JWT 测试，接入实际身份提供商仍需验证其应用设置与端点。邮箱登录通过隔离 SMTP 服务验收，真实邮件投递需配置可用 SMTP 并联调。PostgreSQL 使用关系行存储；百万站点元数据验证和配置应用微基准见 [规模边界与验证](performance-scaling.md)，它们不代表生产高并发容量结论。

## Krun Access

测试使用独立 PostgreSQL 18 数据库，通过 `KRUN_TEST_POSTGRES_URL` 指定连接串。先执行本文开头的依赖安装和构建步骤。浏览器测试需要 OpenSSL 和 Chromium。以下命令在仓库根目录执行。

```sh
: "${KRUN_TEST_POSTGRES_URL:?请指定独立的 PostgreSQL 18 测试库}"
go test -race -count=1 -v ./internal/access ./internal/config ./internal/cli ./internal/control ./internal/storage -run 'Access|Migration'
npx playwright install chromium
go test -tags accessbrowser -count=1 -v ./internal/control -run '^TestAccessApprovalBrowser$'
bash tests/ui/run-worker-access.sh
```

`TestAccessApprovalBrowser` 应输出 `PASS`。它启动本地 HTTPS 认证中心和测试身份源，通过 Playwright 让浏览器在首次登录和复用会话时分别提交原生授权表单，验证来源、回调及查询参数保护。仅用 HTTP 客户端手填 `Origin` 无法发现浏览器受响应头影响而发送 `null` 的问题。CI 使用预装的 Chrome，本地也可设置 `export KRUN_TEST_BROWSER_CHANNEL=chrome` 使用已安装的 Chrome。

控制台浏览器用例会建立独立 schema，启动同源控制台并用真实 CLI 管理环境策略和 Service Token。预期 Playwright 输出 `1 passed`。测试不依赖公司身份源。

Docker Desktop 或 OrbStack 需支持容器通过 `host.docker.internal` 访问宿主机。使用当前目录的 Runtime 镜像联调 Go、Rust 和 workerd。测试替代 Kubernetes 节点发现和上游 OIDC 服务，实际完成浏览器回跳、PKCE、入口凭据验证、业务断言签发及机器凭据撤销。

```sh
docker build -t krun-worker-runtime:test workers/runtime
go test -race -tags accessintegration -count=1 -v ./internal/control -run '^TestAccessSupervisor$'
docker run --rm --cpus 4 --memory 8g --read-only --tmpfs /tmp:rw,mode=1777 \
  --mount "type=bind,source=$PWD/workers/runtime/test,target=/app/test,readonly" \
  --mount "type=bind,source=$PWD/workers/runtime/node_modules/ws,target=/app/node_modules/ws,readonly" \
  --env KRUN_TEST_SUPERVISOR=/usr/local/bin/krun-runtime-supervisor \
  krun-worker-runtime:test node /app/test/r2-workerd-smoke.mjs --access
```

检查输出包含 `PASS: TestAccessSupervisor`、`KRUN ACCESS` 和 `SERVING SUPERVISOR SMOKE PASSED`。容器用例检查公开路径、静态直链、保留头清理、断连后的本地请求以及策略变更后的拒绝行为。控制面和上游身份源在该容器用例中使用本地测试实现。
