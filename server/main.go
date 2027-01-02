// sensusLLM pilot server: asks a command-line AI agent (Claude Code, Gemini CLI or Codex) one question and returns the answer.
// The agents run inside this container with no tools, an empty working folder and only their own key; one at a time, because the
// server it runs on is small. Later the car's radio app talks to this server; for now a test client does (tools/ask.sh).
package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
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
	perMinute  int             // questions per token and minute
	perDay     int             // questions per token and day (UTC)
	queueWait  time.Duration   // how long a question waits for the one that runs
	enabled    map[string]bool // ENABLED_AGENTS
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
		perMinute:  envInt("LIMIT_PER_MINUTE", 6),
		perDay:     envInt("LIMIT_PER_DAY", 200),
		queueWait:  time.Duration(envInt("QUEUE_WAIT_SECONDS", 20)) * time.Second,
		enabled:    map[string]bool{},
	}
	// Only Claude runs without any tools (--tools ""). Gemini CLI and Codex keep some tools and share this container with the others'
	// files, so they run only when the owner names them here, ideally in a container of their own (docs/plan.md).
	for _, n := range strings.Split(env("ENABLED_AGENTS", "claude"), ",") {
		if n = strings.TrimSpace(strings.ToLower(n)); n != "" {
			c.enabled[n] = true
		}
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
	cfg      config
	slotOnce sync.Once
	slot     chan struct{} // one agent at a time

	mu    sync.Mutex
	usage map[string]*use // token id → what it used

	voice voiceConfig // voice.go
	audio audioStore
}

type use struct {
	minute, day     int64 // which minute and day the counts are for
	inMinute, inDay int
}

// tokenID: a short name for a token, for the log and the limits; never the token itself
func tokenID(t string) string { h := sha256.Sum256([]byte(t)); return hex.EncodeToString(h[:4]) }

// allow counts one question for the token; false: over its limit for this minute or this day
func (s *server) allow(id string, now time.Time) (bool, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.usage == nil {
		s.usage = map[string]*use{}
	}
	u := s.usage[id]
	if u == nil {
		u = &use{}
		s.usage[id] = u
	}
	m, d := now.Unix()/60, now.UTC().Unix()/86400
	if u.minute != m {
		u.minute, u.inMinute = m, 0
	}
	if u.day != d {
		u.day, u.inDay = d, 0
	}
	switch {
	case u.inDay >= s.cfg.perDay:
		return false, "daily limit reached"
	case u.inMinute >= s.cfg.perMinute:
		return false, "too many questions, wait a minute"
	}
	u.inMinute++
	u.inDay++
	return true, ""
}

// refund gives back a question that was counted but never ran (the server was busy)
func (s *server) refund(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if u := s.usage[id]; u != nil {
		u.inMinute = max(0, u.inMinute-1)
		u.inDay = max(0, u.inDay-1)
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// authorized: the id of the request's token, "" if it has none of ours
func (s *server) authorized(r *http.Request) string {
	got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || got == "" {
		return ""
	}
	found := ""
	for _, t := range s.cfg.tokens { // every token is compared, so the time says nothing about which one matched
		if subtle.ConstantTimeCompare([]byte(got), []byte(t)) == 1 {
			found = tokenID(t)
		}
	}
	return found
}

type ctxKey struct{}

func idOf(r *http.Request) string { id, _ := r.Context().Value(ctxKey{}).(string); return id }

func (s *server) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := s.authorized(r)
		if id == "" {
			log.Printf("refused: no valid token, from %s", r.Header.Get("X-Real-IP"))
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, id)))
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
		item := map[string]any{"agent": a.name, "enabled": s.cfg.enabled[a.name], "installed": err == nil, "credentials": s.hasCred(a), "model": s.cfg.models[a.name]}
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
	case !s.cfg.enabled[a.name]:
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": a.name + " is not enabled on this server (ENABLED_AGENTS)"})
		return
	case !s.hasCred(a):
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": a.name + " has no credentials on this server"})
		return
	}
	if ok, why := s.allow(idOf(r), time.Now()); !ok {
		log.Printf("limit token=%s: %s", idOf(r), why)
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": why})
		return
	}
	res := s.ask(r.Context(), idOf(r), a, q)
	code := http.StatusOK
	if res.busy {
		s.refund(idOf(r))
		code = http.StatusServiceUnavailable
	} else if res.Error != "" {
		code = http.StatusBadGateway
	}
	writeJSON(w, code, res)
}

// POST /v1/check: can this server reach each provider, and does each agent with a key answer a tiny question?
func (s *server) handleCheck(w http.ResponseWriter, r *http.Request) {
	out := []map[string]any{}
	for _, a := range agents {
		item := map[string]any{"agent": a.name, "network": probe(r.Context(), a, s.cfg.netTimeout)}
		if !s.cfg.enabled[a.name] {
			item["answer"] = "skipped: not enabled (ENABLED_AGENTS)"
		} else if !s.hasCred(a) {
			item["answer"] = "skipped: no credentials"
		} else if ok, why := s.allow(idOf(r), time.Now()); !ok {
			item["error"], item["kind"] = why, "limit"
		} else {
			res := s.ask(r.Context(), idOf(r), a, "Reply with exactly the word OK and nothing else.")
			item["ms"] = res.Ms
			if res.busy {
				s.refund(idOf(r))
			}
			if res.Error != "" {
				item["error"], item["kind"] = res.Error, res.Kind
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
	Kind   string `json:"kind,omitempty"`
	Ms     int64  `json:"ms"`
	busy   bool
}

var errBusy = errors.New("busy")

// ask waits for the one slot at most queueWait, so that a question never waits longer than the radio and nginx do
func (s *server) ask(ctx context.Context, tok string, a agent, question string) askResult {
	s.slotOnce.Do(func() { s.slot = make(chan struct{}, 1) })
	wait := s.cfg.queueWait
	if wait <= 0 {
		wait = 20 * time.Second
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case s.slot <- struct{}{}:
		defer func() { <-s.slot }()
	case <-timer.C:
		log.Printf("busy token=%s agent=%s: another question is running", tok, a.name)
		return askResult{Agent: a.name, Error: "busy: another question is running, ask again in a minute", Kind: "busy", busy: true}
	case <-ctx.Done():
		return askResult{Agent: a.name, Error: "the request was cancelled", Kind: "cancelled", busy: true}
	}
	start := time.Now()
	ctx, cancel := context.WithTimeout(ctx, s.cfg.timeout)
	defer cancel()
	answer, err := s.run(ctx, a, question)
	res := askResult{Agent: a.name, Ms: time.Since(start).Milliseconds()}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		err = fmt.Errorf("timed out after %s", s.cfg.timeout)
	}
	if err != nil {
		// What a CLI prints when it fails may hold its request, its environment or a provider's message: only the kind leaves the server
		res.Kind = classify(err.Error())
		res.Error = a.name + " failed: " + res.Kind
	} else {
		res.Answer = trim(answer, s.cfg.maxAnswer)
	}
	// Only lengths, timing and the kind of error: questions, answers and the CLI's own words stay out of the log
	log.Printf("ask token=%s agent=%s question_chars=%d answer_chars=%d ms=%d error=%q", tok, a.name, len([]rune(question)), len([]rune(res.Answer)), res.Ms, res.Kind)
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
	s := &server{cfg: cfg, voice: loadVoiceConfig()}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, http.StatusOK, map[string]bool{"ok": true}) })
	mux.HandleFunc("GET /v1/agents", s.auth(s.handleAgents))
	mux.HandleFunc("POST /v1/ask", s.auth(s.handleAsk))
	mux.HandleFunc("POST /v1/check", s.auth(s.handleCheck))
	mux.HandleFunc("POST /v1/voice", s.auth(s.handleVoice))
	mux.HandleFunc("GET /v1/audio/{id}", s.auth(s.handleAudio))
	srv := &http.Server{Addr: cfg.listen, Handler: mux, ReadHeaderTimeout: 10 * time.Second, WriteTimeout: 10 * time.Minute}
	names := []string{}
	for _, a := range agents {
		if _, ok := cfg.credential(a); ok && cfg.enabled[a.name] {
			names = append(names, a.name)
		}
	}
	log.Printf("sensusLLM pilot on %s, %d token(s), agents enabled with credentials: %v, voice: %v", cfg.listen, len(cfg.tokens), names, s.voice.key != "")
	log.Fatal(srv.ListenAndServe())
}
