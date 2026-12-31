package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const token = "test-token-0123456789abcdef"

// fake writes a shell script that stands in for an agent's CLI
func fake(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func testServer(t *testing.T, bins map[string]string) *httptest.Server {
	t.Helper()
	return testServerLimited(t, bins, 100)
}

func testServerLimited(t *testing.T, bins map[string]string, perMinute int) *httptest.Server {
	t.Helper()
	dir := t.TempDir()
	os.Mkdir(filepath.Join(dir, "work"), 0o755)
	cfg := config{tokens: []string{token}, timeout: 2 * time.Second, maxAsk: 50, maxAnswer: 20, models: map[string]string{},
		bins: bins, workDir: filepath.Join(dir, "work"), homeRoot: dir, netTimeout: time.Second, perMinute: perMinute, perDay: 1000,
		queueWait: time.Second, enabled: map[string]bool{"claude": true, "gemini": true, "codex": true}}
	s := &server{cfg: cfg}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/agents", s.auth(s.handleAgents))
	mux.HandleFunc("POST /v1/ask", s.auth(s.handleAsk))
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts
}

func call(t *testing.T, ts *httptest.Server, method, path, tok, body string) (int, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func clearCreds(t *testing.T) {
	for _, a := range agents {
		for _, c := range a.creds {
			t.Setenv(c, "")
		}
	}
	t.Setenv("CODEX_LOGIN_HOME", t.TempDir())
}

func TestAuthAndValidation(t *testing.T) {
	clearCreds(t)
	dir := t.TempDir()
	ts := testServer(t, map[string]string{"claude": fake(t, dir, "claude", "echo hi")})
	if code, _ := call(t, ts, "POST", "/v1/ask", "", `{}`); code != 401 {
		t.Fatalf("no token: %d", code)
	}
	if code, _ := call(t, ts, "POST", "/v1/ask", "wrong-token-0123456789abcdef", `{}`); code != 401 {
		t.Fatalf("wrong token: %d", code)
	}
	if code, out := call(t, ts, "POST", "/v1/ask", token, `{"agent":"nope","question":"x"}`); code != 400 || out["error"] != "unknown agent" {
		t.Fatalf("unknown agent: %d %v", code, out)
	}
	if code, _ := call(t, ts, "POST", "/v1/ask", token, `{"agent":"claude","question":"`+strings.Repeat("a", 51)+`"}`); code != 400 {
		t.Fatalf("too long: %d", code)
	}
	if code, out := call(t, ts, "POST", "/v1/ask", token, `{"agent":"claude","question":"hi"}`); code != 503 || !strings.Contains(out["error"].(string), "no credentials") {
		t.Fatalf("no credentials: %d %v", code, out)
	}
}

func TestAskClaudeGetsOnlyItsOwnKeyAndNoTools(t *testing.T) {
	clearCreds(t)
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-test")
	t.Setenv("GEMINI_API_KEY", "gemini-secret")
	dir := t.TempDir()
	// Prints what it got: the gemini key must not be there, --tools must be empty, the question must not be an option
	bin := fake(t, dir, "claude", `env | grep -c GEMINI_API_KEY; echo "key=$ANTHROPIC_API_KEY"; i=0; for a in "$@"; do i=$((i+1)); if [ "$a" = "--tools" ]; then shift $i; echo "tools=[$1]"; break; fi; done; pwd`)
	ts := testServer(t, map[string]string{"claude": bin})
	code, out := call(t, ts, "POST", "/v1/ask", token, `{"agent":"claude","question":"--help"}`)
	if code != 200 {
		t.Fatalf("%d %v", code, out)
	}
	// maxAnswer is 20 in the test: check the start only
	if a := out["answer"].(string); !strings.HasPrefix(a, "0\nkey=sk-ant-test") {
		t.Fatalf("answer %q", a)
	}
}

func TestClaudeArgs(t *testing.T) {
	a, _ := agentByName("claude")
	args := a.args("Question from the driver: --help", "", "")
	joined := strings.Join(args, "|")
	if !strings.Contains(joined, "|--tools||") || args[0] != "-p" || args[1] != "Question from the driver: --help" {
		t.Fatalf("args %q", args)
	}
	c, _ := agentByName("codex")
	cargs := c.args("Q", "gpt-x", "/tmp/out")
	if cargs[0] != "exec" || !strings.Contains(strings.Join(cargs, " "), "-s read-only") || !strings.Contains(strings.Join(cargs, " "), "-m gpt-x") || !strings.HasSuffix(cargs[len(cargs)-1], "Q") {
		t.Fatalf("codex args %q", cargs)
	}
}

func TestCodexAnswerFromFile(t *testing.T) {
	clearCreds(t)
	t.Setenv("CODEX_API_KEY", "sk-test")
	dir := t.TempDir()
	// -o <file> is the 9th argument: write the answer there, and noise on stdout
	bin := fake(t, dir, "codex", `while [ "$1" != "-o" ]; do shift; done; echo "Short answer" > "$2"; echo "progress noise"`)
	ts := testServer(t, map[string]string{"codex": bin})
	code, out := call(t, ts, "POST", "/v1/ask", token, `{"agent":"codex","question":"hi"}`)
	if code != 200 || out["answer"] != "Short answer" {
		t.Fatalf("%d %v", code, out)
	}
}

func TestCodexLoginFile(t *testing.T) {
	clearCreds(t)
	home := t.TempDir()
	t.Setenv("CODEX_LOGIN_HOME", home)
	os.WriteFile(filepath.Join(home, "auth.json"), []byte("{}"), 0o600)
	dir := t.TempDir()
	bin := fake(t, dir, "codex", `while [ "$1" != "-o" ]; do shift; done; echo "home=$CODEX_HOME" > "$2"`)
	ts := testServer(t, map[string]string{"codex": bin})
	code, out := call(t, ts, "POST", "/v1/ask", token, `{"agent":"codex","question":"hi"}`)
	if code != 200 || !strings.HasPrefix(out["answer"].(string), "home=") {
		t.Fatalf("%d %v", code, out)
	}
}

func TestTimeoutKillsAndErrorsAreReported(t *testing.T) {
	clearCreds(t)
	t.Setenv("GEMINI_API_KEY", "g")
	dir := t.TempDir()
	ts := testServer(t, map[string]string{"gemini": fake(t, dir, "gemini", "sleep 30 & sleep 30")})
	start := time.Now()
	code, out := call(t, ts, "POST", "/v1/ask", token, `{"agent":"gemini","question":"hi"}`)
	if code != 502 || out["kind"] != "timeout" || time.Since(start) > 8*time.Second {
		t.Fatalf("%d %v after %s", code, out, time.Since(start))
	}
	ts2 := testServer(t, map[string]string{"gemini": fake(t, dir, "gemini2", `echo "Error: 403 User location is not supported" >&2; exit 1`)})
	code, out = call(t, ts2, "POST", "/v1/ask", token, `{"agent":"gemini","question":"hi"}`)
	if code != 502 || out["kind"] != "region blocked" || strings.Contains(out["error"].(string), "location") {
		t.Fatalf("%d %v", code, out)
	}
}

// what a failing CLI prints never reaches the caller: only its kind
func TestFailedCLIOutputStaysOnTheServer(t *testing.T) {
	clearCreds(t)
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-very-secret")
	dir := t.TempDir()
	ts := testServer(t, map[string]string{"claude": fake(t, dir, "claude", `echo "request: $* key=$ANTHROPIC_API_KEY" >&2; exit 1`)})
	code, out := call(t, ts, "POST", "/v1/ask", token, `{"agent":"claude","question":"private words"}`)
	if code != 502 || out["error"] != "claude failed: other" {
		t.Fatalf("%d %v", code, out)
	}
}

// a second question waits at most queueWait, gets 503, and is not counted against the limit
func TestBusyServerSaysSoAndRefunds(t *testing.T) {
	clearCreds(t)
	t.Setenv("ANTHROPIC_API_KEY", "k")
	dir := t.TempDir()
	ts := testServerLimited(t, map[string]string{"claude": fake(t, dir, "claude", "sleep 1.5; echo slow")}, 2)
	done := make(chan int)
	go func() {
		c, _ := call(t, ts, "POST", "/v1/ask", token, `{"agent":"claude","question":"one"}`)
		done <- c
	}()
	time.Sleep(100 * time.Millisecond)
	code, out := call(t, ts, "POST", "/v1/ask", token, `{"agent":"claude","question":"two"}`)
	if code != 503 || out["kind"] != "busy" {
		t.Fatalf("second: %d %v", code, out)
	}
	if c := <-done; c != 200 {
		t.Fatalf("first: %d", c)
	}
	// two per minute: the busy one was given back, so one more fits
	if code, out := call(t, ts, "POST", "/v1/ask", token, `{"agent":"claude","question":"three"}`); code != 200 {
		t.Fatalf("third: %d %v", code, out)
	}
}

// an agent that is not in ENABLED_AGENTS is not run, credentials or not
func TestOnlyEnabledAgentsRun(t *testing.T) {
	clearCreds(t)
	t.Setenv("GEMINI_API_KEY", "g")
	t.Setenv("ENABLED_AGENTS", "")
	if c := loadConfig(); !c.enabled["claude"] || c.enabled["gemini"] || c.enabled["codex"] {
		t.Fatalf("default: %v", c.enabled)
	}
	t.Setenv("ENABLED_AGENTS", "claude, Gemini")
	if c := loadConfig(); !c.enabled["gemini"] || c.enabled["codex"] {
		t.Fatalf("named: %v", c.enabled)
	}
	dir := t.TempDir()
	ts := testServer(t, map[string]string{"gemini": fake(t, dir, "gemini", "echo ran")})
	// the test server enables all; a server without gemini in the list refuses it
	s := &server{cfg: config{enabled: map[string]bool{"claude": true}, maxAsk: 50, perMinute: 9, perDay: 9}}
	req := httptest.NewRequest("POST", "/v1/ask", strings.NewReader(`{"agent":"gemini","question":"hi"}`))
	rec := httptest.NewRecorder()
	s.handleAsk(rec, req)
	if rec.Code != 503 || !strings.Contains(rec.Body.String(), "not enabled") {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	_ = ts
}

func TestAgentsListsVersionsNotKeys(t *testing.T) {
	clearCreds(t)
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-very-secret")
	dir := t.TempDir()
	ts := testServer(t, map[string]string{"claude": fake(t, dir, "claude", "echo '2.1.358 (Claude Code)'"), "gemini": filepath.Join(dir, "missing"), "codex": filepath.Join(dir, "missing")})
	req, _ := http.NewRequest("GET", ts.URL+"/v1/agents", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, _ := http.DefaultClient.Do(req)
	var raw strings.Builder
	buf := make([]byte, 4096)
	n, _ := resp.Body.Read(buf)
	raw.Write(buf[:n])
	if strings.Contains(raw.String(), "very-secret") || !strings.Contains(raw.String(), `"version":"2.1.358 (Claude Code)"`) || !strings.Contains(raw.String(), `"installed":false`) {
		t.Fatalf("%s", raw.String())
	}
}

func TestClassify(t *testing.T) {
	for msg, want := range map[string]string{
		"timed out after 90s": "timeout", "unsupported_country_region_territory": "region blocked",
		"Just a moment...": "blocked or forbidden", "401 invalid x-api-key": "credentials",
		"429 rate limit": "quota or billing", "weird": "other",
	} {
		if got := classify(msg); got != want {
			t.Errorf("%q: %q, want %q", msg, got, want)
		}
	}
}

func TestLimits(t *testing.T) {
	s := &server{cfg: config{perMinute: 2, perDay: 3}}
	now := time.Date(2026, 12, 31, 23, 58, 0, 0, time.UTC)
	for i, want := range []bool{true, true, false} {
		if ok, _ := s.allow("a", now); ok != want {
			t.Fatalf("question %d in the minute: %v", i+1, ok)
		}
	}
	if ok, _ := s.allow("b", now); !ok {
		t.Fatal("another token has its own limit")
	}
	if ok, _ := s.allow("a", now.Add(time.Minute)); !ok {
		t.Fatal("a new minute")
	}
	if ok, why := s.allow("a", now.Add(90*time.Second)); ok || why != "daily limit reached" {
		t.Fatalf("fourth of the day: %v %q", ok, why)
	}
	if ok, _ := s.allow("a", now.Add(3*time.Minute)); !ok {
		t.Fatal("a new day (UTC) starts over")
	}
}

func TestTooManyGets429(t *testing.T) {
	clearCreds(t)
	t.Setenv("ANTHROPIC_API_KEY", "k")
	dir := t.TempDir()
	ts := testServerLimited(t, map[string]string{"claude": fake(t, dir, "claude", "echo ok")}, 1)
	if code, _ := call(t, ts, "POST", "/v1/ask", token, `{"agent":"claude","question":"a"}`); code != 200 {
		t.Fatalf("first: %d", code)
	}
	if code, out := call(t, ts, "POST", "/v1/ask", token, `{"agent":"claude","question":"b"}`); code != 429 {
		t.Fatalf("second: %d %v", code, out)
	}
}

func TestTokenIDIsShortAndNotTheToken(t *testing.T) {
	id := tokenID(token)
	if len(id) != 8 || strings.Contains(token, id) {
		t.Fatalf("%q", id)
	}
}
