# SensusLLM for the Sensus

The radio's side of [sensusLLM](../README.md): a tile app for the Volvo Sensus head unit (IHU, Windows Embedded Compact 7 with Qt 5.1). It asks an AI agent on **your own** sensusLLM server and shows the answer. **Without such a server and its token it does nothing**: set up `server/` first ([README](../README.md#run-the-pilot-server)). It can also test the way to the server, step by step.

**0.2.0-beta.** The fixed questions have run in a car (IHU 3.2, with 0.1.1-beta). Talk is new and has run in the simulator only. It is a pilot ([docs/plan.md](../docs/plan.md)) and does not control the radio yet.

> [!CAUTION]
> Unofficial software can damage the head unit; you use this at your own risk. Use it only while parked.

## What it does

- **Load from USB**: reads `sensusllm.conf` from the top folder of a USB stick and shows the server it names. Only after **Use it** does it keep the settings on the unit (`\HDD3\Qt\0x0000006C\data\sensusllm.conf`), so the stick can come out afterwards. [`sensusllm.conf.example`](sensusllm.conf.example) shows what goes in it.
- **Test**: the unit's clock and memory, the unit's network permission and firewall, then DNS, TCP, TLS 1.2 (BearSSL, with the certificate checked against 10 root certificates including Let's Encrypt's ISRG X1 and X2), `GET /health` and `GET /v1/agents` with the token. Each step is a line with its time in ms. The lines also go to `data\report.txt` and to `sensusllm-report.txt` on each USB stick that is in.
- **Talk**: tap it and speak. The car's microphone listens until you have been quiet for about a second (or tap again when done; at most 15 s), the sound goes to `POST /v1/voice`, and the page shows what was heard and the answer. Then the answer is read aloud through the car's speakers, in place of the radio or music for that moment; tap for quiet. It needs `GEMINI_API_KEY` on the server, and nginx there must let `/v1/voice` take 1 MB (`server/deploy/nginx.conf.example`). The microphone is opened the way SensusCarPlay's Siri opens it on an IHU 3.2.
- **The question buttons**: up to four fixed questions from `sensusllm.conf` (there is no keyboard yet). One of them goes to `POST /v1/ask`, and the answer appears on the page. Russian and other languages work as UTF-8, if the unit's font has the letters.

The token stays out of the page, the log and the report. It is kept in plain text on the unit's disk, where other apps could read it: give each car a token of its own (`CAR_TOKENS` on the server), and remove it from the server if the car or the stick is lost.

The car needs internet: a phone's hotspot over Wi-Fi.

## Install

With [Homebrew](https://github.com/aaayd/SPAppstore) on the unit: **Repositories**, **Add repository**, type `paveurba/sensusLLM`, **Add**. Then **Apps**, **SensusLLM**, **Install**, while parked.

## Building

Docker, on any computer (the build is Linux with clang, lld, llvm, make and uv; `tools/build.Dockerfile` is the same Fedora that sensus-kit's CI uses):

    git clone --recursive https://github.com/paveurba/sensusLLM && cd sensusLLM
    docker build -t sensusllm-radio-build -f radio/tools/build.Dockerfile radio/tools
    docker run --rm -v "$PWD":/src -w /src/radio sensusllm-radio-build sh -c 'make -C kit/OpenIHU/sdk libs && make dist'
    docker run --rm -v "$PWD":/src -w /src/radio sensusllm-radio-build xvfb-run -a -s '-screen 0 1024x1200x24' make test

`make test` runs the real ARM program in the kit's simulator and the page in Qt 6: every line must say PASS. With `NET=1` it also goes over the PC's internet to a real server (`NET_SERVER`, default `llm.upanet.org`) with a token that is not real. That shows DNS, TCP, TLS and HTTP end to end, and that the server refuses the token.
After a change to `icons/src`, run `uv run --no-project --python 3.13 --with PySide6-Essentials icons/draw.py`.

The build, the view program and the simulator are [sensus-kit](https://github.com/AYastrebov/sensus-kit), pinned in `kit/`.

## Licences

This app: MIT, `LICENSE`. Other people's parts: `THIRD-PARTY.md`. The rest of the repository is GPL-3.0.
