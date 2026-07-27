# FastClaw 轻量 AgentTeam

FastClaw AgentTeam 把当前用户已有的多个 Agent 组合成 **Manager → Team Leader → Workers** 三层团队。Manager 面向用户并对最终结果负责；Team Leader 负责团队内部拆解、委派和验收；Worker 专注执行具体任务。所有 Agent 继续运行在同一个 FastClaw runtime 中。

## 产品入口

打开 FastClaw Web：

1. 进入左侧 **Teams**；
2. 点击 **Create team**；
3. 选择一个 Manager、一个 Team Leader 和 1–8 个 Workers；
4. 打开 Team Room；
5. 把目标发送给 Manager。

例如：

```text
请分析 FastClaw 中新增 OAuth 登录的实施方案：
让 Researcher 检查安全风险，让 Developer 给出代码改造点，
最后汇总成分阶段实施计划和测试清单。
```

Room 时间线会展示用户任务、Manager 流式输出、Team Leader 和 Worker 的开始/完成/失败状态，以及 Manager 最终汇总。刷新页面可以恢复**已经持久化完成**的用户、Manager 和一级委派结果；正在执行的协作在 Stop、刷新或连接断开时会取消，不承诺断线续传。

## 架构

```text
FastClaw Web /teams/{teamId}/room
        │
        ▼
POST /api/teams/{teamId}/room/stream
        │ 认证用户 + 读取用户私有 Team 配置
        ▼
Manager Agent（全局管理协议）
        │ spawn_subagent(leaderId, team brief)
        │ 服务端禁止 Manager 越级委派 Worker
        ▼
Team Leader Agent（团队领导协议）
        │ spawn_subagent(agentId, task)
        │ 服务端校验 Team Context 与 Worker allowlist
        ▼
Worker Agent（现有 FastClaw Agent）
        │ 最终结果
        ▼
Team Leader 复核汇总 → Manager 验收并回答 → SSE → Team Room
```

Team 元数据继续使用 FastClaw `configs` 表中的用户级 `teams` setting。Agent 的模型、Skills、MCP、Memory、Session 和 Workspace 仍由原生 FastClaw 管理。

## API

### 创建 Team

```http
POST /api/teams
Content-Type: application/json
Authorization: Bearer <user-or-admin-key>

{
  "name": "Product Delivery",
  "description": "产品研发协作团队",
  "managerAgentId": "agt_manager",
  "leaderAgentId": "agt_leader",
  "workerAgentIds": ["agt_researcher", "agt_developer"],
  "maxDelegations": 8
}
```

旧的两层 Team 没有 `leaderAgentId` 时继续按 Manager→Workers 运行；新建 Team 应显式提供互不相同的 Manager 和 Team Leader。

### Team CRUD

```text
GET    /api/teams
GET    /api/teams/{id}
PUT    /api/teams/{id}
DELETE /api/teams/{id}
```

### Team Room

```text
GET  /api/teams/{id}/room
POST /api/teams/{id}/room/stream
```

发送任务：

```json
{
  "message": "让研究员分析风险，让开发者给出实施步骤，然后汇总。"
}
```

SSE 事件除现有 `content_delta`、`content`、`tool_call`、`tool_result`、`done` 外，还包括：

- `team_leader_started`
- `team_leader_completed`
- `team_leader_failed`
- `team_worker_started`
- `team_worker_completed`
- `team_worker_failed`

同一用户的同一 Team Room 同时只允许一个活动请求；第二个请求返回 HTTP 409 和 `team_run_active`。Team Room 任务不接受以 `/` 开头的 slash 命令，因为 slash continuation 会切换到普通 Chat 的异步事件协议；此限制避免 Team 流在没有 terminal `done` 时结束。旧的 `POST /api/chat/team/stream` 仅为兼容已有客户端保留并标记为 deprecated，新客户端应使用持久化 Team Room API。

## CLI 演示

仓库提供 [`scripts/demo-agent-team.sh`](../scripts/demo-agent-team.sh)：

```bash
export FASTCLAW_URL=http://127.0.0.1:8003
export FASTCLAW_TOKEN='<user-api-key>'
export MANAGER_AGENT_ID='agt_manager'
export LEADER_AGENT_ID='agt_leader'
export WORKER_AGENT_IDS='agt_researcher,agt_developer'

./scripts/demo-agent-team.sh \
  '分析当前项目的发布风险，并输出负责人明确的执行清单。'
```

脚本会创建一个演示 Team，打印 Team Room URL，并直接输出协作 SSE。Token 只通过环境变量传入，不写入脚本或请求日志。

## 安全与并发边界

- Team 只允许引用当前用户拥有的 Agent；公开或其他用户的 Agent 不能加入。
- `type=agent` API Key 不能读取、创建、更新、删除或运行 Team。
- act-as 只读身份不能执行 Team 写入或协作请求。
- 浏览器不提交成员列表和 Agent Session ID；服务端从已保存 Team 派生。
- Manager 和 Team Leader 获得 `spawn_subagent`，但普通聊天没有可信 Team Context 时调用会被拒绝。
- Dispatcher 强制 Manager 只能委派 Team Leader、Team Leader 只能委派白名单 Worker，并逐次校验用户边界和单轮预算。
- Worker 不注册 `spawn_subagent`，不能递归委派。
- 每 Team 最多 8 个 Workers；单轮默认最多 8 次、最多 16 次委派。
- 每个 Agent 的所有 Web/API/IM/cron/Team turn 使用统一 gate 串行，等待过程支持取消；Worker 单次委派总预算为 5 分钟。
- 同一 Team Room 单活；Stop、刷新或断开连接会取消 Manager、Team Leader 和由其派生的 Worker。
- 当前 POST 使用专用阻塞事件通道，避免 EventHub 缓冲区丢失内容或 terminal event。
- Team Leader/Worker 的 token 和工具临时事件不会混入 Manager 流，只展示明确的生命周期和最终结果。
- Team ID 不作为 Project ID，避免错误共享 Workspace。
- 本地凭据导出文件通过 `.gitignore` 排除；API Token 只通过环境变量传入演示脚本。

## 当前边界与后续扩展

当前 MVP 每个 Team 提供一个固定 `main` Room，以文本结果交换为主，并以**单进程 FastClaw gateway**为强制部署边界。Team 当前按用户存为一张 JSON setting，进程内 mutex 防止并发 CRUD 丢写；所有 Team API 会读取部署清单注入的 `FASTCLAW_GATEWAY_REPLICAS`，当值不是 `1` 时返回 HTTP 503 `agent_teams_single_replica_required`，不会在多副本下弱化 Agent/Session 隔离。Helm 使用 Team 时必须设置 `gateway.replicas=1` 且 `autoscaling.enabled=false`；row-per-Team 存储和分布式 Agent lease 实现之前不得开启多副本。

后续可以在不改变 Agent runtime 的前提下扩展：

- 多 Room 与 Room 标题；
- Team Artifact 共享命名空间；
- 并行 Worker 任务；
- 持久任务看板、审计日志和真正的事件 replay；
- Matrix Channel/AppService 虚拟身份。

Matrix 只作为可选 Channel，不承担 Agent 编排。
