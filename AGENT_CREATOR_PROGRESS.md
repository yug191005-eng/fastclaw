# FastClaw 当前修改进度（跨机器续开发快照）

> 更新时间：2026-07-24  
> 当前分支：`feat/light-agent-team`  
> 当前开发基线：`7299fbf #LLM-2# wip: snapshot agent creator implementation`

## 1. 当前目标

在 FastClaw 中内置一个每个可登录用户默认拥有的私有 **Agent Creator**：用户通过自然语言描述需求，由 Creator 收集必要信息、预览方案并在确认后创建持久化顶层 Agent，同时生成个性化身份文件。

## 2. 已完成实现

### 2.1 内置 Agent Creator

- 每用户使用确定性 Creator ID：`agt_creator_<sha256(userID) 前 12 bytes>`。
- Agent record 使用 `builtin: "agent_creator"` 和 `builtinVersion: 1` 标记。
- Creator 固定为 private、`promptMode=chatbot`，不占用用户 `agent_quota`。
- 仅 active `user` / `super_admin` 自动拥有；`app_user` / `channel_user` 不发放。
- 注册、登录、onboard、管理员创建用户和 UserSpace 加载路径均会幂等补发；历史用户在加载时自动补齐。
- reconcile 会恢复缺失模板、`promptMode=chatbot` 和 private 状态，同时保留已有非空个性化模板。

### 2.2 对话式创建工具

- 新增 Creator 专属 `create_agent` 工具；普通 Agent 不注册该工具。
- 流程约束为：理解需求 → 只问必要问题 → 预览方案 → 用户明确确认 → 调用工具一次。
- 创建内容包括 Agent record、agent-scope model/promptMode，以及：
  - 必需：`SOUL.md`、`IDENTITY.md`
  - 可选：`BOOTSTRAP.md`、`AGENTS.md`、`TOOLS.md`
- 新 Agent 强制 private，默认 `promptMode=agent`，可选择 `chatbot`；model 为空时继承 Creator 当前 model。
- 返回 Agent ID、名称、model、promptMode、写入文件和 chat URL。
- Creator 现在向工具提交结构化 `AgentDesign`，服务端统一渲染专业配置，不再接受模型任意提交 Markdown 文件：
  - Role / Purpose / Audience / Language / Tone
  - Responsibilities / Operating Principles / Boundaries / Escalation Rules
  - Output Style，以及可选的首次对话、工具和编排指引
- 服务端会拒绝缺少职责、边界或至少两项工作原则的过薄设计。
- 创建确认是执行时硬门禁，只接受独立的明确确认短句；“不要确认创建”“我还没有确认创建”等包含确认词的否定句不会误触发。

### 2.3 原子持久化

- 新增 `DBStore.CreateAgentBundle`，在同一事务中完成：
  - owner 状态/角色检查与 Postgres owner row lock
  - quota 计算（排除 built-in）
  - insert-only Agent record
  - agent-scope settings/defaults
  - owner-keyed identity/provisioning files
  - fork knowledge files及其 chunks
- SQLite 对 `SQLITE_BUSY` / `database is locked` 执行整事务退避重试。
- 管理员 provisioning/fork 也已切换到 bundle transaction；中途 settings/file/knowledge chunk 失败会整体回滚。

### 2.4 权限与安全边界

- `create_agent` 要求真实用户消息、Creator owner UserSpace、owner chatter、有效认证、非 actAs read-only、有效角色和 quota。
- `type=agent` API key 不能创建 Agent；`type=user` owner key 可以创建，但不能修改 Creator 身份定义。
- Creator Registry 在构建后永久 seal，只保留 `create_agent`；后续 built-in、plugin、MCP、`load_skill`、sandbox executor、message replacement 均不能重新注入或覆盖工具。
- subagent/delegation context 明确阻止 `create_agent`，且 subagent tool definitions 会过滤该工具。
- 非 admin API key 不能通过以下路径修改 Creator：
  - Agent update/delete、agent-scope config
  - identity files 及 `USER.md` / `MEMORY.md`
  - knowledge upload/delete
  - channel mutation
  - Agent skill install/upload/delete
- API key 判断优先使用 key tier 和显式 Agent ACL，避免同账户 sibling Agent 权限继承，也避免 super_admin 账户的降级 key 获得平台权限。
- `/api/agents`、`/api/users/{id}/agents` 和 `/v1/agents` 均按 key ACL 过滤。
- Creator 不能被 API 设置为 public；历史 public Creator 会在 Ensure/reconcile 时恢复为 private。

### 2.5 路由、缓存与热可见性

- 显式 OpenAI Agent ID 不存在时严格返回 not found，不再回退默认 Agent。
- 无显式 ID 时只使用确定性 `Manager.DefaultAgent`：
  - 只有 Creator → Creator
  - Creator + 1 个普通 Agent → 普通 Agent
  - 多个普通 Agent → 无隐式默认，要求显式选择
- 创建后会 invalidation UserSpace；下一请求可动态 attach 新 Agent，无需重启。
- HTTP API key、HTTP session 和 WebSocket `agents.list` 都会使用 fresh ACL/owner rows 修复跨副本 stale UserSpace。
- WebSocket 每个 `agents.list` frame 重新解析 bearer token，支持 key 撤销和新 Agent 下一帧可见。

### 2.6 文档

- README 已增加 Agent Creator 默认发放、对话式预览确认、个性化文件和 quota-exempt 说明。

### 2.7 安全内置 Provider

- 新增可选的首次启动 Provider 引导：
  - 默认 endpoint：`https://api.zygtoken.com`
  - 默认 model：`gpt-5.5`
  - API key 仅从 `FASTCLAW_BUILTIN_PROVIDER_API_KEY` 读取，不写入源码。
- 只有提供凭据时才创建系统 Provider；已有 Provider 和已有默认模型均不会被覆盖。
- 引导完成后会清除进程环境中的凭据变量；日志只记录 Provider 名称、地址和模型，不记录密钥。

### 2.8 Manager → Team Leader → Worker 三层 AgentTeam

- 参考原 AgentTeams 的组织边界，保留并实现三层职责：
  - Manager：用户入口、定义团队级目标、验收 Leader 结果、对最终答案负责。
  - Team Leader：团队内部规划、Worker 分工、结果复核和统一汇总。
  - Worker：执行专业任务，不能递归委派。
- 服务端受信任 Scope 强制两条合法边：
  - Manager 只能委派配置中的 Team Leader。
  - Team Leader 只能委派该 Team 白名单内的 Workers。
- Manager 和 Leader 分别获得服务端生成的管理/领导协议；浏览器参数和模型工具参数都不能扩大成员白名单或预算。
- Team Room 可展示 Leader 和 Worker 的开始、完成、失败事件；两类下级 Agent 的 token/tool 临时流不会与 Manager 输出混杂。
- 旧 `Manager → Workers` Team 未配置 `leaderAgentId` 时仍可按旧拓扑运行；Web 新建 Team 强制选择互不相同的 Manager、Leader 和至少一个 Worker。

## 3. 主要新增文件

- `internal/creator/creator.go`
- `internal/store/agent_creation.go`
- `internal/agent/tools/create_agent.go`
- `internal/setup/creator_agent.go`
- `internal/agent/manager_creator_test.go`
- `internal/agent/tools/create_agent_test.go`
- `internal/agent/tools/registry_retain_test.go`
- `internal/api/openai_resolve_test.go`
- `internal/api/websocket_test.go`
- `internal/setup/apikey_authority_test.go`
- `internal/store/agent_creation_test.go`
- `internal/creator/creator_test.go`

## 4. 最近验证结果

本机已安装并使用 `go1.26.3 darwin/amd64`。

最新一轮已通过：

```bash
GOCACHE=/tmp/fastclaw-gocache go test ./...
GOCACHE=/tmp/fastclaw-gocache \
  go test -race ./internal/creator ./internal/agent/tools ./internal/gateway \
                ./internal/setup ./internal/teamctx ./internal/teamleader \
                ./internal/teammanager
cd web
pnpm exec tsc --noEmit
pnpm exec eslint src/lib/api.ts src/app/teams/page.tsx \
                 src/components/team-room-screen.tsx
pnpm exec next build --webpack
git diff --check
```

覆盖重点包括：事务回滚、并发 quota、Creator 幂等发放、权限 tier、sibling ACL、Registry seal、system-file/knowledge/channel/skill mutation、防 subagent 创建、strict routing、默认路由、HTTP/WebSocket stale cache。

## 5. 独立审计状态

- 多轮独立审计曾发现并已修复：运行时工具重新注入、knowledge/channel/skill prompt poisoning、WebSocket stale ACL、`USER.md`/`MEMORY.md` 旁路、Creator public 状态、列表 ACL、session stale cache、管理员 fork 非原子。
- 最新代码已在上述修复后通过全仓测试、race 测试和 `git diff --check`。
- 最后一次“APPROVED”独立复审因工具调用被取消，尚未取得最终审计结论；续开发时建议再执行一次只读安全复审。

## 6. 当前快照中的其他文件

按“全部修改文件临时提交”的要求，本快照还包含以下当前工作区文件；它们不全属于 Agent Creator 主功能：

- `.kiro/settings/lsp.json`
- `FASTCLAW_DEEP_DIVE_CN.md`
- `default-agent-IDENTITY.md`
- `default-agent-SOUL.md`
- `docker-compose.local.yml`

已扫描常见密钥模式，未在这些待提交文件中发现真实明文凭据；命中的内容为示例占位符、默认开发密码或代码字段名。

## 7. 尚未执行/后续建议

1. 再执行一次最终只读安全复审，重点检查 Creator 确认门禁、三层委派 Scope、API key tier 和 Provider 密钥引导。
2. 在实际运行环境通过秘密管理方式设置 `FASTCLAW_BUILTIN_PROVIDER_API_KEY`；真实密钥不得提交到 Git。
3. 视需要把 Creator、Provider、三层 AgentTeam 拆分为聚焦 commits，再发起 PR/合并。
