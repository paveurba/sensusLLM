#!/bin/sh
# Test client: ask an agent of the sensusLLM server, as the car will later.
#   SENSUSLLM_TOKEN=... tools/ask.sh claude "What is the capital of Latvia?"
#   SENSUSLLM_TOKEN=... tools/ask.sh agents      list the agents and their versions
#   SENSUSLLM_TOKEN=... tools/ask.sh check       network and a tiny question to each agent
# SENSUSLLM_URL defaults to http://127.0.0.1:8095 (run it on the server, or through an SSH tunnel).
set -eu
url=${SENSUSLLM_URL:-http://127.0.0.1:8095}
: "${SENSUSLLM_TOKEN:?set SENSUSLLM_TOKEN to one of CAR_TOKENS}"
auth="Authorization: Bearer $SENSUSLLM_TOKEN"
case "${1:-}" in
  agents) curl -sS -H "$auth" "$url/v1/agents" ;;
  check)  curl -sS -X POST -H "$auth" "$url/v1/check" ;;
  claude|gemini|codex)
    [ $# -ge 2 ] || { echo "usage: $0 claude|gemini|codex \"question\"" >&2; exit 2; }
    body=$(python3 -c 'import json,sys; print(json.dumps({"agent":sys.argv[1],"question":sys.argv[2]}))' "$1" "$2")
    curl -sS -X POST -H "$auth" -H "Content-Type: application/json" --data "$body" "$url/v1/ask" ;;
  *) echo "usage: $0 agents | check | claude|gemini|codex \"question\"" >&2; exit 2 ;;
esac
echo
