#!/usr/bin/env bash
set -euo pipefail

FASTCLAW_URL="${FASTCLAW_URL:-http://127.0.0.1:8003}"
FASTCLAW_TOKEN="${FASTCLAW_TOKEN:-}"
MANAGER_AGENT_ID="${MANAGER_AGENT_ID:-}"
LEADER_AGENT_ID="${LEADER_AGENT_ID:-}"
WORKER_AGENT_IDS="${WORKER_AGENT_IDS:-}"
TEAM_ID="${TEAM_ID:-}"
TEAM_NAME="${TEAM_NAME:-CLI Demo Team $(date -u +%Y%m%d-%H%M%S)}"
CLEANUP_TEAM="${CLEANUP_TEAM:-0}"
TASK="${1:-请让团队分析当前项目风险，并输出负责人明确的执行清单。}"

if [[ -z "$FASTCLAW_TOKEN" ]]; then
  cat >&2 <<'EOF'
Usage (create a Team):
  FASTCLAW_TOKEN=<user-api-key> \
  MANAGER_AGENT_ID=<agt_manager> \
  LEADER_AGENT_ID=<agt_leader> \
  WORKER_AGENT_IDS=<agt_worker_a,agt_worker_b> \
  ./scripts/demo-agent-team.sh "your task"

Reuse an existing Team with TEAM_ID=<team_id>. Set CLEANUP_TEAM=1 to delete
a Team created by this script after the run.
EOF
  exit 2
fi

created_team=0
stream_file=$(mktemp)
cleanup() {
  rm -f "$stream_file"
  if [[ "$created_team" == "1" && "$CLEANUP_TEAM" == "1" && -n "$TEAM_ID" ]]; then
    curl -fsS -X DELETE \
      -H "Authorization: Bearer ${FASTCLAW_TOKEN}" \
      "${FASTCLAW_URL%/}/api/teams/${TEAM_ID}" >/dev/null || true
  fi
}
trap cleanup EXIT

if [[ -z "$TEAM_ID" ]]; then
  if [[ -z "$MANAGER_AGENT_ID" || -z "$LEADER_AGENT_ID" || -z "$WORKER_AGENT_IDS" ]]; then
    echo "MANAGER_AGENT_ID, LEADER_AGENT_ID and WORKER_AGENT_IDS are required when TEAM_ID is empty" >&2
    exit 2
  fi
  payload=$(python3 - "$TEAM_NAME" "$MANAGER_AGENT_ID" "$LEADER_AGENT_ID" "$WORKER_AGENT_IDS" <<'PY'
import json, sys
name = sys.argv[1]
manager = sys.argv[2]
leader = sys.argv[3]
workers = list(dict.fromkeys(item.strip() for item in sys.argv[4].split(",") if item.strip()))
if not 1 <= len(workers) <= 8:
    raise SystemExit("WORKER_AGENT_IDS must contain 1-8 distinct IDs")
print(json.dumps({
    "name": name,
    "description": "Created by scripts/demo-agent-team.sh",
    "managerAgentId": manager,
    "leaderAgentId": leader,
    "workerAgentIds": workers,
    "maxDelegations": 8,
}))
PY
  )

  response=$(curl -fsS \
    -H "Authorization: Bearer ${FASTCLAW_TOKEN}" \
    -H 'Content-Type: application/json' \
    -d "$payload" \
    "${FASTCLAW_URL%/}/api/teams")
  TEAM_ID=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])' <<<"$response")
  created_team=1
  printf 'Created Team: %s\n' "$TEAM_ID"
else
  printf 'Using Team: %s\n' "$TEAM_ID"
fi

printf 'Open Room: %s/teams/%s/room/\n\n' "${FASTCLAW_URL%/}" "$TEAM_ID"
message_payload=$(python3 - "$TASK" <<'PY'
import json, sys
print(json.dumps({"message": sys.argv[1]}))
PY
)

curl -fsSN \
  -H "Authorization: Bearer ${FASTCLAW_TOKEN}" \
  -H 'Content-Type: application/json' \
  -d "$message_payload" \
  "${FASTCLAW_URL%/}/api/teams/${TEAM_ID}/room/stream" | tee "$stream_file"

if ! grep -Eq '"type"[[:space:]]*:[[:space:]]*"done"' "$stream_file"; then
  echo "Team stream ended without a terminal done event" >&2
  exit 1
fi
printf '\nTeam run completed with terminal done.\n'
