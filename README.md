# sensusLLM

An AI agent for the Volvo Sensus head unit (IHU 3.2, Windows CE 7, Qt 5.1), with the car's radio as a thin client and the agents running on your own server. Unofficial, not affiliated with Volvo, Apple, Anthropic, Google or OpenAI.

**Status: pilot.** Only the server exists so far: it runs the native agent CLIs (Claude Code, Gemini CLI, Codex) in Docker and answers one question at a time over HTTP. Nothing runs in the car yet. The plan, what an independent review found, and the order of the next steps are in [docs/plan.md](docs/plan.md).

## Layout

```
server/                 the pilot server (Go), with the agent CLIs installed in its Docker image
  Dockerfile            pinned CLI versions (CLAUDE_CODE_VERSION, GEMINI_CLI_VERSION, CODEX_VERSION)
  docker-compose.yml    reads .env; listens on 127.0.0.1 only
  .env.example          every setting, empty, with comments (copy to .env; .env is never committed)
tools/ask.sh            test client: ask an agent, list agents, run the check
docs/plan.md            the plan and the review
```

Later: `radio/` for the Windows CE client (built on [SensusCarPlay](https://github.com/klusekP/SensusCarPlay-Source) code), and an iPhone CarPlay voice app if Apple allows it.

## Run the pilot server

You need Docker and a server you control. Everyone runs their own: there is no shared server.

```sh
git clone https://github.com/paveurba/sensusLLM.git && cd sensusLLM/server
cp .env.example .env
# put a token in CAR_TOKENS (openssl rand -hex 24) and the credentials of the agents you want
docker compose up -d --build
```

Then, on the same machine:

```sh
export SENSUSLLM_TOKEN=<one of CAR_TOKENS>
../tools/ask.sh agents                      # installed CLIs, versions, which have credentials
../tools/ask.sh check                       # can the server reach each provider, does each agent answer
../tools/ask.sh claude "Kāda ir Latvijas galvaspilsēta?"
```

### API

All calls except `/health` need `Authorization: Bearer <token>`.

| Call | Does |
| --- | --- |
| `GET /health` | `{"ok":true}` |
| `GET /v1/agents` | each agent: installed, version, credentials set (never the credentials), model |
| `POST /v1/ask` `{"agent":"claude","question":"..."}` | `{"agent","answer","ms"}`, or `{"error"}` with 502 |
| `POST /v1/check` | per agent: does its API answer this server (or a Cloudflare check), and a one-word test answer |

### Credentials

| Agent | In `.env` |
| --- | --- |
| Claude Code | `ANTHROPIC_API_KEY`, or `CLAUDE_CODE_OAUTH_TOKEN` from `claude setup-token` (made on a computer where claude.ai opens: it answers some data-centre addresses, e.g. DigitalOcean, with a Cloudflare check) |
| Gemini CLI | `GEMINI_API_KEY` |
| Codex | `CODEX_API_KEY`, or a ChatGPT login: copy `auth.json` from `codex login` into the `codex-home` volume |

### The radio's logs

The same compose file runs [tusd](https://github.com/tus/tusd), which receives the logs that the [RemoteLogger](https://github.com/aaayd/SensusRemoteLogger) app (by aaayd, installed separately from Homebrew; its own licence) sends from the head unit. nginx checks the car's token in front of it (see `deploy/nginx.conf.example`); the logs land in `server/data/car-logs`, which is not in git.

1. `mkdir -p data/car-logs && sudo chown -R 1000:1000 data`, then `docker compose up -d logs`.
2. Make a token of 16 small letters (RemoteLogger wants exactly that) and put it into `/etc/nginx/sensusllm-logs.conf` as in the example; reload nginx.
3. In the car: RemoteLogger > Settings: server `llm.example.com` (the app adds `https://` and `/files/`), and the token.

### How the agents are kept in their box

- Each CLI runs with no tools (`claude --tools ""`, `codex exec -s read-only`, `gemini` without `--yolo`), in an empty, read-only working folder, with a home of its own and only its own credentials in its environment.
- The container has a read-only file system, no Linux capabilities, `no-new-privileges`, 700 MB of memory and 256 processes at most, and listens on 127.0.0.1 only.
- One question at a time; a time limit kills the CLI and everything it started; questions and answers are capped and never logged (only lengths and timing).

## Licence

GPL-3.0 (see [LICENSE](LICENSE)), so that the radio client can build on SensusCarPlay, which is GPL-3.0.
