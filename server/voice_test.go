package main

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeGemini answers generateContent as Gemini does: text for the recognition model, PCM for the speech model
func fakeGemini(t *testing.T, heard string, calls *[]string) *httptest.Server {
	t.Helper()
	g := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-goog-api-key") != "gkey" {
			w.WriteHeader(403)
			io.WriteString(w, `{"error":{"code":403,"status":"PERMISSION_DENIED","message":"secret detail"}}`)
			return
		}
		body, _ := io.ReadAll(r.Body)
		*calls = append(*calls, r.URL.Path)
		if strings.Contains(r.URL.Path, "tts") {
			if !strings.Contains(string(body), `"AUDIO"`) || !strings.Contains(string(body), "Kore") {
				t.Errorf("speech request without audio settings: %s", body)
			}
			pcm := base64.StdEncoding.EncodeToString([]byte{1, 0, 2, 0, 3, 0})
			io.WriteString(w, `{"candidates":[{"content":{"parts":[{"inlineData":{"mimeType":"audio/L16;codec=pcm;rate=24000","data":"`+pcm+`"}}]}}]}`)
			return
		}
		var req struct {
			Contents []struct {
				Parts []geminiPart `json:"parts"`
			} `json:"contents"`
		}
		json.Unmarshal(body, &req)
		p := req.Contents[0].Parts
		if len(p) != 2 || p[1].InlineData == nil || p[1].InlineData.MimeType != "audio/wav" {
			t.Errorf("recognition request without the recording: %s", body)
		} else if wavData, _ := base64.StdEncoding.DecodeString(p[1].InlineData.Data); string(wavData[:4]) != "RIFF" || len(wavData) != 44+16000 {
			t.Errorf("not a WAV of the recording: %d bytes", len(wavData))
		}
		io.WriteString(w, `{"candidates":[{"content":{"parts":[{"text":"`+heard+`"}]}}]}`)
	}))
	t.Cleanup(g.Close)
	return g
}

func voiceServer(t *testing.T, gemini string, key string) *httptest.Server {
	t.Helper()
	dir := t.TempDir()
	os.Mkdir(filepath.Join(dir, "work"), 0o755)
	clearCreds(t)
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "c")
	bin := fake(t, dir, "claude", `echo "It will be sunny."`)
	cfg := config{tokens: []string{token, "other-token-0123456789abcdef"}, timeout: 2 * time.Second, maxAsk: 50, maxAnswer: 200, models: map[string]string{},
		bins: map[string]string{"claude": bin}, workDir: filepath.Join(dir, "work"), homeRoot: dir, netTimeout: time.Second, perMinute: 100, perDay: 1000,
		queueWait: time.Second, enabled: map[string]bool{"claude": true}}
	s := &server{cfg: cfg, voice: voiceConfig{base: gemini, key: key, sttModel: "flash", ttsModel: "flash-tts", voice: "Kore", timeout: 2 * time.Second}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/voice", s.auth(s.handleVoice))
	mux.HandleFunc("GET /v1/audio/{id}", s.auth(s.handleAudio))
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts
}

func post(t *testing.T, ts *httptest.Server, tok string, body []byte) (int, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest("POST", ts.URL+"/v1/voice", strings.NewReader(string(body)))
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func TestVoice(t *testing.T) {
	var calls []string
	g := fakeGemini(t, "Will it rain in Riga tomorrow?", &calls)
	ts := voiceServer(t, g.URL, "gkey")
	half := make([]byte, 16000) // half a second
	code, out := post(t, ts, token, half)
	if code != 200 || out["question"] != "Will it rain in Riga tomorrow?" || out["answer"] != "It will be sunny." || out["rate"] != 24000.0 || out["bytes"] != 6.0 {
		t.Fatalf("voice: %d %v", code, out)
	}
	if len(calls) != 2 || calls[0] != "/models/flash:generateContent" || calls[1] != "/models/flash-tts:generateContent" {
		t.Fatalf("gemini calls: %v", calls)
	}
	get := func(tok string) (int, string, []byte) {
		req, _ := http.NewRequest("GET", ts.URL+"/v1/audio/"+out["audio"].(string), nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, resp.Header.Get("Content-Type"), b
	}
	if c, ct, b := get(token); c != 200 || ct != "audio/L16;rate=24000;channels=1" || string(b) != "\x01\x00\x02\x00\x03\x00" {
		t.Fatalf("audio: %d %q %v", c, ct, b)
	}
	if c, _, _ := get("other-token-0123456789abcdef"); c != 404 {
		t.Fatalf("another token got the audio: %d", c)
	}
	if c, _ := post(t, ts, token, make([]byte, 100)); c != 400 {
		t.Fatalf("a too short recording: %d", c)
	}
	if c, _ := post(t, ts, token, make([]byte, 16000*2*31)); c != 413 {
		t.Fatalf("a too long recording: %d", c)
	}
}

func TestVoiceNothingHeardAndErrors(t *testing.T) {
	var calls []string
	g := fakeGemini(t, " ", &calls)
	if c, out := post(t, voiceServer(t, g.URL, "gkey"), token, make([]byte, 16000)); c != 422 || out["error"] != "nothing was heard" {
		t.Fatalf("silence: %d %v", c, out)
	}
	if len(calls) != 1 {
		t.Fatalf("spoke although nothing was heard: %v", calls)
	}
	c, out := post(t, voiceServer(t, g.URL, "wrong"), token, make([]byte, 16000))
	if c != 502 || strings.Contains(out["error"].(string), "secret detail") || !strings.Contains(out["error"].(string), "PERMISSION_DENIED") {
		t.Fatalf("a refused key: %d %v", c, out)
	}
	if c, out := post(t, voiceServer(t, g.URL, ""), token, make([]byte, 16000)); c != 503 || !strings.Contains(out["error"].(string), "GEMINI_API_KEY") {
		t.Fatalf("no key: %d %v", c, out)
	}
}

func TestPCMRate(t *testing.T) {
	for mime, want := range map[string]int{"audio/L16;codec=pcm;rate=24000": 24000, "audio/L16; rate=16000": 16000, "audio/L16": 24000, "audio/mpeg": 0, "audio/L16;rate=9": 0} {
		if got, _ := pcmRate(mime); got != want {
			t.Errorf("%s: %d", mime, got)
		}
	}
}

func TestAudioStoreKeepsFew(t *testing.T) {
	var st audioStore
	now := time.Now()
	first := st.put("a", []byte{1}, 24000, now)
	for i := 0; i < audioMost; i++ {
		st.put("a", []byte{1}, 24000, now)
	}
	if _, ok := st.get("a", first, now); ok {
		t.Fatal("the oldest stays")
	}
	last := st.put("a", []byte{1}, 24000, now)
	if _, ok := st.get("a", last, now.Add(audioKeep+time.Second)); ok {
		t.Fatal("kept past its time")
	}
}

func TestSpokenPart(t *testing.T) {
	if got := spokenPart("  Short.  ", 600); got != "Short." {
		t.Fatalf("short: %q", got)
	}
	long := strings.Repeat("Первое предложение здесь. ", 40)
	got := spokenPart(long, 600)
	if n := len([]rune(got)); n > 600 || n < 300 || !strings.HasSuffix(got, ".") {
		t.Fatalf("sentence cut: %d letters, %q", n, got[len(got)-20:])
	}
	words := strings.Repeat("word ", 200)
	if got := spokenPart(words, 600); !strings.HasSuffix(got, "word…") || len([]rune(got)) > 601 {
		t.Fatalf("word cut: %q", got[len(got)-10:])
	}
}

func TestUnwav(t *testing.T) {
	pcm := []byte{1, 2, 3, 4}
	file := wav(pcm, 24000)
	if got, rate, ok := unwav(file); !ok || rate != 24000 || string(got) != string(pcm) {
		t.Fatalf("plain: %v %d %v", got, rate, ok)
	}
	// another chunk of odd size before the sound, and a streamed file's endless size
	extra := append(append([]byte{}, file[:36]...), "LIST\x03\x00\x00\x00abc\x00data\xff\xff\xff\xff\x01\x02\x03\x04"...)
	if got, rate, ok := unwav(extra); !ok || rate != 24000 || string(got) != string(pcm) {
		t.Fatalf("extra chunk: %v %d %v", got, rate, ok)
	}
	stereo := append([]byte{}, file...)
	stereo[22] = 2
	for name, b := range map[string][]byte{"pcm": pcm, "cut": file[:30], "no sound": file[:44], "stereo": stereo} {
		if _, _, ok := unwav(b); ok {
			t.Errorf("%s: taken as a WAV file", name)
		}
	}
}
