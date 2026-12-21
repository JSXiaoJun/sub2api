# OpenAI API Key 出站插件（首个事件计时）：站点适配与维护

本文记录把 AM1 的 `inventory.openai.stream-timing`（0.1.4-am1.1）API Key 适配包接入本仓库
Sub2API 0.2.31 的改动、部署方式、验证结果、已知限制和回退步骤。

## 1. 适用对象

| 项目 | 值 |
| --- | --- |
| 宿主基线 | Sub2API `0.2.31`（`backend/cmd/server/VERSION`；由本地改造分支 + 上游 v0.2.31 合并而来） |
| 宿主改造分支 | `main`（历史：`feat/bluegreen-deploy` 为 0.2.21 基线，`feat/plugin-apikey-0.2.20` 为 0.2.20 基线） |
| 插件 ID / 版本 | `inventory.openai.stream-timing` / `0.1.4-am1.1`（派生 API Key-only 包） |
| 能力 | `openai.apikey.outbound_transport.v1`，平台 `openai`，账号类型 `apikey` |
| 账号范围 | **仅 OpenAI → API Key 上游账号**；OAuth 账号不使用此绑定 |
| 账号分组范围 | 可配置为全部分组，或只对选中账号分组下的 API Key 账号生效；按**被调度账号所属账号分组**判断，不按请求所属订阅分组 |
| 接口范围 | 原生 `POST /v1/responses` 且真实请求体 `stream:true` |
| 管理入口 | 后台 `/admin/plugins`（API：`/api/v1/admin/plugins`） |
| 默认状态 | 安装后 `disabled`，配置 `{"mode":"off"}` |

不接管的路径：非流式 Responses、`/v1/chat/completions`、`/v1/embeddings`、
`/v1/images/*`、`/v1/responses/compact`、`/v1/responses/input_tokens`、原生上游 WebSocket。
Sub2API 会把部分接口转换为 `/responses` 流式请求（Chat Completions 桥接、Anthropic Messages
桥接、图像生成内部调用、WebSocket→HTTP 桥接）。本实现只给**原生 `/v1/responses` 入口**生成
的出站请求打标，转换型桥接保持原路径，避免改变这些接口的首字、重试和错误语义。

## 2. 宿主改动（最小增量）

改动都在 `backend/internal/service` 与插件管理页面：

1. `plugin_manifest.go`：新增 `openai.apikey.outbound_transport.v1` 常量与
   `validOpenAIOutboundCapability`。每个能力只授予一个账号类型；API Key 能力**不**授予
   账号目录（不暴露账号凭据或账号枚举）。
2. `plugin_manager.go`：路由快照拆成 OAuth 和 API Key 两个灰度比例；`RoundTripOpenAIOutbound`
   按账号类型分发，`RoundTripOpenAIOAuth` 保留原 OAuth 语义；`bindingRollout` 缺省值由
   `100` 改为 `0`（缺少绑定不得当作全量路由）；数据库不可读时沿用最后一次显式 API Key 范围。
3. `openai_plugin_transport.go`：私有 context 标记记录「真实请求体是否 `stream:true`」，
   不读取/缓冲/消费请求体；第 4 点的两个真实出站请求构造器打标；API Key 出站前补做
   解析 IP 校验（与原生 API Key 路径一致）。
4. `openai_gateway_forward.go` / `openai_gateway_passthrough.go`：在请求构造完成处打标。
5. `account_test_service.go`：OpenAI Responses 账号测试与真实转发走同一插件路径。
6. 前端 `PluginsView.vue` + 中英文案：灰度显示不再只按 OAuth 绑定取值，文案改为
   OAuth/API Key 两类绑定。
7. 账号分组范围：迁移 `251_plugin_binding_group_scope.sql` 为
   `sub2api_plugin_bindings` 增加 `all_groups` / `group_ids`；`plugin_manager.go`
   在路由快照中携带分组范围，`RoundTripOpenAIOutbound` / `ShouldRouteOpenAIOAuth`
   在灰度命中后再按账号分组过滤；`PUT /admin/plugins/{id}/scope` 支持在线调整，
   不重启插件进程。

与 AM1 参考补丁 `host-reference/host-apikey-AM1-reference.patch` 的差异只有一处：
参考补丁在请求构造器无条件打标，因而 Chat Completions→Responses 桥接也会进入插件；本实现
增加「下游入口必须是原生 `/v1/responses`」的门槛（`TestAPIKeyPluginActualRequestBuildersMarkOnlyNativeResponses`）。
路由判断本身仍只看上游 `POST .../responses` + 私有标记，不看客户端可伪造的请求头。

## 3. 安装与启用

### 3.1 先决条件

- 宿主必须是包含本分支改动的构建（未改动的 0.2.31 只支持 OAuth 能力，上传候选包会显示
  「不支持的出站能力」）。这一步需要重新构建并重启主应用。
- 以 Docker 部署为例：数据卷 `sub2api_data` 挂载到 `/app/data`，配置为
  `/app/data/config.yaml`，插件目录默认 `/app/data/plugins`。
- 保留当前镜像/二进制、`config.yaml`、数据库备份快照。

### 3.2 信任发布者

把下面条目**合并**进现有 `config.yaml` 的 `plugins` 段（不要整段覆盖，保留已有发布者）：

```yaml
plugins:
  allow_unsigned: false
  trusted_publishers:
    sub2api-apikey-stream-timing-20261104: "8OXAxfSk8ehTCW1MKx7l+tivxna6CL3Q4+Sdv565tMA="
```

新增信任公钥和新增宿主代码都需要重启主应用才能生效。

### 3.3 上传

1. 管理员登录 `/admin/plugins`，上传
   `stream-timing-0.1.4-am1.1-apikey-0.2.31.s2plugin`（不是外层 ZIP）。0.2.30 及更早的包
   声明的是旧宿主范围，在新宿主上会显示「不兼容」，不要为了上传去改宿主版本串。
2. 确认：签名「已验证」、兼容「当前版本已测试」、状态「已停用」、只有一条
   API Key 绑定且为关闭。
3. 保存配置 `{"mode":"off"}`，执行「测试」（本地配置校验，不访问上游）。

### 3.4 启用（需要管理员明确决定）

启用接口会打开该插件**已声明的全部绑定**。派生包只声明 API Key，因此启用只会打开
API Key 绑定；仍然要在启用后读回确认 OAuth 绑定不存在、API Key 绑定已开启。

- 灰度按账号 ID 哈希分桶，`rollout_percent=30` 表示稳定命中的是一部分账号，不是「每 100 个
  请求随机放行 30 个」。
- 建议顺序：`mode=off` 全量绑定 → 低比例账号 `mode=hint` → 观察账单与错误率 → 再调整。

### 3.5 按账号分组收窄（可选，推荐）

插件页每个插件卡片提供「生效账号分组」：

- **全部分组**（默认）：保持旧行为，所有匹配的 OpenAI API Key 账号都按灰度命中。
- **指定分组**：只对绑定到选中账号分组的账号启用；未选中分组下的账号直接走宿主原生路径。
  选中列表为空时拒绝启用/保存，必须显式选择分组或切回全部分组。

判定依据是**被调度账号所属的账号分组**（`accounts` ↔ `groups`），不是请求所属的订阅分组。
因此同一个账号如果同时服务多个订阅分组，只要它属于选中账号分组，经过该账号的请求都会走插件。
如果希望按订阅分组隔离，请把目标账号单独绑定到一个专用账号分组，再只选中该分组。

启用后调整分组或灰度不需要重启插件进程，也不需要先停用：

```http
PUT /api/v1/admin/plugins/{id}/scope
Content-Type: application/json

{"rollout_percent":100,"all_groups":false,"group_ids":[12,18]}
```

该接口与启用/停用一样受管理员二次验证保护。数据库是跨实例权威状态，其他实例会在
约 1 秒内通过 reconcile 应用新范围；已进入的请求继续使用进入时的路由快照。

## 4. 配置

| 字段 | 含义 |
| --- | --- |
| `mode` | `off` 不改写流；`hint` 等待后补一个空提示；`delay` 增加延迟 |
| `hint_after_ms` | 固定等待阈值（`mode=hint`） |
| `hint_wait_mode` / `hint_min_ms` / `hint_max_ms` | 随机等待区间 |
| `retry_max_attempts` | 插件内部额外重试次数（默认 2，0 关闭），同账号、输出前、受时间/体积/并发约束 |
| `response_header_timeout_seconds` 等 | 出站 HTTP 客户端参数 |

插件配置由插件自身校验并规范化，宿主保存密文。

注意：`mode` 等字段属于插件自身配置；「生效账号分组」属于宿主绑定
（`sub2api_plugin_bindings.all_groups` / `group_ids`），不会传给插件进程，也不会被
插件配置校验覆盖。

## 5. 验证（隔离环境，未接真实流量）

命令与结果见交付目录 `verification/验证报告.md`。摘要：

- 宿主 `go build ./...`、`go vet`、`go test ./...` 通过（0.2.31 合并后复跑；`go test ./...`
  的唯一失败是 `internal/repository` 的 `TestPgDumper*`，原因见下面第 1 条）。
- 0.2.31 合并后按更新后的清单**重新交叉编译并签名出包**，真实插件进程用例
  （`go test ./internal/service -run TestAPIKeyPlugin`）13/13 通过；`runtimes/*` 与 `ui/*`
  与 0.2.30 包逐字节一致（插件源码未变）。
- 唯一与插件无关的既有失败：Windows 未安装 POSIX `sh` 时 `internal/repository` 的
  `TestPgDumper*` 无法启动 `pg_dump`（`exec: "sh": executable file not found in %PATH%`）。
- 新增测试覆盖：路由边界、私有标记不可伪造、公网 IP 限制、真实进程流、`mode=off`
  逐字节透传、非流式、错误、取消、重试、数据库不可读时范围不变，以及账号分组范围的
  规范化、旧数据默认全部分组、账号命中/跳过与在线更新。
- 真实插件进程 + 本地模拟上游：提示平均在 ~100ms 到达，真实首 token 在 ~400ms；提示为
  `event: sub2api.timing` 空 delta，真实文本和完成事件 `usage` 原样保留。
- 取消在 3 秒内传递到上游。
- 已知缺陷已固化断言：提示发出后上游 503 JSON 带 `usage` 时，交付流里**看不到**该 usage；
  未提示的 503 则逐字节保留。

## 6. 已知限制（必须按此解释）

1. 空提示 ≠ 模型文字提前。它提前提交了 HTTP 200/SSE 首事件，只影响采用 semantic 首事件的
   计时；真实文字、推理和工具结果仍需等上游。部分客户端（含 Chat 桥接）会忽略该事件。
2. 不只是显示差异：提示后上游失败会变成流内失败，依赖「首字」的调度/评分可能受影响。
3. 插件自带有限重试（默认最多额外 2 次、同账号、输出前）。实测重试会在成功后继续只发一次
   提示，但重试本身会增加上游请求次数。
4. 已复现缺陷：提示后晚到 HTTP 错误（例如 503 JSON + `usage`）会丢失该 usage。成功流的
   usage 与账单一致，不能据此推断所有失败路径计费正确。
5. `mode=off` 仍然走插件传输路径（插件进程在链路上），只是不改写流；要让新请求退出插件
   路径必须「停用插件」。
6. 停用会排空最多约 10 秒，超时长请求可能被断开；已进入的请求继续使用进入时的配置。
7. 插件只支持 Linux amd64 / Windows amd64 二进制；其他架构需要自行重编译。
8. 「指定分组」按被调度账号所属账号分组过滤；账号未绑定任何分组，或绑定分组都不在选中
   列表时，该账号的请求不会走插件。新增账号后如果忘记绑定目标分组，会表现为插件对该账号
   不生效，但不会报错。

## 7. 回退

按影响从小到大：

1. **停用插件**：`/admin/plugins` → 停用；或
   `POST /api/v1/admin/plugins/{id}/disable`。读回所有绑定 `enabled=false`，`GET /status`
   显示未运行。新请求立即回到原生路径。
2. **配置回退**：`PUT /api/v1/admin/plugins/{id}/config`，正文 `{"mode":"off"}`。
   注意这只停止流改写，不退出插件传输路径。
3. **卸载插件**：停用后 `DELETE /api/v1/admin/plugins/{id}`，再移除 `config.yaml` 中的
   信任公钥条目（可选，保留不影响停用状态）。
4. **回退宿主**：换回改造前的镜像/二进制与 `config.yaml`，重启主应用。**不要用旧数据库
   备份覆盖新账务数据。** 回退后复查：正常转发、余额查询、新使用记录、插件状态。

## 8. 维护：重新出包

`source/` 是原插件源码。派生包只改清单、重新签名。从 0.2.28 起改为**从源码重新交叉编译**
两个运行时（不再复用旧包内二进制），打包脚本会把「linux 必须是 ELF、windows 必须是 PE」
作为硬性校验：

```sh
# 0) 重编译（工作目录 <plugin-dir>/source，入口 ../pkgroot-fixed/runtimes/）
GOOS=linux   GOARCH=amd64 CGO_ENABLED=0 go build -o ../pkgroot-fixed/runtimes/linux-amd64/stream-timing     ./cmd/stream-timing
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -o ../pkgroot-fixed/runtimes/windows-amd64/stream-timing.exe ./cmd/stream-timing

# 1) 清单只保留 API Key 能力，并声明真实验证过的宿主版本
# 2) 打包 + 签名 + 自校验（替代旧 packager 的 -verify 流程）
cd <plugin-dir>
python build_package.py --host-version 0.2.31
```

- `-out` 相对 `-root` 解析（packager 会先 `chdir` 到包根），所以写 `dist/<name>.s2plugin`；
  `-key` 用绝对路径最稳。仓库里没有 `tools/verify-package.go`，校验统一用上面的 `-verify`。
- 版本号保持 `0.1.4-am1.1`（插件进程 `GetInfo` 上报该版本，清单必须一致）；派生包用
  SHA256 区分。
- 同 ID 插件升级会保留已配置的账号分组范围（`all_groups` / `group_ids`），但灰度比例
  重置为 100；升级后需要重新启用并确认范围。
- 若将来升级宿主版本：先改 `requires.sub2api` / `recommended_sub2api_version` /
  `tested_sub2api_versions`，重新签名，在隔离环境重跑第 5 节全部用例，再部署。
  `plugin_apikey_integration_test.go` 的宿主版本从 `backend/cmd/server/VERSION` 读取，
  清单范围必须覆盖该文件声明的版本，否则用例会停在「incompatible」。
- 不要为通过兼容检查而伪造 `VERSION`、关闭签名校验或跳过登录/二次验证。
- 构建版本串由 `backend/scripts/resolve-version.sh` 决定：`VERSION` 构建参数 > 精确
  git tag（`v*` 或数字开头）> `cmd/server/VERSION`。**不要给分支打
  `0.2.31-apikey-plugin` 这类后缀 tag**——它会被当成预发布版本串，`>=0.2.31` 判定失败，
  插件页显示不兼容；确实要用镜像 tag 区分分支时，构建时显式传 `VERSION=0.2.31`。

### 8.1 0.2.31 出包记录

| 项 | 值 |
| --- | --- |
| 宿主 | 0.2.31（`backend/cmd/server/VERSION`；上游 v0.2.31 + 本地插件/蓝绿改动） |
| 插件包 | `stream-timing-0.1.4-am1.1-apikey-0.2.31.s2plugin` |
| 包 SHA256 | `46938c4b468d2511642548e9db509be1e999433715d9fc46fc0503e872f2efd0` |
| 清单范围 | `>=0.2.31 <0.2.32`，`tested_sub2api_versions: ["0.2.31"]` |
| 变更 | 只改清单与签名；`runtimes/*`、`ui/*` 与 0.2.30 包逐字节一致（插件源码未变） |
| 合并冲突 | `cmd/server/wire.go`、`cmd/server/wire_gen.go`、`internal/service/wire.go`：采纳上游进程级蓝绿生命周期（`provideAppLifecycle` / `provideCleanupFromLifecycle`），保留本地 `ConcurrencyService` 参数与 `Stop(ctx)` 清理步骤（放在 `requestSupportSteps`，排空后才停止心跳/注销进程槽位），并重新 `go generate ./cmd/server` 生成 wire |

历史包（仅对应各自宿主版本）：0.2.30 为 `1136271d…f216f2`，0.2.29 为 `ecfd0627…36aa6f`，
0.2.28 为 `5d4ad1f5…7432e`，0.2.26 为 `dac1218d…78ca1`（修复版，linux 为真 ELF），
0.2.23 为 `6f131969…45ef9`，0.2.22 为 `cd625569…a7a4c`，0.2.21 为 `67422e32…39725`，
0.2.20 为 `1560b94c…03281`，0.2.19 为 `cfd31361…b683`。

## 9. 相关测试

```sh
# 宿主（含真实插件进程集成测试）
SUB2API_TEST_APIKEY_PLUGIN_PACKAGE=<pkg> \
SUB2API_TEST_APIKEY_PLUGIN_KEY_ID=sub2api-apikey-stream-timing-20261104 \
SUB2API_TEST_APIKEY_PLUGIN_PUBLIC_KEY=<base64> \
go test ./internal/service -run TestAPIKeyPlugin -count=1

# 账号分组范围（规范化、旧数据默认全部分组、路由命中/跳过）
go test ./internal/service -run 'TestPluginGroupScope|TestBindingGroupScope|TestPluginScopeUpdate' -count=1

# 与宿主无关的插件自身回归（原始 OAuth 夹具）
cd source && go test ./internal/timing -count=1
# API Key 夹具（临时 overlay，不改源码）
python tools/test-apikey.py
```
