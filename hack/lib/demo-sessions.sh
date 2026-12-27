#!/usr/bin/env bash
# Emit only sessions belonging to this demo's server and managed agents.
mcpruntime_demo_session_names() {
  local server="$1" globex="$2" techcorp="$3"
  jq -r --arg server "$server" --arg globex "$globex" --arg techcorp "$techcorp" '
    (.sessions // .) | .[] | select(.server_ref.name == $server) |
    select((.subject.agent_id == $globex and $globex != "") or (.subject.agent_id == $techcorp and $techcorp != "")) | .name'
}
