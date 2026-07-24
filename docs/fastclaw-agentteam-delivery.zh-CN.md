# FastClaw 轻量 AgentTeam 交付说明与使用演示

> 文档状态：已完成开发、测试、独立复审和运行环境部署
> 更新时间：2026-07-23
> 代码分支：`feat/light-agent-team`
> 运行地址：`http://127.0.0.1:8003`
> 当前版本镜像：`sha256:52a412cbe335242c7770941a5962c16ff83007a0ef9f959da5cdec56a2987170`

---

## 1. 项目概述

本次交付在现有 FastClaw runtime 内增加了一套轻量化 AgentTeam 能力，使用户可以把已有 FastClaw Agent 组合为一个由 Manager 统一协调、1–8 个 Workers 执行专项工作的团队。

本方案不复制完整 AgentTeams 基础设施，不引入新的 Agent runtime、AgentTeams Controller、Kubernetes CRD、Matrix 编排、MinIO、Higress 或独立 Worker 容器。FastClaw 仍是唯一的 Agent 执行、会话、工具调用和协作编排内核。

用户可以直接在 FastClaw 原生 Web 中：

1. 创建 Team；
2. 选择一个 Manager；
3. 选择 1–8 个 Workers；
4. 在 Team Room 中向 Manager 提交任务；
5. 查看 Worker 开始、完成或失败状态；
6. 获取 Manager 汇总后的最终结果；
7. 在必要时点击 Stop 终止整个协作过程。

### 1.1 核心价值

- **轻量**：所有成员复用现有 FastClaw Agent，不增加新控制面。
- **受控**：Manager 只能调用当前 Team 白名单中的 Worker。
- **可见**：用户能够看到 Manager 输出和 Worker 生命周期事件。
- **可停止**：浏览器 Stop、刷新或断开连接会取消 Manager 及其派生 Worker。
- **隔离**：Team、Agent、Session 和 API key 均按用户所有权校验。
- **可回滚**：当前运行容器和上一版本镜像均已保留。

---

## 2. 已交付范围

### 2.1 Team 管理

支持以下操作：

- 创建 Team；
- 查看 Team 列表；
- 查看单个 Team；
- 更新 Team；
- 删除 Team；
- 为 Team 设置一个 Manager；
- 为 Team 设置 1–8 个 Workers；
- 设置单轮最大委派次数，默认 8，允许范围 1–16。

### 2.2 Manager → Worker 协作

Manager 可以使用受控工具：

```text
spawn_subagent(agentId, task)
```

服务端不会信任模型或浏览器自行声明的 Team 信息。每次调用都会重新校验：

- 当前调用者是否为 Team Manager；
- Team 是否属于当前用户；
- 目标 Worker 是否属于当前用户；
- Worker 是否在当前 Team allowlist 中；
- 当前轮次是否还有委派预算；
- Worker 是否尝试递归委派。

Worker 只返回最终结果给 Manager。Worker 的 token delta 和内部工具临时事件不会与 Manager 输出交错。

### 2.3 原生 Web Team Room

新增页面：

```text
/teams
/teams/{teamId}/room/
```

页面支持：

- Team 列表；
- Create Team 对话框；
- Manager 和 Worker 选择；
- Worker 数量 1–8 限制；
- Team 删除；
- 原生 Team Room；
- Manager/Worker 身份 Badge；
- Manager 流式输出；
- Worker started/completed/failed 状态；
- Markdown 结果显示；
- Stop 按钮；
- 已完成历史恢复；
- 错误提示和无障碍状态播报。

### 2.4 不包含的范围

当前版本不包含：

- Kubernetes AgentTeam Controller；
- 独立 Worker 容器；
- Matrix 编排；
- 多 Room；
- Worker 并行执行调度器；
- 跨节点分布式 Agent turn lease；
- 进行中任务断线重放；
- Team 共享文件系统。

---

## 3. 当前运行实例

### 3.1 服务信息

| 项目 | 当前值 |
|---|---|
| FastClaw URL | `http://127.0.0.1:8003` |
| 容器 | `fastclaw-local` |
| 状态 | `running` |
| 健康检查 | `livez=ok` |
| 数据卷 | `fastclaw-data` |
| Gateway 副本声明 | `FASTCLAW_GATEWAY_REPLICAS=1` |
| 最终镜像 | `sha256:52a412cbe335242c7770941a5962c16ff83007a0ef9f959da5cdec56a2987170` |

### 3.2 示例 Team

| 角色 | 名称 | Agent ID |
|---|---|---|
| Manager | `default` | `agt_056225fe753adb4039` |
| Worker | `researcher` | `agt_0bc16d28f708b3c24e` |
| Worker | `developer` | `agt_b7e7181f32d239b83d` |

Team：

```text
Name: FastClaw Product Team
ID: team_d18f230e1a2c06aa
```

打开地址：

```text
http://127.0.0.1:8003/teams/team_d18f230e1a2c06aa/room/
```

Worker 职责：

- `researcher`：资料调研、事实核验、风险分析；
- `developer`：技术方案、代码改造、测试与交付建议。

---

## 4. 架构设计

### 4.1 组件关系

```text
┌──────────────────────────────────────────────────────────────┐
│ FastClaw Web                                                  │
│ /teams                 /teams/{teamId}/room                  │
└──────────────────────────────┬───────────────────────────────┘
                               │ HTTPS / SSE
                               ▼
┌──────────────────────────────────────────────────────────────┐
│ FastClaw Team API                                             │
│ - 用户认证与可写权限校验                                     │
│ - Team 所有权与成员校验                                      │
│ - Team Room 单活 gate                                        │
│ - 服务端派生 Team Session                                    │
│ - 专用无丢失事件通道                                         │
└──────────────────────────────┬───────────────────────────────┘
                               │ 只启动 Manager
                               ▼
┌──────────────────────────────────────────────────────────────┐
│ Manager Agent                                                 │
│ - 理解用户目标                                                │
│ - 拆解任务                                                    │
│ - spawn_subagent                                              │
│ - 汇总 Worker 结果                                            │
└──────────────────────────────┬───────────────────────────────┘
                               │ 可信 Team Context
                               │ allowlist + budget
                 ┌─────────────┴──────────────┐
                 ▼                            ▼
┌──────────────────────────┐     ┌──────────────────────────┐
│ Researcher Worker        │     │ Developer Worker         │
│ 调研、核验、风险分析      │     │ 技术方案、代码、测试      │
└─────────────┬────────────┘     └─────────────┬────────────┘
              └──────────────┬─────────────────┘
                             │ 最终结果
                             ▼
                    Manager 综合回答
                             │
                             ▼
                     Team Room 时间线
```

### 4.2 一次请求的执行顺序

1. 用户在 Team Room 输入任务。
2. 浏览器调用：

   ```http
   POST /api/teams/{teamId}/room/stream
   ```

3. 服务端根据登录身份读取 owner-scope Team。
4. 服务端重新校验 Manager、Workers 和用户所有权。
5. 服务端生成可信 `teamctx.Scope`，浏览器不能伪造该对象。
6. Manager 开始处理任务。
7. Manager 调用 `spawn_subagent`。
8. Dispatcher 校验 Worker allowlist 和委派预算。
9. Worker 使用自己的 FastClaw Agent 配置、模型、Skills、MCP、Memory 和 Session 执行。
10. Worker 最终结果返回 Manager。
11. Manager 进行综合分析并输出最终答案。
12. 服务端发送唯一 terminal `done`。
13. 前端结束 loading 状态并恢复输入框焦点。

### 4.3 Session 规则

Team Room 的 Manager Session 由服务端固定派生：

```text
team-<teamId>-room-main
```

Worker Session 也由服务端按照 Team、Room 和 Worker 派生。浏览器不能提交或覆盖这些 Session ID。

---

## 5. 快速使用指南

### 5.1 前置条件

使用前确认：

- FastClaw 已运行；
- 用户已登录；
- 当前用户至少拥有两个 Agent；
- 一个 Agent 用作 Manager；
- 至少一个 Agent 用作 Worker；
- LLM Provider 可用；
- 当前 gateway 为单副本。

健康检查：

```bash
curl -fsS http://127.0.0.1:8003/livez
```

预期输出：

```text
ok
```

### 5.2 创建 Team

1. 打开 FastClaw Web：

   ```text
   http://127.0.0.1:8003
   ```

2. 登录后点击左侧 **Teams**。
3. 点击 **Create team**。
4. 填写 Team 名称，例如：

   ```text
   Product Delivery Team
   ```

5. 填写说明，例如：

   ```text
   负责需求分析、技术设计、开发与交付检查。
   ```

6. 选择 Manager。
7. 勾选 1–8 个 Workers。
8. 点击 **Create and open room**。

### 5.3 Worker 选择规则

- Manager 不能同时作为当前 Team 的 Worker；
- 至少选择 1 个 Worker；
- 最多选择 8 个 Worker；
- 所有成员必须属于当前用户；
- 达到 8 个后，未选中的 checkbox 会禁用；
- Worker 不能在本轮继续调用其他 Worker。

### 5.4 提交任务

建议任务中明确：

- 最终目标；
- 希望使用的 Worker；
- 每个 Worker 的职责；
- 输出格式；
- 验收标准。

推荐示例：

```text
请评估 FastClaw 新增 OAuth 登录的实施方案。

1. 让 Researcher 调研 OAuth 2.1、PKCE、回调地址和 Token 存储的安全风险；
2. 让 Developer 分析后端 API、数据库、Web 页面和测试需要修改的位置；
3. 最后由你汇总为分阶段实施计划，包含风险、负责人、测试清单和回滚方案。
```

### 5.5 查看执行过程

时间线中会出现：

1. 用户任务；
2. Manager 的流式文本；
3. Worker started；
4. Worker completed 或 Worker failed；
5. Worker 最终结果；
6. Manager 最终综合答案。

### 5.6 停止任务

任务进行中时，发送按钮会变成 Stop 按钮。

点击 Stop 后：

- 浏览器中止当前 SSE 请求；
- 服务端 request context 被取消；
- Manager 停止；
- 由 Manager 派生的 Worker 同时收到取消信号；
- Team Room 单活 gate 被释放；
- 页面追加“Team run cancelled”状态；
- 输入框重新获得焦点。

### 5.7 刷新和历史恢复

当前版本支持恢复已经持久化完成的历史，包括：

- 用户消息；
- Manager 最终输出；
- `spawn_subagent` tool call；
- Worker tool result；
- Worker 失败 metadata。

当前版本不承诺进行中协作的断线续传。刷新、关闭页面或网络断开会取消本次 Team run。

---

## 6. Web 演示流程

### 6.1 演示入口

```text
http://127.0.0.1:8003/teams/team_d18f230e1a2c06aa/room/
```

### 6.2 推荐演示任务

```text
请为 FastClaw 下一次版本发布做一次交付评审。

- 让 Researcher 检查安全、权限、并发、数据一致性和运维风险；
- 让 Developer 检查代码改造点、测试覆盖、构建和回滚方案；
- 最后汇总成一份按 P0/P1/P2 分类的发布清单，列出风险、负责人、验证命令和 Go/No-Go 条件。
```

### 6.3 预期演示现象

正常情况下，页面应依次出现类似内容：

```text
User
  请为 FastClaw 下一次版本发布做一次交付评审……

Manager
  我会先拆分安全评审和工程交付检查……

Status
  researcher started: 检查安全、权限、并发和运维风险

Worker · researcher
  调研结果：……

Status
  developer started: 检查代码、测试、构建和回滚

Worker · developer
  工程检查结果：……

Manager
  综合结论：
  P0：……
  P1：……
  Go/No-Go 条件：……
```

实际 Worker 调用顺序由 Manager 模型决定。服务端只允许调用 Team 白名单成员。

### 6.4 演示讲解重点

演示时建议强调：

- 用户只和 Manager 对话；
- Worker 不是前端伪造的角色，而是真实 FastClaw Agent；
- Worker 使用自己已有的 Agent 配置和能力；
- Manager 无法调用 Team 之外的 Agent；
- Worker 无法递归扩散任务；
- Stop 会真实取消服务端执行，而不是只隐藏前端 loading；
- 所有结果保存在 Team 专属 Session 中。

---

## 7. CLI 演示

仓库提供脚本：

```text
scripts/demo-agent-team.sh
```

脚本能力：

- 创建演示 Team；
- 或复用已有 `TEAM_ID`；
- 打印 Team Room URL；
- 发送任务；
- 原样显示 SSE；
- 校验是否收到 terminal `done`；
- 可选删除脚本创建的 Team；
- API Token 只从环境变量读取。

### 7.1 创建新 Team 并演示

```bash
cd /home/ec2-user/ygz-workspace/fastclaw

export FASTCLAW_URL='http://127.0.0.1:8003'
export FASTCLAW_TOKEN='<user-api-key>'
export MANAGER_AGENT_ID='agt_056225fe753adb4039'
export WORKER_AGENT_IDS='agt_0bc16d28f708b3c24e,agt_b7e7181f32d239b83d'

./scripts/demo-agent-team.sh \
  '让 Researcher 检查发布风险，让 Developer 给出测试与回滚步骤，最后汇总为发布检查表。'
```

### 7.2 复用现有 Team

```bash
export FASTCLAW_URL='http://127.0.0.1:8003'
export FASTCLAW_TOKEN='<user-api-key>'
export TEAM_ID='team_d18f230e1a2c06aa'

./scripts/demo-agent-team.sh \
  '分析当前系统最重要的三个交付风险，并给出验证命令。'
```

### 7.3 演示后自动清理新建 Team

```bash
export CLEANUP_TEAM=1
```

`CLEANUP_TEAM=1` 只删除脚本本次创建的 Team，不删除 Agent、Session 或其他 Team。

### 7.4 成功输出

成功结束时脚本会输出：

```text
Team run completed with terminal done.
```

如果 SSE 没有 terminal `done`，脚本返回非零退出码。

### 7.5 Token 安全要求

不要：

- 把 Token 写进脚本；
- 把 Token 放在 URL query；
- 把 Token 提交到 Git；
- 把 Token 粘贴到截图或飞书正文。

建议：

```bash
read -rsp 'FastClaw token: ' FASTCLAW_TOKEN
export FASTCLAW_TOKEN
```

演示完成后删除临时 API key。

---

## 8. API 使用说明

### 8.1 认证

请求使用用户或管理员身份：

```http
Authorization: Bearer <user-or-admin-key>
```

`type=agent` API key 不能访问 Team API，防止单 Agent 权限被扩大为整个 Team 权限。

### 8.2 创建 Team

```bash
curl -fsS \
  -H "Authorization: Bearer ${FASTCLAW_TOKEN}" \
  -H 'Content-Type: application/json' \
  -d '{
    "name": "Product Delivery",
    "description": "产品研发协作团队",
    "managerAgentId": "agt_056225fe753adb4039",
    "workerAgentIds": [
      "agt_0bc16d28f708b3c24e",
      "agt_b7e7181f32d239b83d"
    ],
    "maxDelegations": 8
  }' \
  http://127.0.0.1:8003/api/teams
```

### 8.3 Team CRUD

```text
GET    /api/teams
POST   /api/teams
GET    /api/teams/{id}
PUT    /api/teams/{id}
DELETE /api/teams/{id}
```

### 8.4 获取 Team Room

```bash
curl -fsS \
  -H "Authorization: Bearer ${FASTCLAW_TOKEN}" \
  http://127.0.0.1:8003/api/teams/team_d18f230e1a2c06aa/room
```

返回内容包括：

- Team；
- Manager；
- Workers；
- Room ID；
- Room Session ID；
- 已完成历史。

### 8.5 发送 Team 任务

```bash
curl -fsSN \
  -H "Authorization: Bearer ${FASTCLAW_TOKEN}" \
  -H 'Content-Type: application/json' \
  -d '{
    "message": "请让团队检查当前发布风险并输出执行清单。"
  }' \
  http://127.0.0.1:8003/api/teams/team_d18f230e1a2c06aa/room/stream
```

### 8.6 SSE 事件

可能出现：

| 事件 | 含义 |
|---|---|
| `content_delta` | Manager 增量文本 |
| `content` | Manager 完整文本 |
| `tool_call` | Manager 调用工具 |
| `tool_result` | 工具结果 |
| `team_worker_started` | Worker 开始 |
| `team_worker_completed` | Worker 完成 |
| `team_worker_failed` | Worker 失败 |
| `error` | 当前 Team run 出错 |
| `done` | 当前 SSE 正常终止 |

前端 parser 会校验：

- HTTP `Content-Type` 必须包含 `text/event-stream`；
- 支持 LF 和 CRLF；
- JSON 必须合法；
- 事件类型必须在白名单内；
- 各事件必要字段必须存在；
- `done` 是严格终止边界；
- 非用户主动取消的 EOF 必须已经看到 `done`。

### 8.7 Slash 命令限制

Team Room 不接受以 `/` 开头的 slash 命令，例如：

```text
/goal resume
```

服务端返回 HTTP 400。原因是 slash continuation 属于普通 Chat 的异步协议，当前 Team Room 使用单请求、单 terminal `done` 协议，禁止混用以避免悬挂或错误恢复。

### 8.8 Legacy API

旧接口仍保留：

```text
POST /api/chat/team/stream
```

该接口只用于兼容已有客户端，已标记 deprecated。它仍会校验每个 Agent 的用户所有权，并拒绝 `type=agent` API key。新功能必须使用持久化 Team Room API。

---

## 9. 权限与安全边界

### 9.1 用户所有权

创建、更新和运行 Team 时，服务端要求：

```text
Manager.UserID == CurrentUser.ID
Worker.UserID  == CurrentUser.ID
Team.Owner     == CurrentUser.ID
```

任何 cross-owner 成员都会被拒绝。

### 9.2 浏览器不可信

浏览器只提交任务内容，不提交可信的：

- Manager ID；
- Worker allowlist；
- Team Session ID；
- Worker Session ID；
- 委派预算；
- Team user scope。

以上信息全部由服务端根据已保存 Team 派生。

### 9.3 API key 边界

| API key 类型 | Team API |
|---|---|
| admin | 按有效用户身份访问 |
| user | 可以访问自己拥有的 Team |
| agent | 拒绝 |

拒绝 Agent key 的原因是：Agent key 通常只授权少数 Agent，如果允许创建或运行 Team，会把权限扩大到其他 Workers。

### 9.4 防递归

- `spawn_subagent` 只注册给 Team Manager；
- Worker 不注册该工具；
- Dispatcher 要求调用者 ID 等于当前 Team Manager；
- Worker 即使同时是另一个 Team 的 Manager，也不能在当前 Worker 调用上下文中继续委派。

### 9.5 委派预算

`teamctx.Scope.AllowDelegation()` 使用 mutex 原子消费预算。即使 Manager 同时发起多个工具调用，也不能突破单轮最大委派次数。

### 9.6 Agent turn gate

每个 Agent 的以下入口共用同一个 turn gate：

- Web；
- API；
- IM；
- cron；
- Team Manager；
- Team Worker；
- OpenAI streaming API。

这可以保护 Agent 内共享的 Registry、Session 和 Sandbox routing 状态，避免并发 turn 互相覆盖调用者或 Session。

等待 gate 时会监听 context 取消。Worker 的 5 分钟预算包含排队时间。

### 9.7 Team Room 单活

同一用户的同一 Team Room 同时只允许一个 active run。

第二个请求返回：

```http
HTTP/1.1 409 Conflict
```

```json
{
  "error": "this Team Room already has an active run",
  "code": "team_run_active"
}
```

### 9.8 多副本 fail closed

当前 Agent gate 和 Team JSON setting mutex 是进程内机制。因此轻量 AgentTeam 强制要求 gateway 单副本。

服务端读取：

```text
FASTCLAW_GATEWAY_REPLICAS
```

当其值不是 `1` 时，Team API 返回：

```http
HTTP/1.1 503 Service Unavailable
```

```json
{
  "error": "lightweight AgentTeams requires a single FastClaw gateway replica",
  "code": "agent_teams_single_replica_required"
}
```

Postgres 部署如果没有显式声明副本数，也会 fail closed。

Helm 使用 Team 时必须设置：

```yaml
gateway:
  replicas: 1
autoscaling:
  enabled: false
```

严格单副本时 Helm 使用 `Recreate` 更新策略，避免 RollingUpdate 的 `maxSurge` 在升级窗口内同时运行两个 Team-enabled gateway。

---

## 10. 数据与密钥保护

### 10.1 Team 元数据

当前 Team 元数据存储在 owner user-scope 的：

```text
configs(kind=setting, name=teams)
```

它适合当前单进程轻量 MVP。未来支持多副本前，应迁移为 row-per-Team 并加入数据库事务或乐观版本控制。

### 10.2 LLM/API 密钥

AgentTeam 不把 LLM API key 复制到 Team payload、前端或 Worker 生命周期事件中。每个 Agent 继续使用 FastClaw 原有 Provider 配置。

### 10.3 本地凭据文件

`.gitignore` 已加入：

```gitignore
/FASTCLAW_ADMIN_CREDENTIALS.txt
*_CREDENTIALS.txt
```

预先存在的管理员凭据文件没有被读取或删除。由于该文件可能保存真实管理员密码，建议完成交付后主动轮换密码。

---

## 11. 测试与验收结果

### 11.1 Go 全仓测试

执行：

```bash
go test ./...
```

结果：全部通过。

覆盖的 AgentTeam 场景包括：

- TeamEntry 新旧结构兼容；
- Team CRUD；
- owner isolation；
- cross-owner Worker 拒绝；
- `type=agent` key 拒绝；
- Manager/Worker 重叠拒绝；
- Team 动态 Web fallback；
- Manager 注册 `spawn_subagent`；
- Worker 不注册 `spawn_subagent`；
- 无 Team context 拒绝；
- 非 allowlist Worker 拒绝；
- Worker 递归调用拒绝；
- 委派预算；
- per-Agent turn gate 串行；
- 等待 gate 时取消；
- Team Room 单活；
- Team 并发创建不丢 sibling write；
- slash continuation 拒绝；
- SSE protocol error 后仍输出 terminal `done`；
- 多副本 fail closed；
- Postgres 未声明副本数 fail closed；
- legacy foreign member 拒绝；
- Manager → Worker → Manager 完整协作。

并发相关测试额外重复执行 30 次，全部通过。

### 11.2 Manager → Worker → Manager E2E 单测

fake provider E2E 已验证：

1. Manager 第一次模型调用；
2. Manager 生成 `spawn_subagent`；
3. Dispatcher 校验 Team scope；
4. Worker 模型执行；
5. Worker 结果返回 Manager；
6. Manager 第二次模型调用；
7. Manager 输出最终汇总。

事件链包括：

```text
team_worker_started
team_worker_completed
tool_call
tool_result
content
done
```

### 11.3 Web 构建

生产构建结果：

- TypeScript：通过；
- Next production build：通过；
- Static pages：44/44；
- `/teams`：已生成；
- `/teams/_/room`：已生成；
- Team 改动文件定向 ESLint：零错误。

说明：全仓旧代码仍存在与本次 Team 无关的既有 lint 问题，因此验收依据是 Team 改动文件定向 lint 和完整 production build。

### 11.4 Helm 验证

验证矩阵：

| 配置 | 渲染的副本声明 | Team 状态 |
|---|---:|---|
| 默认 HPA | `10` | fail closed |
| 严格单副本 | `1` | 可用 |
| gateway/HPA 错配 | 保守取最大值 `2` | fail closed |

严格单副本策略验证：

```text
single_strategy=Recreate
no_overlap=true
```

### 11.5 最终镜像

```text
sha256:52a412cbe335242c7770941a5962c16ff83007a0ef9f959da5cdec56a2987170
```

镜像构建成功。

### 11.6 隔离镜像烟测

在端口 `8005` 使用临时 Volume 验证：

```text
livez=ok
room_status=200
root_status=200
unauth_api_status=401
room_distinct=true
```

### 11.7 当前 8003 E2E

最终部署后验证：

```text
team_list_status=200
room_status=200
slash_status=400
stream_status=200
stream_error_events=1
terminal_done_events=1
temporary_key_removed=true
```

其中 SSE 测试使用当前离线 Provider，验证即使模型连接失败，Team stream 也会发送明确 error 和唯一 terminal `done`。

### 11.8 独立复审

完成多轮独立安全、并发、SSE、Helm 和前端复审。最终结论：

```text
APPROVED
```

---

## 12. 部署与回滚

### 12.1 当前部署

```text
Container: fastclaw-local
Image: sha256:52a412cbe335242c7770941a5962c16ff83007a0ef9f959da5cdec56a2987170
Port: 8003 -> 18953
Volume: fastclaw-data -> /data/.fastclaw
Restart policy: unless-stopped
Gateway replicas: 1
Health: ok
```

### 12.2 回滚资源

保留资源：

```text
Rollback container: fastclaw-local-pre-final
Rollback image: fastclaw-local:pre-agentteam-final-20260723
```

旧容器当前为 exited，没有删除。不要删除 `fastclaw-data`。

### 12.3 回滚原则

回滚前：

1. 记录当前容器状态；
2. 确认 `fastclaw-data` 仍存在；
3. 停止新容器；
4. 恢复旧容器名称或使用回滚镜像；
5. 重新检查 `/livez`；
6. 检查 8003 Team 路由和普通 Chat。

涉及生产切换时，应由有权限的运维人员执行，不建议直接复制未经审核的删除命令。

---

## 13. 当前环境限制

### 13.1 LLM Provider 离线

当前 8003 Agent Provider 指向：

```text
http://host.docker.internal:11434/v1/chat/completions
```

宿主验证结果：

```text
127.0.0.1:11434 status=000
listener=0
```

即宿主没有进程监听 11434。因此当前真实在线演示会产生 Provider connection error。这不是 AgentTeam allowlist、Session 或调用链错误。

已经验证：

- 代码级 Manager → Worker → Manager E2E 完整通过；
- 真实 8003 失败路径能够输出 error + 唯一 terminal `done`；
- Provider 恢复后无需重新部署 AgentTeam。

### 13.2 恢复 Provider 后检查

确认宿主端点：

```bash
curl -fsS http://127.0.0.1:11434/v1/models
```

如果 FastClaw 容器使用 `host.docker.internal`，Linux Docker 还需要正确的 host-gateway 映射，并确认模型服务监听容器可以访问的地址，而不是仅限不可达网络命名空间。

Provider 恢复后重新执行：

```bash
export TEAM_ID='team_d18f230e1a2c06aa'
./scripts/demo-agent-team.sh '让两个 Worker 分别完成风险分析和技术方案，然后汇总。'
```

---

## 14. 常见问题排查

### 14.1 Team API 返回 401

原因：未登录或 Token 无效。

检查：

- 是否已经登录 Web；
- `Authorization` 是否为 `Bearer`；
- API key 是否已删除或轮换。

### 14.2 Team API 返回 403

常见原因：

- 使用了 `type=agent` API key；
- 当前身份是只读 act-as；
- 尝试访问不属于当前用户的 Team。

### 14.3 创建 Team 返回 400

检查：

- Team 名称是否为空；
- 是否选择 Manager；
- 是否至少选择一个 Worker；
- Worker 是否超过 8 个；
- Manager 是否也在 Worker 列表；
- 成员是否全部属于当前用户；
- `maxDelegations` 是否在 1–16。

### 14.4 Team Room 返回 409

错误：

```text
team_run_active
```

说明同一 Room 已有活动任务。等待任务结束，或者在原页面点击 Stop 后重试。

### 14.5 Team API 返回 503

错误：

```text
agent_teams_single_replica_required
```

说明部署可能运行多个 gateway 副本。当前轻量 Team 必须使用严格单副本。

### 14.6 SSE 没有 done

前端和 CLI 脚本会把非主动取消且没有 `done` 的 EOF 视为协议错误。

检查：

- 反向代理是否提前断开 SSE；
- 服务端是否重启；
- 是否使用旧镜像；
- `Content-Type` 是否为 `text/event-stream`；
- 是否发送了不支持的 slash command。

### 14.7 Worker 不执行

检查：

- Manager 模型是否支持工具调用；
- Worker 是否在 Team allowlist；
- Worker Agent 是否仍存在；
- Worker 是否仍属于当前用户；
- 单轮委派预算是否耗尽；
- Provider 是否可用。

### 14.8 Stop 后仍运行

最终版本的 Team handler使用 request context，不使用普通 Chat 的 `context.WithoutCancel`。如果仍观察到运行：

- 确认当前镜像 ID；
- 确认请求走 `/api/teams/{id}/room/stream`；
- 检查是否实际运行的是普通 Chat 接口；
- 检查代理是否缓存或重放请求。

---

## 15. 使用建议

### 15.1 Manager 角色建议

Manager 适合：

- 需求理解；
- 任务拆分；
- Worker 选择；
- 冲突消解；
- 结果汇总；
- 最终验收。

Manager 的 SOUL/Identity 中建议明确：

- 先分析，再委派；
- Worker 任务必须具体；
- 不重复调用同一 Worker 做相同工作；
- 汇总时指出共识、分歧和风险；
- 最终输出必须满足用户格式。

### 15.2 Worker 角色建议

每个 Worker 应有清晰、互补的职责，例如：

| Worker | 适合职责 |
|---|---|
| Researcher | 调研、事实核验、安全与合规 |
| Developer | 代码、架构、测试、交付 |
| Reviewer | 独立审查、找反例、验收 |
| Product | 用户场景、优先级、验收标准 |
| Ops | 部署、监控、容量、回滚 |

避免创建多个职责完全相同的 Worker，否则 Manager 可能重复委派并浪费 token。

### 15.3 高质量任务模板

```text
目标：<最终要解决的问题>

请按以下方式协作：
1. 让 <Worker A> 负责 <范围 A>；
2. 让 <Worker B> 负责 <范围 B>；
3. 如结果冲突，请明确指出并给出取舍依据；
4. 最后由 Manager 输出 <指定格式>。

约束：
- <时间/技术/安全约束>
- <禁止事项>

验收标准：
- <标准 1>
- <标准 2>
```

---

## 16. 后续演进建议

### P1

- Team 独立数据表，替代 owner-scope JSON 整体设置；
- 数据库事务或 optimistic version；
- 分布式 Agent turn lease；
- 分布式 Team Room lease；
- 真正的断线 replay；
- Team run 审计记录。

### P2

- 多 Room；
- Worker 并行任务；
- Team Artifact 共享空间；
- Team 模板；
- Worker 能力标签与自动选择；
- 成本、token 和耗时统计；
- 持久化任务看板。

### 可选 Channel

未来可以把 Matrix、飞书或其他 IM 作为 Team Channel，但 Channel 只负责收发消息。Agent 编排仍由 FastClaw Team scope、Manager 和 dispatcher 完成。

---

## 17. 交付文件索引

### 后端

```text
internal/config/config.go
internal/teamctx/scope.go
internal/gateway/team_subagent.go
internal/setup/handlers_teams.go
internal/setup/handlers_team_chat.go
internal/setup/server.go
internal/agent/events.go
internal/agent/loop.go
internal/agent/tools/subagent.go
```

### 前端

```text
web/src/app/teams/page.tsx
web/src/app/teams/[id]/layout.tsx
web/src/app/teams/[id]/room/page.tsx
web/src/components/team-room-screen.tsx
web/src/components/app-sidebar.tsx
web/src/lib/api.ts
```

### 测试

```text
internal/agent/turn_gate_test.go
internal/config/team_test.go
internal/teamctx/scope_test.go
internal/gateway/team_subagent_test.go
internal/setup/handlers_teams_test.go
internal/setup/server_spa_test.go
```

### 文档与演示

```text
docs/agent-teams.zh-CN.md
docs/fastclaw-agentteam-delivery.zh-CN.md
scripts/demo-agent-team.sh
```

---

## 18. 最终验收清单

- [x] 用户可以创建 Manager + 1–8 Workers 的 Team；
- [x] Team 成员复用现有 FastClaw Agent；
- [x] 不引入独立 AgentTeam 控制面；
- [x] 原生 FastClaw Web Team Room；
- [x] Manager 只能调用 allowlist Worker；
- [x] Worker 不可递归委派；
- [x] Team/Agent 所有权隔离；
- [x] `type=agent` key fail closed；
- [x] Team Session 由服务端派生；
- [x] per-Agent turn gate；
- [x] Team Room 单活；
- [x] Stop 真实取消服务端；
- [x] SSE content/done 不通过 EventHub 丢弃；
- [x] SSE runtime parser 和 terminal 校验；
- [x] 已完成历史恢复；
- [x] 多副本 fail closed；
- [x] Go 全仓测试通过；
- [x] Web production build 通过；
- [x] 定向 ESLint 通过；
- [x] 最终镜像构建通过；
- [x] 隔离 E2E 通过；
- [x] 8003 蓝绿部署通过；
- [x] 回滚容器与镜像保留；
- [x] 最终独立复审 APPROVED；
- [x] 临时 API key 已删除；
- [ ] 宿主 LLM 11434 恢复后执行真实在线演示。

---

## 19. 总结

FastClaw 轻量 AgentTeam 已完成端到端交付。它以最小改造复用 FastClaw 现有 Agent、Session、工具和 Web 能力，实现了 Manager 主导、Worker 受控执行的多 Agent 协作。

当前版本适合单 gateway 的本地、开发或受控单实例部署。权限、递归、并发、取消、SSE terminal 和密钥边界均已经过测试与独立复审。多副本环境会主动 fail closed，不会以降低隔离性为代价继续运行。

当前唯一未完成的现场演示条件是宿主 LLM Provider 11434 未运行。恢复 Provider 后，可以直接使用现有 Team Room 或 `scripts/demo-agent-team.sh` 进行真实 Manager → Workers → Manager 演示，无需重新开发或部署 AgentTeam。
