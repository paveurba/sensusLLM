/* SPDX-License-Identifier: MIT
 * SensusLLM's program: the server and its token from a USB stick, a test of the way to the server, and a question to the agent there.
 *
 * Qt's thread (the page's signals, on_start, on_beat) starts a job; a second thread does it and only appends to `lines` and fills `answer`;
 * on_beat hands both to the page and, when the job is done, gives the unit's network back. The token never goes to the page, the log or the report.
 * Talk (voice.c): the car's microphone until the driver is quiet, the sound to the server's /v1/voice, the answer shown and then read aloud. */
#include "tile.h"
#include "log.h"
#include "net/net.h"
#include "voice.h"
#include <ihu/ihu.h>

enum { Q_MAX = 4, Q_LEN = 400 };
typedef struct { char server[104], token[132], agent[16]; int questions; char q[Q_MAX][Q_LEN]; } Conf;
enum { IDLE, RUNNING, DONE };
enum { TEST = 1, ASK, LOAD, TALK };
enum { LISTENING = 1, THINKING, SPEAKING };                  /* what Talk is doing: the page's `talk` */
enum { HEAD = 2048, SPEECH_MOST = 2600000 };                 /* room for the request before the sound; the spoken answer, about 54 s at 24 kHz */

static Conf conf, pending;                 /* conf: written on Qt's thread while no job runs; pending: by the LOAD job */
static int have_conf, have_pending;
static volatile int state;
static int kind, which, unit_asked;
static wchar_t lines[6000];
static volatile unsigned lines_n;
static unsigned lines_shown;
static wchar_t answer[6000];
static int answer_n, loaded_ok;
static char wire[24 << 10];                /* the request, then the answer: the job's alone */
static char text[8 << 10];                 /* a file */
static short recorded[HEAD / 2 + VOICE_MOST_S * VOICE_RATE];  /* the request's head, then the sound right after it */
static volatile int talk_stage, stop_listening, stop_speaking;
static int talk_shown;
static wchar_t heard[800];                 /* what the server heard */
static volatile int heard_n, answer_ready;

/* ---- small things without a C library ---- */

static unsigned len(const char *s) { unsigned n = 0; while (s[n]) n++; return n; }
static int same(const char *a, const char *b, unsigned n) { for (unsigned i = 0; i < n; i++) if (a[i] != b[i]) return 0; return 1; }
static const char *find(const char *s, unsigned n, const char *what)
{
  unsigned k = len(what);
  for (unsigned i = 0; i + k <= n; i++) if (same(s + i, what, k)) return s + i;
  return 0;
}
typedef struct { char *p; unsigned n, max; } Out;
static void put(Out *o, const char *s, unsigned n) { for (unsigned i = 0; i < n && o->n + 1 < o->max; i++) o->p[o->n++] = s[i]; o->p[o->n] = 0; }
static void puts_(Out *o, const char *s) { put(o, s, len(s)); }
static void putu(Out *o, unsigned v) { char b[12]; int i = 11; b[i] = 0; do { b[--i] = (char)('0' + v % 10); v /= 10; } while (v); puts_(o, b + i); }
/* ASCII to wide */
static void wide(wchar_t *w, unsigned max, const char *s) { unsigned i = 0; for (; s[i] && i + 1 < max; i++) w[i] = (unsigned char)s[i]; w[i] = 0; }
/* UTF-8 to UTF-16; a broken sequence becomes U+FFFD */
static int utf16(const unsigned char *s, unsigned n, wchar_t *w, int max)
{
  int k = 0;
  for (unsigned i = 0; i < n && k + 2 < max;) {
    unsigned c = s[i], more = c < 0x80 ? 0 : (c & 0xe0) == 0xc0 ? 1 : (c & 0xf0) == 0xe0 ? 2 : (c & 0xf8) == 0xf0 ? 3 : 9;
    if (more == 9 || i + more >= n + (more ? 0 : 1)) { w[k++] = 0xfffd; i++; continue; }
    c = more ? c & (0x3f >> more) : c;
    unsigned j = 1;
    for (; j <= more; j++) { if ((s[i + j] & 0xc0) != 0x80) break; c = c << 6 | (s[i + j] & 0x3f); }
    if (j <= more) { w[k++] = 0xfffd; i += j; continue; }
    i += 1 + more;
    if (c >= 0x10000) { c -= 0x10000; w[k++] = (wchar_t)(0xd800 + (c >> 10)); w[k++] = (wchar_t)(0xdc00 + (c & 0x3ff)); }
    else w[k++] = (wchar_t)c;
  }
  w[k] = 0;
  return k;
}
/* UTF-16 to UTF-8, for the report */
static void utf8(Out *o, const wchar_t *w, unsigned n)
{
  for (unsigned i = 0; i < n; i++) {
    unsigned c = w[i];
    if (c >= 0xd800 && c < 0xdc00 && i + 1 < n) { c = 0x10000 + ((c - 0xd800) << 10) + (w[i + 1] - 0xdc00); i++; }
    char b[4]; unsigned k;
    if (c < 0x80) { b[0] = (char)c; k = 1; }
    else if (c < 0x800) { b[0] = (char)(0xc0 | c >> 6); b[1] = (char)(0x80 | (c & 0x3f)); k = 2; }
    else if (c < 0x10000) { b[0] = (char)(0xe0 | c >> 12); b[1] = (char)(0x80 | (c >> 6 & 0x3f)); b[2] = (char)(0x80 | (c & 0x3f)); k = 3; }
    else { b[0] = (char)(0xf0 | c >> 18); b[1] = (char)(0x80 | (c >> 12 & 0x3f)); b[2] = (char)(0x80 | (c >> 6 & 0x3f)); b[3] = (char)(0x80 | (c & 0x3f)); k = 4; }
    put(o, b, k);
  }
}
static int hex4ok(const char *p, const char *e)
{
  if (e - p < 4) return 0;
  for (int i = 0; i < 4; i++) { char c = p[i]; if (!((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F'))) return 0; }
  return 1;
}
static unsigned hex4(const char *p)
{
  unsigned v = 0;
  for (int i = 0; i < 4; i++) { char c = p[i]; v = v << 4 | (unsigned)(c <= '9' ? c - '0' : (c | 0x20) - 'a' + 10); }
  return v;
}
/* one code point as UTF-8 into out, which has room for `room` bytes; how many, 0 if it does not fit */
static unsigned put_utf8(char *out, unsigned room, unsigned u)
{
  unsigned k = u < 0x80 ? 1 : u < 0x800 ? 2 : u < 0x10000 ? 3 : 4;
  if (k >= room) return 0;
  if (k == 1) out[0] = (char)u;
  else if (k == 2) { out[0] = (char)(0xc0 | u >> 6); out[1] = (char)(0x80 | (u & 0x3f)); }
  else if (k == 3) { out[0] = (char)(0xe0 | u >> 12); out[1] = (char)(0x80 | (u >> 6 & 0x3f)); out[2] = (char)(0x80 | (u & 0x3f)); }
  else { out[0] = (char)(0xf0 | u >> 18); out[1] = (char)(0x80 | (u >> 12 & 0x3f)); out[2] = (char)(0x80 | (u >> 6 & 0x3f)); out[3] = (char)(0x80 | (u & 0x3f)); }
  return k;
}

/* ---- JSON: just enough of it, but by its grammar. Each returns where the thing ends, or 0 if it is not good JSON ---- */

static const char *ws(const char *p, const char *e) { while (p < e && (*p == ' ' || *p == '\t' || *p == '\n' || *p == '\r')) p++; return p; }
/* a string at its opening quote; decoded as UTF-8 into raw (max bytes, cut short there) if raw */
static const char *jstring(const char *p, const char *e, char *raw, unsigned max, unsigned *got)
{
  unsigned n = 0;
  if (p >= e || *p != '"') return 0;
  for (p++; p < e;) {
    unsigned char c = (unsigned char)*p++;
    unsigned u = c, k = 1;
    if (c == '"') { if (got) *got = n; return p; }
    if (c < 0x20) return 0;
    if (c == '\\') {
      if (p >= e) return 0;
      c = (unsigned char)*p++;
      if (c == '"' || c == '\\' || c == '/') u = c;
      else if (c == 'b' || c == 'f' || c == 't') u = ' ';
      else if (c == 'n' || c == 'r') u = '\n';
      else if (c == 'u') {
        if (!hex4ok(p, e)) return 0;
        u = hex4(p); p += 4;
        if (u >= 0xdc00 && u < 0xe000) return 0;
        if (u >= 0xd800 && u < 0xdc00) {
          if (e - p < 6 || p[0] != '\\' || p[1] != 'u' || !hex4ok(p + 2, e)) return 0;
          unsigned l = hex4(p + 2);
          if (l < 0xdc00 || l >= 0xe000) return 0;
          p += 6;
          u = 0x10000 + ((u - 0xd800) << 10) + (l - 0xdc00);
        }
      } else return 0;
      if (raw) { k = put_utf8(raw + n, max - n, u); n += k; }
      continue;
    }
    if (raw && n + 1 < max) raw[n++] = (char)c;           /* UTF-8 bytes as they are: utf16() checks them */
  }
  return 0;
}
static const char *jvalue(const char *p, const char *e)
{
  p = ws(p, e);
  if (p >= e) return 0;
  if (*p == '"') return jstring(p, e, 0, 0, 0);
  if (*p == '{' || *p == '[') {
    int depth = 0;
    while (p < e) {
      if (*p == '"') { if (!(p = jstring(p, e, 0, 0, 0))) return 0; continue; }
      if (*p == '{' || *p == '[') depth++;
      else if ((*p == '}' || *p == ']') && --depth == 0) return p + 1;
      p++;
    }
    return 0;
  }
  const char *v = p;                                      /* a number, true, false or null */
  while (p < e && ((*p >= '0' && *p <= '9') || (*p >= 'a' && *p <= 'z') || *p == '-' || *p == '+' || *p == '.' || *p == 'E')) p++;
  return p > v ? p : 0;
}
/* the value of `key` in the object at s: its start, and its end in *end; 0 if there is none */
static const char *jfield(const char *s, const char *e, const char *key, const char **end)
{
  char name[40];
  unsigned k;
  const char *p = ws(s, e);
  if (p >= e || *p != '{') return 0;
  p = ws(p + 1, e);
  if (p < e && *p == '}') return 0;
  for (;;) {
    if (!(p = jstring(p, e, name, sizeof name, &k))) return 0;
    p = ws(p, e);
    if (p >= e || *p != ':') return 0;
    const char *v = ws(p + 1, e), *ve = jvalue(v, e);
    if (!ve) return 0;
    if (k == len(key) && same(name, key, k)) { *end = ve; return v; }
    p = ws(ve, e);
    if (p >= e || *p != ',') return 0;
    p = ws(p + 1, e);
  }
}
static int jtrue(const char *s, const char *e, const char *key) { const char *ve, *v = jfield(s, e, key, &ve); return v && ve - v == 4 && same(v, "true", 4); }
/* the string value of `key` in the object at s, as UTF-16; -1 if there is none */
static int json_text(const char *s, unsigned n, const char *key, wchar_t *w, int max)
{
  static char raw[16 << 10];
  const char *ve, *v = jfield(s, s + n, key, &ve);
  unsigned k;
  if (!v || *v != '"' || !jstring(v, ve, raw, sizeof raw, &k)) return -1;
  return utf16((const unsigned char *)raw, k, w, max);
}
/* {"agents":[{"agent":"claude","credentials":true,"installed":true,...},...]}: is this agent installed and has it credentials? -1 not good JSON */
static int agent_ready(const char *s, unsigned n, const char *agent)
{
  const char *ve, *e = s + n, *p = jfield(s, e, "agents", &ve);
  if (!p || *p != '[') return -1;
  for (p = ws(p + 1, ve); p < ve && *p != ']';) {
    const char *oe = jvalue(p, ve), *ne, *name = oe ? jfield(p, oe, "agent", &ne) : 0;
    char got[16];
    unsigned k;
    if (!oe) return -1;
    if (name && jstring(name, ne, got, sizeof got, &k) && k == len(agent) && same(got, agent, k)) return jtrue(p, oe, "installed") && jtrue(p, oe, "credentials");
    p = ws(oe, ve);
    if (p < ve && *p == ',') p = ws(p + 1, ve);
  }
  return 0;
}

/* ---- what the job says: appended only, so that Qt's thread can read up to lines_n while it goes on ---- */

static void say(const wchar_t *line)
{
  unsigned n = __atomic_load_n(&lines_n, __ATOMIC_RELAXED), k = (unsigned)ihu_wcslen(line);
  if (n + k + 2 >= sizeof lines / sizeof *lines) return;
  if (n) lines[n++] = L'\n';
  for (unsigned i = 0; i < k; i++) lines[n + i] = line[i];
  ihu_log(L"[llm] %s", line);
  __atomic_store_n(&lines_n, n + k, __ATOMIC_RELEASE);
}
/* wsprintfW writes at most 1024 letters; every %s given to SAY is shorter than 400 */
#define SAY(...) do { wchar_t said_[1100]; wsprintfW(said_, __VA_ARGS__); say(said_); } while (0)

/* ---- the settings: sensusllm.conf, lines of key=value in UTF-8 ---- */

static void cut(char **a, char **b)                   /* the spaces at both ends */
{
  while (*a < *b && (**a == ' ' || **a == '\t')) (*a)++;
  while (*b > *a && ((*b)[-1] == ' ' || (*b)[-1] == '\t' || (*b)[-1] == '\r')) (*b)--;
}
static void copy(char *to, unsigned max, const char *a, const char *b) { unsigned n = 0; while (a + n < b && n + 1 < max) { to[n] = a[n]; n++; } to[n] = 0; }
/* 0, or what is wrong, for the page */
static const wchar_t *parse(char *s, unsigned n, Conf *c)
{
  for (unsigned i = 0; i < sizeof *c; i++) ((char *)c)[i] = 0;
  if (n >= 3 && same(s, "\xef\xbb\xbf", 3)) { s += 3; n -= 3; }
  for (char *p = s, *end = s + n; p < end;) {
    char *e = p;
    while (e < end && *e != '\n') e++;
    char *eq = p;
    while (eq < e && *eq != '=') eq++;
    char *k = p, *ke = eq, *v = eq + 1, *ve = e;
    p = e + 1;
    cut(&k, &ke);
    if (eq >= e || k == ke || *k == '#') continue;
    cut(&v, &ve);
    unsigned kn = (unsigned)(ke - k);
    if (kn == 6 && same(k, "server", 6)) {
      if (ve - v > 8 && same(v, "https://", 8)) v += 8;
      while (ve > v && ve[-1] == '/') ve--;
      copy(c->server, sizeof c->server, v, ve);
    } else if (kn == 5 && same(k, "token", 5)) copy(c->token, sizeof c->token, v, ve);
    else if (kn == 5 && same(k, "agent", 5)) copy(c->agent, sizeof c->agent, v, ve);
    else if (kn == 8 && same(k, "question", 8) && c->questions < Q_MAX && ve > v) copy(c->q[c->questions++], Q_LEN, v, ve);
  }
  unsigned dots = 0, sn = len(c->server);
  for (unsigned i = 0; i < sn; i++) {
    char ch = c->server[i];
    if (ch >= 'A' && ch <= 'Z') c->server[i] = ch = (char)(ch + 32);
    if (!((ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || ch == '.' || ch == '-')) return L"server= may have only a host name, such as llm.example.com";
    dots += ch == '.';
  }
  if (sn < 4 || !dots) return L"server= is missing";
  unsigned tn = len(c->token);
  if (tn < 24) return L"token= is missing or shorter than 24 characters";
  for (unsigned i = 0; i < tn; i++) if (c->token[i] <= ' ' || c->token[i] > '~') return L"token= has a space or a letter that is not plain ASCII";
  if (!c->agent[0]) { static const char claude[] = "claude"; copy(c->agent, sizeof c->agent, claude, claude + 6); }
  for (const char *a = c->agent; *a; a++) if (*a < 'a' || *a > 'z') return L"agent= is a name such as claude";
  if (!c->questions) {
    static const char *const usual[] = { "Say hello to the driver in one short sentence.", "\xd0\xa1\xd0\xba\xd0\xbe\xd0\xbb\xd1\x8c\xd0\xba\xd0\xbe "
      "\xd0\xba\xd0\xb8\xd0\xbb\xd0\xbe\xd0\xbc\xd0\xb5\xd1\x82\xd1\x80\xd0\xbe\xd0\xb2 \xd0\xbe\xd1\x82 \xd0\xa0\xd0\xb8\xd0\xb3\xd0\xb8 \xd0\xb4\xd0\xbe "
      "\xd0\x92\xd0\xb8\xd0\xbb\xd1\x8c\xd0\xbd\xd1\x8e\xd1\x81\xd0\xb0?" };     /* "How many kilometres from Riga to Vilnius?" in Russian */
    for (int i = 0; i < 2; i++) copy(c->q[c->questions++], Q_LEN, usual[i], usual[i] + len(usual[i]));
  }
  return 0;
}
static int read_file(const wchar_t *path, char *buf, unsigned max, unsigned *got)
{
  HANDLE f = CreateFileW(path, GENERIC_READ, FILE_SHARE_READ, 0, OPEN_EXISTING, FILE_ATTRIBUTE_NORMAL, 0);
  DWORD n = 0;
  *got = 0;
  if (f == INVALID_HANDLE_VALUE) return 0;
  int ok = ReadFile(f, buf, max - 1, &n, 0) && n < max - 1;          /* a file as large as the buffer is no settings file */
  CloseHandle(f);
  buf[n] = 0; *got = n;
  return ok;
}
static int write_file(const wchar_t *path, const char *buf, unsigned n)
{
  HANDLE f = CreateFileW(path, GENERIC_WRITE, 0, 0, CREATE_ALWAYS, FILE_ATTRIBUTE_NORMAL, 0);
  DWORD put = 0;
  if (f == INVALID_HANDLE_VALUE) return 0;
  int ok = WriteFile(f, buf, n, &put, 0) && put == n;
  FlushFileBuffers(f);
  CloseHandle(f);
  return ok;
}
static void data_path(wchar_t *path, const wchar_t *name)
{
  wsprintfW(path, L"%sdata", tile_base());
  CreateDirectoryW(path, 0);
  wsprintfW(path, L"%sdata\\%s", tile_base(), name);
}
/* the sticks that are in: \UH1, \UH2 ...; each(path of the stick) */
static void each_stick(void (*each)(const wchar_t *stick, void *arg), void *arg)
{
  WIN32_FIND_DATAW fd;
  HANDLE h = FindFirstFileW(L"\\UH*", &fd);
  if (h == INVALID_HANDLE_VALUE) return;
  do {
    if (!(fd.dwFileAttributes & FILE_ATTRIBUTE_DIRECTORY) || ihu_wcslen(fd.cFileName) > 40) continue;     /* \UH1, \UH10: short */
    wchar_t stick[64];
    wsprintfW(stick, L"\\%s", fd.cFileName);
    each(stick, arg);
  } while (FindNextFileW(h, &fd));
  FindClose(h);
}

/* ---- the page ---- */

static void show_conf(void)
{
  static wchar_t w[Q_MAX * Q_LEN + 8];
  wchar_t s[110];
  tile_set("configured", have_conf);
  wide(s, 110, have_conf ? conf.server : "");
  tile_set_text("server", s, (int)ihu_wcslen(s));
  int k = 0;
  for (int i = 0; have_conf && i < conf.questions; i++) {
    if (k) w[k++] = L'\n';
    k += utf16((const unsigned char *)conf.q[i], len(conf.q[i]), w + k, (int)(sizeof w / sizeof *w) - k);
  }
  tile_set_text("questions", w, k);
}
static DWORD work(void *arg);
static void start(int what, int q)
{
  if (__atomic_load_n(&state, __ATOMIC_ACQUIRE) != IDLE || have_pending) return;
  if (what != LOAD && !have_conf) return;
  if (what == ASK && (q < 0 || q >= conf.questions)) return;
  lines_n = lines_shown = 0;
  answer_n = 0; heard_n = 0; answer_ready = 0;
  stop_listening = stop_speaking = 0;
  talk_stage = what == TALK ? LISTENING : 0;
  kind = what; which = q;
  tile_set_text("progress", L"", 0);
  if (what != LOAD) { tile_set_text("answer", L"", 0); tile_set_text("heard", L"", 0); }
  unit_asked = what != LOAD && net_ask(conf.server);
  __atomic_store_n(&state, RUNNING, __ATOMIC_RELEASE);
  tile_set("busy", what);
  if (!host_thread(work, 0)) {
    say(L"The unit gives the app no second thread: try again.");
    __atomic_store_n(&state, DONE, __ATOMIC_RELEASE);
  }
}
void llm_test(void) { start(TEST, 0); }
void llm_ask(int q) { start(ASK, q); }
void llm_load(void) { start(LOAD, 0); }
void llm_talk(void) { start(TALK, 0); }
/* while it listens: the driver has finished, the sound goes now; while it speaks: quiet */
void llm_stop(void)
{
  if (__atomic_load_n(&state, __ATOMIC_ACQUIRE) != RUNNING || kind != TALK) return;
  if (talk_stage == LISTENING) stop_listening = 1;
  else if (talk_stage == SPEAKING) stop_speaking = 1;
}
void llm_choose(int yes)
{
  if (!have_pending || __atomic_load_n(&state, __ATOMIC_ACQUIRE) != IDLE) return;
  have_pending = 0;
  tile_set("pending", 0);
  if (!yes) { ihu_log(L"[llm] the server from the stick is not taken"); return; }
  wchar_t path[320];
  data_path(path, L"sensusllm.conf");
  Out o = { text, 0, sizeof text };
  puts_(&o, "# from a USB stick; the token is private\nserver="); puts_(&o, pending.server);
  puts_(&o, "\ntoken="); puts_(&o, pending.token); puts_(&o, "\nagent="); puts_(&o, pending.agent); puts_(&o, "\n");
  for (int i = 0; i < pending.questions; i++) { puts_(&o, "question="); puts_(&o, pending.q[i]); puts_(&o, "\n"); }
  int saved = write_file(path, text, o.n);
  conf = pending;
  have_conf = 1;
  ihu_log(L"[llm] server taken from the stick, %s", saved ? L"saved" : L"NOT saved");
  show_conf();
  const wchar_t *said = saved ? L"Saved on the unit. The stick may go: Test checks the way to the server." : L"Taken for now, but it could not be saved on the unit's disk.";
  tile_set_text("progress", said, (int)ihu_wcslen(said));
}

void on_start(void)
{
  wchar_t path[320];
  unsigned n;
  data_path(path, L"sensusllm.conf");
  if (read_file(path, text, sizeof text, &n) && n) {
    const wchar_t *bad = parse(text, n, &conf);
    have_conf = !bad;
    if (bad) ihu_log(L"[llm] the saved settings are not good: %s", bad);
  }
  ihu_log(have_conf ? L"[llm] server set, %d questions" : L"[llm] no server set", conf.questions);
  show_conf();
}

void on_beat(void)
{
  int s = __atomic_load_n(&state, __ATOMIC_ACQUIRE);
  unsigned n = __atomic_load_n(&lines_n, __ATOMIC_ACQUIRE);
  if (n != lines_shown) { lines_shown = n; tile_set_text("progress", lines, (int)n); }
  int stage = __atomic_load_n(&talk_stage, __ATOMIC_ACQUIRE);
  if (stage != talk_shown) { talk_shown = stage; tile_set("talk", stage); }
  if (__atomic_load_n(&answer_ready, __ATOMIC_ACQUIRE) == 1) {   /* Talk shows what was heard and the answer before it speaks */
    answer_ready = 2;
    tile_set_text("heard", heard, heard_n);
    tile_set_text("answer", answer, answer_n);
  }
  if (s != DONE) return;
  if (unit_asked) net_give_back();
  unit_asked = 0;
  if (kind == ASK || (kind == TALK && answer_ready != 2)) { tile_set_text("answer", answer, answer_n); tile_set_text("heard", heard, heard_n); }
  talk_stage = 0; talk_shown = 0; tile_set("talk", 0);
  if (kind == LOAD && loaded_ok) {
    wchar_t w[110];
    wide(w, 110, pending.server);
    have_pending = 1;
    tile_set_text("pendingServer", w, (int)ihu_wcslen(w));
    tile_set("pending", 1);
  }
  tile_set("busy", 0);
  __atomic_store_n(&state, IDLE, __ATOMIC_RELEASE);
}

/* ---- the jobs, on the second thread ---- */

static void looked(const wchar_t *stick, void *arg)
{
  int *found = arg;
  wchar_t path[96];
  unsigned n;
  if (*found) return;
  wsprintfW(path, L"%s\\sensusllm.conf", stick);
  if (!read_file(path, text, sizeof text, &n)) return;
  *found = 1;
  const wchar_t *bad = parse(text, n, &pending);
  if (bad) { SAY(L"%s has a mistake: %s", path, bad); return; }
  wchar_t w[110], a[16];
  wide(w, 110, pending.server); wide(a, 16, pending.agent);
  SAY(L"Found %s: server %s, agent %s, %d questions.", path, w, a, pending.questions);
  loaded_ok = 1;
}
static void load(void)
{
  int found = 0;
  loaded_ok = 0;
  say(L"Looks for sensusllm.conf on the USB sticks ...");
  each_stick(looked, &found);
  if (!found) say(L"No stick has sensusllm.conf in its top folder. radio/sensusllm.conf.example in the repository shows what goes in it.");
}

typedef struct { int answer, all, open, firewall; } Way;
enum { REFUSED = 10013 };
static void open_way(Way *w)
{
  w->answer = -1; w->all = w->open = 0;
  DWORD start = GetTickCount();
  while (unit_asked && w->answer == -1 && GetTickCount() - start < 2000) { Sleep(20); w->answer = net_answer(); }  /* a known car opened without ever answering */
  if (!unit_asked) say(L"The unit's network framework did not take the request; trying anyway.");
  else if (w->answer == -1) say(L"The unit did not answer in 2 s; trying anyway, as the showcase saw in a car.");
  else if (w->answer == 0) say(L"The unit opens the way to the server.");
  else SAY(L"The unit says no to the way out (%d); trying anyway.", w->answer);
}
/* a firewall rule that lets this program out on TCP 443 and DNS, or all programs: that one only for the lookup and the connection */
static void firewall(Way *w, int all)
{
  if (w->open) net_firewall_end();
  w->all = all;
  w->firewall = net_firewall(all);
  w->open = !w->firewall;
  if (w->firewall) SAY(L"The firewall rule %s could not be set: 0x%x.", all ? L"for all programs" : L"for this app", w->firewall);
}
static void close_way(Way *w) { if (w->open) net_firewall_end(); w->open = 0; }
static const wchar_t *connect_problem(int e)
{
  switch (e) {
  case NET_NO_SOCKETS: return L"the unit has no sockets for apps";
  case NET_NO_NAMES: return L"the address lookup got no answer in 10 s: is the phone's hotspot on?";
  case REFUSED: return L"blocked by the unit (10013)";
  case 11001: case 11002: case 11003: case 11004: return L"the name of the server is not found";
  case 10060: return L"no answer from the server in 8 s";
  case 10061: return L"the server refuses the connection";
  }
  return 0;
}
/* a socket, or minus */
static int connect_to(Way *w, unsigned *ms_lookup, unsigned *ms_connect)
{
  NetRoute r;
  if (!w->open) { firewall(w, w->all); if (!w->open && !w->all) firewall(w, 1); }
  int s = net_connect(conf.server, &r);
  if (s < 0 && !w->all && (-s == REFUSED || -s == NET_NO_NAMES || (-s >= 11001 && -s <= 11004))) {
    firewall(w, 1);                                       /* the unit may not go by a rule for this program alone */
    s = net_connect(conf.server, &r);
  }
  int all = w->all;
  if (w->all) close_way(w);                               /* a connection that is made needs no rule: no other program gets out from now on */
  *ms_lookup = r.lookup_ms; *ms_connect = r.connect_ms;
  if (s < 0) {
    const wchar_t *why = connect_problem(-s);
    if (why) SAY(L"No connection: %s.", why);
    else SAY(L"No connection: error %d.", -s);
  } else {
    unsigned a = r.address;
    SAY(L"DNS %u ms, TCP %u ms to %u.%u.%u.%u (address %d of %d)%s.", r.lookup_ms, r.connect_ms, a & 255, a >> 8 & 255, a >> 16 & 255, a >> 24, r.tried, r.found,
        all ? L", the firewall open for all programs while it connected" : L"");
  }
  return s;
}
/* Content-Length of a head, whatever the case of its name; -1 if there is none or it is no number */
static int content_length(const char *head, unsigned n)
{
  static const char name[] = "\r\ncontent-length:";
  for (unsigned i = 0; i + sizeof name - 1 <= n; i++) {
    unsigned j = 0;
    while (j < sizeof name - 1 && (head[i + j] | (head[i + j] >= 'A' && head[i + j] <= 'Z' ? 0x20 : 0)) == name[j]) j++;
    if (j < sizeof name - 1) continue;
    const char *p = head + i + j, *e = head + n;
    while (p < e && *p == ' ') p++;
    unsigned v = 0, digits = 0;
    for (; p < e && *p >= '0' && *p <= '9' && digits < 9; p++, digits++) v = v * 10 + (unsigned)(*p - '0');
    return digits && (p >= e || *p == '\r') ? (int)v : -1;
  }
  return -1;
}
/* the request in `wire`, the answer back in it: the status, and the body */
typedef struct { int status, tls; unsigned got, tls_ms, ms; const char *body; unsigned body_n; } Reply;
/* the head of a request: the line, the host, the token if `auth`, and for a body its kind and length */
static void head(Out *o, const char *method, const char *path, int auth, const char *type, unsigned body_n)
{
  puts_(o, method); puts_(o, " "); puts_(o, path); puts_(o, " HTTP/1.0\r\nHost: "); puts_(o, conf.server);
  puts_(o, "\r\nUser-Agent: SensusLLM/0.1\r\nAccept-Encoding: identity\r\n");
  if (auth) { puts_(o, "Authorization: Bearer "); puts_(o, conf.token); puts_(o, "\r\n"); }
  if (type) { puts_(o, "Content-Type: "); puts_(o, type); puts_(o, "\r\nContent-Length: "); putu(o, body_n); puts_(o, "\r\n"); }
  puts_(o, "\r\n");
}
/* sends req[0..req_n), the answer into buf (max bytes, one kept for a 0) */
static void exchange(Way *w, const char *req, unsigned req_n, unsigned seconds, Reply *r, char *buf, unsigned max)
{
  unsigned a, c;
  r->status = 0; r->tls = 0; r->got = 0; r->body = 0; r->body_n = 0; r->ms = 0;
  int s = connect_to(w, &a, &c);
  if (s < 0) { r->status = -1; return; }
  DWORD start = GetTickCount();
  r->tls = net_request(s, conf.server, req, req_n, seconds, buf, max - 1, &r->got, &r->tls_ms);
  r->ms = GetTickCount() - start;
  buf[r->got] = 0;
  const char *h = find(buf, r->got, "\r\n\r\n");
  if (h && r->got > 12 && same(buf, "HTTP/1.", 7) && buf[8] == ' ' && buf[12] == ' ' && buf[9] >= '1' && buf[9] <= '5' && buf[10] >= '0' && buf[10] <= '9' && buf[11] >= '0' && buf[11] <= '9') {
    r->status = (buf[9] - '0') * 100 + (buf[10] - '0') * 10 + (buf[11] - '0');
    r->body = h + 4; r->body_n = r->got - (unsigned)(r->body - buf);
  }
  /* The answer counts only when it is whole: as long as its Content-Length, or, without one, ended by TLS's goodbye (HTTP/1.0 ends a body by closing) */
  int whole = 0, length = r->body ? content_length(buf, (unsigned)(h - buf)) : -1;
  if (r->got >= max - 1) say(L"The answer is longer than the app can take.");
  else if (r->body && (r->tls == 0 || r->tls == 31)) whole = length >= 0 ? (unsigned)length == r->body_n : r->tls == 0;
  if (!whole) {
    if (r->tls == NET_TIMEOUT) SAY(L"No answer in %u s (TLS handshake and request %u ms).", seconds, r->tls_ms);
    else if (r->tls == NET_NO_CLOCK) say(L"The unit's clock cannot be read: TLS needs it.");
    else if (r->tls == NET_NO_MEMORY) say(L"Not enough memory for TLS.");
    else if (r->tls == NET_NO_RANDOM) say(L"The unit gives no random numbers: no TLS without them.");
    else if (r->tls >= 32 && r->tls < 64) SAY(L"The server's certificate is refused: BearSSL X.509 error %d. Is the unit's date right?", r->tls);
    else if (r->tls && r->tls != 31) SAY(L"TLS failed: BearSSL error %d.", r->tls);
    else SAY(L"The answer came incomplete (%u bytes).", r->got);
    r->status = -1; r->body = 0; r->body_n = 0;
  }
}
static void request(Way *w, const char *method, const char *path, int auth, const char *body, unsigned body_n, unsigned seconds, Reply *r)
{
  static char req[4096];
  Out o = { req, 0, sizeof req };
  head(&o, method, path, auth, body ? "application/json" : 0, body_n);
  if (body) put(&o, body, body_n);
  exchange(w, req, o.n, seconds, r, wire, sizeof wire);
  for (unsigned i = 0; i < o.n; i++) req[i] = 0;          /* the token stays nowhere it is not needed */
}
static void report(const wchar_t *what)
{
  Out o = { text, 0, sizeof text };
  unsigned short t[8] = { 0 };
  net_clock(t);
  wchar_t head[200];
  wsprintfW(head, L"SensusLLM %s, %s, %04u-%02u-%02u %02u:%02u:%02u UTC\r\n", tile_version(), what, t[0], t[1], t[3], t[4], t[5], t[6]);
  utf8(&o, head, (unsigned)ihu_wcslen(head));
  unsigned n = __atomic_load_n(&lines_n, __ATOMIC_ACQUIRE);
  for (unsigned i = 0, from = 0; i <= n; i++)
    if (i == n || lines[i] == L'\n') { utf8(&o, lines + from, i - from); puts_(&o, "\r\n"); from = i + 1; }
  wchar_t path[320];
  data_path(path, L"report.txt");
  write_file(path, text, o.n);
}
static void to_stick(const wchar_t *stick, void *arg)
{
  wchar_t path[96];
  wsprintfW(path, L"%s\\sensusllm-report.txt", stick);
  if (write_file(path, text, *(unsigned *)arg)) ihu_log(L"[llm] the report is on %s", stick);
}
static void report_to_sticks(void) { unsigned n = (unsigned)len(text); each_stick(to_stick, &n); }

typedef struct { DWORD size, load, total, free, page_total, page_free, virtual_total, virtual_free; } Memory;
static void test(void)
{
  unsigned short t[8] = { 0 };
  wchar_t s[110];
  wide(s, 110, conf.server);
  SAY(L"SensusLLM %s, server %s.", tile_version(), s);
  if (!net_clock(t)) say(L"Clock: cannot be read.");
  else {
    SAY(L"Clock (UTC): %04u-%02u-%02u %02u:%02u:%02u.", t[0], t[1], t[3], t[4], t[5], t[6]);
    if (t[0] < 2026) say(L"The year is too early: certificates will be refused until the unit has the date.");
  }
  void (*status)(Memory *);
  *(void **)&status = GetProcAddressW(LoadLibraryW(L"coredll.dll"), L"GlobalMemoryStatus");
  if (status) {
    Memory m = { sizeof m, 0, 0, 0, 0, 0, 0, 0 };
    status(&m);
    SAY(L"Memory: %u%% in use, %u MB of %u MB free.", m.load, m.free >> 20, m.total >> 20);
  }
  Way w;
  open_way(&w);
  Reply r;
  request(&w, "GET", "/health", 0, 0, 0, 12, &r);
  int good = r.status == 200 && r.body && jtrue(r.body, r.body + r.body_n, "ok");
  if (r.status > 0) SAY(L"HTTPS /health: %d%s, TLS handshake and request %u ms, all %u ms.", r.status, good ? L" ok" : L"", r.tls_ms, r.ms);
  if (good) {
    request(&w, "GET", "/v1/agents", 1, 0, 0, 30, &r);
    wchar_t a[16];
    wide(a, 16, conf.agent);
    int ready = r.status == 200 ? agent_ready(r.body, r.body_n, conf.agent) : 0;
    if (r.status == 200) SAY(L"Token accepted. Agent %s: %s.", a, ready > 0 ? L"ready" : ready < 0 ? L"the server's list cannot be read" : L"not installed, or no credentials on the server");
    else if (r.status == 401) say(L"The server does not accept the token: look at token= in sensusllm.conf and CAR_TOKENS on the server.");
    else if (r.status == 429) say(L"The server says: too many requests now. Wait a minute.");
    else if (r.status > 0) SAY(L"/v1/agents answers %d.", r.status);
    good = r.status == 200 && ready > 0;
  }
  close_way(&w);
  say(good ? L"Result: the way to the server works." : L"Result: something on the way does not work; the lines above say what.");
  report(L"test");
  report_to_sticks();
}
static void ask(void)
{
  static char body[2 * Q_LEN + 64];
  Out o = { body, 0, sizeof body };
  const char *q = conf.q[which];
  puts_(&o, "{\"agent\":\""); puts_(&o, conf.agent); puts_(&o, "\",\"question\":\"");
  for (const char *p = q; *p; p++) {
    unsigned char c = (unsigned char)*p;
    if (c == '"' || c == '\\') { char e[2] = { '\\', (char)c }; put(&o, e, 2); }
    else if (c < 0x20) puts_(&o, " ");
    else put(&o, p, 1);
  }
  puts_(&o, "\"}");
  wchar_t a[16];
  wide(a, 16, conf.agent);
  SAY(L"Question %d to %s, %u bytes.", which + 1, a, len(q));
  Way w;
  open_way(&w);
  Reply r;
  request(&w, "POST", "/v1/ask", 1, body, o.n, 150, &r);
  close_way(&w);
  if (r.status == 200 && r.body) {
    answer_n = json_text(r.body, r.body_n, "answer", answer, (int)(sizeof answer / sizeof *answer));
    if (answer_n < 0) {
      answer_n = json_text(r.body, r.body_n, "error", answer, (int)(sizeof answer / sizeof *answer));
      if (answer_n > 300) answer[answer_n = 300] = 0;
      if (answer_n > 0) SAY(L"The agent could not answer: %s", answer);
      answer_n = 0;
    }
    if (answer_n > 0) SAY(L"Answer: %d letters in %u ms.", answer_n, r.ms);
    else say(L"The server's reply has no answer.");
  } else if (r.status == 401) say(L"The server does not accept the token: look at token= in sensusllm.conf and CAR_TOKENS on the server.");
  else if (r.status == 429) say(L"The server says: too many questions now. Wait a minute.");
  else if (r.status > 0) {
    /* 502: the agent failed, and the kind of it; 503: busy, or the agent is not enabled */
    int n = r.body ? json_text(r.body, r.body_n, "error", answer, 300) : -1;
    if (n > 0) SAY(L"The server answers %d: %s", r.status, answer);
    else SAY(L"The server answers %d.", r.status);
    answer_n = 0;
  }
  if (answer_n < 0) answer_n = 0;
  report(L"question");
}
static unsigned jnumber(const char *s, unsigned n, const char *key)
{
  const char *ve, *v = jfield(s, s + n, key, &ve);
  unsigned x = 0;
  for (; v && v < ve && *v >= '0' && *v <= '9' && x < 100000000u; v++) x = x * 10 + (unsigned)(*v - '0');
  return x;
}
static void server_said(const Reply *r)
{
  int n = r->body ? json_text(r->body, r->body_n, "error", answer, 300) : -1;
  if (n > 0) SAY(L"The server answers %d: %s", r->status, answer);
  else SAY(L"The server answers %d.", r->status);
  answer_n = 0;
}
static void talk(void)
{
  short *sound = recorded + HEAD / 2;
  unsigned got = 0;
  VoiceHeard h;
  voice_hush();                                          /* the radio is quiet while it listens, thinks and speaks */
  say(L"Listening: speak now, or tap Done.");
  int e = voice_record(sound, VOICE_MOST_S * VOICE_RATE, &got, &stop_listening, &h);
  if (e != VOICE_OK && !(e == VOICE_NOTHING && stop_listening)) voice_release();
  if (e == VOICE_NO_MIC) { say(L"The car's microphone could not be opened."); report(L"talk"); return; }
  if (e == VOICE_SILENT_MIC) { say(L"The car's microphone gives no sound."); report(L"talk"); return; }
  if (e == VOICE_NOTHING && !stop_listening) { say(L"Nothing was heard. Tap Talk and speak."); return; }
  if (got < VOICE_RATE / 2) { voice_release(); say(L"That was too short."); return; }
  SAY(L"Heard %u.%u s, the loudest %d of 32767 (raised %d).", got / VOICE_RATE, got % VOICE_RATE * 10 / VOICE_RATE, h.peak, h.raised);
  __atomic_store_n(&talk_stage, THINKING, __ATOMIC_RELEASE);
  /* the head goes right before the sound, so that the two leave as one */
  static char top[HEAD];
  char path[64];
  Out p = { path, 0, sizeof path };
  puts_(&p, "/v1/voice?agent="); puts_(&p, conf.agent);
  Out o = { top, 0, sizeof top };
  head(&o, "POST", path, 1, "application/octet-stream", got * 2);
  char *req = (char *)sound - o.n;
  for (unsigned i = 0; i < o.n; i++) req[i] = top[i];
  Way w;
  open_way(&w);
  Reply r;
  exchange(&w, req, o.n + got * 2, 230, &r, wire, sizeof wire);
  for (unsigned i = 0; i < o.n; i++) req[i] = top[i] = 0; /* the token stays nowhere it is not needed */
  if (r.body && (r.status == 200 || r.status == 502 || r.status == 503)) {
    heard_n = json_text(r.body, r.body_n, "question", heard, (int)(sizeof heard / sizeof *heard));
    if (heard_n < 0) heard_n = 0;
  }
  if (r.status == 200 && r.body) {
    answer_n = json_text(r.body, r.body_n, "answer", answer, (int)(sizeof answer / sizeof *answer));
    if (answer_n < 0) answer_n = 0;
    char id[40];
    wchar_t wid[40];
    int idn = json_text(r.body, r.body_n, "audio", wid, 40);
    unsigned rate = jnumber(r.body, r.body_n, "rate"), bytes = jnumber(r.body, r.body_n, "bytes");
    SAY(L"Heard %d letters, answered %d, in %u ms.", heard_n, answer_n, r.ms);
    __atomic_store_n(&answer_ready, 1, __ATOMIC_RELEASE);
    if (idn <= 0 || idn > 32) {
      int m = json_text(r.body, r.body_n, "audio_error", wid, 40);
      SAY(L"No spoken answer%s%s.", m > 0 ? L": " : L"", m > 0 ? wid : L"");
    } else if (bytes > SPEECH_MOST || rate < 8000 || rate > 48000) SAY(L"The spoken answer is too long for the unit (%u bytes): read it.", bytes);
    else {
      for (int i = 0; i <= idn; i++) id[i] = (char)wid[i];
      Out q = { path, 0, sizeof path };
      puts_(&q, "/v1/audio/"); puts_(&q, id);
      static char req2[1024];
      Out o2 = { req2, 0, sizeof req2 };
      head(&o2, "GET", path, 1, 0, 0);
      char *speech = ihu_alloc(bytes + 2048);
      if (!speech) say(L"Not enough memory for the spoken answer.");
      else {
        exchange(&w, req2, o2.n, 60, &r, speech, bytes + 2048);
        for (unsigned i = 0; i < o2.n; i++) req2[i] = 0;
        if (r.status == 200 && r.body && r.body_n >= 2) {
          __atomic_store_n(&talk_stage, SPEAKING, __ATOMIC_RELEASE);
          int played = voice_play((const unsigned char *)r.body, r.body_n, (int)rate, &stop_speaking);
          if (played < 0) say(L"The car plays another source now: the answer is on the screen.");
          else if (!played) say(L"The car's sound output could not be opened: the answer is on the screen.");
        } else if (r.status > 0) SAY(L"The spoken answer: the server answers %d.", r.status);
        ihu_free(speech);
      }
    }
  } else if (r.status == 401) say(L"The server does not accept the token: look at token= in sensusllm.conf and CAR_TOKENS on the server.");
  else if (r.status == 422) say(L"The server heard no words. Try again, a little closer or louder.");
  else if (r.status == 429) say(L"The server says: too many questions now. Wait a minute.");
  else if (r.status == 404) say(L"This server has no voice yet: it needs a newer sensusLLM server.");
  else if (r.status > 0) server_said(&r);
  voice_release();
  close_way(&w);
  report(L"talk");
}
static DWORD work(void *arg)
{
  (void)arg;
  if (kind == TEST) test();
  else if (kind == ASK) ask();
  else if (kind == TALK) talk();
  else load();
  __atomic_store_n(&state, DONE, __ATOMIC_RELEASE);
  return 0;
}
