# sensusLLM

An AI agent for the Volvo Sensus head unit (IHU 3.2, Windows CE 7, Qt 5.1), with the car's radio as a thin client and the agents running on your own server. Unofficial, not affiliated with Volvo, Apple, Anthropic, Google or OpenAI.

**Status: pilot.** The server runs the native agent CLIs (Claude Code, Gemini CLI, Codex) in Docker and answers one question at a time over HTTPS. The radio app in `radio/` tests the way to the server and asks fixed questions; it has run in the simulator only, not yet in a car. The plan, what an independent review found, and the order of the next steps are in [docs/plan.md](docs/plan.md).

## Layout

```
server/                 the pilot server (Go), with the agent CLIs installed in its Docker image
  Dockerfile            pinned CLI versions (CLAUDE_CODE_VERSION, GEMINI_CLI_VERSION, CODEX_VERSION)
  docker-compose.yml    reads .env; listens on 127.0.0.1 only
  .env.example          every setting, empty, with comments (copy to .env; .env is never committed)
  deploy/nginx.conf.example   HTTPS in front of the server and the log receiver
radio/                  the radio app SensusLLM (Homebrew, PackageID 0x6C): see radio/README.md
  sensusllm.conf.example      what goes on the USB stick for the car
spappstore.json         this repository as a Homebrew store, with the packages in packages/
tools/ask.sh            test client: ask an agent, list agents, run the check
tools/store.py          puts a new radio package into spappstore.json and packages/
docs/plan.md            the plan, the reviews, where it stands
```

## In the car

In Homebrew on the unit: **Repositories**, **Add repository**, `paveurba/sensusLLM`, then install **SensusLLM** while parked. Put `sensusllm.conf` (see [radio/sensusllm.conf.example](radio/sensusllm.conf.example)) with your server and one of its `CAR_TOKENS` on a USB stick, tap **Load from USB**, **Use it**, then **Test**. [radio/README.md](radio/README.md) has the rest.

Later, perhaps: an iPhone CarPlay voice app, if Apple allows it.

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
| `POST /v1/ask` `{"agent":"claude","question":"..."}` | `{"agent","answer","ms"}`; or `{"error","kind"}` with 502 when the agent fails (only the kind, such as `credentials` or `timeout`, never the CLI's own output), 503 when another question runs longer than `QUEUE_WAIT_SECONDS` or the agent is not enabled, 429 over the limits |
| `POST /v1/check` | per agent: does its API answer this server (or a Cloudflare check), and a one-word test answer |
| `POST /v1/voice?agent=claude` with the raw sound as the body: 16 kHz, 16-bit little-endian mono PCM, 0.25 to 30 s | Talk: Gemini writes down what was said, the agent answers it, Gemini reads the answer aloud (the first 600 letters). `{"question","answer","agent","audio","rate","bytes","ms":{"hear","ask","speak"}}`; `audio_error` in place of `audio` when only the speaking failed; 422 when no words were heard, 503 without `GEMINI_API_KEY` |
| `GET /v1/audio/{audio}` | the spoken answer as raw PCM (`audio/L16;rate=24000;channels=1`), for 5 minutes and only with the token that asked |

### Put it on the internet

The car reaches the server only over HTTPS on port 443, with a certificate that a public root signs (the radio trusts ISRG X1 and X2 of Let's Encrypt and 8 others; TLS 1.2). The container listens on 127.0.0.1 only, so put nginx in front of it:

1. A DNS name for the server, such as `llm.example.com`, with an A record to its address.
2. The certificate first, since nginx refuses an HTTPS server whose certificate does not exist yet. Use either `certbot certonly --standalone -d YOUR.NAME` while nothing listens on port 80, or, with nginx already running, a site that is only the example's first `server` block (port 80, `/.well-known/acme-challenge/` from `/var/www/certbot`) and then `certbot certonly --webroot -w /var/www/certbot -d YOUR.NAME`.
3. Then the whole site: `sed s/llm.example.com/YOUR.NAME/g deploy/nginx.conf.example > /etc/nginx/sites-enabled/YOUR.NAME` (it keeps TLS 1.2 on, limits requests, and serves only `/health`, `/v1/` and `/files/`; `/v1/voice` takes up to 1 MB and waits up to 240 s, the rest 32 KB and 150 s). Create `/etc/nginx/sensusllm-logs.conf` as in "The radio's logs" below, or remove its `include` and `/files/` block. Then `nginx -t && systemctl reload nginx`. Certbot renews a certificate by itself the way it was made: the webroot way keeps working behind nginx, while a standalone one needs `certbot reconfigure --cert-name YOUR.NAME --webroot -w /var/www/certbot` once nginx runs.
4. Check from another computer: `curl https://YOUR.NAME/health` gives `{"ok":true}`, and `curl https://YOUR.NAME/v1/agents` without a token gives 401.

Give each car a token of its own in `CAR_TOKENS`, and remove a token when its car or stick is lost.

### Credentials

| Agent | In `.env` |
| --- | --- |
| Claude Code | `ANTHROPIC_API_KEY`, or `CLAUDE_CODE_OAUTH_TOKEN` from `claude setup-token` (made on a computer where claude.ai opens: it answers some data-centre addresses, e.g. DigitalOcean, with a Cloudflare check) |
| Gemini CLI | `GEMINI_API_KEY` |
| Codex | `CODEX_API_KEY`, or a ChatGPT login: copy `auth.json` from `codex login` into the `codex-home` volume |
| Voice (Talk), for every agent | `GEMINI_API_KEY` from [aistudio.google.com/apikey](https://aistudio.google.com/apikey): Gemini hears the driver and reads the answer aloud. The sound and the answer go to Google; on the free tier Google may use them to improve its products. `GEMINI_STT_MODEL`, `GEMINI_TTS_MODEL` and `GEMINI_VOICE` choose the models and the voice. A Google One / Gemini subscription gives no API key. `tools/set-key.sh root@YOUR.SERVER` asks for the key hidden, checks it with Google, writes it into `.env` and restarts the server |

### The radio's logs

The same compose file runs [tusd](https://github.com/tus/tusd), which receives the logs that the [RemoteLogger](https://github.com/aaayd/SensusRemoteLogger) app (by aaayd, installed separately from Homebrew; its own licence) sends from the head unit. nginx checks the car's token in front of it (see `deploy/nginx.conf.example`); the logs land in `server/data/car-logs`, which is not in git.

1. `mkdir -p data/car-logs && sudo chown -R 1000:1000 data`, then `docker compose up -d logs`.
2. Make a token of 16 small letters (RemoteLogger wants exactly that) and put it into `/etc/nginx/sensusllm-logs.conf` as in the example; reload nginx.
3. In the car: RemoteLogger > Settings: server `llm.example.com` (the app adds `https://` and `/files/`), and the token.

### How the agents are kept in their box

- Only the agents in `ENABLED_AGENTS` run; the default is `claude`, which runs with no tools at all (`--tools ""`). Gemini CLI (without `--yolo`) and Codex (`exec -s read-only`) can still read files and use some tools, and they share this container, including another agent's home and the Codex login volume, with network access. A prompt injection could therefore reach those files: enable them only if you accept that, preferably each in a deployment of its own.
- Each CLI runs in an empty, read-only working folder, with a home of its own and only its own credentials in its environment.
- The container has a read-only file system, no Linux capabilities, `no-new-privileges`, 700 MB of memory and 256 processes at most, and listens on 127.0.0.1 only.
- One question at a time; a time limit kills the CLI and everything it started; questions and answers are capped and never logged (only lengths and timing).

## Licence

GPL-3.0 (see [LICENSE](LICENSE)). The radio app in `radio/` is MIT, like the sensus-kit parts it is built from; `radio/THIRD-PARTY.md` lists them.
