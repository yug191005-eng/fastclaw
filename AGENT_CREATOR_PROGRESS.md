# FastClaw 当前修改进度（跨机器续开发快照）

> 更新时间：2026-07-24  
> 当前分支：`feat/light-agent-team`  
> 快照基线：`600c679 #LLM-2# feat: add lightweight agent teams`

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

使用项目要求的 Go 1.25.0 临时工具链：`/tmp/fastclaw-go1.25.0/go/bin/go`。

最新一轮已通过：

```bash
PATH=/tmp/fastclaw-go1.25.0/go/bin:$PATH go test ./...
PATH=/tmp/fastclaw-go1.25.0/go/bin:$PATH \
  go test -race ./internal/store ./internal/creator ./internal/agent/tools \
                ./internal/agent ./internal/gateway ./internal/api ./internal/setup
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

1. 在新机器 checkout 本快照分支后安装 Go 1.25+，重新运行全仓和 race 测试。
2. 再执行一次最终独立安全复审，重点检查 Creator mutation、API key tier、stale cache 和 admin bundle transaction。
3. 用户此前提出的“本机安装 Go”及“将 FastClaw 默认 provider 设置为当前 cc-switch provider”尚未执行；该请求在实施前被切换为提交快照任务。
4. 视需要把临时快照拆分为更聚焦的 commits，再发起 PR/合并。
