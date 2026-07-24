# FastClaw 项目深度介绍报告

> 目标：帮助第一次接触 `yug191005-eng/fastclaw` / `fastclaw-ai/fastclaw` 的研发、产品或集成方，快速建立对项目定位、架构、核心模块、运行路径和二次开发入口的系统认知。  
> 分析基于本地真实仓库 `/home/ec2-user/ygz-workspace/fastclaw`，当前分支 `dev`，最新提交 `36f2c88 Merge pull request #88 from G4614/codex/openai-provider-compat`。

---

## 1. 一句话定位

**FastClaw 是一个用 Go 编写的轻量级 AI Agent 运行时 / Agent Factory：它负责创建、管理和运行多个 AI Agent，并提供 LLM 调用、工具执行、沙箱隔离、会话记忆、技能系统、多渠道接入、Web 管理台和 OpenAI 兼容 API。**

官方 README 对它的定位是：

> “A lightweight AI Agent runtime written in Go.”  
> “Single binary - Any LLM - Multi-agent - Sandbox - Cloud-ready”

更具体地说，FastClaw 不是单纯的聊天 UI，也不是单一 bot 框架，而是一个面向“把 Agent 作为平台能力交付”的后端运行时。它既能作为自托管的 Agent 管理平台使用，也能作为上游 SaaS / bot / workflow 产品背后的 Agent 执行层。

---

## 2. 项目基本信息

### 2.1 仓库与版本

- 克隆地址：`gh repo clone yug191005-eng/fastclaw`
- 本地路径：`/home/ec2-user/ygz-workspace/fastclaw`
- 当前分支：`dev`
- 当前提交：`36f2c88`
- Go 模块：`github.com/fastclaw-ai/fastclaw`
- 许可证：FastClaw Community License，基于 Apache 2.0 但附带额外限制

### 2.2 技术栈

后端：

- Go 1.25+
- Cobra CLI
- 标准库 `net/http` + `http.ServeMux`
- SQLite / PostgreSQL
- Redis 可选，用于多副本场景下的消息总线与租约
- Docker / E2B / Boxlite 沙箱后端
- Telegram、Discord、Slack、Feishu、LINE 等 IM SDK
- MinIO/S3 兼容对象存储

前端：

- Next.js 16
- React 19
- TypeScript
- Tailwind CSS 4
- shadcn / Base UI / lucide-react
- streamdown / KaTeX / Mermaid 相关 Markdown 渲染组件

构建与发布：

- `Makefile`
- Docker multi-stage build
- GitHub Actions：`docker.yml`、`release.yml`
- GoReleaser 配置：`.goreleaser.yaml`

### 2.3 代码规模概览

本地静态扫描结果：

- 总文件数：约 522 个，排除 `.git`、构建目录、依赖目录
- Go 文件：约 292 个
- TSX 文件：约 87 个
- Markdown 文件：约 35 个
- Python 脚本：约 23 个
- 顶层主要目录：
  - `cmd/`
  - `internal/`
  - `web/`
  - `skills/`
  - `plugins/`
  - `deploy/`
  - `docs/`
  - `tools/`
  - `workspace/`

注意：当前执行环境没有安装 `go` 命令，因此本次没有实际运行 `go test ./...`；本文结论主要来自 README、文档和源码静态阅读。

---

## 3. 你应该如何理解 FastClaw

FastClaw 可以从四个层面理解：

```text
┌──────────────────────────────────────────────┐
│ Web Dashboard / CLI / OpenAI-compatible API   │
│ 管理台、命令行、上游 SaaS 集成接口             │
└──────────────────────┬───────────────────────┘
                       │
┌──────────────────────▼───────────────────────┐
│ Gateway Runtime                               │
│ 用户空间加载、Agent 管理、渠道、Cron、插件、API │
└──────────────────────┬───────────────────────┘
                       │
┌──────────────────────▼───────────────────────┐
│ Agent Runtime                                 │
│ ReAct loop、LLM Provider、工具、技能、记忆、会话 │
└──────────────────────┬───────────────────────┘
                       │
┌──────────────────────▼───────────────────────┐
│ Persistence / Sandbox / Object Store          │
│ SQLite/Postgres、workspace、Docker/E2B/Boxlite │
└──────────────────────────────────────────────┘
```

### 3.1 FastClaw 的核心抽象

| 抽象 | 含义 |
|---|---|
| User | FastClaw 平台用户，拥有 agents、API keys、sessions、configs |
| Agent | 一个可运行的 AI Agent，拥有 SOUL / IDENTITY / MEMORY / skills / model / tools |
| UserSpace | 某个用户视角下解析出来的运行空间，包括该用户可访问的 agents 和配置快照 |
| Session | 某个用户与某个 Agent 的对话历史，可绑定 channel/chat/project |
| Config | DB 中的分层配置，包含 provider、channels、settings、tools 等 |
| Skill | Agent 可加载的能力包，既有全局技能，也有 agent 私有技能 |
| Tool | Agent 可调用的函数能力，如文件、exec、web、cron、knowledge、image、tts 等 |
| Channel | IM 接入通道，如 Telegram / Discord / Slack / Feishu / LINE |
| Cron Job | Agent 自己或 UI 创建的定时任务，触发后通过 MessageBus 回灌给 Agent |
| Sandbox | 隔离执行环境，承载 exec/file 等危险工具调用 |
| Project Runtime | 编程 Agent 的“可运行项目预览”层，能启动 dev server 并暴露 preview URL |

---

## 4. 顶层目录解读

```text
fastclaw/
├── cmd/fastclaw/          # CLI 入口和子命令
├── internal/              # 后端核心实现
├── web/                   # Next.js 管理台 / Web Chat
├── skills/                # 内置技能包
├── plugins/               # 插件示例
├── tools/                 # 辅助工具，如 openclaw-plugin-bridge
├── docs/                  # 上游 API、Coding Agent Runtime 文档
├── deploy/                # Docker / Kubernetes 部署材料
├── workspace/             # 示例 Agent 系统文件
├── Makefile               # 构建、测试、发布入口
├── Dockerfile             # 多阶段构建镜像
└── README.md              # 项目主说明
```

### 4.1 `cmd/fastclaw/`：单二进制入口

FastClaw 的 CLI 入口位于：

- `cmd/fastclaw/main.go`
- `cmd/fastclaw/commands.go`
- `cmd/fastclaw/cmd_*.go`

主命令：

```bash
fastclaw
fastclaw gateway
fastclaw daemon start|stop|restart|status|logs|install|uninstall
fastclaw agents ...
fastclaw apikey ...
fastclaw provider ...
fastclaw skill ...
fastclaw channels ...
fastclaw cron ...
fastclaw projects ...
fastclaw tools ...
fastclaw usage ...
```

`main.go` 的默认行为是启动 gateway，默认端口 `18953`。它会：

1. 加载 `FASTCLAW_*` 环境配置；
2. 安装内置 skills；
3. 创建 Gateway；
4. 创建 Web Setup Server；
5. 创建 OpenAI-compatible API Server；
6. 注册 Coding Agent Project Runtime；
7. 启动 HTTP 服务。

### 4.2 `internal/`：核心后端

`internal/` 是项目真正的业务核心。扫描到的主要包如下：

| 包 | 作用 |
|---|---|
| `internal/gateway` | 运行时总控，负责 store、UserSpace、channels、cron、plugins、sandbox、bus |
| `internal/agent` | Agent ReAct loop、上下文构建、工具、技能、记忆、目标、事件流 |
| `internal/api` | OpenAI-compatible `/v1/*` API 和 WebSocket |
| `internal/setup` | Web dashboard 后端 API + 静态前端托管 |
| `internal/store` | SQLite/Postgres 统一持久层 |
| `internal/config` | 配置结构、分层解析、环境变量加载 |
| `internal/provider` | LLM provider 抽象，OpenAI / Anthropic / compatible |
| `internal/sandbox` | Docker / E2B / Boxlite 沙箱抽象与实现 |
| `internal/channels` | IM channel 管理和消息路由 |
| `internal/cron` | DB-backed 定时任务调度器 |
| `internal/plugin` | JSON-RPC 子进程插件系统 |
| `internal/runtime` | Coding Agent 项目 runtime / dev preview |
| `internal/toolproviders` | web_search / image_gen / tts 等工具 provider chain |
| `internal/auth` | Cookie session / API key 鉴权 |
| `internal/users` | 用户与 API key 管理 |
| `internal/usage` | token usage 计量与 quota |
| `internal/workspace` | workspace / object store 抽象 |

### 4.3 `web/`：管理台和 Agent UI

前端是 Next.js App Router 项目。典型页面包括：

```text
/admin/users
/admin/usage
/admin/chats
/agents
/agents/[id]
/agents/[id]/chat
/agents/[id]/chat/[session]
/agents/[id]/customize
/agents/[id]/knowledge
/agents/[id]/models
/agents/[id]/skills
/agents/[id]/channels
/agents/[id]/scheduler
/agents/[id]/project/[pid]
/providers
/models
/skills
/plugins
/tools
/cron
/apikeys
/settings/runtime
```

前端的职责是围绕 Agent 管理展开：Agent 列表、模型配置、技能、知识库、渠道、定时任务、会话历史、运行时预览等。

---

## 5. 启动链路：从 `fastclaw` 到 Web UI

核心入口在 `cmd/fastclaw/main.go`。

简化调用链如下：

```text
main()
  └─ rootCmd.Execute()
      └─ runGateway(port)
          ├─ config.LoadEnv()
          ├─ agent.InstallBundledSkills()
          ├─ gateway.New(env)
          │   ├─ store.New(...)
          │   ├─ workspace.Factory{...}
          │   ├─ bus.New / bus.NewRedis
          │   ├─ channels.NewManager
          │   ├─ cron.NewSchedulerFromStore
          │   ├─ plugin.NewManager
          │   └─ users.Accounts / usage.Meter / sandbox pool
          ├─ setup.NewServer(port)
          ├─ api.NewServer(...)
          ├─ runtime.NewManager(...)
          └─ webSrv.Run(ctx)
```

有几个关键设计点：

1. **Gateway 启动时不急着加载所有 Agent**  
   `internal/gateway` 注释明确说：Gateway 不在 boot 阶段加载任何 agents，而是 authenticated request 到来后按用户懒加载 `UserSpace`。

2. **DB 是主状态源**  
   README 写得很明确：数据库是 source of truth，除了 skill 文件夹。Agent 文件、sessions、apikeys、configs、channels 都在 DB 或 DB + workspace 存储中。

3. **Web UI 与 API 共用同一个运行态**  
   `setup.Server` 负责 dashboard API 和静态前端；`api.Server` 负责 `/v1/*`，它们都挂到同一个 HTTP mux 上。

4. **敏感启动环境变量会被 scrub**  
   `runGateway` 在读取 boot config 后调用 `config.ScrubBootSecrets()`，意图是减少 LLM 工具通过 `/proc/<pid>/environ` 泄露 DSN / object store secret 的风险。

---

## 6. 配置模型：env-only bootstrap + DB runtime config

FastClaw 不使用 `fastclaw.json`。README 和 `internal/config/config.go` 都强调：

```text
Bootstrap 设置：来自 FASTCLAW_* 环境变量
运行时配置：存在数据库 configs/channels/settings 等表中
```

### 6.1 关键环境变量

| 环境变量 | 默认值 | 作用 |
|---|---|---|
| `FASTCLAW_HOME` | `~/.fastclaw` | SQLite DB、skills、agent 文件根目录 |
| `FASTCLAW_PORT` | `18953` | Web UI / Gateway 端口 |
| `FASTCLAW_BIND` | `loopback` | `127.0.0.1` 或 `0.0.0.0` |
| `FASTCLAW_STORAGE_TYPE` | `sqlite` | `sqlite` 或 `postgres` |
| `FASTCLAW_STORAGE_DSN` | 空 | Postgres DSN；为空则 SQLite |
| `FASTCLAW_REDIS_ENABLED` | `false` | 是否启用 Redis 总线/租约 |
| `FASTCLAW_SANDBOX_ENABLED` | dashboard | 是否启用沙箱 |
| `FASTCLAW_SANDBOX_BACKEND` | dashboard | `docker` / `e2b` / `boxlite` |
| `FASTCLAW_OBJECT_STORE_*` | unset | S3/MinIO 对象存储配置 |
| `FASTCLAW_LOG_LEVEL` | `info` | 日志级别 |

### 6.2 分层配置

配置存在 DB 的 `configs` 表中，具有 scope 概念：

```text
system/global
  ↓
user
  ↓
agent
```

`scope` 包提供了：

- setting precedence：agent > user > system
- provider / channel / setting 的作用域解析
- timezone 和用户偏好解析

这使得 FastClaw 可以实现：

- 系统默认模型；
- 用户私有 provider；
- agent 独有模型/温度/沙箱配置；
- agent scope shadows system by name。

---

## 7. 持久层：统一 Store 接口

核心接口：`internal/store/store.go`。

`Store` 是一个很大的统一接口，覆盖：

- Users
- Web sessions
- Push devices
- API keys
- Agent records
- Sessions
- Projects
- Project runtimes
- Session messages
- Session events
- Agent files
- Knowledge chunks
- Configs
- Channels
- Cron jobs
- Channel leases
- Usage / quotas
- Agent goals

### 7.1 主要表

从源码和迁移逻辑看，核心表包括：

| 表 | 作用 |
|---|---|
| `users` | 平台用户、app_user、角色、配额等 |
| `web_sessions` | Web 登录 cookie session |
| `apikeys` | API keys，支持 admin/user/agent 类型 |
| `apikey_agents` | API key 与 agent ACL |
| `agents` | Agent 元数据、owner、public access 等 |
| `agent_files` | SOUL.md / IDENTITY.md / MEMORY.md 等系统文件 |
| `sessions` | 会话工作集，包含当前对话 JSON |
| `session_messages` | append-only 消息归档，保留完整历史 |
| `session_events` | 流式事件持久化，支持断线恢复 |
| `configs` | provider/settings/tools 等分层配置 |
| `channels` | IM 机器人绑定 |
| `channel_leases` | 多副本 channel poller 租约 |
| `cron_jobs` | Agent 定时任务 |
| `projects` | Agent workspace 项目分组 |
| `project_runtimes` | coding-agent live preview 运行实例 |
| `agent_knowledge_chunks` | Agent 知识库分块 |
| `token_usage_daily` / `token_usage_log` | token 用量统计 |
| `quotas` | 用户 quota |
| `agent_goals` | `/goal` 目标状态 |

### 7.2 SQLite 与 Postgres

`internal/store/database.go` 实现 `DBStore`。有几个工程化细节值得注意：

- SQLite 使用 `modernc.org/sqlite`，纯 Go 驱动；
- SQLite 强制 `MaxOpenConns=1`，避免多连接写入造成 `SQLITE_BUSY`；
- Postgres 允许较宽连接池；
- migrate 逻辑包含大量历史迁移函数，说明项目仍在快速迭代，但已经注意到了向后兼容。

---

## 8. Agent Runtime：FastClaw 的核心

Agent 核心位于 `internal/agent/`。

### 8.1 Agent 结构

`internal/agent/loop.go` 中的 `Agent` 结构非常大，说明它是系统中心。关键字段包括：

| 字段 | 含义 |
|---|---|
| `provider` | LLM provider |
| `registry` | 工具注册表 |
| `sessions` | 会话管理器 |
| `memory` | MEMORY.md / 长期记忆 |
| `ctxBuilder` | 系统提示词和上下文构建器 |
| `mcpMgr` | MCP 管理器 |
| `hooks` | hook 注册表 |
| `model` / `temperature` / `maxTokens` | 模型参数 |
| `sandboxPool` | session/project scoped 沙箱池 |
| `goalStore` | `/goal` 目标状态 |
| `projectRuntime` | coding-agent 项目运行时 |
| `meter` / `quotaStore` | 用量统计与 quota |
| `workspaceStore` | 产物与 workspace 持久化 |
| `skillsLearner` | 技能学习器 |

### 8.2 Agent Manager

`internal/agent/manager.go` 负责根据 `config.ResolvedAgent` 构建 Agent。

重要设计：

1. **Provider 可按 Agent 解析**  
   `providerForAgent` 会从 `rc.Model` 解析 `<provider>/<model>`，并从 agent merged providers 中取对应 API key / base URL。这样不同 Agent 可以使用不同 provider credentials。

2. **Manager 必须带 UserID**  
   `NewManager` 如果没有 `WithUserID` 会报错。这体现了 FastClaw 的多用户隔离设计：Agent 运行时必须知道 owner / chatter 所属 user scope。

3. **Store wiring 很完整**  
   `buildAgent` 会把 sessionStore、memoryStore、workspaceStore、dataStore、meter、quotaStore 等注入 Agent，使 Agent 工具不只是本地文件操作，而是连接到平台持久层。

4. **工具按能力动态注册**  
   有 dataStore 时注册 cron/timezone/preference/goal；有 workspaceStore 时启用对象存储技能；有 knowledge searcher 时注册知识搜索。

### 8.3 ReAct loop 与工具

工具集中在：

```text
internal/agent/tools/
```

扫描到的工具类型包括：

- file/read/write/list
- exec/bash session
- apply_patch
- web_fetch
- web_search
- memory_search
- knowledge_search
- load_skill
- skill_install
- image_gen
- tts
- cron
- goal/update_goal
- delegate/subagent
- message/send
- timezone/preference
- billing
- route

Agent 的大致处理路径可以理解为：

```text
用户消息 / API 请求 / channel inbound / cron fired
  ↓
Gateway processInbound / API handler / Web handler
  ↓
Agent.HandleMessage / HandleMessageStream / HandleWebChatStream
  ↓
ContextBuilder 构造系统 prompt + memory + skills + tools 描述
  ↓
Provider.Chat 或 Provider.ChatStream
  ↓
如果 LLM 返回 tool_calls：执行 registry 中的工具
  ↓
工具结果作为 tool message 追加回上下文
  ↓
继续迭代直到模型给出最终回答或达到 maxToolIterations
  ↓
写入 session / session_messages / usage / events
  ↓
通过 channel/web/API 返回
```

---

## 9. LLM Provider 层

核心位于 `internal/provider/`。

### 9.1 抽象

`provider.Message` 是内部统一消息结构，支持：

- role/content
- multimodal content parts
- tool calls
- thinking/reasoning
- timestamp
- RawAssistant
- Origin
- Provider / Model 审计字段

其中 `RawAssistant` 很关键：它保留 provider 原始 assistant message JSON，用于 prompt cache 和某些 provider 的 reasoning replay。

### 9.2 Provider 实现

目前主要实现：

- `OpenAIProvider`
- `AnthropicProvider`
- OpenAI-compatible API 通过 `NewProvider(apiKey, apiBase, apiType)` 统一构造

README 支持：OpenAI、Anthropic、Ollama、OpenRouter、Groq、DeepSeek、Mistral，以及任何 OpenAI-compatible API。

### 9.3 工程细节

`provider.go` 里自定义 HTTP client，设置 `ResponseHeaderTimeout=60s`，避免 SSE 建连后迟迟不返回 header 导致整个 chat queue 卡死。

这是一个很实际的生产问题处理：如果上游 LLM 挂住，后续同 agent 的消息会被串行队列阻塞。

---

## 10. API 层：两套接口

FastClaw 有两类 HTTP API。

### 10.1 `/v1/*`：上游应用集成 API

文档：`docs/upstream-api.md`。核心接口：

| 接口 | 作用 |
|---|---|
| `POST /v1/chat/completions` | OpenAI-compatible chat，支持 stream |
| `GET /v1/agents` | 查看当前 API key 可访问的 agents |
| `POST /v1/users` | 显式创建 upstream app_user |
| `GET /v1/usage` | 查询用量 |
| `PUT /v1/quota` / `GET /v1/quota` / `DELETE /v1/quota` | 配额管理 |
| `/ws` | WebSocket gateway |

`/v1/chat/completions` 是 OpenAI-compatible，但增加了 FastClaw 扩展字段：

```json
{
  "agent_id": "agt_...",
  "user": "upstream-user-123",
  "params": {},
  "images": [],
  "imageUrls": [],
  "attachments": []
}
```

`user` 字段和 `X-Fastclaw-End-User` header 可以把请求映射到 app_user，实现上游 SaaS 自有用户与 FastClaw 隔离用户的绑定。

### 10.2 `/api/*`：Dashboard / 管理 API

`internal/setup/server.go` 注册了约 124 条路由，覆盖：

- 登录/注册/onboarding
- 当前用户资料
- provider/config/settings
- chat/stream/history/sessions
- agents CRUD
- agent files/system files/knowledge files
- projects/runtime/preview
- channels/webhooks
- skills/plugins/tools
- cron jobs
- API keys
- users/admin/usage

这是 Web 管理台的主要后端。

---

## 11. Web 管理台

Web UI 位于 `web/`，Next.js 16 + React 19。

核心能力：

- 平台概览
- Agent 列表与 Agent 详情
- Agent Chat / Session 管理
- 自定义 SOUL / IDENTITY / MEMORY 等系统文件
- Knowledge 文件上传
- Skills 安装与管理
- Models / Providers 配置
- Channels 配置
- Cron / Scheduler
- API keys
- Admin 用户/用量/聊天管理
- Runtime / Coding Agent preview

从页面路径看，FastClaw 的产品形态已经比较接近“多租户 Agent 管理平台”，而不是单机 CLI 工具。

---

## 12. Channel 系统：把 Agent 接到 IM 平台

核心包：`internal/channels/`。

### 12.1 支持通道

README 中明确支持：

- Telegram
- Discord
- Slack
- Feishu
- LINE
- WeChat 相关代码也存在 channel login/status 路由
- Web channel
- Plugin channel

### 12.2 MessageBus 路由

简化模型：

```text
Channel adapter 收到外部消息
  ↓
bus.InboundMessage
  ↓
Gateway processInbound
  ↓
Agent runtime
  ↓
bus.OutboundMessage
  ↓
channels.Manager.routeOutbound
  ↓
对应 Channel.SendMessage
```

`channels.Manager` 用 `channel:accountID` 做路由 key。对于 Telegram、Discord、Slack、Feishu long-conn 等 polling/长连接型适配器，使用 singleton + lease 机制，避免多副本部署时同一个 bot 被多个进程同时消费。

### 12.3 多副本协调

- `channel_leases` 表保存 holder；
- `redis` 可选用于消息总线；
- `ChannelChecker` 被 cron scheduler 用于判断目标 channel 是否还在线。

---

## 13. Cron / 定时任务

核心包：`internal/cron/`。

Cron 支持三类：

| 类型 | 示例 | 含义 |
|---|---|---|
| exact | `14:30` | 每天固定时间 |
| interval | `5m`, `1h` | 间隔执行 |
| cron | `*/5 * * * *` | cron 表达式 |

DB-backed scheduler 会：

1. 从 DB 查询 due jobs；
2. 通过 `LockCronJob` 加锁，避免多副本重复执行；
3. 检查 channel 是否存在；
4. 把定时任务变成 inbound message 发到 bus；
5. 更新 next_run；
6. 如果目标 channel 连续缺失，累计失败次数，超过阈值自动删除。

Agent 侧的 cron tool 在有 dataStore 时才注册，因此用户可以在对话中说“每天 9 点提醒我”，Agent 通过工具写入 `cron_jobs`。

---

## 14. Sandbox 系统

核心包：`internal/sandbox/`。

抽象接口：

```go
type Executor interface {
    Exec(ctx, command, timeout)
    ReadFile(ctx, path)
    WriteFile(ctx, path, content)
    ListDir(ctx, path)
    Backend() string
    Close() error
}
```

支持后端：

- Docker
- E2B
- Boxlite

关键设计：

1. **按 Agent / Project / Session 隔离**  
   `ExecutorPool.Get(ctx, agentID, projectID, sessionID)` 会按作用域获取沙箱。

2. **Project 覆盖 Session 隔离**  
   普通会话隔离在 session workspace；同一个 project 下的多个 session 共享 workspace 和 runtime。

3. **远端 workspace 同步**  
   对 E2B / Boxlite 这种非 host bind mount 的后端，需要把 sandbox 内文件同步回 workspace store。

4. **PortExposer 支持 preview**  
   Coding Agent Runtime 依赖 `ExposePort` 暴露 dev server。

这是 FastClaw 安全边界的关键部分：exec / file 类工具不应该随意落到宿主机，尤其在 hosted/cloud 模式中。

---

## 15. Coding Agent Project Runtime

文档：`docs/coding-agent-runtime.md`。这是 FastClaw 很有特色的一层。

它解决的问题是：让 Agent 不只是“写代码”，还可以：

1. 创建/绑定一个 project；
2. 从模板 scaffold 项目；
3. 启动 dev server；
4. 返回 preview URL；
5. 用户继续聊天，Agent 修改文件；
6. HMR / dev server 实时反映修改。

核心表：

- `projects`
- `project_runtimes`

核心 API：

| 路径 | 作用 |
|---|---|
| `GET /api/agents/{id}/projects/{pid}/runtime` | 查询 runtime 状态 |
| `POST /api/agents/{id}/projects/{pid}/runtime/up` | 启动/创建 runtime |
| `POST .../sleep` | 休眠容器 |
| `POST .../wake` | 唤醒容器 |
| `DELETE .../runtime` | 停止并删除 runtime 记录 |
| `GET .../preview` | 获取 preview URL |
| `GET .../runtime/logs` | 获取日志 |

Agent 工具侧会出现：

- `start_app_preview`
- `app_preview_logs`

该能力让 FastClaw 可以作为“coding agent SaaS”的底层 runtime。

---

## 16. Plugin 系统

核心包：`internal/plugin/`。

插件模型：

- 每个插件目录有 `plugin.json`；
- 插件作为子进程运行；
- 使用 JSON-RPC 通信；
- 支持 capabilities：channel、tool、provider、hook；
- 可以通过配置启用/禁用；
- 插件可以发 notification，例如 `chat.send`。

示例目录：

```text
plugins/
├── fastclaw-plugin-demo
├── mem0
├── openclaw-plugin-demo
└── post-turn-echo-demo
```

插件系统让 FastClaw 可以扩展：

- 新 channel；
- 新工具；
- post-turn hook；
- 外部 memory provider。

---

## 17. Skills 系统

内置技能位于：

```text
skills/
├── code-runner
├── data-analysis
├── fastclaw-api-integration
├── fastclaw-skill-guide
├── fastclaw-skill-learner
├── find-skills
├── image-gen
├── skill-creator
├── translation
└── web-search
```

构建时 `Makefile` 的 `bundle-skills` 会把部分技能复制到：

```text
internal/agent/bundled_skills/
```

Agent Runtime 通过 `SkillsLoader` 将 skills 加入系统提示词，并让工具 `load_skill` 在运行时加载具体技能内容。配置里还支持每个 skill / 每个 agent 的 env injection，例如 FAL_KEY、REPLICATE_API_TOKEN 等。

---

## 18. 安全模型与隔离边界

FastClaw 的安全设计主要体现在这些地方：

### 18.1 用户隔离

- 所有请求必须由 auth middleware 解析出真实 `user_id`；
- `config.UserIDFromContext` 没有默认用户 fallback；
- app_user 通过 API key + external_id 绑定；
- sessions / memory / usage / preferences 都按 user/agent 隔离。

### 18.2 API key ACL

API key 类型：

| 类型 | 范围 |
|---|---|
| admin | 平台级自动化 |
| user | 某个 owner 下的 agents |
| agent | 显式授权的 agent 子集 |

`/v1/chat/completions` 会检查 `Identity.CanAccessAgent`，越权 agent 返回 404 而不是 403，避免泄露 agent 是否存在。

### 18.3 沙箱隔离

执行工具通过 sandbox Executor：

- Docker / E2B / Boxlite；
- session/project scoped workspace；
- sandbox required 时不允许 fallback 到 host shell；
- 远端 sandbox 文件需要同步回 durable workspace。

### 18.4 敏感配置处理

- 启动后 scrub boot secrets；
- provider credentials 存在 DB config 或 env 引用；
- 插件 config schema 标记 sensitive；
- 对多渠道 token 做验证后保存。

---

## 19. 构建、运行与测试

### 19.1 安装/运行

README 推荐：

```bash
curl -fsSL https://raw.githubusercontent.com/fastclaw-ai/fastclaw/main/install.sh | bash
fastclaw
```

本地源码构建：

```bash
make build
make install
```

后台运行：

```bash
fastclaw daemon start
fastclaw daemon status
fastclaw daemon stop
fastclaw daemon install
```

默认 Web UI：

```text
http://localhost:18953
```

### 19.2 构建流程

`Makefile` 的 `build`：

```text
build-web
  cd web && pnpm install --frozen-lockfile && pnpm build
  cp web/out internal/setup/web

bundle-skills
  copy skills into internal/agent/bundled_skills

CGO_ENABLED=0 go build -o bin/fastclaw ./cmd/fastclaw
```

### 19.3 Docker

Dockerfile 三阶段：

1. Node 22 alpine 构建 Web UI；
2. Go 1.25 alpine 构建 fastclaw binary；
3. Alpine runtime，复制 binary 和 skills，暴露 18953。

默认：

```text
FASTCLAW_HOME=/data/.fastclaw
HOME=/data
ENTRYPOINT fastclaw
CMD gateway
```

### 19.4 测试

Makefile：

```bash
make test
# 实际为 go test ./...
```

本次分析环境没有 `go` 命令，无法实际跑测试。源码中测试分布较广，尤其：

- `internal/agent`：Agent、tools、memory、goals、skills、slash 等；
- `internal/store`：迁移、cron、session、knowledge、channel lease；
- `internal/provider`：OpenAI/Anthropic 序列化、retry、raw assistant；
- `internal/setup`：handlers、skills、knowledge；
- `internal/sandbox`：生命周期与 E2B 相关测试；
- `internal/scope`：配置优先级和 timezone；
- `cmd/fastclaw`：apikey CLI。

---

## 20. 典型请求链路

### 20.1 Web Chat 链路

```text
浏览器 /agents/{id}/chat
  ↓
POST /api/chat/stream
  ↓
setup.Server.handleChatStream
  ↓
UserResolver.UserSpaceFor(userID)
  ↓
Agent Manager 找到 agent
  ↓
Agent.HandleWebChatStream
  ↓
Provider.ChatStream + tools loop
  ↓
agent.EventHub / SSE
  ↓
浏览器实时显示 tokens/tool events
```

### 20.2 OpenAI-compatible API 链路

```text
POST /v1/chat/completions
Authorization: Bearer <FastClaw API key>
  ↓
auth.Resolver 解析 API key / app_user
  ↓
api.Server.userSpaceFor
  ↓
resolveAgent(agent_id/header/default)
  ↓
附件落盘到 session workspace
  ↓
Agent.HandleMessageStream 或 full response
  ↓
OpenAI SSE / JSON 返回
```

### 20.3 IM Channel 链路

```text
Telegram / Discord / Slack / Feishu / LINE inbound
  ↓
Channel adapter
  ↓
bus.InboundMessage
  ↓
Gateway processInbound
  ↓
UserSpaceFor(owner/chatter)
  ↓
Agent.HandleMessage
  ↓
bus.OutboundMessage
  ↓
channels.Manager.routeOutbound
  ↓
Channel.SendMessage
```

### 20.4 Cron 链路

```text
Agent 工具 create_cron_job / UI 创建 cron row
  ↓
store.cron_jobs
  ↓
cron.Scheduler.pollStore
  ↓
LockCronJob
  ↓
构造 bus.InboundMessage
  ↓
Gateway / Agent 正常处理
  ↓
通过原 channel/chat 返回结果
```

### 20.5 Coding Agent Preview 链路

```text
用户创建 Project 或 loose chat
  ↓
Agent 获得 projectRuntime 工具
  ↓
start_app_preview
  ↓
runtime.Manager.Up
  ↓
scaffold template + start dev server
  ↓
ExposePort / preview URL
  ↓
用户继续聊天 → Agent 修改 workspace 文件 → HMR 生效
```

---

## 21. 适合用 FastClaw 做什么

### 21.1 自托管 Agent 平台

适合团队内部部署，用来创建多个专用 Agent：研发助手、数据分析助手、运营助手、客服助手等。

### 21.2 上游 SaaS 的 Agent runtime

`docs/upstream-api.md` 明确面向 SaaS、bot、marketplace、workflow product。上游产品保留自己的用户体系，FastClaw 提供：

- Agent 执行；
- memory；
- tools；
- usage/quota；
- 多 agent 管理；
- OpenAI-compatible API。

### 21.3 多渠道 bot 后端

通过 channels，一个 Agent 可以同时接 Telegram、Discord、Slack、Feishu、LINE 等。

### 21.4 Coding Agent / App Builder 后端

通过 project runtime 和 preview，FastClaw 可以支撑“用户一句话生成/修改 Web 应用并实时预览”的产品形态。

---

## 22. 项目优势

1. **单二进制交付**  
   Go 后端 + 静态 Web UI embed，部署简单。

2. **多用户/多 Agent 是一等公民**  
   不是事后加权限，而是 Store、UserSpace、Config、API key 都围绕多租户设计。

3. **运行时能力完整**  
   LLM、tools、skills、memory、cron、channels、sandbox、plugin 都在一个系统内闭环。

4. **既有 UI，又有 API，又有 CLI**  
   适合手动管理、自动化和上游集成三种场景。

5. **关注生产问题**  
   如 LLM HTTP header timeout、SQLite 单连接、channel lease、cron lock、session events 恢复、secret scrub 等。

6. **Coding Agent 方向有清晰设计**  
   `docs/coding-agent-runtime.md` 说明项目不仅是通用聊天 Agent，还在向“可运行项目生成/预览”演进。

---

## 23. 风险与复杂点

1. **代码仍在快速迭代**  
   store migration 很多，说明 schema 变化频繁；二次开发要重视迁移兼容。

2. **Agent loop 文件很大**  
   `internal/agent/loop.go` 超过 3000 行，承担了大量职责；新贡献者理解成本较高。

3. **运行依赖多**  
   完整体验涉及 Go、Node/pnpm、SQLite/Postgres、Docker/E2B/Boxlite、LLM provider、IM tokens、对象存储、Redis 等。

4. **渠道和权限模型复杂**  
   owner、chatter、app_user、channel owner、agent owner、API key ACL、public agent 之间的关系需要认真理解。

5. **Hosted SaaS 许可证限制**  
   License 明确限制“作为面向无关组织的多租户 FastClaw SaaS 托管”，商业化前需要确认授权。

6. **本次未跑测试**  
   当前机器缺少 `go`，无法验证 `go test ./...`。如果要进入开发，应先准备 Go 1.25+ 环境并跑测试。

---

## 24. 推荐阅读顺序

如果你要快速熟悉项目，建议按这个顺序读：

1. `README.md`  
   了解产品定位、使用方式、配置理念。

2. `cmd/fastclaw/main.go`  
   看启动链路和各大模块如何组装。

3. `internal/gateway/gateway.go`  
   理解运行时总控、store、channel、cron、plugin、sandbox 如何初始化。

4. `internal/store/store.go` + `internal/store/database.go`  
   理解数据模型和持久化边界。

5. `internal/config/config.go` + `internal/scope/`  
   理解配置作用域、provider/model/channel/settings 的合并逻辑。

6. `internal/agent/manager.go`  
   理解 Agent 如何被构造、store/tool/sandbox 如何注入。

7. `internal/agent/loop.go`  
   深入 Agent loop、上下文、工具调用、streaming、memory。

8. `internal/agent/tools/`  
   理解工具能力和风险边界。

9. `internal/api/openai.go` + `docs/upstream-api.md`  
   理解上游应用如何接入。

10. `internal/setup/server.go` + `web/src/app/`  
    理解 Web 管理台和 dashboard API。

11. `internal/channels/` + `internal/cron/`  
    理解外部 IM 和定时任务。

12. `docs/coding-agent-runtime.md` + `internal/runtime/`  
    理解 Coding Agent / Preview 能力。

---

## 25. 二次开发入口建议

### 25.1 增加一个新的 LLM provider

关注：

```text
internal/provider/
internal/config/config.go
web/src/app/providers/page.tsx
```

需要实现 provider.Provider 接口，处理 Chat / ChatStream / ToolCalls / Usage / RawAssistant。

### 25.2 增加一个新的工具

关注：

```text
internal/agent/tools/registry.go
internal/agent/tools/*.go
internal/agent/manager.go
```

如果工具需要持久化，就要从 Manager 注入 store；如果工具需要外部 provider chain，关注 `internal/toolproviders/`。

### 25.3 增加一个新的 IM channel

关注：

```text
internal/channels/
internal/gateway/channel_register.go 类文件
internal/setup/handlers_agent_channels.go
web/src/app/agents/[id]/channels/page.tsx
```

要实现 Channel 接口：Start、SendMessage、Name、AccountID 等，并考虑 singleton lease。

### 25.4 增加 Dashboard 页面

关注：

```text
web/src/app/...
web/src/lib/api.ts
internal/setup/server.go
internal/setup/handlers_*.go
```

后端 route 用 `net/http` 的 method pattern，如：

```go
mux.HandleFunc("GET /api/agents/{id}/...", auth(handler))
```

### 25.5 修改数据模型

关注：

```text
internal/store/store.go
internal/store/database.go
internal/store/*_test.go
```

需要同时考虑 SQLite/Postgres 兼容、迁移幂等、索引、已有数据迁移。

---

## 26. 最小运行路径

如果你只想把项目跑起来：

```bash
# 需要 Go 1.25+、Node 22+、pnpm
cd /home/ec2-user/ygz-workspace/fastclaw
make build
./bin/fastclaw
```

然后打开：

```text
http://localhost:18953
```

如果要只作为上游 API runtime：

1. 启动 FastClaw；
2. 通过 UI 或 CLI 创建用户、Agent、Provider；
3. 创建 API key；
4. 上游应用调用：

```http
POST /v1/chat/completions
Authorization: Bearer <fastclaw-api-key>
Content-Type: application/json
```

---

## 27. 总结

FastClaw 是一个相当完整的 Agent runtime 平台。它的核心价值不在于“做一个聊天页面”，而在于把生产级 Agent 需要的周边能力整合成一个可部署、可管理、可扩展的系统：

- 多 Agent 管理；
- 多用户隔离；
- LLM provider 抽象；
- 工具与技能系统；
- 沙箱执行；
- 会话、记忆、知识库；
- 多渠道 IM；
- Cron 定时任务；
- API key 与上游 SaaS 集成；
- Web 管理台；
- Coding Agent runtime / preview。

如果你是第一次接触这个项目，建议先把它理解为：

> **一个面向 Agent 产品化的“后端操作系统”：Web UI 用于管理，OpenAI-compatible API 用于集成，Gateway/Agent Runtime 用于执行，Store/Sandbox/Channels/Plugins 用于把 Agent 变成可长期运行的服务。**

后续如果要深入贡献，最值得优先掌握的是三条主线：

1. `Gateway → UserSpace → Agent Manager → Agent Loop` 的运行链路；
2. `Store / Config / Scope` 的多租户数据模型；
3. `Tools / Sandbox / Skills / Channels` 的扩展边界。
