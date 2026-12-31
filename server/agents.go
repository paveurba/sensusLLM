package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// The pilot's instruction to every agent. The tools of the car come later; here the agents get none.
const instruction = "You are a voice assistant in a car, answering the driver. Answer in one to three short sentences that can be read aloud, " +
	"in the language of the question. Do not use Markdown, lists or links. Do not run commands, read files or use tools."

// agent: one native CLI. Each runs with only its own credentials (creds: the first one set is used), an empty working folder and
// a home of its own, so no agent sees another's key or anything of the server.
type agent struct {
	name   string
	bin    string
	creds  []string // env names it can log in with, preferred first
	keyEnv string   // the first of creds: what /v1/agents reports as "key"
	args   func(prompt, model, outFile string) []string
	reads  bool   // the answer is in outFile, not on stdout
	probe  string // a URL of its API that answers without a key
}

var agents = []agent{
	{
		name: "claude", bin: "claude",
		// API key, or a subscription token made with `claude setup-token` on a computer where claude.ai is reachable
		creds: []string{"ANTHROPIC_API_KEY", "CLAUDE_CODE_OAUTH_TOKEN"},
		args: func(p, model, _ string) []string {
			a := []string{"-p", p, "--output-format", "text", "--tools", "", "--strict-mcp-config", "--no-session-persistence", "--append-system-prompt", instruction}
			if model != "" {
				a = append(a, "--model", model)
			}
			return a
		},
		probe: "https://api.anthropic.com/v1/models",
	},
	{
		name: "gemini", bin: "gemini",
		creds: []string{"GEMINI_API_KEY"},
		args: func(p, model, _ string) []string {
			// Without --yolo, tools that change anything are not offered in a run without a terminal
			a := []string{"-p", instruction + "\n\n" + p, "--output-format", "text", "--approval-mode", "default"}
			if model != "" {
				a = append(a, "-m", model)
			}
			return a
		},
		probe: "https://generativelanguage.googleapis.com/v1beta/models",
	},
	{
		name: "codex", bin: "codex",
		// API key; a ChatGPT login (auth.json) is used instead when the codex-home volume holds one (see .env.example)
		creds: []string{"CODEX_API_KEY", "OPENAI_API_KEY"},
		args: func(p, model, out string) []string {
			a := []string{"exec", "--skip-git-repo-check", "--ephemeral", "-s", "read-only", "--color", "never", "-o", out}
			if model != "" {
				a = append(a, "-m", model)
			}
			return append(a, instruction+"\n\n"+p)
		},
		reads: true,
		probe: "https://api.openai.com/v1/models",
	},
}

func init() {
	for i := range agents {
		agents[i].keyEnv = agents[i].creds[0]
	}
}

func agentByName(name string) (agent, bool) {
	for _, a := range agents {
		if a.name == strings.ToLower(strings.TrimSpace(name)) {
			return a, true
		}
	}
	return agent{}, false
}

// credential: the first credential of the agent that is set, as NAME=value
func (c config) credential(a agent) (string, bool) {
	for _, name := range a.creds {
		if v := strings.TrimSpace(os.Getenv(name)); v != "" {
			return name + "=" + v, true
		}
	}
	if a.name == "codex" && c.codexLogin() {
		return "", true
	}
	return "", false
}

// codexLogin: a ChatGPT login copied into the codex-home volume (auth.json from `codex login` on another computer)
func (c config) codexLogin() bool {
	_, err := os.Stat(filepath.Join(env("CODEX_LOGIN_HOME", "/codex-home"), "auth.json"))
	return err == nil
}

func (s *server) command(ctx context.Context, a agent, args []string) (*exec.Cmd, error) {
	home := filepath.Join(s.cfg.homeRoot, "home-"+a.name)
	if err := os.MkdirAll(home, 0o700); err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, s.cfg.bins[a.name], args...)
	cmd.Dir = s.cfg.workDir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "LANG=C.UTF-8", "NO_COLOR=1", "CI=1",
		"DISABLE_AUTOUPDATER=1", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1"}
	if cred, ok := s.cfg.credential(a); ok && cred != "" {
		cmd.Env = append(cmd.Env, cred)
	}
	if a.name == "codex" && s.cfg.codexLogin() {
		cmd.Env = append(cmd.Env, "CODEX_HOME="+env("CODEX_LOGIN_HOME", "/codex-home"))
	}
	// The whole process group goes at the timeout: the CLIs start helpers of their own
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 3 * time.Second
	return cmd, nil
}

// limited keeps the first n bytes and drops the rest, so a talkative CLI cannot fill the memory
type limited struct {
	buf bytes.Buffer
	n   int
}

func (l *limited) Write(p []byte) (int, error) {
	if room := l.n - l.buf.Len(); room > 0 {
		if len(p) > room {
			l.buf.Write(p[:room])
		} else {
			l.buf.Write(p)
		}
	}
	return len(p), nil
}

func (s *server) run(ctx context.Context, a agent, question string) (string, error) {
	if _, ok := s.cfg.credential(a); !ok {
		return "", fmt.Errorf("%s has no credentials on this server", a.name)
	}
	out := ""
	if a.reads {
		f, err := os.CreateTemp(s.cfg.homeRoot, a.name+"-answer-*")
		if err != nil {
			return "", err
		}
		out = f.Name()
		f.Close()
		defer os.Remove(out)
	}
	// The question never begins the argument, so it cannot be read as an option of the CLI
	cmd, err := s.command(ctx, a, a.args("Question from the driver: "+question, s.cfg.models[a.name], out))
	if err != nil {
		return "", err
	}
	stdout, stderr := &limited{n: 64 << 10}, &limited{n: 16 << 10}
	cmd.Stdout, cmd.Stderr, cmd.Stdin = stdout, stderr, nil
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.buf.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.buf.String())
		}
		return "", fmt.Errorf("%s failed (%v): %s", a.name, err, msg)
	}
	if a.reads {
		b, err := os.ReadFile(out)
		if err != nil {
			return "", err
		}
		return string(b), nil
	}
	return stdout.buf.String(), nil
}

func (s *server) version(ctx context.Context, a agent) (string, error) {
	cmd, err := s.command(ctx, a, []string{"--version"})
	if err != nil {
		return "", err
	}
	b, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("not runnable: %v", err)
	}
	return strings.TrimSpace(strings.SplitN(string(b), "\n", 2)[0]), nil
}

// probe: does the provider's API answer this server at all? Without a key it should say 401/403/405 in its own words; a
// Cloudflare page or no answer means the network is in the way.
func probe(ctx context.Context, a agent, timeout time.Duration) map[string]any {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, a.probe, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return map[string]any{"url": a.probe, "reachable": false, "error": err.Error()}
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	blocked := strings.Contains(string(body), "Just a moment") || strings.Contains(string(body), "cf-chl")
	return map[string]any{"url": a.probe, "reachable": !blocked, "status": resp.StatusCode, "cloudflare_challenge": blocked}
}

// classify: a short reason for a failed answer, for the check
func classify(msg string) string {
	m := strings.ToLower(msg)
	switch {
	case strings.Contains(m, "timed out"):
		return "timeout"
	case strings.Contains(m, "unsupported_country") || strings.Contains(m, "not available in your") || strings.Contains(m, "location is not supported") || strings.Contains(m, "region"):
		return "region blocked"
	case strings.Contains(m, "just a moment") || strings.Contains(m, "cloudflare") || strings.Contains(m, "403"):
		return "blocked or forbidden"
	case strings.Contains(m, "401") || strings.Contains(m, "invalid api key") || strings.Contains(m, "invalid x-api-key") || strings.Contains(m, "authentication") || strings.Contains(m, "api key"):
		return "credentials"
	case strings.Contains(m, "429") || strings.Contains(m, "quota") || strings.Contains(m, "rate limit") || strings.Contains(m, "credit"):
		return "quota or billing"
	}
	return "other"
}
