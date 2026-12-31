// sensusLLM pilot server: asks a command-line AI agent (Claude Code, Gemini CLI or Codex) one question and returns the answer.
// The agents run inside this container with no tools, an empty working folder and only their own key; one at a time, because the
// server it runs on is small. Later the car's radio app talks to this server; for now a test client does (tools/ask.sh).
package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

type config struct {
	listen     string
	tokens     []string
	timeout    time.Duration
	maxAsk     int
	maxAnswer  int
	models     map[string]string // agent → model, "" for the CLI's default
	bins       map[string]string // agent → executable
	workDir    string
	homeRoot   string
	netTimeout time.Duration
}

func env(name, def string) string {
	if v := strings.TrimSpace(os.Getenv(name)); v != "" {
		return v
	}
	return def
}

func envInt(name string, def int) int {
	if n, err := strconv.Atoi(env(name, "")); err == nil && n > 0 {
		return n
	}
	return def
}

func loadConfig() config {
	c := config{
		listen:     env("LISTEN_ADDR", ":8080"),
		timeout:    time.Duration(envInt("AGENT_TIMEOUT_SECONDS", 90)) * time.Second,
		maxAsk:     envInt("MAX_QUESTION_CHARS", 1000),
		maxAnswer:  envInt("MAX_ANSWER_CHARS", 4000),
		models:     map[string]string{},
		bins:       map[string]string{},
		workDir:    env("WORK_DIR", "/work"),
		homeRoot:   env("HOME_ROOT", os.TempDir()),
		netTimeout: 8 * time.Second,
	}
	for _, t := range strings.Split(os.Getenv("CAR_TOKENS"), ",") {
		if t = strings.TrimSpace(t); len(t) >= 24 { // short tokens are refused, not used
			c.tokens = append(c.tokens, t)
		}
	}
	for _, a := range agents {
		c.models[a.name] = env(strings.ToUpper(a.name)+"_MODEL", "")
		c.bins[a.name] = env(strings.ToUpper(a.name)+"_BIN", a.bin)
	}
	return c
}

type server struct {
	cfg  config
	busy sync.Mutex // one agent at a time
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *server) authorized(r *http.Request) bool {
	got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || got == "" {
		return false
	}
	for _, t := range s.cfg.tokens {
		if subtle.ConstantTimeCompare([]byte(got), []byte(t)) == 1 {
			return true
		}
	}
	return false
}

func (s *server) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.authorized(r) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		next(w, r)
	}
}

func (s *server) hasCred(a agent) bool { _, ok := s.cfg.credential(a); return ok }

// GET /v1/agents: which agents are installed, their versions, and whether credentials are set. Never the credentials themselves.
func (s *server) handleAgents(w http.ResponseWriter, r *http.Request) {
	out := []map[string]any{}
	for _, a := range agents {
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		version, err := s.version(ctx, a)
		cancel()
		item := map[string]any{"agent": a.name, "installed": err == nil, "credentials": s.hasCred(a), "model": s.cfg.models[a.name]}
		if err == nil {
			item["version"] = version
		} else {
			item["error"] = err.Error()
		}
		out = append(out, item)
	}
	writeJSON(w, http.StatusOK, map[string]any{"agents": out})
}

type askRequest struct {
	Agent    string `json:"agent"`
	Question string `json:"question"`
}

// POST /v1/ask {"agent":"claude","question":"..."}
func (s *server) handleAsk(w http.ResponseWriter, r *http.Request) {
	var req askRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad request"})
		return
	}
	a, ok := agentByName(req.Agent)
	q := strings.TrimSpace(req.Question)
	switch {
	case !ok:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unknown agent"})
		return
	case q == "" || len([]rune(q)) > s.cfg.maxAsk:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("question must be 1 to %d characters", s.cfg.maxAsk)})
		return
	case !s.hasCred(a):
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": a.name + " has no credentials on this server"})
		return
	}
	res := s.ask(r.Context(), a, q)
	code := http.StatusOK
	if res.Error != "" {
		code = http.StatusBadGateway
	}
	writeJSON(w, code, res)
}

// POST /v1/check: can this server reach each provider, and does each agent with a key answer a tiny question?
func (s *server) handleCheck(w http.ResponseWriter, r *http.Request) {
	out := []map[string]any{}
	for _, a := range agents {
		item := map[string]any{"agent": a.name, "network": probe(r.Context(), a, s.cfg.netTimeout)}
		if !s.hasCred(a) {
			item["answer"] = "skipped: no credentials"
		} else {
			res := s.ask(r.Context(), a, "Reply with exactly the word OK and nothing else.")
			item["ms"] = res.Ms
			if res.Error != "" {
				item["error"], item["kind"] = res.Error, classify(res.Error)
			} else {
				item["answer"], item["ok"] = res.Answer, strings.Contains(strings.ToUpper(res.Answer), "OK")
			}
		}
		out = append(out, item)
	}
	writeJSON(w, http.StatusOK, map[string]any{"checks": out})
}

type askResult struct {
	Agent  string `json:"agent"`
	Answer string `json:"answer,omitempty"`
	Error  string `json:"error,omitempty"`
	Ms     int64  `json:"ms"`
}

func (s *server) ask(ctx context.Context, a agent, question string) askResult {
	s.busy.Lock()
	defer s.busy.Unlock()
	start := time.Now()
	ctx, cancel := context.WithTimeout(ctx, s.cfg.timeout)
	defer cancel()
	answer, err := s.run(ctx, a, question)
	res := askResult{Agent: a.name, Ms: time.Since(start).Milliseconds()}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		err = fmt.Errorf("timed out after %s", s.cfg.timeout)
	}
	if err != nil {
		res.Error = trim(err.Error(), 600)
	} else {
		res.Answer = trim(answer, s.cfg.maxAnswer)
	}
	// Only lengths and timing: questions and answers stay out of the log
	log.Printf("ask agent=%s question_chars=%d answer_chars=%d ms=%d error=%t", a.name, len([]rune(question)), len([]rune(res.Answer)), res.Ms, res.Error != "")
	return res
}

func trim(s string, max int) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > max {
		return string(r[:max]) + "…"
	}
	return s
}

func main() {
	cfg := loadConfig()
	if len(cfg.tokens) == 0 {
		log.Fatal("CAR_TOKENS is empty (each token needs at least 24 characters): set it in .env")
	}
	s := &server{cfg: cfg}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, http.StatusOK, map[string]bool{"ok": true}) })
	mux.HandleFunc("GET /v1/agents", s.auth(s.handleAgents))
	mux.HandleFunc("POST /v1/ask", s.auth(s.handleAsk))
	mux.HandleFunc("POST /v1/check", s.auth(s.handleCheck))
	srv := &http.Server{Addr: cfg.listen, Handler: mux, ReadHeaderTimeout: 10 * time.Second, WriteTimeout: 10 * time.Minute}
	names := []string{}
	for _, a := range agents {
		if _, ok := cfg.credential(a); ok {
			names = append(names, a.name)
		}
	}
	log.Printf("sensusLLM pilot on %s, %d token(s), agents with credentials: %v", cfg.listen, len(cfg.tokens), names)
	log.Fatal(srv.ListenAndServe())
}
