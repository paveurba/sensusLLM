# sensusLLM pilot server, with the native agent CLIs installed in the image (pinned versions; bump them here).
FROM golang:1.26-bookworm AS build
WORKDIR /src
COPY go.mod *.go ./
RUN CGO_ENABLED=0 go test ./... && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/sensusllm .

FROM node:22-bookworm-slim
ARG CLAUDE_CODE_VERSION=2.1.358
ARG GEMINI_CLI_VERSION=0.74.1
ARG CODEX_VERSION=0.180.0
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates git ripgrep && rm -rf /var/lib/apt/lists/* \
 && npm install -g --omit=dev \
      @anthropic-ai/claude-code@${CLAUDE_CODE_VERSION} \
      @google/gemini-cli@${GEMINI_CLI_VERSION} \
      @openai/codex@${CODEX_VERSION} \
 && npm cache clean --force \
 && useradd --create-home --uid 10001 agent \
 && mkdir -p /work /state /codex-home && chown agent:agent /state /codex-home
COPY --from=build /out/sensusllm /usr/local/bin/sensusllm
USER agent
ENV HOME=/state/home HOME_ROOT=/state WORK_DIR=/work LISTEN_ADDR=:8080
EXPOSE 8080
HEALTHCHECK --interval=60s --timeout=5s CMD node -e "fetch('http://127.0.0.1:8080/health').then(r=>process.exit(r.ok?0:1)).catch(()=>process.exit(1))"
CMD ["sensusllm"]
