# Plan

An AI agent for the Volvo Sensus head unit (IHU 3.2: Windows CE 7, ARM, Qt 5.1, 24 MB per app). The radio is only a client; the agents run on the owner's own server. This plan was first written in [upaSensusCarPlay](https://github.com/paveurba/upaSensusCarPlay) and revised on 2026-12-31 after a review by Codex; the review's points are marked **(review)**.

## Decision and order

What it is worth: **little while driving** (ChatGPT already has a CarPlay app, Siri and Volvo's own voice control cover most of the rest), **a lot for development** ("why is the driver display empty?" answered from the radio's own logs; Claude Code on the Mac looking into the car through the server). So the order is:

| # | Milestone | Done when |
| --- | --- | --- |
| 0 | **Pilot server** (this repository, `server/`): the native CLIs answer one question over HTTP, from Docker on the owner's server | `tools/ask.sh check` answers with each agent that has credentials, on deb |
| 1 | Check [aaayd/SensusRemoteLogger](https://github.com/aaayd/SensusRemoteLogger): it may already bring the radio's logs to the server | logs from the car arrive, or it is clear why not |
| 2 | **Radio test build, measuring only** **(review)**: route and DNS over the iPhone hotspot, a TLS handshake with real certificate checks, memory and stack, clock, reconnects; and the HMI's events while apps are opened by hand | a report from the car with all of these |
| 3 | **Read-only diagnostics** **(review)**: an authenticated connection radio → server, a redacted status report the agent can read, parked only, no actions driven by the model | the agent answers "why is X not working?" from real car data |
| 4 | Decide voice: on the radio, or on the iPhone (CarPlay) | see "Voice: two ways", each with its own acceptance criteria |
| 5 | Actions with confirmation (Open, then Act), each a separate review | — |
| — | Installs, owner mode: **out of the first design** **(review)**; reconsider only after 3–5 work | — |

**Where it stands (2026-12-31).** 0 is done on deb (`llm.upanet.org`, Claude only). For 1, the log receiver runs behind nginx and is waiting for the car. For 2, `radio/` (SensusLLM, Homebrew, PackageID 0x6C) is built and in this repository's store. It does not yet do the HMI events or reconnects, and it has run only in the kit's simulator. There the real ARM program gets through to `llm.upanet.org` with a checked certificate, and the server refuses a token that is not real.

A second Codex review, of all parts, found these, now fixed:
- Two radio buffer overflows: a long error text from the server, and a long stick name.
- Incomplete or broken TLS replies were used.
- The JSON reading was loose. It now follows the grammar.
- A DNS lookup that timed out could run beside the next one.
- The firewall rule for all programs stayed open for a whole job. It now lasts only for the lookup and the connection.
- The server's queue ignored the timeout. It now waits at most `QUEUE_WAIT_SECONDS` and answers 503 "busy", with the question given back to the limits.
- The CLIs' raw error output went to the radio. Now only its kind does.
- Gemini and Codex run only if named in `ENABLED_AGENTS`, because they keep some tools and share the container. They should get their own containers before they are enabled.

## The pilot server (milestone 0)

- Go service in Docker; the image installs the native CLIs at pinned versions (Claude Code, Gemini CLI, Codex). It runs them, it does not call the providers' APIs itself.
- `POST /v1/ask` runs one CLI with no tools, an empty read-only working folder, its own home and only its own credentials; one at a time (deb has 1 CPU and 2 GB); killed with everything it started at the time limit.
- `POST /v1/check` shows for each provider whether its API answers the server (or a Cloudflare page does) and whether the agent answers a one-word question, with a reason when it fails (credentials, region, quota, timeout).
- Secrets only in `server/.env` (never committed); `.env.example` lists the names.

### deb, measured 2026-12-31

deb is a DigitalOcean droplet (AS14061, Amsterdam), 1 CPU, 2 GB RAM, about 800 MB free.

| | From deb |
| --- | --- |
| api.anthropic.com, api.openai.com, api.x.ai, chatgpt.com/backend-api/codex | answer normally (401/405 without a key) |
| generativelanguage.googleapis.com | answers (403 "permission denied" without a key: whether Gemini works from there shows only with a key) |
| claude.ai (login) | **Cloudflare check** ("Just a moment"): a Claude subscription cannot be logged into from deb; make `claude setup-token` on the Mac and put the token in `.env`, or use an API key |
| auth.openai.com, accounts.google.com | answer normally |

None of the CLIs is installed on deb itself; they live in the image only.

## Architecture (later milestones)

```
radio app (Windows CE) ──TLS, outgoing only──▶ owner's server (Docker)  ──▶ agent CLIs / providers
   tool runner, fixed list                       agent loop, credentials,
   local confirmation                            limits, conversation
```

- The radio never runs code or commands from the network. Every ability is a named handler in the app; an unknown name is refused.
- The radio opens the connection; nothing listens on the car.

### Protocol **(review)**

- Versioned messages with a request ID, an expiry time and a per-session counter against replays; strict schemas with size limits; the car refuses anything else.
- Authorization is decided in the car, per tool, not by the model or the server.
- **Everything the model reads is untrusted:** tool results, logs, file names, store descriptions can carry instructions ("prompt injection"). The server marks them as data; the car never acts on text from them without the user's confirmation.
- Redact before anything reaches the model or a log: hotspot password, phone book, call list, position, tokens. Log tool names, IDs, sizes and outcomes, not full arguments and results (this replaces the earlier "log everything").

### TLS on the radio **(review)**

**Done in `radio/` (simulator only):** all of BearSSL (from Slint Showcase's build, which ran in a car), 10 trust anchors including ISRG X1 and X2, host name and time checks, fail closed on any TLS or framing error, and `CeGenRandom` with failure handling. Still open: how trust anchors get updated, and a clock that is wrong.

The SensusCarPlay code compiles only parts of BearSSL (`int`, `hash`, `kdf`, `mac`, `codec`, `symcipher`, `ec`, `rand`: `build.py` in SensusCarPlay); the TLS engine (`ssl`), certificate checking (`x509`) and RSA are **not** in its `third_party/bearssl`. Needed: add them; check the chain, the host name and the validity time; fail closed; use `CeGenRandom` for randomness and fail if it fails; plan how trust anchors get updated and what happens when the clock is wrong. TLS 1.2 only (BearSSL); the server's proxy must keep TLS 1.2 on.

### Pairing **(review)**

- The server issues a long, random token at pairing; the car stores it in its folder. (Earlier the plan also said the car makes it: the server does.)
- Pairing code: single use, high entropy, short-lived (10 min), rate-limited, consumed atomically.
- The car shows the server it is about to pair with (address and certificate fingerprint) and asks for a tap before it pairs. That stops a copied or swapped USB file from pairing the car elsewhere.
- **From USB:** a file with address, fingerprint and code (made by the server). The car reads it only from the stick's root, only when Settings > Assistant > Pair is open, and tells the user to remove it.
- **By hand:** the same three on the screen's keyboard.
- Revoke on the server (remove the token) or in the car (Unpair); tokens can be rotated. SensusCarPlay's "Clear data" deletes everything today (`how-it-works.md`); whether the token survives it is a decision to make, not an assumption.

### Tools

| Kind | Examples | Rule |
| --- | --- | --- |
| Look | software version, memory, uptime, programs (`programs.h`), routes and Wi-Fi (`traces.h`), CarPlay and receiver state (`status.h`), the app's own reports | parked first; redacted; bounded size |
| Open | open an app as a tap on its icon would, back to ours | the HMI request event is not known yet (`NotifyLaunchQtApp` only tells that an app opened): find it in test build 2 |
| Act | sound source (`route.h`), start/stop the receiver, driver display settings (`cluster.h`), save the report (`export.h`) | confirmation shown on the radio for this exact action, with a tap; a reliable parked signal that fails closed |
| Never | writing outside the app's folder, starting programs, telematics commands not on the list (e.g. 0x30f, which cuts the radio's own route: `source.h`), anything touching driving | not implemented |

**Installs and owner mode (out of the first design).** The review: arbitrary file reads, package links, removals and ending programs undo the allowlist; a spoken yes can come from a passenger or a recording; a hash from the same store as the package does not prove where it came from; a USB backup does not guarantee recovery. If ever: signed packages from keys the owner pinned, an action-specific confirmation on the radio, a tested recovery procedure, never Volvo's own files.

## Voice: two ways (milestone 4)

| | On the radio | On the iPhone (CarPlay app) |
| --- | --- | --- |
| How | mic → server → speech → car speakers | Apple's "voice-based conversational" CarPlay apps (iOS 26.4+, entitlement `com.apple.developer.carplay-voice-based-conversation`) |
| Hard part | sound on Windows CE next to CarPlay: the mic is set up only for the phone's calls today and has shown silent input (`voice.h`); 16 kHz 16-bit is 32 kB/s **(review)** | Apple's approval; voice first, no text or images in answers; no control of car or iPhone by the app itself |
| Car tools | same radio tool runner | same: the server sends tool calls to the radio, never through CarPlay |
| For others | Homebrew | App Store review |
| Acceptance | a question answered by voice while parked, CarPlay off, music ducked and back | the same through CarPlay, with Apple's entitlement |

## Models

The server chooses: a setting (Claude, Gemini, Grok) sets the default, "ask Gemini: …" uses another for one question, and each name maps to a model version and credentials in `.env`. The conversation is kept on the server, so a switch keeps what was said. Grok has no native CLI in the pilot; it would come in through its API.

## Languages

Russian and English all the way (speech recognition detects the language; all models answer in it; good voices exist). Latvian is understood and answered, but natural voices are rare. The radio's Cyrillic fonts are likely there (Sensus has Russian menus) but untested in our Qt app.

## How others use it

Everyone runs their own server from this repository (`docker compose up`), with their own credentials in `.env`, and pairs their car to it. A shared server run by us would mean accounts, costs, abuse and privacy duties: not planned.

## Existing work

No LLM app for Sensus exists (search of the web and GitHub, 2026-12-31). Related: [aaayd/SensusRemoteLogger](https://github.com/aaayd/SensusRemoteLogger) (logs to your own server), [aaayd/SPAppstore](https://github.com/aaayd/SPAppstore) (Homebrew), [nis057489/sensushome](https://github.com/nis057489/sensushome) (an online Sensus app with confirmations), [aaayd/OpenIHU-Diagnostics](https://github.com/aaayd/OpenIHU-Diagnostics) (car data through the connectivity module, unfinished). Read each licence before reusing code. WinGPT (Windows 3.1) proves a small native client works, but its TLS is insecure by its author's own words and it is GPL v2 only: not reused.

## Safety

Voice first, short answers, nothing to read or type while driving. Parked-only for anything beyond answering.
