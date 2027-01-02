package main

// Voice: the radio sends what the driver said, the server has Gemini write it down, asks the agent as POST /v1/ask does, and has
// Gemini read the answer aloud. Claude cannot hear or speak through its API, so both ends are Gemini's (GEMINI_API_KEY).
//
//   POST /v1/voice?agent=claude   body: raw PCM, 16-bit little-endian, mono, 16000 Hz (the radio's microphone), at most MaxVoiceSeconds
//     200 {"question","answer","agent","audio":"<id>","rate":24000,"bytes":N,"ms":{...}}   or "audio_error" when only the speech failed
//     422 {"error":"nothing was heard"}
//   GET /v1/audio/<id>            the answer's speech: raw PCM, 16-bit little-endian, mono, at "rate". Kept in memory for a few minutes,
//                                 for the token that asked only; never written to disk.
//
// Recordings and speech are never logged or stored: the log has lengths and times only, as for /v1/ask.

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	voiceRate       = 16000 // what the radio records
	maxVoiceSeconds = 30
	audioKeep       = 5 * time.Minute
	audioMost       = 8   // answers kept at once; the oldest goes first
	spokenMost      = 600 // letters read aloud, about 40 s: the radio keeps the whole sound in memory
)

const transcribePrompt = "This is a recording of a driver speaking to a voice assistant in a car. Write down exactly what is said, in the language " +
	"it is said in, with normal punctuation. Reply with only the words spoken. If nothing intelligible is said, reply with nothing at all."

type voiceConfig struct {
	base, key, sttModel, ttsModel, voice string
	timeout                              time.Duration
}

func loadVoiceConfig() voiceConfig {
	return voiceConfig{
		base:     strings.TrimRight(env("GEMINI_BASE_URL", "https://generativelanguage.googleapis.com/v1beta"), "/"),
		key:      strings.TrimSpace(os.Getenv("GEMINI_API_KEY")),
		sttModel: env("GEMINI_STT_MODEL", "gemini-3.5-flash-lite"),
		ttsModel: env("GEMINI_TTS_MODEL", "gemini-3.8-flash-lite-tts"),
		voice:    env("GEMINI_VOICE", "Kore"),
		timeout:  time.Duration(envInt("VOICE_TIMEOUT_SECONDS", 40)) * time.Second,
	}
}

type spoken struct {
	pcm     []byte
	rate    int
	owner   string
	expires time.Time
}

type audioStore struct {
	mu    sync.Mutex
	items map[string]*spoken
	order []string
}

func (st *audioStore) put(owner string, pcm []byte, rate int, now time.Time) string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	id := hex.EncodeToString(b)
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.items == nil {
		st.items = map[string]*spoken{}
	}
	st.sweep(now)
	for len(st.order) >= audioMost {
		delete(st.items, st.order[0])
		st.order = st.order[1:]
	}
	st.items[id] = &spoken{pcm: pcm, rate: rate, owner: owner, expires: now.Add(audioKeep)}
	st.order = append(st.order, id)
	return id
}

func (st *audioStore) get(owner, id string, now time.Time) (*spoken, bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.sweep(now)
	a, ok := st.items[id]
	if !ok || a.owner != owner {
		return nil, false
	}
	return a, true
}

func (st *audioStore) sweep(now time.Time) {
	kept := st.order[:0]
	for _, id := range st.order {
		if a := st.items[id]; a != nil && now.Before(a.expires) {
			kept = append(kept, id)
		} else {
			delete(st.items, id)
		}
	}
	st.order = kept
}

// wav puts a WAV header before raw 16-bit mono PCM, as Gemini wants a known container
func wav(pcm []byte, rate int) []byte {
	var b bytes.Buffer
	w := func(v any) { _ = binary.Write(&b, binary.LittleEndian, v) }
	b.WriteString("RIFF")
	w(uint32(36 + len(pcm)))
	b.WriteString("WAVEfmt ")
	w(uint32(16))
	w(uint16(1))
	w(uint16(1))
	w(uint32(rate))
	w(uint32(rate * 2))
	w(uint16(2))
	w(uint16(16))
	b.WriteString("data")
	w(uint32(len(pcm)))
	b.Write(pcm)
	return b.Bytes()
}

type geminiPart struct {
	Text       string `json:"text,omitempty"`
	InlineData *struct {
		MimeType string `json:"mimeType"`
		Data     string `json:"data"`
	} `json:"inlineData,omitempty"`
}

type geminiReply struct {
	Candidates []struct {
		Content struct {
			Parts []geminiPart `json:"parts"`
		} `json:"content"`
		FinishReason string `json:"finishReason"`
	} `json:"candidates"`
	Error *struct {
		Code   int    `json:"code"`
		Status string `json:"status"`
	} `json:"error"`
}

var errNoKey = errors.New("no GEMINI_API_KEY")

// gemini calls generateContent. Only the HTTP status and Google's status word can reach the radio or the log, never the reply's text
func (vc voiceConfig) gemini(ctx context.Context, model string, body any) (*geminiReply, error) {
	if vc.key == "" {
		return nil, errNoKey
	}
	data, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, "POST", vc.base+"/models/"+model+":generateContent", bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", vc.key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("gemini unreachable")
	}
	defer resp.Body.Close()
	var out geminiReply
	if err := json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(&out); err != nil {
		return nil, fmt.Errorf("gemini %d: unreadable reply", resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK || out.Error != nil {
		st := ""
		if out.Error != nil {
			st = " " + out.Error.Status
		}
		return nil, fmt.Errorf("gemini %d%s", resp.StatusCode, st)
	}
	return &out, nil
}

func (vc voiceConfig) transcribe(ctx context.Context, pcm []byte) (string, error) {
	body := map[string]any{
		"contents": []any{map[string]any{"parts": []any{
			map[string]any{"text": transcribePrompt},
			map[string]any{"inlineData": map[string]string{"mimeType": "audio/wav", "data": base64.StdEncoding.EncodeToString(wav(pcm, voiceRate))}},
		}}},
		"generationConfig": map[string]any{"temperature": 0},
	}
	out, err := vc.gemini(ctx, vc.sttModel, body)
	if err != nil {
		return "", err
	}
	var text strings.Builder
	for _, c := range out.Candidates {
		for _, p := range c.Content.Parts {
			text.WriteString(p.Text)
		}
		break
	}
	return strings.TrimSpace(text.String()), nil
}

// speak returns 16-bit mono PCM and its rate
func (vc voiceConfig) speak(ctx context.Context, text string) ([]byte, int, error) {
	body := map[string]any{
		"contents": []any{map[string]any{"parts": []any{map[string]any{"text": text}}}},
		"generationConfig": map[string]any{
			"responseModalities": []string{"AUDIO"},
			"speechConfig":       map[string]any{"voiceConfig": map[string]any{"prebuiltVoiceConfig": map[string]string{"voiceName": vc.voice}}},
		},
	}
	out, err := vc.gemini(ctx, vc.ttsModel, body)
	if err != nil {
		return nil, 0, err
	}
	for _, c := range out.Candidates {
		for _, p := range c.Content.Parts {
			if p.InlineData == nil || p.InlineData.Data == "" {
				continue
			}
			pcm, err := base64.StdEncoding.DecodeString(p.InlineData.Data)
			if err != nil {
				return nil, 0, fmt.Errorf("gemini: bad audio")
			}
			if pcm, rate, ok := unwav(pcm); ok {
				return pcm, rate, nil
			}
			rate, ok := pcmRate(p.InlineData.MimeType)
			if !ok {
				return nil, 0, fmt.Errorf("gemini: audio is not 16-bit PCM")
			}
			return pcm, rate, nil
		}
	}
	return nil, 0, fmt.Errorf("gemini: no audio")
}

// unwav takes the sound and its rate out of a 16-bit mono PCM WAV file, which the newer voice models send
func unwav(b []byte) ([]byte, int, bool) {
	if len(b) < 12 || string(b[:4]) != "RIFF" || string(b[8:12]) != "WAVE" {
		return nil, 0, false
	}
	rate := 0
	for b = b[12:]; len(b) >= 8; {
		id, size := string(b[:4]), int(binary.LittleEndian.Uint32(b[4:8]))
		b = b[8:]
		if id == "data" {
			// a streamed file may give a size larger than the file
			pcm := b[:min(size, len(b))]
			return pcm[:len(pcm)&^1], rate, rate != 0 && len(pcm) > 1
		}
		if size > len(b) {
			break
		}
		if id == "fmt " {
			if size < 16 || binary.LittleEndian.Uint16(b[2:]) != 1 || binary.LittleEndian.Uint16(b[14:]) != 16 {
				return nil, 0, false
			}
			if rate = int(binary.LittleEndian.Uint32(b[4:])); rate < 8000 || rate > 48000 {
				return nil, 0, false
			}
		}
		b = b[min(size+size&1, len(b)):]
	}
	return nil, 0, false
}

// pcmRate reads "audio/L16;codec=pcm;rate=24000"
func pcmRate(mime string) (int, bool) {
	parts := strings.Split(strings.ReplaceAll(strings.ToLower(mime), " ", ""), ";")
	if len(parts) == 0 || parts[0] != "audio/l16" {
		return 0, false
	}
	rate := 24000
	for _, p := range parts[1:] {
		if v, ok := strings.CutPrefix(p, "rate="); ok {
			n, err := strconv.Atoi(v)
			if err != nil || n < 8000 || n > 48000 {
				return 0, false
			}
			rate = n
		}
	}
	return rate, true
}

// POST /v1/voice
func (s *server) handleVoice(w http.ResponseWriter, r *http.Request) {
	id := idOf(r)
	name := r.URL.Query().Get("agent")
	if name == "" {
		name = "claude"
	}
	a, ok := agentByName(name)
	switch {
	case !ok:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unknown agent"})
		return
	case !s.cfg.enabled[a.name]:
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": a.name + " is not enabled on this server (ENABLED_AGENTS)"})
		return
	case !s.hasCred(a):
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": a.name + " has no credentials on this server"})
		return
	case s.voice.key == "":
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "voice needs GEMINI_API_KEY on this server"})
		return
	}
	most := voiceRate * 2 * maxVoiceSeconds
	pcm, err := io.ReadAll(http.MaxBytesReader(w, r.Body, int64(most)))
	switch {
	case err != nil:
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": fmt.Sprintf("at most %d seconds", maxVoiceSeconds)})
		return
	case len(pcm) < voiceRate/2 || len(pcm)%2 != 0: // under a quarter of a second
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "the recording is too short"})
		return
	}
	if ok, why := s.allow(id, time.Now()); !ok {
		log.Printf("limit token=%s: %s", id, why)
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": why})
		return
	}
	ms := map[string]int64{}
	ctx, cancel := context.WithTimeout(r.Context(), s.voice.timeout)
	t := time.Now()
	question, err := s.voice.transcribe(ctx, pcm)
	cancel()
	ms["hear"] = time.Since(t).Milliseconds()
	if err != nil {
		s.refund(id)
		log.Printf("voice token=%s hear failed: %v", id, err)
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "speech recognition failed: " + err.Error()})
		return
	}
	if question == "" {
		s.refund(id)
		log.Printf("voice token=%s audio_ms=%d nothing heard", id, len(pcm)*1000/(voiceRate*2))
		writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": "nothing was heard"})
		return
	}
	question = trim(question, s.cfg.maxAsk)
	res := s.ask(r.Context(), id, a, question)
	ms["ask"] = res.Ms
	out := map[string]any{"question": question, "agent": a.name, "ms": ms}
	if res.busy {
		s.refund(id)
		out["error"] = res.Error
		writeJSON(w, http.StatusServiceUnavailable, out)
		return
	}
	if res.Error != "" {
		out["error"], out["kind"] = res.Error, res.Kind
		writeJSON(w, http.StatusBadGateway, out)
		return
	}
	out["answer"] = res.Answer
	ctx, cancel = context.WithTimeout(r.Context(), s.voice.timeout)
	t = time.Now()
	speech, rate, err := s.voice.speak(ctx, spokenPart(res.Answer, spokenMost))
	cancel()
	ms["speak"] = time.Since(t).Milliseconds()
	if err != nil {
		out["audio_error"] = err.Error() // the answer is still there to read
	} else {
		out["audio"], out["rate"], out["bytes"] = s.audio.put(id, speech, rate, time.Now()), rate, len(speech)
	}
	log.Printf("voice token=%s agent=%s audio_ms=%d question_chars=%d answer_chars=%d speech_bytes=%d ms=%v error=%q", id, a.name,
		len(pcm)*1000/(voiceRate*2), len([]rune(question)), len([]rune(res.Answer)), len(speech), ms, errText(err))
	writeJSON(w, http.StatusOK, out)
}

// spokenPart: the answer up to `most` letters, ended at the last sentence (or else word) that fits
func spokenPart(s string, most int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= most {
		return string(r)
	}
	r = r[:most]
	for i := len(r) - 1; i > most/2; i-- {
		if (r[i] == '.' || r[i] == '!' || r[i] == '?' || r[i] == '。') && (i+1 == len(r) || r[i+1] == ' ' || r[i+1] == '\n') {
			return string(r[:i+1])
		}
	}
	for i := len(r) - 1; i > most/2; i-- {
		if r[i] == ' ' || r[i] == '\n' {
			return strings.TrimSpace(string(r[:i])) + "…"
		}
	}
	return string(r) + "…"
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// GET /v1/audio/{id}
func (s *server) handleAudio(w http.ResponseWriter, r *http.Request) {
	a, ok := s.audio.get(idOf(r), r.PathValue("id"), time.Now())
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "no such audio"})
		return
	}
	w.Header().Set("Content-Type", fmt.Sprintf("audio/L16;rate=%d;channels=1", a.rate))
	w.Header().Set("Content-Length", strconv.Itoa(len(a.pcm)))
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(a.pcm)
}
