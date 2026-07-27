# FastClaw AgentTeams architecture

FastClaw follows the organizational boundaries of the open-source AgentTeams
project while using an in-process Web runtime instead of Matrix, containers,
and object storage.

## Resource model

```text
User organization
└── one global Manager
    ├── Team A
    │   └── one Team Leader
    │       ├── Worker A1
    │       └── Worker A2
    └── Team B
        └── one Team Leader
            ├── Worker B1
            └── Worker B2
```

The following invariants are enforced by the server:

- All Teams owned by one user share the same global Manager.
- Every Team has exactly one Leader.
- A Leader or Worker belongs to exactly one Team.
- The Manager cannot delegate directly to a Team Worker.
- A Leader can delegate only to Workers in that Leader's Team.
- Workers cannot recursively delegate.

## Coordination turns

Team coordination is event-driven, not invocation-count driven. The Manager or
Leader may contact a subordinate again when there is substantive new work, a
question, a decision, a blocker response, verification, or a revision.
Acknowledgement-only loops are forbidden by the trusted runtime contract.

FastClaw does not impose a Team-level Leader or Worker call counter. Runaway
execution is bounded by the Agent runtime's tool-iteration, cancellation, and
wall-time limits.

A Web Team Room request starts one Manager runtime turn. Longer projects continue
outside that HTTP request through database-backed ProjectFlow/TaskFlow state and
the transactional Outbox dispatcher, which can asynchronously wake the Leader,
Workers, and Manager in stable project/task sessions.

The database is the workflow source of truth: `team_projects` stores DAG/LOOP
contracts, `team_tasks` and dependency edges store execution state,
`team_loop_iterations` stores immutable bounded review decisions, `team_events`
is the append-only audit timeline, and `team_outbox` provides leased,
at-least-once delivery. A Loop iteration represents dispatch, result collection,
Leader evaluation, and an explicit continue/stop decision rather than a raw LLM
call. `maxIterations` bounds these complete business iterations; Agent runtime
tool-iteration and wall-time limits independently bound each model turn.

## Runtime mapping

| Open-source AgentTeams | FastClaw lightweight runtime |
| --- | --- |
| Manager/Leader/Worker Matrix identities | FastClaw Agent IDs |
| Leader Room and Team Room events | authenticated Team Room stream and lifecycle events |
| Matrix membership boundary | trusted `teamctx.Scope` allowlist |
| Worker containers | process-local Agent instances |
| Matrix timeline | Team Room chat history for human-visible conversation; `team_events` for the authoritative workflow timeline |
| Durable transport delivery | transactional `team_outbox` with lease, retry, fencing, and postcondition checks |
| Runtime safety | Agent tool-iteration, cancellation, wall-time limits, plus LOOP `maxIterations` for business rounds |

This mapping preserves organization and authorization semantics. It does not
claim that an in-process request is equivalent to the open-source system's
asynchronous container and Matrix infrastructure.
