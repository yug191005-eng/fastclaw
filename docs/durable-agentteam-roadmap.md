# Durable AgentTeam delivery roadmap

This roadmap orders the remaining work so transport expansion does not hide
state-machine or recovery defects. Each phase has an explicit exit gate; Matrix
work starts only after the local durable workflow passes the production
reliability gate.

## Phase 1 — Durable workflow MVP (complete)

Delivered:

- Database-backed Project, Task, dependency, Loop iteration, event, and Outbox state.
- Optimistic concurrency and transactional event/Outbox writes.
- Recoverable DAG promotion, delivery fencing, retry, and Agent postconditions.
- Closed revision workflow and bounded immutable LOOP decisions.
- Active-project Team topology protection.

Exit gate: DAG, revision, blocking, LOOP stop, cancellation, and replay converge
from persisted state without relying on an HTTP request remaining alive.

## Phase 2 — Workflow control plane

### Phase 2A: owner-scoped HTTP API (complete)

The first API slice exposes:

- `GET /api/teams/{id}/projects`
- `GET /api/teams/{id}/projects/{projectId}`
- `GET /api/teams/{id}/projects/{projectId}/events?afterSequence=N`
- `POST /api/teams/{id}/projects/{projectId}/transition`
- `GET /api/teams/{id}/outbox?status=failed&limit=100`
- `POST /api/teams/{id}/outbox/{eventId}/retry`

Project detail includes tasks, dependency edges, and Loop iterations. Mutations
are limited to pause, resume, and cancel, require `expectedVersion`, and go
through `teamflow.Service`. Resume writes a durable reconciliation event and
also attempts immediate ready-task promotion. Failed deliveries retain
`lastError`; manual retry is owner/Team scoped and atomically resets lease and
retry state.

These endpoints reject Agent API keys and read-only impersonation. They do not
inherit the process-local Team Room's single-replica restriction because their
coordination primitives are database CAS and Outbox leases.

### Phase 2B: Team Room workflow UI (MVP complete)

The Team Room now includes a responsive Project panel with:

- Project mode, status, goal, acceptance contract, and version.
- DAG nodes and dependency edges.
- Task assignee, attempt, version, result, revision feedback, and dwell state.
- LOOP iteration history, max iterations, decisions, summaries, and stop reason.
- Event timeline pagination.
- Outbox pending/processing/failed views, dead-letter reason, and retry action.
- Pause, resume, and cancel actions with visible CAS-conflict refresh behavior.
- Team delete blockers that link directly to the active Project.

Exit gate: an owner can inspect and operate a workflow without using Agent tools
or direct database access, and stale browser mutations cannot overwrite newer
state. The MVP meets this gate through versioned mutations, conflict refresh,
and owner-scoped delivery replay.

## Phase 3 — Reliability and production verification

### 3.1 Full organization-chain E2E

Build a deterministic fake provider test that runs:

1. Human request to Manager.
2. Manager creates/activates a Project.
3. Leader creates the DAG and delegates ready work.
4. Worker runs and submits.
5. Leader requests revision or accepts.
6. Revision returns to the same Worker session with feedback.
7. Acceptance promotes downstream tasks.
8. Manager observes completion and records the terminal Project decision.

Implemented: `TestDurableTeamDAGRevisionPromotionCompletesEndToEnd` drives the
real Manager/Leader/Worker Agent tool loops with a deterministic provider,
LocalTransport, dispatcher, transactional Outbox, and DB-backed sessions. It
asserts revision context continuity, downstream promotion, ordered events,
Project completion, and a fully delivered Outbox.

Cover DAG success, revision, blocked/interrupted work, cancellation, LOOP
continue/stop, and max-iteration termination.

### 3.2 Crash and replay matrix

Add deterministic failpoints and restart from the same database at least at:

- State/event/Outbox commit, before HTTP response.
- Outbox claim, before Agent invocation.
- During Agent invocation, before durable state progress.
- State progress, before Outbox Ack.
- Leader acceptance, before synchronous DAG promotion.
- Project resume, before synchronous reconciliation.
- Lease expiry while a stale dispatcher is still running.

Implemented first recovery slice: file-backed SQLite restart tests now cover a
crash after claim and a crash after durable ready-task promotion but before
Outbox Ack. Both assert lease reclaim, stale-owner fencing, terminal Ack, and a
single idempotent `task_ready` event. Agent-invocation failpoints and the full
organization-chain fake-provider E2E remain next.

For every point, assert at-least-once delivery, fencing of stale owners, no
invalid duplicate transition, and eventual convergence after restart.

### 3.3 PostgreSQL CI and migrations

- Run Store, TeamFlow, dispatcher, and API integration suites against PostgreSQL.
- Test fresh schema creation and upgrades from the last released schema.
- Run migrations repeatedly to prove idempotence.
- Exercise concurrent claim with `FOR UPDATE SKIP LOCKED`, CAS conflicts, lease
  expiry, and owner-scoped replay under real PostgreSQL locking.
- Make PostgreSQL workflow tests a required CI check.

### 3.4 Metrics and operational diagnostics

Expose bounded-cardinality metrics for:

- Outbox rows by destination and status.
- Claim-to-Ack latency and retry count.
- Terminal failures and manual requeues.
- Oldest pending/processing delivery age.
- Tasks by status and task status dwell time.
- Project completion/cancellation duration.
- CAS conflicts and reconciliation failures.

Do not use user, Team, Project, Task, or event IDs as metric labels. Keep IDs in
structured logs and the authenticated event timeline instead.

### 3.5 Deployment smoke test

Build and run the current branch in a real local multi-Agent deployment. Execute
one DAG with revision and one LOOP with stop, restart the gateway during active
work, inspect the UI/API timeline, replay one forced failed delivery, and verify
that terminal state matches the persisted event history.

Phase 3 exit gate: SQLite and PostgreSQL CI pass; the crash matrix converges;
metrics expose backlog and dead letters; and the deployment smoke test survives
a gateway restart without manual database repair.

## Phase 4 — Matrix transport

Phase 4 starts only after the Phase 3 exit gate passes.

### 4.1 Transport registry and contract

- Select transport by configured destination instead of constructing
  `LocalTransport` directly in the dispatcher.
- Keep `teamflow.TeamTransport` as the behavioral contract.
- Run one transport contract suite against Local and Matrix implementations.
- Keep all state mutation behind authenticated `teamflow.Service` methods.

### 4.2 Matrix persistence

Design migrations for:

- Agent/Team Matrix identities.
- Manager, Leader, and Team room mappings.
- Per-account sync cursor/next batch token.
- Inbound event deduplication and processing status.
- Matrix event ID to durable workflow event/idempotency key correlation.

All mappings must be owner scoped and unique. Cursor advancement and inbound
deduplication must be transactional so restart cannot skip or duplicate a
workflow mutation.

### 4.3 Structured event envelope

Every workflow-related Matrix event carries or resolves to:

- `projectId`
- `taskId` when applicable
- `eventType`
- `idempotencyKey`
- sender identity and mapped Team/room

Treat message content as untrusted input. Authorization comes from persisted
identity/room membership and the TeamFlow transition rules, never from IDs
claimed only inside the event body.

### 4.4 Sync, replay, and failure behavior

- Backfill from the persisted cursor after restart.
- Deduplicate redelivered Matrix events.
- Convert outbound transient errors into leased Outbox retry.
- Mark permanent identity/room/membership errors with actionable `lastError`.
- Preserve ordering where the workflow requires it without globally serializing
  unrelated Teams.
- Verify Local and Matrix transports produce equivalent durable outcomes.

Phase 4 exit gate: Matrix restart/replay tests, transport contract tests, and a
real Manager Room → Leader Room → Team Room workflow all pass with event dedup,
owner isolation, and no direct database mutation from inbound handlers.

## Delivery order

1. Finish Phase 2B UI on the current HTTP control plane.
2. Implement Phase 3 E2E and crash failpoints.
3. Add PostgreSQL CI, metrics, and deployment smoke automation.
4. Freeze the transport contract and schema design.
5. Implement and validate MatrixTransport.
